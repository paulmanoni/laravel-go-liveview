package live

import (
	"encoding/json"
	"reflect"
	"strings"
)

// TreeEntry is one live instance's part of a reply: its whole tree
// (Full), the change to the tree the browser holds (Tree without Full),
// or its whole HTML when that is smaller than the change.
type TreeEntry struct {
	ID   string  `json:"id"`
	Full bool    `json:"full,omitempty"`
	Tree any     `json:"tree,omitempty"`
	HTML *string `json:"html,omitempty"`
}

// shadow is what the browser holds, kept as hashes: per instance a tree
// of statics ids and the hash of each dynamic, with each loop item's
// key. The strings themselves are not kept, except long ones (up to
// longBudget an instance) that a token patch can be cut against.
type shadow struct {
	st       *staticTable
	sent     []uint64       // bitset of the statics ids the browser holds
	strs     map[uint64]int // long strings the browser holds, by hash
	trees    map[string]*hframe
	htmlOnly map[string]bool // instances last sent as plain HTML

	// newStatics and newStrs are what the entry being built sent, taken
	// back when that entry goes as HTML instead.
	newStatics []int
	newStrs    []uint64

	// deps are, per instance, the dependency hashes of the parts the
	// browser holds; stale is set when a kept part doesn't stand where
	// the browser holds it (track.go).
	deps  map[string]map[uint64]bool
	stale bool
}

// snapshot is a shadow's state before a reply, to go back to when the
// reply is dropped.
type snapshot struct {
	sent     []uint64
	strs     map[uint64]int
	trees    map[string]*hframe
	htmlOnly map[string]bool
	deps     map[string]map[uint64]bool
}

func (sh *shadow) snapshot() snapshot {
	s := snapshot{sent: append([]uint64(nil), sh.sent...), strs: make(map[uint64]int, len(sh.strs)),
		trees: make(map[string]*hframe, len(sh.trees)), htmlOnly: make(map[string]bool, len(sh.htmlOnly)),
		deps: make(map[string]map[uint64]bool, len(sh.deps))}
	for k, v := range sh.strs {
		s.strs[k] = v
	}
	for k, v := range sh.trees {
		s.trees[k] = v
	}
	for k, v := range sh.htmlOnly {
		s.htmlOnly[k] = v
	}
	for k, v := range sh.deps {
		s.deps[k] = v
	}
	return s
}

func (sh *shadow) restore(s snapshot) {
	sh.sent, sh.strs, sh.trees, sh.htmlOnly, sh.deps = s.sent, s.strs, s.trees, s.htmlOnly, s.deps
	sh.stale = false
}

// hframe is a frame as the browser holds it: per dynamic, a string's
// hash in vals, or in kids an *hframe, *hblock or tref (or the *lstr of
// a long string kept whole). kids is nil when every dynamic is a short
// string, as in most rows.
type hframe struct {
	sid  int32
	key  uint64 // its key's hash as a loop item; 0 for none
	dep  uint64 // the dependency hash it was rendered from; 0 for none
	vals []uint64
	kids []any
}

type hblock struct {
	items []*hframe
	dep   uint64
}

// lstr is a long string kept whole for token patches.
type lstr struct {
	h uint64
	s string
}

func newShadow(st *staticTable) *shadow {
	return &shadow{st: st, strs: map[uint64]int{}, trees: map[string]*hframe{}, htmlOnly: map[string]bool{}, deps: map[string]map[uint64]bool{}}
}

const (
	refMin     = 64       // markup this long is kept by the browser under an id
	tokenMin   = 1024     // markup this long changes by token patch
	longBudget = 16 << 10 // long strings kept whole, per instance
)

func (sh *shadow) sid(f *tframe) int {
	if f.sid == 0 {
		f.sid = sh.st.id(f.s) + 1
	}
	return f.sid - 1
}

