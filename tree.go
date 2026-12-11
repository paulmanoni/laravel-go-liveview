package live

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html/template"
	"io"
	"strconv"
	"strings"
	"text/template/parse"
)

// Render trees. After html/template has escaped the templates, every
// {{action}}, {{range}}/{{if}}/{{with}} and live component is wrapped in
// markers, so a render's output says which parts the template fixes
// (statics) and which it computed (dynamics). The session keeps the trees
// the browser holds and sends only what changed in them.
const (
	mDyn      = "\x00d" // a dynamic: an action's output
	mDynEnd   = "\x00e"
	mBlock    = "\x00b" // a block: range, if or with
	mBlockEnd = "\x00f"
	mItem     = "\x00i" // one item of a block: an iteration or a branch
	mItemEnd  = "\x00j"
	mInst     = "\x00c" // a live component: followed by its id and \x00
	mInstEnd  = "\x00k"
)

// dispatch is the one template executed directly: html/template escapes
// it, and with it everything it may call, exactly once.
const dispatch = "$lv"

type lvCall struct {
	N string
	D any
}

// prepare escapes the set through the dispatch template and marks the
// escaped trees.
func prepare(t *template.Template, tracking bool, pure map[string]bool) error {
	var names []string
	for _, tt := range t.Templates() {
		n := tt.Name()
		if n == "" || n == dispatch || tt.Tree == nil || tt.Tree.Root == nil || strings.HasSuffix(n, ".html") && isBlank(tt.Tree.Root) {
			continue
		}
		names = append(names, n)
	}
	var b strings.Builder
	b.WriteString(`{{define "` + dispatch + `"}}`)
	for i, n := range names {
		if i == 0 {
			b.WriteString(`{{if eq .N ` + quote(n) + `}}`)
		} else {
			b.WriteString(`{{else if eq .N ` + quote(n) + `}}`)
		}
		b.WriteString(`{{template ` + quote(n) + ` .D}}`)
	}
	if len(names) > 0 {
		b.WriteString(`{{end}}`)
	}
	b.WriteString(`{{end}}`)
	if _, err := t.New(dispatch).Parse(b.String()); err != nil {
		return err
	}
	// Executing it with no name runs nothing, but escapes everything.
	if err := t.ExecuteTemplate(io.Discard, dispatch, lvCall{}); err != nil {
		return err
	}
	for _, tt := range t.Templates() {
		if tt.Name() == dispatch || tt.Tree == nil || tt.Tree.Root == nil {
			continue
		}
		markList(tt.Tree.Root, "")
		if tracking {
			tracker{pure}.track(tt.Tree.Root)
		}
	}
	return nil
}

func quote(s string) string { return fmt.Sprintf("%q", s) }

func isBlank(l *parse.ListNode) bool {
	for _, n := range l.Nodes {
		if t, ok := n.(*parse.TextNode); !ok || len(bytes.TrimSpace(t.Text)) > 0 {
			return false
		}
	}
	return true
}

func text(s string) *parse.TextNode {
	return &parse.TextNode{NodeType: parse.NodeText, Text: []byte(s)}
}

// markList wraps the nodes of a list in markers. closers is what a
// {{break}} or {{continue}} here must write to close the markers open
// since its range's item began.
func markList(l *parse.ListNode, closers string) {
	if l == nil {
		return
	}
	out := make([]parse.Node, 0, len(l.Nodes)*3)
	for _, n := range l.Nodes {
		switch n := n.(type) {
		case *parse.ActionNode:
			if len(n.Pipe.Decl) > 0 || isMarkerCall(n) {
				out = append(out, n) // a declaration writes nothing
				continue
			}
			out = append(out, text(mDyn), n, text(mDynEnd))
		case *parse.TemplateNode:
			out = append(out, text(mDyn), n, text(mDynEnd))
		case *parse.IfNode:
			inner := ""
			if closers != "" {
				inner = mItemEnd + mBlockEnd + closers
			}
			markItem(n.List, inner)
			markItem(n.ElseList, inner)
			out = append(out, text(mBlock), n, text(mBlockEnd))
		case *parse.RangeNode:
			if x := streamRange(n); x != nil {
				out = append(out, streamMarker(x))
			}
			markItem(n.List, mItemEnd)
			markItem(n.ElseList, "")
			out = append(out, text(mBlock), n, text(mBlockEnd))
		case *parse.WithNode:
			inner := ""
			if closers != "" {
				inner = mItemEnd + mBlockEnd + closers
			}
			markItem(n.List, inner)
			markItem(n.ElseList, inner)
			out = append(out, text(mBlock), n, text(mBlockEnd))
		case *parse.BreakNode, *parse.ContinueNode:
			// The iteration ends here: close what is open in it first.
			out = append(out, text(closers), n)
		default:
			out = append(out, n)
		}
	}
	l.Nodes = out
}

