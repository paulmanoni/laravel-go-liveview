package live

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"time"
)

// Transports carry the same messages a websocket does: a session diffs
// its renders against what it sent last whichever way they travel, and
// versions (Patch.V, Patch.Base) let the browser spot a reply it missed.
//
//	POST Prefix/s/{id}          one clientMsg; the reply is a JSON array of serverMsg
//	GET  Prefix/s/{id}/events   server-sent events: messages outside a reply
//	GET  Prefix/s/{id}/poll     the same, for a proxy that buffers events
const (
	transportWebsocket = "websocket"
	transportSSE       = "sse"
	transportHTTP      = "http"
)

// transportFor is the transport a page starts with: Config.Transport, or
// by use. Live components keep their state between events, so they get
// the websocket; a page that loads in Connected needs a way to be told,
// so SSE; any other page only answers events, so HTTP.
func (e *Engine) transportFor(s *Session) string {
	switch e.cfg.Transport {
	case transportWebsocket, transportSSE, transportHTTP:
		return e.cfg.Transport
	}
	if len(s.comps) > 0 {
		return transportWebsocket
	}
	if reflect.ValueOf(s.page).MethodByName("Connected").IsValid() {
		return transportSSE
	}
	return transportHTTP
}

// borrow is the pending session id for an HTTP message from r: the
// page's owner, before it expires. Unlike take, it leaves the session
// pending, with a new expiry, so the next message finds it; a websocket
// that joins takes it over.
func (e *Engine) borrow(id string, r *http.Request) *Session {
	for {
		v, ok := e.pending.Load(id)
		if !ok {
			return nil
		}
		p := v.(*pendingSession)
		if p.owner != e.owner(r) || time.Now().After(p.expires) {
			return nil
		}
		next := &pendingSession{s: p.s, owner: p.owner, expires: time.Now().Add(e.cfg.SessionTTL)}
		if e.pending.CompareAndSwap(id, v, next) {
			return p.s
		}
	}
}

// sameOrigin refuses a request another site's page made: a browser sends
// Origin on POST and on cross-origin GETs.
func sameOrigin(r *http.Request) bool {
	o := r.Header.Get("Origin")
	if o == "" {
		return r.Header.Get("Sec-Fetch-Site") != "cross-site"
	}
	u, err := url.Parse(o)
	return err == nil && u.Host == r.Host
}

func (e *Engine) servePost(w http.ResponseWriter, r *http.Request) {
	if !sameOrigin(r) || !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		http.Error(w, "live: forbidden", http.StatusForbidden)
		return
	}
	var m clientMsg
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&m); err != nil {
		http.Error(w, "live: bad message", http.StatusBadRequest)
		return
	}
	s := e.borrow(r.PathValue("id"), r)
	if s == nil {
		writeMsgs(w, []serverMsg{{T: "reload", Ref: m.Ref}})
		return
	}
	s.hmu.Lock()
	defer s.hmu.Unlock()
	if m.Ref != 0 && m.Ref == s.lastRef {
		writeMsgs(w, s.lastReply) // a retry: the handler ran already
		return
	}
	ctx, cancel := context.WithTimeout(withBase(r.Context(), w, r), 30*time.Second)
	defer cancel()
	msgs := s.handle(ctx, m)
	s.lastRef, s.lastReply = m.Ref, msgs
	writeMsgs(w, msgs)
}

// handle answers one message from the browser, on any transport but the
// websocket's join.
func (s *Session) handle(ctx context.Context, m clientMsg) []serverMsg {
	switch m.T {
	case "join":
		msgs := []serverMsg{{T: "render", Ref: m.Ref, Patch: s.RenderContext(ctx)}}
		if reflect.ValueOf(s.page).MethodByName("Connected").IsValid() {
			// What the page loads once the browser is there arrives on
			// the event stream, so the join answers at once.
			bctx := context.WithoutCancel(ctx)
			if b, ok := ctx.Value(baseKey{}).(base); ok {
				bctx = withBase(bctx, nil, b.r) // the reply is written by then
			}
			s.e.background(bctx, func(ctx context.Context) {
				cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
				defer cancel()
				if p, ok := s.connected(cctx); ok {
					s.enqueue(serverMsg{T: "ok", Patch: p})
				}
			})
		}
		return msgs
	case "resync":
		return []serverMsg{{T: "render", Ref: m.Ref, Patch: s.RenderContext(ctx)}}
	case "event":
		return []serverMsg{{T: "ok", Ref: m.Ref, Patch: s.ComponentEvent(ctx, m.C, m.Name, m.Args)}}
	case "patch":
		return []serverMsg{{T: "ok", Ref: m.Ref, Patch: s.patchTo(ctx, m.URL)}}
	}
	return []serverMsg{{T: "ok", Ref: m.Ref}}
}

func writeMsgs(w http.ResponseWriter, msgs []serverMsg) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(msgs)
}

// enqueue queues a message for the event stream.
func (s *Session) enqueue(m serverMsg) {
	s.outMu.Lock()
	s.out = append(s.out, m)
	s.outMu.Unlock()
	select {
	case s.outSig <- struct{}{}:
	default:
	}
}

