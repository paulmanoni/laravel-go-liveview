package live

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// browser is what client/live.js does with trees, in Go: it applies
// replies to its own copy, so tests can check that the copy's HTML is
// the server's.
type browser struct {
	statics map[int][]string
	strs    map[int]string
	trees   map[string]any // decoded frames, or a string for an html entry
	streams map[int]*cstream
}

type cstream struct {
	keys  []string
	items []*cframe
	limit int
}

type cstreamRef int

func newBrowser() *browser {
	return &browser{statics: map[int][]string{}, strs: map[int]string{}, trees: map[string]any{}, streams: map[int]*cstream{}}
}

type cframe struct {
	t int
	s []string
	d []any
}

type cblock struct{ items []*cframe }

type cref string

// apply takes a reply's entries, as JSON travels.
func (b *browser) apply(t *testing.T, entries []TreeEntry) {
	t.Helper()
	raw, _ := json.Marshal(entries)
	var es []struct {
		ID   string          `json:"id"`
		Full bool            `json:"full"`
		Tree json.RawMessage `json:"tree"`
		HTML *string         `json:"html"`
	}
	if err := json.Unmarshal(raw, &es); err != nil {
		t.Fatal(err)
	}
	for _, e := range es {
		var v any
		if len(e.Tree) > 0 {
			d := json.NewDecoder(strings.NewReader(string(e.Tree)))
			d.UseNumber()
			if err := d.Decode(&v); err != nil {
				t.Fatal(err)
			}
		}
		switch {
		case e.HTML != nil:
			b.trees[e.ID] = *e.HTML
		case e.Full:
			b.trees[e.ID] = b.decode(t, v)
		default:
			old, ok := b.trees[e.ID].(*cframe)
			if !ok {
				t.Fatalf("change for %s, which the browser holds as %T", e.ID, b.trees[e.ID])
			}
			b.trees[e.ID] = b.change(t, old, v)
		}
	}
}

func (b *browser) decode(t *testing.T, v any) any {
	switch v := v.(type) {
	case string:
		return v
	case map[string]any:
		if _, ok := v["st"]; ok {
			return b.stream(t, v)
		}
		if id, ok := v["id"]; ok {
			return cref(id.(string))
		}
		if r, ok := v["r"]; ok {
			n := num(r)
			if s, ok := v["v"]; ok {
				b.strs[n] = s.(string)
			}
			return b.strs[n]
		}
		if c, ok := v["c"]; ok {
			blk := &cblock{}
			for _, it := range c.([]any) {
				blk.items = append(blk.items, b.decode(t, it).(*cframe))
			}
			return blk
		}
		id := num(v["t"])
		if s, ok := v["s"]; ok {
			var ss []string
			for _, x := range s.([]any) {
				ss = append(ss, x.(string))
			}
			b.statics[id] = ss
		}
		f := &cframe{t: id, s: b.statics[id]}
		dd, ok := v["d"].([]any)
		if !ok {
			t.Fatalf("bad node %s", jsonOf(v))
		}
		for _, x := range dd {
			f.d = append(f.d, b.decode(t, x))
		}
		if len(f.s) != len(f.d)+1 {
			t.Fatalf("frame %d: %d statics, %d dynamics", id, len(f.s), len(f.d))
		}
		return f
	}
	t.Fatalf("decode %T", v)
	return nil
}

func (b *browser) stream(t *testing.T, v map[string]any) cstreamRef {
	id := num(v["st"])
	s := b.streams[id]
	if s == nil || v["rs"] != nil {
		ns := &cstream{}
		if s != nil {
			ns.limit = s.limit
		}
		s = ns
		b.streams[id] = s
	}
	if v["lm"] != nil {
		s.limit = num(v["lm"])
	}
	if dx, ok := v["dx"].([]any); ok {
		for _, k := range dx {
			if i := slices.Index(s.keys, k.(string)); i >= 0 {
				s.keys = slices.Delete(s.keys, i, i+1)
				s.items = slices.Delete(s.items, i, i+1)
			}
		}
	}
	front := false
	its, _ := v["it"].([]any)
	for _, x := range its {
		e := x.([]any)
		at, key, f := num(e[0]), e[1].(string), b.decode(t, e[2]).(*cframe)
		i := -1
		if key != "" {
			i = slices.Index(s.keys, key)
		}
		switch {
		case i >= 0:
			s.items[i] = f
		case at == 0:
			s.keys = append([]string{key}, s.keys...)
			s.items = append([]*cframe{f}, s.items...)
			front = true
		default:
			s.keys = append(s.keys, key)
			s.items = append(s.items, f)
			front = false
		}
	}
	for s.limit > 0 && len(s.items) > s.limit {
		if front {
			s.keys, s.items = s.keys[:len(s.keys)-1], s.items[:len(s.items)-1]
		} else {
			s.keys, s.items = s.keys[1:], s.items[1:]
		}
	}
	return cstreamRef(id)
}