func markItem(l *parse.ListNode, closers string) {
	if l == nil {
		return
	}
	markList(l, closers)
	l.Nodes = append(append([]parse.Node{text(mItem)}, l.Nodes...), text(mItemEnd))
}

// isMarkerCall is {{lvC $}} or {{lvE}}, which write markers themselves.
func isMarkerCall(n *parse.ActionNode) bool {
	if len(n.Pipe.Cmds) == 0 || len(n.Pipe.Cmds[0].Args) == 0 {
		return false
	}
	id, ok := n.Pipe.Cmds[0].Args[0].(*parse.IdentifierNode)
	return ok && (id.Ident == "lvC" || id.Ident == "lvE")
}

// executeTo runs template name through the dispatch template.
func executeTo(t *template.Template, w io.Writer, name string, data any) error {
	if t.Lookup(name) == nil {
		return fmt.Errorf("html/template: no such template %q", name)
	}
	return t.ExecuteTemplate(w, dispatch, lvCall{N: name, D: data})
}

// stripMarkers is a render's plain HTML.
func stripMarkers(s string) string {
	if !strings.Contains(s, "\x00") {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] != 0 || i+1 >= len(s) {
			b.WriteByte(s[i])
			continue
		}
		i++
		if s[i] == 'c' || s[i] == 'h' || s[i] == 's' || s[i] == 't' {
			if k := strings.IndexByte(s[i+1:], 0); k >= 0 {
				i += k + 1
			}
		}
	}
	return b.String()
}

// The tree a render builds. A dynamic is a string (markup), a *tframe
// (a nested frame), a *tblock (a block's items) or a tref (a live
// component, whose tree is kept by its id).
type tframe struct {
	s    []string
	d    []any
	sid  int    // statics id + 1, once looked up
	ikey string // item key, once read
	ikd  bool   // ikey was read
	dep  uint64 // the dependency hash it was rendered from (track.go)
	keep uint64 // kept: the browser's part of this dependency hash stands
	held *hframe
}

type tblock struct {
	items  []*tframe
	stream *streamOps // a stream's block: items to add, kept by the browser
	dep    uint64
	keep   uint64
	held   *hblock
}

type tref string

// parseTree reads a marked render into the tree of its root and the
// trees of the live components it rendered (by id, in render order).
func parseTree(out string) (root *tframe, insts map[string]*tframe, order []string) {
	p := &treeParser{src: out, insts: map[string]*tframe{}}
	root = p.frame()
	return root, p.insts, p.order
}

type treeParser struct {
	src   string
	i     int
	insts map[string]*tframe
	order []string
	ops   *streamOps // read, for the block that follows
}

