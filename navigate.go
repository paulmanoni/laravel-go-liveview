package live

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

// A navigate between live pages sends the new page's root and, for the
// layout around it, only what changed from the layout the browser holds:
//
//	GET /orders  X-Live-Navigate: 1  X-Live-Layout: <key the browser holds>
//	→ {"title", "root", "layout": key, "ops"?: token steps | "text"?: layout}
//
// A layout is the document with the page's root cut out (a NUL marks
// where it goes), keyed by its hash. The engine keeps recent layouts, so
// it can diff the one a browser holds against the new one; a browser
// whose layout it no longer has gets the text whole, as on its first
// navigate.

// layoutCache keeps the layouts the engine served last.
type layoutCache struct {
	mu    sync.Mutex
	texts map[string]string
	order []string
}

const layoutCacheSize = 256

func (c *layoutCache) get(key string) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	t, ok := c.texts[key]
	return t, ok
}

func (c *layoutCache) put(key, text string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.texts == nil {
		c.texts = map[string]string{}
	}
	if _, ok := c.texts[key]; ok {
		return
	}
	c.texts[key] = text
	c.order = append(c.order, key)
	if len(c.order) > layoutCacheSize {
		delete(c.texts, c.order[0])
		c.order = c.order[1:]
	}
}

func layoutKey(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:9])
}

// navReply is the answer to a navigate.
type navReply struct {
	Title  string `json:"title"`
	Root   string `json:"root"`
	Layout string `json:"layout"`
	Ops    []any  `json:"ops,omitempty"`
	Text   string `json:"text,omitempty"`
	// Patch, in place of Root, is the page's change in the browser's
	// own session.
	Patch *serverMsg `json:"patch,omitempty"`
}

// serveDocument writes a page's first render: the document, or for a
// navigate the root and the layout's changes.
func (e *Engine) serveDocument(w http.ResponseWriter, r *http.Request, page any, doc, root string) {
	w.Header().Add("Vary", "X-Live-Navigate, X-Live-Layout")
	at := strings.Index(doc, root)
	if r.Header.Get("X-Live-Navigate") == "" || at < 0 {
		// A full load, or a layout that didn't place the page where it
		// can be cut out.
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, doc)
		return
	}
	text := doc[:at] + "\x00" + doc[at+len(root):]
	reply := e.layoutReply(r, page, text)
	reply.Root = root
	writeNav(w, reply)
}

// layoutReply is a navigate's reply for the layout text: nothing when
// the browser holds it, else its changes from the one it holds, or it
// whole.
func (e *Engine) layoutReply(r *http.Request, page any, text string) navReply {
	key := layoutKey(text)
	e.layouts.put(key, text)
	reply := navReply{Title: titleOf(page), Layout: key}
	if held := r.Header.Get("X-Live-Layout"); held != key {
		if old, ok := e.layouts.get(held); ok && held != "" {
			reply.Ops = layoutPatch(old, text)
		}
		if reply.Ops == nil || size(reply.Ops) >= len(text) {
			reply.Ops, reply.Text = nil, text
		}
	}
	return reply
}