func num(v any) int {
	n, _ := strconv.Atoi(fmt.Sprint(v))
	return n
}

// change applies {"u":{i:X}} to a frame.
func (b *browser) change(t *testing.T, f *cframe, v any) *cframe {
	u := v.(map[string]any)["u"].(map[string]any)
	nf := &cframe{t: f.t, s: f.s, d: append([]any(nil), f.d...)}
	idx := make([]string, 0, len(u))
	for k := range u {
		idx = append(idx, k)
	}
	sort.Strings(idx)
	for _, k := range idx {
		i := num(k)
		nf.d[i] = b.changeDyn(t, nf.d[i], u[k])
	}
	return nf
}

func (b *browser) changeDyn(t *testing.T, old any, x any) any {
	m, ok := x.(map[string]any)
	if !ok {
		return x.(string)
	}
	switch {
	case m["u"] != nil:
		return b.change(t, old.(*cframe), m)
	case m["k"] != nil:
		return b.loop(t, old.(*cblock), m["k"].([]any))
	case m["p"] != nil:
		return applyTokens(old.(string), m["p"].([]any))
	}
	return b.decode(t, m)
}

func (b *browser) loop(t *testing.T, old *cblock, steps []any) *cblock {
	out := &cblock{}
	cur := 0
	for _, st := range steps {
		switch st := st.(type) {
		case json.Number:
			n := num(st)
			if n > 0 {
				out.items = append(out.items, old.items[cur:cur+n]...)
				cur += n
			} else {
				cur += -n
			}
		case map[string]any:
			switch {
			case st["m"] != nil:
				it := old.items[num(st["m"])]
				if st["u"] != nil {
					it = b.change(t, it, map[string]any{"u": st["u"]})
				}
				out.items = append(out.items, it)
			case st["u"] != nil:
				out.items = append(out.items, b.change(t, old.items[cur], st))
				cur++
			default:
				out.items = append(out.items, b.decode(t, st).(*cframe))
			}
		}
	}
	return out
}

func applyTokens(old string, steps []any) string {
	toks := tokens(old)
	var b strings.Builder
	cur := 0
	for _, st := range steps {
		switch st := st.(type) {
		case json.Number:
			n := num(st)
			if n > 0 {
				b.WriteString(strings.Join(toks[cur:cur+n], ""))
				cur += n
			} else {
				cur += -n
			}
		case string:
			b.WriteString(st)
		case []any:
			p, n := num(st[0]), num(st[1])
			b.WriteString(strings.Join(toks[p:p+n], ""))
		}
	}
	return b.String()
}

func (b *browser) html(id string) string {
	var sb strings.Builder
	b.write(&sb, b.trees[id])
	return sb.String()
}

func (b *browser) write(sb *strings.Builder, n any) {
	switch n := n.(type) {
	case string:
		sb.WriteString(n)
	case *cframe:
		for i, s := range n.s {
			sb.WriteString(s)
			if i < len(n.d) {
				b.write(sb, n.d[i])
			}
		}
	case *cblock:
		for _, it := range n.items {
			b.write(sb, it)
		}
	case cref:
		b.write(sb, b.trees[string(n)])
	case cstreamRef:
		for _, it := range b.streams[int(n)].items {
			b.write(sb, it)
		}
	}
}

// same checks the browser's page against the session's.
func (b *browser) same(t *testing.T, s *Session) {
	t.Helper()
	if got, want := b.html("c0"), s.html(); got != want {
		t.Fatalf("browser HTML differs:\n got %s\nwant %s", got, want)
	}
}

func jsonOf(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
