package live

import (
	"context"
	"fmt"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// componentPatch renders one live component again and diffs it against
// its element in the HTML the browser holds. The ops are addressed from
// the component's element.
func (s *Session) componentPatch(ctx context.Context, path string, en *liveEntry) (Patch, error) {
	t, err := s.e.templates()
	if err != nil {
		return Patch{}, err
	}
	r := &renderPass{ctx: ctx, s: s, seen: map[string]bool{path: true}, count: map[string]int{}}
	inst := en.inst.Interface()
	out, err := s.e.execute(t, r, "x-"+en.ct.tag, inst, path, en.cid)
	if err != nil {
		return Patch{}, err
	}
	s.drop(path, r.seen)

	box := &html.Node{Type: html.ElementNode, Data: "div", DataAtom: atom.Div}
	page, err := html.ParseFragment(strings.NewReader(s.last), box)
	if err != nil {
		return Patch{}, err
	}
	for _, n := range page {
		box.AppendChild(n)
	}
	old := findCID(box, en.cid)
	fresh, err := html.ParseFragment(strings.NewReader(out), box)
	if err != nil {
		return Patch{}, err
	}
	var neu *html.Node
	for _, n := range fresh {
		if n.Type == html.ElementNode {
			neu = n
			break
		}
	}
	if old == nil || neu == nil {
		return Patch{}, fmt.Errorf("live: component %s lost its element", en.cid)
	}
	var d differ
	d.node(old, neu, []int{})
	p := Patch{C: en.cid}
	if len(d.ops) > 0 {
		if opsSize(d.ops) < len(out) {
			p.Ops = d.ops
		} else {
			p.HTML = render(neu)
		}
	}
	old.Parent.InsertBefore(neu, old)
	old.Parent.RemoveChild(old)
	var sb strings.Builder
	for c := box.FirstChild; c != nil; c = c.NextSibling {
		_ = html.Render(&sb, c)
	}
	s.last = sb.String()
	return p, nil
}

func findCID(n *html.Node, cid string) *html.Node {
	if n.Type == html.ElementNode {
		for _, a := range n.Attr {
			if a.Key == "data-lv-c" && a.Val == cid {
				return n
			}
		}
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if f := findCID(c, cid); f != nil {
			return f
		}
	}
	return nil
}
