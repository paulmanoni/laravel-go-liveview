package live

import (
	"encoding/json"
	"regexp"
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

// shadow is what the browser holds: the statics and long strings it was
// sent, by id, and each instance's tree.
type shadow struct {
	statics  map[string]int
	strs     map[string]int
	trees    map[string]*tframe
	htmlOnly map[string]bool // instances last sent as plain HTML

	// newStatics and newStrs are the ids handed out by the entry being
	// built, taken back when that entry goes as HTML instead.
	newStatics, newStrs []string
}

func newShadow() *shadow {
	return &shadow{statics: map[string]int{}, strs: map[string]int{}, trees: map[string]*tframe{}, htmlOnly: map[string]bool{}}
}

const (
	refMin   = 64   // markup this long is kept by the browser under an id
	tokenMin = 1024 // markup this long changes by token patch
)

// enc is a tree's full form for this connection.
func (sh *shadow) enc(n any) any {
	switch n := n.(type) {
	case string:
		return sh.str(n)
	case *tframe:
		// The id first: a frame's first occurrence in the JSON carries its
		// statics, and the frame comes before its dynamics.
		id, known := sh.statics[n.skey()]
		if !known {
			id = len(sh.statics)
			sh.statics[n.skey()] = id
			sh.newStatics = append(sh.newStatics, n.skey())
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

func (sh *shadow) str(s string) any {
	if len(s) < refMin {
		return s
	}
	if id, ok := sh.strs[s]; ok {
		return map[string]any{"r": id}
	}
	id := len(sh.strs)
	sh.strs[s] = id
	sh.newStrs = append(sh.newStrs, s)
	return map[string]any{"r": id, "v": s}
}

// diff is the change from old to neu, and whether there is one.
func (sh *shadow) diff(old, neu any) (any, bool) {
	switch n := neu.(type) {
	case string:
		o, ok := old.(string)
		if ok && o == n {
			return nil, false
		}
		if ok && len(o) >= tokenMin && len(n) >= tokenMin {
			if p := tokenPatch(o, n); p != nil {
				// Sizing the full send must not register the string: a
				// ref the browser never received would dangle later.
				full := n
				if _, held := sh.strs[n]; held {
					full = ""
				}
				if size(map[string]any{"p": p}) < size(full) {
					return map[string]any{"p": p}, true
				}
				return sh.str(n), true
			}
		}
		return sh.str(n), true
	case *tframe:
		if o, ok := old.(*tframe); ok && o.skey() == n.skey() {
			u := map[string]any{}
			for i := range n.d {
				if c, changed := sh.diff(o.d[i], n.d[i]); changed {
					u[itoa(i)] = c
				}
			}
			if len(u) == 0 {
				return nil, false
			}
			return map[string]any{"u": u}, true
		}
	case *tblock:
		if o, ok := old.(*tblock); ok {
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
func (sh *shadow) loop(old, neu []*tframe) ([]any, bool) {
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
	item := func(o, n *tframe, move int) {
		if o.skey() != n.skey() {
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

	oldKeys, okOld := itemKeys(old)
	newKeys, okNew := itemKeys(neu)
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
	at := map[string]int{}
	for i, k := range oldKeys {
		at[k] = i
	}
	wanted := map[string]bool{}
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

var keyRe = regexp.MustCompile(`^\s*<[a-zA-Z][^>]*?\s(?:id|key|data-lv-key)="([^"]*)"`)

// itemKeys are the items' keys: a live component's id, or the id (or key)
// of the item's first element. ok is false unless every item has a
// distinct one.
func itemKeys(items []*tframe) ([]string, bool) {
	out := make([]string, len(items))
	seen := map[string]bool{}
	for i, it := range items {
		k := itemKey(it)
		if k == "" || seen[k] {
			return nil, false
		}
		seen[k] = true
		out[i] = k
	}
	return out, true
}

func itemKey(f *tframe) string {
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
	var b strings.Builder
	for i, s := range f.s {
		b.WriteString(s)
		if strings.Contains(b.String(), ">") || i == len(f.d) {
			break
		}
		if x, ok := f.d[i].(string); ok {
			b.WriteString(x)
		} else {
			break
		}
	}
	if m := keyRe.FindStringSubmatch(b.String()); m != nil {
		return "k:" + m[1]
	}
	return ""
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
		old, held := sh.trees[id]
		if !held || sh.htmlOnly[id] {
			out = append(out, TreeEntry{ID: id, Full: true, Tree: sh.enc(t)})
			delete(sh.htmlOnly, id)
			sh.trees[id] = t
			continue
		}
		sh.newStatics, sh.newStrs = sh.newStatics[:0], sh.newStrs[:0]
		c, changed := sh.diff(old, t)
		sh.trees[id] = t
		if !changed {
			continue
		}
		if !hasRefs(t) {
			h := htmlOf(t, nil)
			if len(h)+16 < size(c) {
				out = append(out, TreeEntry{ID: id, HTML: &h})
				for _, k := range sh.newStatics {
					delete(sh.statics, k)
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

// forget drops the instances the browser no longer reaches from c0.
func (sh *shadow) forget() {
	reach := map[string]bool{}
	var walk func(n any)
	walk = func(n any) {
		switch n := n.(type) {
		case *tframe:
			for _, d := range n.d {
				walk(d)
			}
		case *tblock:
			for _, it := range n.items {
				walk(it)
			}
		case tref:
			if !reach[string(n)] {
				reach[string(n)] = true
				walk(sh.trees[string(n)])
			}
		}
	}
	reach["c0"] = true
	walk(sh.trees["c0"])
	for id := range sh.trees {
		if !reach[id] {
			delete(sh.trees, id)
			delete(sh.htmlOnly, id)
		}
	}
}