func (sh *shadow) has(id int) bool {
	return id/64 < len(sh.sent) && sh.sent[id/64]&(1<<(id%64)) != 0
}

func (sh *shadow) mark(id int, on bool) {
	for id/64 >= len(sh.sent) {
		sh.sent = append(sh.sent, 0)
	}
	if on {
		sh.sent[id/64] |= 1 << (id % 64)
	} else {
		sh.sent[id/64] &^= 1 << (id % 64)
	}
}

// enc is a tree's full form for this connection.
func (sh *shadow) enc(n any) any {
	switch n := n.(type) {
	case string:
		return sh.str(n)
	case *tframe:
		if n.keep != 0 {
			sh.stale = true // a kept part where the browser holds none
			return ""
		}
		// The id first: a frame's first occurrence in the JSON carries its
		// statics, and the frame comes before its dynamics.
		id := sh.sid(n)
		known := sh.has(id)
		if !known {
			sh.mark(id, true)
			sh.newStatics = append(sh.newStatics, id)
		}
		d := make([]any, len(n.d))
		for i, x := range n.d {
			d[i] = sh.enc(x)
		}
		if known {
			return map[string]any{"t": id, "d": d}
		}
		return map[string]any{"t": id, "s": n.s, "d": d}
	case *tblock:
		if n.stream != nil {
			return sh.encStream(n)
		}
		if n.keep != 0 {
			sh.stale = true
			return ""
		}
		items := make([]any, len(n.items))
		for i, it := range n.items {
			items[i] = sh.enc(it)
		}
		return map[string]any{"c": items}
	case tref:
		return map[string]any{"id": string(n)}
	}
	return ""
}

// encStream is a stream's change: the browser keeps its items, so the
// change is the same whether it holds the stream or not.
func (sh *shadow) encStream(n *tblock) any {
	o := n.stream
	m := map[string]any{"st": o.ID}
	if len(n.items) > 0 {
		items := make([]any, len(n.items))
		for i, it := range n.items {
			at := -1
			if i < len(o.At) {
				at = o.At[i]
			}
			items[i] = []any{at, strings.TrimPrefix(itemKey(it), "k:"), sh.enc(it)}
		}
		m["it"] = items
	}
	if len(o.Del) > 0 {
		m["dx"] = o.Del
	}
	if o.Reset {
		m["rs"] = 1
	}
	if o.Limit > 0 {
		m["lm"] = o.Limit
	}
	return m
}

// hstream is a stream as the shadow holds it: by id, without its items.
type hstream int64

func (sh *shadow) str(s string) any {
	if len(s) < refMin {
		return s
	}
	h := hashStr(s)
	if id, ok := sh.strs[h]; ok {
		return map[string]any{"r": id}
	}
	id := len(sh.strs)
	sh.strs[h] = id
	sh.newStrs = append(sh.newStrs, h)
	return map[string]any{"r": id, "v": s}
}

// keepFrame is f as the shadow holds it; budget is what is left for
// long strings kept whole.
func (sh *shadow) keepFrame(f *tframe, budget *int, deps map[uint64]bool) *hframe {
	if f.keep != 0 {
		deps[f.held.dep] = true
		return f.held
	}
	h := &hframe{sid: int32(sh.sid(f)), dep: f.dep, vals: make([]uint64, len(f.d))}
	if f.dep != 0 {
		deps[f.dep] = true
	}
	kid := func(i int, v any) {
		if h.kids == nil {
			h.kids = make([]any, len(f.d))
		}
		h.kids[i] = v
	}
	for i, x := range f.d {
		switch x := x.(type) {
		case string:
			h.vals[i] = hashStr(x)
			if len(x) >= tokenMin && len(x) <= *budget {
				*budget -= len(x)
				kid(i, &lstr{h: h.vals[i], s: strings.Clone(x)})
			}
		case *tframe:
			kid(i, sh.keepFrame(x, budget, deps))
		case *tblock:
			if x.stream != nil {
				kid(i, hstream(x.stream.ID))
				continue
			}
			if x.keep != 0 {
				deps[x.held.dep] = true
				keepDeps(x.held, deps)
				kid(i, x.held)
				continue
			}
			b := &hblock{dep: x.dep, items: make([]*hframe, len(x.items))}
			if x.dep != 0 {
				deps[x.dep] = true
			}
			for j, it := range x.items {
				b.items[j] = sh.keepFrame(it, budget, deps)
				if it.keep == 0 {
					if k := itemKey(it); k != "" {
						b.items[j].key = hashStr(k)
					}
				}
			}
			kid(i, b)
		case tref:
			kid(i, x)
		}
	}
	return h
}

