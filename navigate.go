package live

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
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
	key := layoutKey(text)
	e.layouts.put(key, text)
	reply := navReply{Title: titleOf(page), Root: root, Layout: key}
	if held := r.Header.Get("X-Live-Layout"); held != key {
		if old, ok := e.layouts.get(held); ok && held != "" {
			reply.Ops = layoutPatch(old, text)
		}
		if reply.Ops == nil || size(reply.Ops) >= len(text) {
			reply.Ops, reply.Text = nil, text
		}
	}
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
