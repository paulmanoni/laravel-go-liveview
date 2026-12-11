package live

import (
	"encoding/binary"
	"hash/maphash"
	"html/template"
	"math"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"text/template/parse"
)

// Change tracking. When the templates load, each {{range}}, {{if}} and
// {{with}} that is not inside a range body, and each item of such a
// range, is wrapped in a check:
//
//	{{$lvk := lvSkip $ <id> . $vars...}}{{$lvk}}{{if lvRun $lvk}}…{{end}}
//
// lvSkip hashes what the part reads (fields of the dot or of $, and the
// variables from outside it, found by walking its parse tree). When the
// browser already holds that part as rendered from the same values, it
// writes a keep marker and the part does not run; otherwise it writes the
// hash, kept with the part for the next event. A part that calls a
// function other than the pure built-ins, or another template, is never
// wrapped. The diff checks that a kept part stands where the browser
// holds it; when it doesn't, the instance renders again in full.
const (
	mDep  = "\x00h" // a part's dependency hash: 16 hex digits and \x00
	mKeep = "\x00s" // a kept part, by its dependency hash
)

// read is a value a part depends on: a path of fields from the dot, $
// or a variable.
type read struct {
	base byte // '.', '$' or 'v'
	vr   int  // the variable's index among the call's arguments
	path []string
}

type partInfo struct {
	reads  []read
	parent int // for an item: its range's part; -1 for a block
}

var parts = struct {
	sync.RWMutex
	list  []partInfo
	byKey map[string]int
}{byKey: map[string]int{}}

// addPart registers a part, by its source: templates parsed again (as in
// Dev) reuse the ids of the parts they had, so the registry stays bounded.
func addPart(p partInfo, src []parse.Node) int {
	var b strings.Builder
	b.WriteString(strconv.Itoa(p.parent))
	for _, n := range src {
		b.WriteByte(0)
		b.WriteString(n.String())
	}
	key := b.String()
	parts.Lock()
	defer parts.Unlock()
	if id, ok := parts.byKey[key]; ok {
		return id
	}
	parts.list = append(parts.list, p)
	parts.byKey[key] = len(parts.list) - 1
	return len(parts.list) - 1
}

func part(i int) partInfo {
	parts.RLock()
	defer parts.RUnlock()
	return parts.list[i]
}

// pure are the functions a tracked part may call: their output depends
// on their arguments only.
var pure = map[string]bool{
	"and": true, "or": true, "not": true, "len": true, "index": true, "slice": true,
	"eq": true, "ne": true, "lt": true, "le": true, "gt": true, "ge": true,
	"print": true, "printf": true, "println": true, "html": true, "js": true, "urlquery": true,
	"json": true, "list": true, "dict": true, "dump": true, "bind": true, "event": true,
}

// reads walks a part's nodes for what it reads. ok is false when the part
// can't be tracked.
type reader struct {
	reads    []read
	vars     []string        // outside variables read, by first use
	declared map[string]bool // variables the part declares
	ok       bool
	pure     map[string]bool // the engine's pure functions besides the built-in ones
	ranges   int             // ranges the walk is inside
	brk      bool            // a break of the range around the part
}

func (rd *reader) use(base byte, name string, path []string) {
	r := read{base: base, path: path}
	if base == 'v' {
		r.vr = -1
		for i, v := range rd.vars {
			if v == name {
				r.vr = i
			}
		}
		if r.vr < 0 {
			rd.vars = append(rd.vars, name)
			r.vr = len(rd.vars) - 1
		}
	}
	rd.reads = append(rd.reads, r)
}