// keepDeps adds the dependency hashes of a kept block's items.
func keepDeps(b *hblock, deps map[uint64]bool) {
	for _, it := range b.items {
		if it.dep != 0 {
			deps[it.dep] = true
		}
	}
}

// held is dynamic i of h as diff takes it.
func (h *hframe) held(i int) any {
	if h.kids != nil && h.kids[i] != nil {
		return h.kids[i]
	}
	return h.vals[i]
}

// diff is the change from old, as the shadow holds it, to neu, and
// whether there is one.
func (sh *shadow) diff(old, neu any) (any, bool) {
	switch n := neu.(type) {
	case string:
		h := hashStr(n)
		switch o := old.(type) {
		case uint64:
			if o == h {
				return nil, false
			}
		case *lstr:
			if o.h == h {
				return nil, false
			}
			if len(n) >= tokenMin {
				if p := tokenPatch(o.s, n); p != nil {
					// Sizing the full send must not register the string: a
					// ref the browser never received would dangle later.
					full := n
					if _, held := sh.strs[h]; held {
						full = ""
					}
					if size(map[string]any{"p": p}) < size(full) {
						return map[string]any{"p": p}, true
					}
				}
			}
		}
		return sh.str(n), true
	case *tframe:
		if n.keep != 0 {
			if o, ok := old.(*hframe); ok && o.dep == n.keep {
				n.held = o
				return nil, false
			}
			sh.stale = true
			return nil, false
		}
		if o, ok := old.(*hframe); ok && int(o.sid) == sh.sid(n) {
			u := map[string]any{}
			for i := range n.d {
				if c, changed := sh.diff(o.held(i), n.d[i]); changed {
					u[itoa(i)] = c
				}
			}
			if len(u) == 0 {
				return nil, false
			}
			return map[string]any{"u": u}, true
		}
	case *tblock:
		if n.stream != nil {
			if o, ok := old.(hstream); ok && int64(o) == n.stream.ID && len(n.items) == 0 &&
				len(n.stream.Del) == 0 && !n.stream.Reset {
				return nil, false
			}
			return sh.encStream(n), true
		}
		if n.keep != 0 {
			if o, ok := old.(*hblock); ok && o.dep == n.keep {
				n.held = o
				return nil, false
			}
			sh.stale = true
			return nil, false
		}
		if o, ok := old.(*hblock); ok {
			steps, changed := sh.loop(o.items, n.items)
			if !changed {
				return nil, false
			}
			return map[string]any{"k": steps}, true
		}
	case tref:
		if o, ok := old.(tref); ok && o == n {
			return nil, false
		}
	}
	return sh.enc(neu), true
}

