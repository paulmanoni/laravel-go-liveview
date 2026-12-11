package live

import (
	"context"
	_ "embed"
	"encoding/json"
	"html/template"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

//go:embed client/live.js
var clientJS []byte

//go:embed client/vue.js
var vueJS []byte

//go:embed client/react.js
var reactJS []byte

// clientMsg is what the browser sends.
type clientMsg struct {
	T    string         `json:"t"` // "join", "event", "resync" or "patch"
	Ref  int            `json:"ref"`
	S    string         `json:"s,omitempty"`
	Name string         `json:"name,omitempty"`
	C    string         `json:"c,omitempty"` // the live component, "" for the page
	Args map[string]any `json:"args,omitempty"`
	URL  string         `json:"url,omitempty"` // a patch's new address
}

// serverMsg is what the server answers.
type serverMsg struct {
	T   string `json:"t"` // "render" (every tree), "ok" (a patch) or "reload"
	Ref int    `json:"ref"`
	Patch
}

// Runtime serves the engine's own paths under Config.Prefix: the client
// script and the websocket. Mount it at Prefix + "/".
func (e *Engine) Runtime() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+e.cfg.Prefix+"/live.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		_, _ = w.Write([]byte(strings.Replace(string(clientJS), "__LIVE_PREFIX__", template.JSEscapeString(e.cfg.Prefix), 1)))
	})
	for name, src := range map[string][]byte{"vue.js": vueJS, "react.js": reactJS} {
		mux.HandleFunc("GET "+e.cfg.Prefix+"/"+name, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
			_, _ = w.Write(src)
		})
	}
	mux.HandleFunc("GET "+e.cfg.Prefix+"/components.js", func(w http.ResponseWriter, r *http.Request) {
		b := e.bundle()
		serveJS(w, r, b.index, b.hash)
	})
	mux.HandleFunc("GET "+e.cfg.Prefix+"/c/{file}", func(w http.ResponseWriter, r *http.Request) {
		b := e.bundle()
		tag := strings.TrimSuffix(r.PathValue("file"), ".js")
		src, ok := b.modules[tag]
		if !ok {
			http.NotFound(w, r)
			return
		}
		serveJS(w, r, src, b.hashes[tag])
	})
	mux.HandleFunc("GET "+e.cfg.Prefix+"/f/{path...}", func(w http.ResponseWriter, r *http.Request) {
		src, ok := e.bundle().files[r.PathValue("path")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		serveJS(w, r, src, "")
	})
	mux.HandleFunc("GET "+e.cfg.Prefix+"/ws", e.serveSocket)
	mux.HandleFunc("POST "+e.cfg.Prefix+"/s/{id}", e.servePost)
	mux.HandleFunc("GET "+e.cfg.Prefix+"/s/{id}/events", e.serveEvents)
	mux.HandleFunc("GET "+e.cfg.Prefix+"/s/{id}/poll", e.servePoll)
	return mux
}

// serveJS serves a script; a request naming its current hash (?v=) may
// cache it for good.
func serveJS(w http.ResponseWriter, r *http.Request, src, hash string) {
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	if hash != "" && r.URL.Query().Get("v") == hash {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "no-cache")
	}
	_, _ = io.WriteString(w, src)
}

func (e *Engine) serveSocket(w http.ResponseWriter, r *http.Request) {
	c, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer c.CloseNow()
	ctx := r.Context()

	var join clientMsg
	if err := wsjson.Read(ctx, c, &join); err != nil || join.T != "join" {
		c.Close(websocket.StatusPolicyViolation, "expected join")
		return
	}
	s := e.take(join.S, r)
	if s == nil {
		_ = wsjson.Write(ctx, c, serverMsg{T: "reload", Ref: join.Ref})
		c.Close(websocket.StatusNormalClosure, "session expired")
		return
	}
	// A dropped socket can join the session again within SessionTTL,
	// from the same owner.
	defer func() {
		e.sockets.Delete(s.id)
		e.pending.Store(s.id, &pendingSession{s: s, owner: e.owner(r), expires: time.Now().Add(e.cfg.SessionTTL)})
	}()
	if err := wsjson.Write(ctx, c, serverMsg{T: "render", Ref: join.Ref, Patch: s.RenderContext(ctx)}); err != nil {
		return
	}
	// Messages outside a reply, such as the Connected of a page navigated
	// to in this session.
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-s.outSig:
				for _, m := range s.drain() {
					if wsjson.Write(ctx, c, m) != nil {
						return
					}
				}
			}
		}
	}()
	// What the page loads once its browser is there, such as a slow query.
	cctx, cancel := context.WithTimeout(withBase(ctx, nil, r), 30*time.Second)
	p, ok := s.connected(cctx)
	cancel()
	if ok {
		if err := wsjson.Write(ctx, c, serverMsg{T: "ok", Patch: p}); err != nil {
			return
		}
	}
	for {
		var m clientMsg
		if err := wsjson.Read(ctx, c, &m); err != nil {
			return
		}
		if m.T == "resync" {
			if err := wsjson.Write(ctx, c, serverMsg{T: "render", Ref: m.Ref, Patch: s.RenderContext(ctx)}); err != nil {
				return
			}
			continue
		}
		if m.T != "event" && m.T != "patch" {
			continue
		}
		evCtx, cancel := context.WithTimeout(withBase(ctx, nil, r), 30*time.Second)
		var p Patch
		if m.T == "patch" {
			p = s.patchTo(evCtx, m.URL)
		} else {
			p = s.ComponentEvent(evCtx, m.C, m.Name, m.Args)
		}
		cancel()
		if err := wsjson.Write(ctx, c, serverMsg{T: "ok", Ref: m.Ref, Patch: p}); err != nil {
			return
		}
	}
}

func jsonJS(v any) (template.JS, error) {
	b, err := json.Marshal(v)
	return template.JS(b), err
}