func (rd *reader) node(n parse.Node, dot bool) {
	if !rd.ok || n == nil {
		return
	}
	switch n := n.(type) {
	case *parse.ListNode:
		if n != nil {
			for _, c := range n.Nodes {
				rd.node(c, dot)
			}
		}
	case *parse.BreakNode:
		if rd.ranges == 0 {
			rd.brk = true
		}
	case *parse.TextNode, *parse.CommentNode, *parse.ContinueNode,
		*parse.BoolNode, *parse.NumberNode, *parse.StringNode, *parse.NilNode:
	case *parse.ActionNode:
		rd.pipe(n.Pipe, dot)
	case *parse.IfNode:
		rd.pipe(n.Pipe, dot)
		rd.node(n.List, dot)
		rd.node(n.ElseList, dot)
	case *parse.WithNode:
		rd.pipe(n.Pipe, dot)
		rd.node(n.List, false) // the dot is the pipe's value, read above
		rd.node(n.ElseList, dot)
	case *parse.RangeNode:
		rd.pipe(n.Pipe, dot)
		rd.ranges++
		rd.node(n.List, false)
		rd.ranges--
		rd.node(n.ElseList, dot)
	case *parse.PipeNode:
		rd.pipe(n, dot)
	case *parse.DotNode:
		if dot {
			rd.use('.', "", nil)
		}
	case *parse.FieldNode:
		if dot {
			rd.use('.', "", n.Ident)
		}
	case *parse.VariableNode:
		name := n.Ident[0]
		switch {
		case name == "$":
			rd.use('$', "", n.Ident[1:])
		case rd.declared[name]:
		default:
			rd.use('v', name, n.Ident[1:])
		}
	case *parse.ChainNode:
		rd.node(n.Node, dot) // its fields read into that value, hashed whole
	case *parse.IdentifierNode:
		if !pure[n.Ident] && !rd.pure[n.Ident] && !strings.HasPrefix(n.Ident, "_html_template_") {
			rd.ok = false
		}
	default: // a template call, or anything new
		rd.ok = false
	}
}

func (rd *reader) pipe(p *parse.PipeNode, dot bool) {
	if p == nil {
		return
	}
	for _, c := range p.Cmds {
		for _, a := range c.Args {
			rd.node(a, dot)
		}
	}
	for _, v := range p.Decl {
		if p.IsAssign && !rd.declared[v.Ident[0]] {
			rd.ok = false // sets a variable outside: a skipped part wouldn't
		}
		rd.declared[v.Ident[0]] = true
	}
}

func (tr tracker) readsOf(nodes []parse.Node, declared []string) (*reader, bool) {
	rd := &reader{declared: map[string]bool{}, ok: true, pure: tr.pure}
	for _, d := range declared {
		rd.declared[d] = true
	}
	for _, n := range nodes {
		rd.node(n, true)
	}
	return rd, rd.ok
}

// skipFuncs are the functions the wrappers call.
var skipFuncs = template.FuncMap{"lvSkip": lvSkip}

// lvMark is what lvSkip returns: the marker to write, held up to its
// capacity. Its length is what {{if}} tests: zero for a kept part, so one
// call both writes the marker and decides whether the part runs.
type lvMark []byte

func (m lvMark) String() string {
	if cap(m) == 1 {
		return "" // noMark: no hash, the part runs
	}
	return string(m[:cap(m)])
}

var noMark = lvMark(make([]byte, 1, 1)[:1:1])

// wrapper is a part's check, around body.
func wrapper(id int, vars []string, body []parse.Node) []parse.Node {
	src := `{{if $lvk := lvSkip $ ` + strconv.Itoa(id) + ` .}}{{$lvk}}{{else}}{{$lvk}}{{end}}`
	trees, err := parse.Parse("lv", src, "{{", "}}", map[string]any(skipFuncs))
	if err != nil {
		panic(err) // a fixed template
	}
	n := trees["lv"].Root.Nodes[0].(*parse.IfNode)
	call := n.Pipe.Cmds[0]
	for _, v := range vars {
		call.Args = append(call.Args, &parse.VariableNode{NodeType: parse.NodeVariable, Ident: []string{v}})
	}
	n.List.Nodes = append(n.List.Nodes, body...)
	return []parse.Node{n}
}

// tracker wraps the parts of an engine's templates; pure is the engine's
// own pure functions (Config.PureFuncs).
type tracker struct{ pure map[string]bool }