// loop is the steps that build the new items from the old ones: kept
// runs, skips, new items, changed items, and moves of keyed items.
func (sh *shadow) loop(old []*hframe, neu []*tframe) ([]any, bool) {
	steps := []any{}
	changed := len(old) != len(neu)
	run := func(n int) { // merge runs of keeps (n > 0) and skips (n < 0)
		if k := len(steps); k > 0 {
			if last, ok := steps[k-1].(int); ok && (last > 0) == (n > 0) {
				steps[k-1] = last + n
				return
			}
		}
		steps = append(steps, n)
	}
	// A kept item is the browser's item of its dependency hash: most
	// often the one at its own place.
	var claimed []bool
	var lost bool
	for i, n := range neu {
		if n.keep == 0 {
			continue
		}
		if i < len(old) && old[i].dep == n.keep {
			if claimed == nil {
				claimed = make([]bool, len(old))
			}
			n.held, claimed[i] = old[i], true
		} else {
			lost = true
		}
	}
	if lost {
		byDep := map[uint64][]int{}
		for i := len(old) - 1; i >= 0; i-- {
			if d := old[i].dep; d != 0 && (claimed == nil || !claimed[i]) {
				byDep[d] = append(byDep[d], i)
			}
		}
		for _, n := range neu {
			if n.keep == 0 || n.held != nil {
				continue
			}
			js := byDep[n.keep]
			if len(js) == 0 {
				sh.stale = true
				return nil, false
			}
			n.held = old[js[len(js)-1]]
			byDep[n.keep] = js[:len(js)-1]
		}
	}
	item := func(o *hframe, n *tframe, move int) {
		if n.keep != 0 {
			switch {
			case n.held != o && move < 0:
				sh.stale = true // by position, at another item's place
			case move >= 0:
				steps = append(steps, map[string]any{"m": move})
				changed = true
			default:
				run(1)
			}
			return
		}
		if int(o.sid) != sh.sid(n) {
			if move < 0 {
				run(-1) // the cursor's old item goes
			}
			steps = append(steps, sh.enc(n))
			changed = true
			return
		}
		c, ch := sh.diff(o, n)
		switch {
		case move >= 0 && ch:
			steps = append(steps, map[string]any{"m": move, "u": c.(map[string]any)["u"]})
			changed = true
		case move >= 0:
			steps = append(steps, map[string]any{"m": move})
			changed = true
		case ch:
			steps = append(steps, c)
			changed = true
		default:
			run(1)
		}
	}

	oldKeys, okOld := heldKeys(old)
	newKeys, okNew := newItemKeys(neu)
	if !okOld || !okNew {
		// By position.
		for i, n := range neu {
			if i < len(old) {
				item(old[i], n, -1)
			} else {
				steps = append(steps, sh.enc(n))
			}
		}
		return steps, changed
	}
	at := make(map[uint64]int, len(oldKeys))
	for i, k := range oldKeys {
		at[k] = i
	}
	wanted := make(map[uint64]bool, len(newKeys))
	for _, k := range newKeys {
		wanted[k] = true
	}
	taken := make([]bool, len(old))
	cur := 0
	for i, n := range neu {
		j, ok := at[newKeys[i]]
		if !ok || taken[j] {
			steps = append(steps, sh.enc(n))
			changed = true
			continue
		}
		if j >= cur {
			// Skip the old items before j that no new item wants.
			clear := true
			for x := cur; x < j; x++ {
				if wanted[oldKeys[x]] && !taken[x] {
					clear = false
					break
				}
			}
			if clear {
				if j > cur {
					run(-(j - cur))
					changed = true
				}
				cur = j + 1
				taken[j] = true
				item(old[j], n, -1)
				continue
			}
		}
		taken[j] = true
		item(old[j], n, j)
	}
	if !changed && cur != len(old) {
		changed = true
	}
	return steps, changed
}

// heldKeys are the keys the shadow's items were kept with; ok is false
// unless every item has a distinct one.
func heldKeys(items []*hframe) ([]uint64, bool) {
	out := make([]uint64, len(items))
	seen := make(map[uint64]bool, len(items))
	for i, it := range items {
		if it.key == 0 || seen[it.key] {
			return nil, false
		}
		seen[it.key] = true
		out[i] = it.key
	}
	return out, true
}

