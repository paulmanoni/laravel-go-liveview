package live

import (
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// An Op is one change to the browser's DOM, addressed by a path of
// childNodes indexes from the page root:
//
//	["t", path, text]          set a text or comment node's value
//	["a", path, set, remove]   set and remove attributes
//	["r", path, html]          replace the node with html
//	["h", path, html]          replace the node's children with html
//	["+", path, html]          append html to the node's children
//	["-", path, n]             remove the node's last n children
type Op []any

// diffHTML returns the ops that turn old into new, both fragments of
// the page root's children. ok is false when a fragment doesn't parse.
func diffHTML(old, new string) (ops []Op, ok bool) {
	ctx := &html.Node{Type: html.ElementNode, Data: "div", DataAtom: atom.Div}
	a, err := html.ParseFragment(strings.NewReader(old), ctx)
	if err != nil {
		return nil, false
	}
	b, err := html.ParseFragment(strings.NewReader(new), ctx)
	if err != nil {
		return nil, false
	}
	var d differ
	d.children(a, b, nil)
	return d.ops, true
}

type differ struct{ ops []Op }

func (d *differ) add(op ...any) { d.ops = append(d.ops, Op(op)) }

func clonePath(p []int, i int) []int {
	q := make([]int, len(p)+1)
	copy(q, p)
	q[len(p)] = i
	return q
}

// children diffs two child lists under the node at path.
func (d *differ) children(a, b []*html.Node, path []int) {
	if keyedLists(a, b) {
		if !sameKeys(a, b) {
			d.add("h", path, renderAll(b))
			return
		}
	}
	n := min(len(a), len(b))
	for i := 0; i < n; i++ {
		d.node(a[i], b[i], clonePath(path, i))
	}
	switch {
	case len(b) > len(a):
		d.add("+", path, renderAll(b[n:]))
	case len(a) > len(b):
		d.add("-", path, len(a)-len(b))
	}
}

func (d *differ) node(a, b *html.Node, path []int) {
	if a.Type != b.Type || (a.Type == html.ElementNode && (a.Data != b.Data || key(a) != key(b))) {
		d.add("r", path, render(b))
		return
	}
	switch a.Type {
	case html.TextNode, html.CommentNode:
		if a.Data != b.Data {
			d.add("t", path, b.Data)
		}
		return
	case html.ElementNode:
	default:
		return
	}
	set, remove := attrDiff(a.Attr, b.Attr)
	if len(set) > 0 || len(remove) > 0 {
		d.add("a", path, set, remove)
	}
	if hasAttr(a, "lv-ignore") {
		return
	}
	d.children(kids(a), kids(b), path)
}

func kids(n *html.Node) []*html.Node {
	var out []*html.Node
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		out = append(out, c)
	}
	return out
}

func key(n *html.Node) string {
	if n.Type != html.ElementNode {
		return ""
	}
	for _, a := range n.Attr {
		if a.Key == "id" && a.Namespace == "" {
			return a.Val
		}
	}
	return ""
}

func hasAttr(n *html.Node, k string) bool {
	for _, a := range n.Attr {
		if a.Key == k {
			return true
		}
	}
	return false
}

// keyedLists reports whether both lists' elements all carry ids, so a
// change of order or membership replaces the list rather than patching
// every item by position.
func keyedLists(a, b []*html.Node) bool {
	seen := false
	for _, l := range [][]*html.Node{a, b} {
		for _, n := range l {
			if n.Type == html.ElementNode {
				if key(n) == "" {
					return false
				}
				seen = true
			}
		}
	}
	return seen
}

func sameKeys(a, b []*html.Node) bool {
	ka, kb := keys(a), keys(b)
	if len(ka) != len(kb) {
		// Appends and removals at the end diff by position.
		short, long := ka, kb
		if len(short) > len(long) {
			short, long = long, short
		}
		for i := range short {
			if short[i] != long[i] {
				return false
			}
		}
		return true
	}
	for i := range ka {
		if ka[i] != kb[i] {
			return false
		}
	}
	return true
}

func keys(l []*html.Node) []string {
	var out []string
	for _, n := range l {
		if n.Type == html.ElementNode {
			out = append(out, key(n))
		}
	}
	return out
}

func attrDiff(a, b []html.Attribute) (map[string]string, []string) {
	old := map[string]string{}
	for _, x := range a {
		old[attrName(x)] = x.Val
	}
	set := map[string]string{}
	for _, x := range b {
		k := attrName(x)
		if v, ok := old[k]; !ok || v != x.Val {
			set[k] = x.Val
		}
		delete(old, k)
	}
	remove := []string{}
	for k := range old {
		remove = append(remove, k)
	}
	if len(set) == 0 {
		set = nil
	}
	return set, remove
}

func attrName(a html.Attribute) string {
	if a.Namespace != "" {
		return a.Namespace + ":" + a.Key
	}
	return a.Key
}

func render(n *html.Node) string {
	var sb strings.Builder
	_ = html.Render(&sb, n)
	return sb.String()
}

func renderAll(l []*html.Node) string {
	var sb strings.Builder
	for _, n := range l {
		_ = html.Render(&sb, n)
	}
	return sb.String()
}

func opsSize(ops []Op) int {
	n := 0
	for _, op := range ops {
		for _, x := range op {
			if s, ok := x.(string); ok {
				n += len(s)
			}
		}
		n += 16
	}
	return n
}
