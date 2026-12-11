package live

import (
	"context"
	"strings"
	"testing"
	"testing/fstest"
)

func renderPage(t *testing.T, files map[string]string, page any) string {
	t.Helper()
	fsys := fstest.MapFS{}
	for k, v := range files {
		fsys[k] = &fstest.MapFile{Data: []byte(v)}
	}
	e, err := New(Config{Templates: fsys})
	if err != nil {
		t.Fatal(err)
	}
	html, err := e.render(page)
	if err != nil {
		t.Fatal(err)
	}
	return html
}

type shop struct {
	Title string
	Items []item
	Busy  bool
}

type item struct {
	ID   int
	Name string
}

func (s *shop) Template() string { return "shop" }

func (s *shop) Remove(ctx context.Context, id int) error { return nil }

type Button struct {
	Component
	Variant  string `default:"secondary"`
	Disabled bool
	Children Node
}

type Card struct {
	Component
	Title    string `live:",required"`
	Children Node
	Footer   Node
}

type Badge struct {
	Component
	N int
}

var (
	_ = Register[Button]()
	_ = Register[Card]()
	_ = Register[Badge]()
)

var shopComponents = map[string]string{
	"components/button.html":     `<button class="btn btn-{{.Variant}}" type="button" disabled="{{.Disabled}}">{{.Children}}</button>`,
	"components/card.html":       `<section class="card"><h2>{{.Title}}</h2>{{.Children}}{{if .Footer}}<footer>{{.Footer}}</footer>{{end}}</section>`,
	"components/form/badge.html": `<b>{{.N}}</b>`,
}

func TestComponents(t *testing.T) {
	files := map[string]string{
		"shop.html": `<script setup>
import Card from "./components/card"
import Button from "./components/button"
import Badge from "./components/form/badge"
</script>
<Card :title=".Title">
<ul>{{range .Items}}<li id="item-{{.ID}}">{{.Name}} <Button variant="danger" class="sm" id="rm-{{.ID}}" @click="Remove(.ID)">Remove {{.Name}}</Button></li>{{end}}</ul>
<x-slot:footer><Button :disabled=".Busy">Save</Button> <Badge :n="len .Items" /></x-slot:footer>
</Card>`,
	}
	for k, v := range shopComponents {
		files[k] = v
	}
	got := renderPage(t, files, &shop{Title: "Cart <1>", Items: []item{{1, "Pen"}, {2, "Ink"}}, Busy: true})
	for _, want := range []string{
		`<section class="card"><h2>Cart &lt;1&gt;</h2>`,
		`<li id="item-1">Pen <button class="btn btn-danger sm" type="button" id="rm-1" lv-click="Remove" lv-click-args="[1]">Remove Pen</button></li>`,
		`<footer><button class="btn btn-secondary" type="button" disabled>Save</button> <b>2</b></footer>`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing\n  %s\nin\n  %s", want, got)
		}
	}
}

// shopImports is the <script setup> importing the shop components src uses.
func shopImports(src string) string {
	var b strings.Builder
	for _, c := range [][2]string{{"Button", "./components/button"}, {"Card", "./components/card"}, {"Badge", "./components/form/badge"}, {"Link", "./components/link"}} {
		if strings.Contains(src, "<"+c[0]) {
			b.WriteString(`import ` + c[0] + ` from "` + c[1] + `";`)
		}
	}
	if b.Len() == 0 {
		return ""
	}
	return "<script setup>" + b.String() + "</script>"
}

func TestComponentErrors(t *testing.T) {
	cases := map[string]string{
		`<Buton>Save</Buton>`:                `shop.html:1: <Buton> is not imported (did you mean Button?)`,
		`<Card title="a" titel="a">x</Card>`: `shop.html:1: <Card titel>: Card has no prop "titel" and <section> takes no such attribute (did you mean title?)`,
		`<Card>x</Card>`:                     `shop.html:1: <Card>: title is required`,
		`<Badge n="two" />`:                  `<Badge n="two">`,
		`<Badge n />`:                        `give n a value`,
		`<Badge>x</Badge>`:                   `Badge has no Children live.Node field`,
		`<Card title="a"><x-slot:foot>x</x-slot:foot></Card>`: `Card has no slot "foot" (add a live.Node field Foot) (did you mean footer?)`,
		`<Button :disabled="len .Items">x</Button>`:           `a int doesn't fit Button.Disabled, a bool`,
		"\n\n<Card title=\"a\">x":                             `shop.html:3: <Card>: no </Card>`,
		`<Button :disabled="">x</Button>`:                     `an expression is empty`,
		`<x-slot:footer>x</x-slot:footer>`:                    `belongs directly inside a component tag`,
		`<Button :disabled=".Nope">x</Button>`:                `can't evaluate field Nope`,
	}
	for src, want := range cases {
		files := map[string]string{"shop.html": shopImports(src) + src}
		for k, v := range shopComponents {
			files[k] = v
		}
		fsys := fstest.MapFS{}
		for k, v := range files {
			fsys[k] = &fstest.MapFile{Data: []byte(v)}
		}
		e, err := New(Config{Templates: fsys})
		if err == nil {
			_, err = e.render(&shop{})
		}
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s:\n  got  %v\n  want %s", src, err, want)
		}
	}
}