// newItemKeys are the hashes of the items' keys, as heldKeys reads them.
func newItemKeys(items []*tframe) ([]uint64, bool) {
	out := make([]uint64, len(items))
	seen := make(map[uint64]bool, len(items))
	for i, it := range items {
		var h uint64
		if it.keep != 0 {
			h = it.held.key
		} else if k := itemKey(it); k != "" {
			h = hashStr(k)
		}
		if h == 0 {
			return nil, false
		}
		if seen[h] {
			return nil, false
		}
		seen[h] = true
		out[i] = h
	}
	return out, true
}

// itemKey is an item's key: a live component's id, or the id (or key)
// of the item's first element; "" for none.
func itemKey(f *tframe) string {
	if !f.ikd {
		f.ikey, f.ikd = readKey(f), true
	}
	return f.ikey
}

func readKey(f *tframe) string {
	// A component reference first: the item is that instance.
	for i, d := range f.d {
		if strings.TrimSpace(f.s[i]) != "" {
			break
		}
		if r, ok := d.(tref); ok {
			return "c:" + string(r)
		}
		if _, ok := d.(string); !ok {
			break
		}
	}
	// The item's start, up to its first element's end. Most rows have
	// it whole in their first static.
	start := f.s[0]
	if !strings.Contains(start, ">") {
		var b strings.Builder
		for i, s := range f.s {
			b.WriteString(s)
			if strings.Contains(s, ">") || i == len(f.d) {
				break
			}
			x, ok := f.d[i].(string)
			if !ok {
				break
			}
			b.WriteString(x)
			if strings.Contains(x, ">") {
				break
			}
		}
		start = b.String()
	}
	if k, ok := firstKey(start); ok {
		return "k:" + k
	}
	return ""
}

// firstKey is the id, key or data-lv-key attribute of the element s
// starts with (after spaces), as `^\s*<[a-zA-Z][^>]*?\s(?:id|key|data-lv-key)="([^"]*)"`
// would read it.
func firstKey(s string) (string, bool) {
	s = strings.TrimLeft(s, " \t\n\f\r")
	if len(s) < 2 || s[0] != '<' || !('a' <= s[1]|0x20 && s[1]|0x20 <= 'z') {
		return "", false
	}
	for i := 2; i < len(s) && s[i] != '>'; i++ {
		switch s[i] {
		case ' ', '\t', '\n', '\f', '\r':
		default:
			continue
		}
		rest := s[i+1:]
		for _, a := range [...]string{`id="`, `key="`, `data-lv-key="`} {
			if strings.HasPrefix(rest, a) {
				v := rest[len(a):]
				if j := strings.IndexByte(v, '"'); j >= 0 {
					return v[:j], true
				}
			}
		}
	}
	return "", false
}

// tokens cuts markup before every < and after every >, " and &#34;.
func tokens(s string) []string {
	var out []string
	start := 0
	for i := 0; i < len(s); i++ {
		switch {
		case s[i] == '<' && i > start:
			out = append(out, s[start:i])
			start = i
		case s[i] == '>' || s[i] == '"':
			out = append(out, s[start:i+1])
			start = i + 1
		case strings.HasPrefix(s[i:], "&#34;"):
			out = append(out, s[start:i+5])
			start = i + 5
			i += 4
		}
	}
	if start < len(s) {
		out = append(out, s[start:])
	}
	return out
}

// tokenPatch is the steps from old's tokens to neu's: the common start
// and end copied, the middle inserted.
func tokenPatch(old, neu string) []any {
	a, b := tokens(old), tokens(neu)
	pre := 0
	for pre < len(a) && pre < len(b) && a[pre] == b[pre] {
		pre++
	}
	suf := 0
	for suf < len(a)-pre && suf < len(b)-pre && a[len(a)-1-suf] == b[len(b)-1-suf] {
		suf++
	}
	var steps []any
	if pre > 0 {
		steps = append(steps, pre)
	}
	if skip := len(a) - pre - suf; skip > 0 {
		steps = append(steps, -skip)
	}
	if mid := strings.Join(b[pre:len(b)-suf], ""); mid != "" {
		steps = append(steps, mid)
	}
	if suf > 0 {
		steps = append(steps, suf)
	}
	return steps
}