// frame reads text and dynamics up to a closing marker (left unread).
func (p *treeParser) frame() *tframe {
	f := &tframe{}
	var cur strings.Builder
	push := func(d any) {
		f.s = append(f.s, cur.String())
		cur.Reset()
		f.d = append(f.d, d)
	}
	for p.i < len(p.src) {
		k := strings.IndexByte(p.src[p.i:], 0)
		if k < 0 || p.i+k+1 >= len(p.src) {
			cur.WriteString(p.src[p.i:])
			p.i = len(p.src)
			break
		}
		cur.WriteString(p.src[p.i : p.i+k])
		p.i += k
		switch p.src[p.i+1] {
		case 'e', 'f', 'j', 'k':
			f.s = append(f.s, cur.String())
			return f
		case 'd':
			p.i += 2
			inner := p.frame()
			p.expect('e')
			push(collapse(inner))
		case 't':
			end := strings.IndexByte(p.src[p.i+2:], 0)
			if end < 0 {
				p.i = len(p.src)
				continue
			}
			ops := &streamOps{}
			if json.Unmarshal([]byte(p.src[p.i+2:p.i+2+end]), ops) == nil {
				p.ops = ops
			}
			p.i += 2 + end + 1
		case 'b':
			p.i += 2
			b := &tblock{stream: p.ops}
			p.ops = nil
			switch k, h := p.hash(); k {
			case 'h':
				b.dep = h
			case 's':
				b.keep = h
				p.skipTo('f')
				push(b)
				continue
			}
			for p.i+1 < len(p.src) && p.src[p.i] == 0 && p.src[p.i+1] == 'i' {
				p.i += 2
				b.items = append(b.items, p.frame())
				p.expect('j')
			}
			p.skipTo('f')
			push(b)
		case 'c':
			end := strings.IndexByte(p.src[p.i+2:], 0)
			if end < 0 {
				p.i = len(p.src)
				continue
			}
			id := p.src[p.i+2 : p.i+2+end]
			p.i += 2 + end + 1
			inner := p.frame()
			p.expect('k')
			if _, dup := p.insts[id]; !dup {
				p.order = append(p.order, id)
			}
			p.insts[id] = inner
			push(tref(id))
		case 'h', 's':
			k, h := p.hash()
			if k == 'h' {
				f.dep = h
			} else {
				f.keep = h
			}
		default:
			cur.WriteByte(0)
			p.i++
		}
	}
	f.s = append(f.s, cur.String())
	return f
}

// hash reads a dependency or keep marker at the cursor: its kind and hash,
// or 0 when there is none.
func (p *treeParser) hash() (byte, uint64) {
	if p.i+19 > len(p.src) || p.src[p.i] != 0 || (p.src[p.i+1] != 'h' && p.src[p.i+1] != 's') || p.src[p.i+18] != 0 {
		return 0, 0
	}
	h, err := strconv.ParseUint(p.src[p.i+2:p.i+18], 16, 64)
	if err != nil {
		return 0, 0
	}
	k := p.src[p.i+1]
	p.i += 19
	return k, h
}

func (p *treeParser) expect(c byte) {
	if p.i+1 < len(p.src) && p.src[p.i] == 0 && p.src[p.i+1] == c {
		p.i += 2
	}
}

// skipTo moves past the next marker c, dropping what an unbalanced
// render left before it.
func (p *treeParser) skipTo(c byte) {
	for p.i+1 < len(p.src) {
		if p.src[p.i] == 0 && p.src[p.i+1] == c {
			p.i += 2
			return
		}
		p.i++
	}
}

// collapse makes a dynamic's frame plain markup when it holds none, and
// the frame it holds when it is nothing but that.
func collapse(f *tframe) any {
	if len(f.d) == 0 {
		return f.s[0]
	}
	if len(f.d) == 1 && f.s[0] == "" && f.s[1] == "" {
		switch d := f.d[0].(type) {
		case *tframe, tref:
			return d
		}
	}
	return f
}

// html writes a tree's markup, each component's from its own tree.
func treeHTML(b *strings.Builder, n any, insts map[string]*tframe) {
	switch n := n.(type) {
	case string:
		b.WriteString(n)
	case *tframe:
		for i, s := range n.s {
			b.WriteString(s)
			if i < len(n.d) {
				treeHTML(b, n.d[i], insts)
			}
		}
	case *tblock:
		for _, it := range n.items {
			treeHTML(b, it, insts)
		}
	case tref:
		if t := insts[string(n)]; t != nil {
			treeHTML(b, t, insts)
		}
	}
}

func htmlOf(n any, insts map[string]*tframe) string {
	var b strings.Builder
	treeHTML(&b, n, insts)
	return b.String()
}

// hasRefs reports whether a tree renders another component.
func hasRefs(n any) bool {
	switch n := n.(type) {
	case tref:
		return true
	case *tframe:
		for _, d := range n.d {
			if hasRefs(d) {
				return true
			}
		}
	case *tblock:
		for _, it := range n.items {
			if hasRefs(it) {
				return true
			}
		}
	}
	return false
}