// track wraps the parts of a marked list that change tracking can skip.
// It runs after markList, on lists outside any range body.
func (tr tracker) track(l *parse.ListNode) {
	if l == nil {
		return
	}
	out := make([]parse.Node, 0, len(l.Nodes))
	for i := 0; i < len(l.Nodes); i++ {
		n := l.Nodes[i]
		// markList left each block as mBlock, the node, mBlockEnd.
		if t, ok := n.(*parse.TextNode); ok && string(t.Text) == mBlock && i+2 < len(l.Nodes) {
			blk := l.Nodes[i+1]
			out = append(out, n)
			if rd, ok := tr.readsOf([]parse.Node{blk}, nil); ok {
				id := addPart(partInfo{reads: rd.reads, parent: -1}, []parse.Node{blk})
				if r, isRange := blk.(*parse.RangeNode); isRange {
					tr.trackItems(r, id)
				} else {
					tr.trackInner(blk)
				}
				out = append(out, wrapper(id, rd.vars, []parse.Node{blk})...)
			} else {
				tr.trackInner(blk)
				out = append(out, blk)
			}
			out = append(out, l.Nodes[i+2])
			i += 2
			continue
		}
		out = append(out, n)
	}
	l.Nodes = out
}

// trackInner tracks inside an if or with that isn't tracked whole.
func (tr tracker) trackInner(n parse.Node) {
	switch n := n.(type) {
	case *parse.IfNode:
		tr.track(n.List)
		tr.track(n.ElseList)
	case *parse.WithNode:
		tr.track(n.List)
		tr.track(n.ElseList)
	case *parse.RangeNode:
		tr.track(n.ElseList)
	}
}

// trackItems wraps each iteration of a tracked range: its body sits
// between mItem and mItemEnd.
func (tr tracker) trackItems(r *parse.RangeNode, parent int) {
	l := r.List
	if l == nil || len(l.Nodes) < 2 {
		return
	}
	body := l.Nodes[1 : len(l.Nodes)-1]
	// The range's own variables are outside the item: passed like any other.
	// A kept item doesn't run, so it can't break the range.
	rd, ok := tr.readsOf(body, nil)
	if !ok || rd.brk {
		tr.track(r.ElseList)
		return
	}
	id := addPart(partInfo{reads: rd.reads, parent: parent}, body)
	nodes := []parse.Node{l.Nodes[0]}
	nodes = append(nodes, wrapper(id, rd.vars, append([]parse.Node(nil), body...))...)
	nodes = append(nodes, l.Nodes[len(l.Nodes)-1])
	l.Nodes = nodes
	tr.track(r.ElseList)
}

// lvSkip is a part's check: a keep marker when the browser holds the part
// as rendered from the same values, else the hash to keep with it ("" when
// the values can't be hashed).
func lvSkip(root any, id int, dot any, vars ...any) lvMark {
	f, err := frameOf(root)
	if err != nil || f.r.s == nil {
		return noMark
	}
	p := part(id)
	var h maphash.Hash
	h.SetSeed(seed)
	var b [8]byte
	binary.LittleEndian.PutUint64(b[:], uint64(id))
	h.Write(b[:])
	r := f.r
	if r.occ == nil {
		r.occ = map[occKey]int{}
	}
	key := occKey{f.cid, id}
	occ := r.occ[key]
	if p.parent >= 0 {
		occ = r.occ[occKey{f.cid, p.parent}] // the range this item is in
	} else {
		occ++
		r.occ[key] = occ
	}
	binary.LittleEndian.PutUint64(b[:], uint64(occ))
	h.Write(b[:])
	for _, rd := range p.reads {
		var base reflect.Value
		switch rd.base {
		case '.':
			base = reflect.ValueOf(dot)
		case '$':
			base = reflect.ValueOf(root)
		default:
			if rd.vr >= len(vars) {
				return noMark
			}
			base = reflect.ValueOf(vars[rd.vr])
		}
		v, ok := follow(base, rd.path)
		if !ok || !hashValue(&h, v, 0, nil) {
			return noMark
		}
	}
	sum := h.Sum64()
	if sum == 0 {
		sum = 1 // 0 means "no hash"
	}
	m := make([]byte, 19)
	m[0], m[1], m[18] = 0, 'h', 0
	const digits = "0123456789abcdef"
	for i := 0; i < 16; i++ {
		m[17-i] = digits[sum>>(4*i)&15]
	}
	inst := f.cid
	if inst == "" {
		inst = "c0"
	}
	if r.s.track && r.s.sh.deps[inst][sum] {
		m[1] = 's'
		return lvMark(m[:0])
	}
	return lvMark(m)
}

type occKey struct {
	cid string
	id  int
}