func size(v any) int {
	b, _ := json.Marshal(v)
	return len(b)
}

func itoa(i int) string {
	const digits = "0123456789"
	if i < 10 {
		return digits[i : i+1]
	}
	return itoa(i/10) + digits[i%10:i%10+1]
}

// entries are what a render changed for the browser: insts are the trees
// this render made (the page's under "c0"), in render order.
func (sh *shadow) entries(insts map[string]*tframe, order []string) []TreeEntry {
	var out []TreeEntry
	for _, id := range order {
		t := insts[id]
		budget := longBudget
		old, held := sh.trees[id]
		sh.newStatics, sh.newStrs = sh.newStatics[:0], sh.newStrs[:0]
		deps := make(map[uint64]bool, len(sh.deps[id]))
		if !held || sh.htmlOnly[id] {
			out = append(out, TreeEntry{ID: id, Full: true, Tree: sh.enc(t)})
			if sh.stale {
				return nil
			}
			delete(sh.htmlOnly, id)
			sh.trees[id] = sh.keepFrame(t, &budget, deps)
			sh.deps[id] = deps
			continue
		}
		c, changed := sh.diff(old, t)
		if sh.stale {
			return nil
		}
		sh.trees[id] = sh.keepFrame(t, &budget, deps)
		sh.deps[id] = deps
		if !changed {
			continue
		}
		if !hasRefs(t) && !hasKept(t) {
			h := htmlOf(t, nil)
			if len(h)+16 < size(c) {
				out = append(out, TreeEntry{ID: id, HTML: &h})
				for _, k := range sh.newStatics {
					sh.mark(k, false)
				}
				for _, k := range sh.newStrs {
					delete(sh.strs, k)
				}
				sh.htmlOnly[id] = true
				continue
			}
		}
		out = append(out, TreeEntry{ID: id, Tree: c})
	}
	return out
}

// differs is the first instance of a full render that the shadow holds
// differently, or "".
func (sh *shadow) differs(insts map[string]*tframe, order []string) string {
	for _, id := range order {
		budget := longBudget
		h := sh.keepFrame(insts[id], &budget, map[uint64]bool{})
		if !reflect.DeepEqual(h, sh.trees[id]) {
			return id
		}
	}
	return ""
}

// forget drops the instances the browser no longer reaches from c0.
func (sh *shadow) forget() {
	reach := map[string]bool{}
	var walk func(n any)
	walk = func(n any) {
		switch n := n.(type) {
		case *hframe:
			for _, d := range n.kids {
				walk(d)
			}
		case *hblock:
			for _, it := range n.items {
				walk(it)
			}
		case tref:
			if !reach[string(n)] {
				reach[string(n)] = true
				if t := sh.trees[string(n)]; t != nil {
					walk(t)
				}
			}
		}
	}
	reach["c0"] = true
	if t := sh.trees["c0"]; t != nil {
		walk(t)
	}
	for id := range sh.trees {
		if !reach[id] {
			delete(sh.trees, id)
			delete(sh.htmlOnly, id)
			delete(sh.deps, id)
		}
	}
}

// hasKept reports whether a tree holds kept parts, which only the
// browser can write out.
func hasKept(n any) bool {
	switch n := n.(type) {
	case *tframe:
		if n.keep != 0 {
			return true
		}
		for _, d := range n.d {
			if hasKept(d) {
				return true
			}
		}
	case *tblock:
		if n.keep != 0 || n.stream != nil {
			return true // a stream's items are the browser's too
		}
		for _, it := range n.items {
			if hasKept(it) {
				return true
			}
		}
	}
	return false
}
