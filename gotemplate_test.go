package live

import (
	"context"
	"iter"
	"strings"
	"testing"
	"testing/fstest"
)

// Go's template language works in live templates as html/template
// runs it, and stays right as events change the data.

type tplRow struct {
	ID     int
	Name   string
	Active bool
	Tags   []string // makes the struct unhashable
}

type tplPage struct {
	Title  string
	Rows   []tplRow
	Scores map[string]int
	Note   *string
	N      int
}

func (p *tplPage) Template() string { return "orders" }
func (p *tplPage) Bump(ctx context.Context) error {
	p.N++
	p.Rows[1].Active = !p.Rows[1].Active
	p.Scores["c"] = p.N
	p.Note = nil
	return nil
}
func (p *tplPage) Pick(ctx context.Context, id int) error { p.Rows = p.Rows[1:]; return nil }
func (p *tplPage) Seq() iter.Seq[int] {
	return func(yield func(int) bool) {
		for i := range p.N + 1 {
			if !yield(i * 10) {
				return
			}
		}
	}
}

type TplPanel struct {
	Component
	Heading  string
	Items    []tplRow
	Children Node
}

var _ = Register[TplPanel]()

var tplFiles = fstest.MapFS{
	// A layout and partials in files of {{define}}s alone.
	"layout.html": {Data: []byte(`{{define "layout"}}<html><body>{{block "sidebar" .}}<nav>default</nav>{{end}}<main>{{block "content" .}}{{end}}</main></body></html>{{end}}`)},
	"partials.html": {Data: []byte(`<script setup>import TplPanel from "./components/tpl_panel"</script>
{{- define "orders.card"}}<b{{if .Active}} class="on"{{end}}>{{.Name}}{{range .Tags}}#{{.}}{{end}}</b>{{end}}
{{- define "orders.pick"}}<button @click="Pick(.ID)">{{.Name}}</button>{{end}}
{{- define "orders.panel"}}<TplPanel :heading=".Title" :items=".Rows">n={{.N}}</TplPanel>{{end}}`)},
	"components/tpl_panel.html": {Data: []byte(`<section><h2>{{.Heading}}</h2>{{$n := 0}}{{range $i, $it := .Items}}{{$n = $i}}{{if $it.Active}}<em>{{$it.Name}}</em>{{end}}{{end}}<p>{{$n}}</p>{{template "orders.card" (index .Items 0)}}{{with .Children}}{{.}}{{end}}</section>`)},
	// A page that renders the layout and fills its blocks.
	"orders.html": {Data: []byte(`{{template "layout" .}}
{{ define "sidebar" }}<aside>{{.Title}}</aside>{{ end }}
{{define "content"}}
{{- /* a <Tag> in a comment, and "}}" in one */ -}}
<i id="app">{{` + "`{{ vue }}`" + `}}</i><script>if (a<b) { x = "<Thing>" }</script>
{{- $first := ""}}
<p>{{range $i, $r := .Rows}}{{if $i}},{{end}}{{if not $r.Active}}{{continue}}{{end}}{{if gt $r.ID 50}}{{break}}{{end}}{{$r.Name}}/{{$.Title}}{{if eq $first ""}}{{$first = $r.Name}}{{end}}{{else}}none{{end}}</p>
<p>first={{$first}} {{range $k, $v := .Scores}}{{$k}}:{{$v}};{{end}} {{with .Note}}{{.}}{{else with .Rows}}rows{{else}}none{{end}}</p>
<p>{{range $i := 3}}{{$i}}{{end}}|{{range .Seq}}{{.}},{{end}}|{{printf "%03d" .N}}|{{len .Title | print "len="}}|{{(index .Rows 0).Name}}</p>
<ul>
  {{- range .Rows}}
  <li>{{template "orders.card" .}}{{template "orders.pick" .}}</li>
  {{- end}}
</ul>
{{template "orders.panel" .}}
<button @click="Bump">{{.N}}</button>
{{end}}`)},
}

func TestGoTemplateFeatures(t *testing.T) {
	e, err := New(Config{Templates: tplFiles})
	if err != nil {
		t.Fatal(err)
	}
	note := "hi"
	page := &tplPage{Title: "T", Note: &note, Scores: map[string]int{"b": 2, "a": 1},
		Rows: []tplRow{{1, "one", true, []string{"x"}}, {2, "two", false, nil}, {99, "big", true, nil}, {3, "three", true, nil}}}
	s, _ := newSession(e, page)
	out, err := s.renderRoot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	s.Render()
	for _, want := range []string{
		`<html><body><aside>T</aside><main>`,
		`<i id="app">{{ vue }}</i><script>if (a<b) { x = "<Thing>" }</script>`,
		`<p>one/T,,</p>`,
		`<p>first=one a:1;b:2; hi</p>`,
		`<p>012|0,|000|len=1|one</p>`,
		`<li><b class="on">one#x</b><button lv-click="Pick" lv-click-args="[1]">one</button></li>`,
		`<section><h2>T</h2><em>one</em><em>big</em><em>three</em><p>3</p><b class="on">one#x</b>n=0</section>`,
	} {
		if got := stripMarkers(out); !strings.Contains(got, want) {
			t.Errorf("missing %s in\n%s", want, got)
		}
	}
	// verifyTracking checks each update against a full render.
	if p := s.Event(context.Background(), "Bump", nil); p.Error != "" {
		t.Fatal(p.Error)
	}
	if p := s.Event(context.Background(), "Pick", map[string]any{"$args": []any{float64(1)}}); p.Error != "" {
		t.Fatal(p.Error)
	}
	for _, want := range []string{
		`<p>two/T,</p>`,
		`<p>first=two a:1;b:2;c:1; rows</p>`,
		`<p>012|0,10,|001|len=1|two</p>`,
		`n=1</section>`,
	} {
		if got := s.html(); !strings.Contains(got, want) {
			t.Errorf("after events: missing %s in\n%s", want, got)
		}
	}
}

// A component in a partial called with another dot has no live page to
// belong to: the error says what to do.
func TestComponentInForeignPartial(t *testing.T) {
	fsys := fstest.MapFS{
		"orders.html":               {Data: []byte(`<script setup>import TplPanel from "./components/tpl_panel"</script>{{range .Rows}}{{template "rowp" .}}{{end}}{{define "rowp"}}<TplPanel :heading=".Name">x</TplPanel>{{end}}`)},
		"components/tpl_panel.html": {Data: []byte(`<section>{{.Heading}}</section>`)},
	}
	e, err := New(Config{Templates: fsys})
	if err != nil {
		t.Fatal(err)
	}
	_, err = e.render(&tplPage{Rows: []tplRow{{1, "one", true, []string{"a"}}}})
	if err == nil || !strings.Contains(err.Error(), "make the partial a component") {
		t.Fatalf("got %v", err)
	}
}