func (s *Session) drain() []serverMsg {
	s.outMu.Lock()
	defer s.outMu.Unlock()
	out := s.out
	s.out = nil
	return out
}

// serveEvents streams the messages a session sends outside a reply, as
// server-sent events.
func (e *Engine) serveEvents(w http.ResponseWriter, r *http.Request) {
	if !sameOrigin(r) {
		http.Error(w, "live: forbidden", http.StatusForbidden)
		return
	}
	id := r.PathValue("id")
	s := e.borrow(id, r)
	fl, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "live: streaming unsupported", http.StatusInternalServerError)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no")
	if s == nil {
		writeEvent(w, serverMsg{T: "reload"})
		fl.Flush()
		return
	}
	_, _ = fmt.Fprint(w, ": open\n\n")
	fl.Flush()
	beat := time.NewTicker(15 * time.Second)
	defer beat.Stop()
	for {
		for _, m := range s.drain() {
			writeEvent(w, m)
		}
		fl.Flush()
		select {
		case <-r.Context().Done():
			return
		case <-s.outSig:
		case <-beat.C:
			if e.borrow(id, r) == nil {
				return // taken by a websocket, or expired
			}
			_, _ = fmt.Fprint(w, ": beat\n\n")
		}
	}
}

func writeEvent(w http.ResponseWriter, m serverMsg) {
	b, _ := json.Marshal(m)
	_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
}

// servePoll answers with the messages queued outside a reply, waiting
// up to 25 seconds for one.
func (e *Engine) servePoll(w http.ResponseWriter, r *http.Request) {
	if !sameOrigin(r) {
		http.Error(w, "live: forbidden", http.StatusForbidden)
		return
	}
	s := e.borrow(r.PathValue("id"), r)
	if s == nil {
		writeMsgs(w, []serverMsg{{T: "reload"}})
		return
	}
	t := time.NewTimer(25 * time.Second)
	defer t.Stop()
	for {
		if msgs := s.drain(); len(msgs) > 0 {
			writeMsgs(w, msgs)
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-t.C:
			writeMsgs(w, []serverMsg{})
			return
		case <-s.outSig:
		}
	}
}

// patchTo moves the page to u, an address of the same route: the page
// stays, its HandleParams runs and what changed goes back. An address
// of another route, or a page without HandleParams, answers with a
// command to navigate there instead.
func (s *Session) patchTo(ctx context.Context, raw string) Patch {
	s.mu.Lock()
	if s.req == nil {
		s.mu.Unlock()
		return Patch{Error: s.e.errorText(errors.New("live: this session has no page request to patch"))}
	}
	u, err := s.req.URL.Parse(raw)
	ok := err == nil && (u.Host == "" || u.Host == s.req.Host) && s.e.sameRoute(s.req.URL, u) &&
		reflect.ValueOf(s.page).MethodByName("HandleParams").IsValid()
	s.mu.Unlock()
	if !ok {
		// Another route, or a page that takes no new address (Mount may
		// need what the route's middleware loads): load it anew.
		return Patch{JS: []Command{{Op: "visit", Arg: raw}}}
	}
	u.Scheme, u.Host = "", ""
	return s.within(ctx, u.RequestURI(), func(ctx context.Context) Patch { return s.patchIn(ctx, u) })
}

// patchIn moves the page to u, a page of its route.
func (s *Session) patchIn(ctx context.Context, u *url.URL) Patch {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.injectAll(ctx)
	s.js, s.emits = nil, nil
	ctx = context.WithValue(ctx, sessionKey{}, s)
	req := s.req.Clone(ctx)
	req.URL = u
	req.RequestURI = u.RequestURI()
	pv := reflect.ValueOf(s.page)
	if err := callHook(pv, "HandleParams", ctx, req); err != nil {
		return Patch{Error: s.e.errorText(err), JS: s.js}
	}
	s.req = req.Clone(context.Background())
	trees, err := s.update(ctx, "", nil)
	if err != nil {
		return Patch{Error: s.e.errorText(err), JS: s.js}
	}
	p := s.stamp(Patch{Trees: trees, JS: s.js})
	p.URL = u.RequestURI()
	return p
}

func (e *Engine) sameRoute(a, b *url.URL) bool {
	if e.cfg.SameRoute != nil {
		return e.cfg.SameRoute(a, b)
	}
	return a.Path == b.Path
}

// PushPatch moves the page whose event handler is running to u, an
// address of the same route: the browser's address changes and the
// page's HandleParams runs, without a new page load. An address of
// another route, or a page without HandleParams, is a PushNavigate.
func PushPatch(ctx context.Context, u string) {
	Push(ctx, Command{Op: "patch", Arg: u})
}

// PushNavigate goes to u: in place, keeping the browser's scripts and
// styles, when u is another live page with the same ones; else as a
// full page load. Command{Op: "navigate"} stays a full load.
func PushNavigate(ctx context.Context, u string) {
	Push(ctx, Command{Op: "visit", Arg: u})
}