// follow walks a path of fields (or string map keys) from v, as the
// template does; ok is false at anything else, a method included.
func follow(v reflect.Value, path []string) (reflect.Value, bool) {
	for _, name := range path {
		for v.IsValid() && (v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface) {
			if v.IsNil() {
				return reflect.Value{}, false
			}
			v = v.Elem()
		}
		switch v.Kind() {
		case reflect.Struct:
			idx := fieldIndex(v.Type(), name)
			if idx == nil {
				return reflect.Value{}, false
			}
			v = v.FieldByIndex(idx)
		case reflect.Map:
			if v.Type().Key().Kind() != reflect.String {
				return reflect.Value{}, false
			}
			v = v.MapIndex(reflect.ValueOf(name).Convert(v.Type().Key()))
		default:
			return reflect.Value{}, false
		}
	}
	return v, true
}

var fields sync.Map // fieldKey -> []int; nil when there's no such exported field

type fieldKey struct {
	t    reflect.Type
	name string
}

// fieldIndex is the index of t's exported field name, or nil.
func fieldIndex(t reflect.Type, name string) []int {
	k := fieldKey{t, name}
	if v, ok := fields.Load(k); ok {
		return v.([]int)
	}
	sf, ok := t.FieldByName(name)
	var idx []int
	if ok && sf.IsExported() {
		idx = sf.Index
	}
	fields.Store(k, idx)
	return idx
}

// hashValue writes v, followed deeply, into h; false for what can't be
// hashed (a func or a channel) or nests too deep.
func hashValue(h *maphash.Hash, v reflect.Value, depth int, seen map[uintptr]bool) bool {
	if depth > 32 {
		return false
	}
	var b [8]byte
	u64 := func(x uint64) {
		binary.LittleEndian.PutUint64(b[:], x)
		h.Write(b[:])
	}
	if !v.IsValid() {
		h.WriteByte(0)
		return true
	}
	switch v.Kind() {
	case reflect.Bool:
		if v.Bool() {
			h.WriteByte(1)
		} else {
			h.WriteByte(2)
		}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		u64(uint64(v.Int()))
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		u64(v.Uint())
	case reflect.Float32, reflect.Float64:
		u64(math.Float64bits(v.Float()))
	case reflect.Complex64, reflect.Complex128:
		c := v.Complex()
		u64(math.Float64bits(real(c)))
		u64(math.Float64bits(imag(c)))
	case reflect.String:
		u64(uint64(v.Len()))
		h.WriteString(v.String())
	case reflect.Slice, reflect.Array:
		if v.Kind() == reflect.Slice && v.IsNil() {
			h.WriteByte(0)
			return true
		}
		u64(uint64(v.Len()))
		if v.Type().Elem().Kind() == reflect.Uint8 && v.Kind() == reflect.Slice {
			h.Write(v.Bytes())
			return true
		}
		for i := 0; i < v.Len(); i++ {
			if !hashValue(h, v.Index(i), depth+1, seen) {
				return false
			}
		}
	case reflect.Map:
		if v.IsNil() {
			h.WriteByte(0)
			return true
		}
		u64(uint64(v.Len()))
		// Entries in any order: sum their own hashes.
		var sum uint64
		it := v.MapRange()
		for it.Next() {
			var e maphash.Hash
			e.SetSeed(seed)
			if !hashValue(&e, it.Key(), depth+1, seen) || !hashValue(&e, it.Value(), depth+1, seen) {
				return false
			}
			sum += e.Sum64()
		}
		u64(sum)
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			if !hashValue(h, v.Field(i), depth+1, seen) {
				return false
			}
		}
	case reflect.Pointer:
		if v.IsNil() {
			h.WriteByte(0)
			return true
		}
		if seen == nil {
			seen = map[uintptr]bool{}
		}
		p := v.Pointer()
		if seen[p] {
			u64(uint64(p))
			return true
		}
		seen[p] = true
		defer delete(seen, p)
		h.WriteByte(3)
		return hashValue(h, v.Elem(), depth+1, seen)
	case reflect.Interface:
		if v.IsNil() {
			h.WriteByte(0)
			return true
		}
		h.WriteString(v.Elem().Type().String())
		return hashValue(h, v.Elem(), depth+1, seen)
	default: // func, chan, unsafe pointer
		return v.IsNil()
	}
	return true
}