type Link struct {
	Component
	Rest Attrs
}

var _ = Register[Link]()

func TestComponentAttrsSafety(t *testing.T) {
	for _, src := range []string{`<Button onclick="alert(1)">x</Button>`, `<Link onClick="alert(1)" />`} {
		files := map[string]string{"shop.html": shopImports(src) + src, "components/link.html": `<a>{{len .Rest}}</a>`}
		for k, v := range shopComponents {
			files[k] = v
		}
		if _, err := engineWith(t, files); err == nil || !strings.Contains(err.Error(), "use @click") {
			t.Errorf("%s fell through: %v", src, err)
		}
	}
	// Attrs takes anything else, and the root still gets it.
	got := renderPage(t, map[string]string{"shop.html": `<script setup>import Link from "./components/link"</script><Link href="/x" data-n="1" />`, "components/link.html": `<a class="l">{{len .Rest}}</a>`}, &shop{})
	if want := `<a class="l" href="/x" data-n="1">2</a>`; !strings.Contains(got, want) {
		t.Errorf("got %s, want %s", got, want)
	}
}

type Field struct {
	Component
	Label string
	Hint  string
}

func (f *Field) Init() { f.Hint = "optional" }

var _ = Register[Field]()

func TestComponentRoot(t *testing.T) {
	files := map[string]string{
		"shop.html": `<script setup>import Field from "./components/field"</script><Field label="Name" class="wide" name="n" placeholder="{{.Title}}" />`,
		// Two roots: the attrs marker picks the element extras land on.
		"components/field.html": `<label>{{.Label}}</label>
<input attrs class="in {{if .Hint}}hinted{{end}}" type="text">`,
	}
	got := renderPage(t, files, &shop{Title: "Pen"})
	for _, want := range []string{
		`<label>Name</label>`,
		`<input type="text" name="n" placeholder="Pen" class="in hinted wide">`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing\n  %s\nin\n  %s", want, got)
		}
	}
	// Without the marker, two roots take no extras.
	files["components/field.html"] = `<label>{{.Label}}</label><input>`
	if _, err := engineWith(t, files); err == nil || !strings.Contains(err.Error(), "mark an element in its template with attrs") {
		t.Errorf("got %v", err)
	}
}

// A component's template may sit beside its struct instead of under
// components/: the file named after a component struct is its template.
func TestComponentBesideStruct(t *testing.T) {
	got := renderPage(t, map[string]string{
		"shop.html":         `<script setup>import Badge from "./badge"</script><p>{{.Title}}</p><Badge n="3" />`,
		"badge.html":        `<i>{{.N}}</i>`,
		"widgets/card.html": `<div>{{.Title}}{{.Children}}</div>`,
	}, &shop{Title: "Orders"})
	if !strings.Contains(got, "<i>3</i>") || !strings.Contains(got, "<p>Orders</p>") {
		t.Fatalf("got %s", got)
	}

	fsys := fstest.MapFS{
		"shop.html":  {Data: []byte(`<script setup>import Panel from "./panel"</script><Panel />`)},
		"panel.html": {Data: []byte(`<div></div>`)},
	}
	_, err := New(Config{Templates: fsys})
	if err == nil || !strings.Contains(err.Error(), "panel.html has no component struct: define a struct Panel") {
		t.Fatalf("hint: %v", err)
	}
}

type eventPage struct{}

func (eventPage) Template() string              { return "page" }
func (eventPage) Add(ctx context.Context) error { return nil }

// An event on a component tag lands on its root element; a template with
// no single root has nowhere to put it.
func TestComponentEventNeedsRoot(t *testing.T) {
	fsys := fstest.MapFS{
		"page.html":  {Data: []byte(`<script setup>import Badge from "./badge"</script><Badge n="1" @click="Add()" />`)},
		"badge.html": {Data: []byte(`N {{.N}}`)},
	}
	_, err := New(Config{Templates: fsys})
	if err == nil || !strings.Contains(err.Error(), "Badge's template has no single root element") {
		t.Fatalf("got %v", err)
	}
	got := renderPage(t, map[string]string{
		"page.html":  `<script setup>import Badge from "./badge"</script><Badge n="1" @click="Add()" />`,
		"badge.html": `<i>{{.N}}</i>`,
	}, &eventPage{})
	if !strings.Contains(got, `<i lv-click="Add" lv-click-args="[]">1</i>`) {
		t.Fatalf("got %s", got)
	}
}