func writeNav(w http.ResponseWriter, reply navReply) {
	w.Header().Set("Content-Type", "application/vnd.live+json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(reply)
}

// layoutPatch is the token steps from old to neu, as the browser applies
// a long string's (n keep, -n skip, "…" insert), with every unchanged
// run kept: a moved aria-current costs two small edits, not the markup
// between them. It is Myers' diff over tokens; past maxEdits it returns
// nil, and the caller sends the text.
func layoutPatch(old, neu string) []any {
	a, b := tokens(old), tokens(neu)
	const maxEdits = 500
	n, m := len(a), len(b)
	max := n + m
	if max > 0 && maxEdits < max {
		max = maxEdits
	}
	off := max + 1
	v := make([]int, 2*max+3)
	var trace [][]int
	found := false
	for d := 0; d <= max && !found; d++ {
		snap := make([]int, len(v))
		copy(snap, v)
		trace = append(trace, snap)
		for k := -d; k <= d; k += 2 {
			var x int
			if k == -d || k != d && v[off+k-1] < v[off+k+1] {
				x = v[off+k+1]
			} else {
				x = v[off+k-1] + 1
			}
			y := x - k
			for x < n && y < m && a[x] == b[y] {
				x++
				y++
			}
			v[off+k] = x
			if x >= n && y >= m {
				found = true
				break
			}
		}
	}
	if !found {
		return nil
	}
	// Walk back through the trace into keep / skip / insert operations.
	type op struct {
		kind byte // '=', '-', '+'
		tok  string
	}
	var ops []op
	x, y := n, m
	for d := len(trace) - 1; d >= 0; d-- {
		vv := trace[d]
		k := x - y
		var prevK int
		if k == -d || k != d && vv[off+k-1] < vv[off+k+1] {
			prevK = k + 1
		} else {
			prevK = k - 1
		}
		prevX := vv[off+prevK]
		prevY := prevX - prevK
		for x > prevX && y > prevY {
			x--
			y--
			ops = append(ops, op{'=', a[x]})
		}
		if d == 0 {
			break
		}
		if x == prevX {
			y--
			ops = append(ops, op{'+', b[y]})
		} else {
			x--
			ops = append(ops, op{'-', a[x]})
		}
	}
	for i, j := 0, len(ops)-1; i < j; i, j = i+1, j-1 {
		ops[i], ops[j] = ops[j], ops[i]
	}
	var steps []any
	var ins strings.Builder
	keep, skip := 0, 0
	flush := func() {
		if keep > 0 {
			steps = append(steps, keep)
			keep = 0
		}
		if skip > 0 {
			steps = append(steps, -skip)
			skip = 0
		}
		if ins.Len() > 0 {
			steps = append(steps, ins.String())
			ins.Reset()
		}
	}
	for _, o := range ops {
		switch o.kind {
		case '=':
			if skip > 0 || ins.Len() > 0 {
				flush()
			}
			keep++
		case '-':
			if keep > 0 {
				flush()
			}
			skip++
		case '+':
			if keep > 0 {
				flush()
			}
			ins.WriteString(o.tok)
		}
	}
	flush()
	if steps == nil {
		steps = []any{}
	}
	return steps
}

// A navigate from a page whose browser names its session (X-Live-Session)
// renders the new page into that session: the browser keeps its root, and
// the reply is the change from the trees it holds. Statics it was sent
// stay, so markup the two pages share (a page header, a table) costs only
// its values. The route ran as for any request; the old page's live
// components are gone, the new page's mount, as on a load.

// heldSession is the session id names, for a navigate from r: pending or
// joined by a websocket, from the page's owner.
func (e *Engine) heldSession(id string, r *http.Request) *Session {
	if id == "" {
		return nil
	}
	if v, ok := e.sockets.Load(id); ok {
		if p := v.(*pendingSession); p.owner == e.owner(r) {
			return p.s
		}
		return nil
	}
	return e.borrow(id, r)
}

// navigate makes page the session's, from request r, and returns what
// changed for the browser; false, with the session as it was, when the
// page needs another transport than the one the browser has open.
func (s *Session) navigate(ctx context.Context, page any, r *http.Request) (Patch, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	old := struct {
		page   any
		comps  map[string]*liveEntry
		byCID  map[string]string
		nextC  int
		req    *http.Request
		joined bool
		snap   snapshot
	}{s.page, s.comps, s.byCID, s.nextC, s.req, s.joined, s.sh.snapshot()}
	s.page, s.comps, s.byCID, s.nextC = page, map[string]*liveEntry{}, map[string]string{}, 0
	s.req, s.joined = r.Clone(context.Background()), false
	suspended := s.suspended.Swap(false)
	s.js, s.emits = nil, nil
	s.sh.deps = map[string]map[uint64]bool{} // nothing of the old page is kept by value
	s.deferMu.Lock()
	oldDeferred := s.deferred
	s.deferred = nil
	s.deferMu.Unlock()
	trees, err := s.update(context.WithValue(ctx, sessionKey{}, s), "", nil)
	if err != nil || s.e.transportFor(s) != s.tr {
		s.page, s.comps, s.byCID, s.nextC, s.req, s.joined = old.page, old.comps, old.byCID, old.nextC, old.req, old.joined
		s.sh.restore(old.snap)
		s.suspended.Store(suspended)
		s.deferMu.Lock()
		s.deferred = oldDeferred
		s.deferMu.Unlock()
		return Patch{}, false
	}
	return s.stamp(Patch{Trees: trees, JS: s.js}), true
}

// serveNavigate answers a navigate rendered into the browser's session:
// the page's changes, and the layout's.
func (e *Engine) serveNavigate(w http.ResponseWriter, r *http.Request, layout *componentType, page any, s *Session, p Patch) {
	const cut = "<lv-root-cut></lv-root-cut>"
	text, err := e.document(r.Context(), layout, page, cut)
	text = strings.Replace(text, cut, "\x00", 1)
	if err != nil || strings.Count(text, "\x00") != 1 {
		http.Error(w, "live: the layout can't be cut around the page", http.StatusInternalServerError)
		return
	}
	reply := e.layoutReply(r, page, text)
	reply.Patch = &serverMsg{T: "ok", Patch: p}
	writeNav(w, reply)
	if s.waits() {
		// As on a join: what the page loads once it shows comes after.
		// The request's context: what its middleware put there, such as
		// the signed-in user, is the page's.
		e.background(context.WithoutCancel(r.Context()), func(ctx context.Context) {
			cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
			defer cancel()
			if p, ok := s.connected(cctx); ok {
				s.enqueue(serverMsg{T: "ok", Patch: p})
			}
		})
	}
}
