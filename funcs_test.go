package live

import (
	"context"
	"fmt"
	"html/template"
	"strings"
	"testing"
	"testing/fstest"
	"text/template/parse"
)

type fnUserKey struct{}

type fnPage struct {
	Names []string
	N     int
}

func (p *fnPage) Template() string              { return "fn" }
func (p *fnPage) Add(ctx context.Context) error { p.N++; p.Names = append(p.Names, "dee"); return nil }

func TestContextAndPureFuncs(t *testing.T) {
	fsys := fstest.MapFS{
		"fn.html": {Data: []byte(`<p>{{with user}}hi {{.}}{{else}}guest{{end}}|{{if and auth (can "edit")}}edit{{end}}|{{token}}|{{"x" | shout}}|{{me.Name}}</p>
<ul>{{range .Names}}<li>{{shout .}}</li>{{end}}</ul>{{template "nav" .}}{{range .Names}}{{template "item" .}}{{end}}<button @click="Add">{{.N}}</button>
{{define "nav"}}<nav>{{user}}</nav>{{end}}{{define "item"}}<i>{{user}}</i>{{end}}`)},
	}
	e, err := New(Config{
		Templates: fsys,
		PureFuncs: template.FuncMap{"shout": strings.ToUpper},
		ContextFuncs: func(ctx context.Context) template.FuncMap {
			u, _ := ctx.Value(fnUserKey{}).(string)
			return template.FuncMap{
				"user":  func() any { return map[bool]any{true: u, false: nil}[u != ""] },
				"auth":  func() bool { return u != "" },
				"can":   func(ability string) (bool, error) { return u == "ann" && ability == "edit", nil },
				"token": func() template.HTML { return template.HTML("<input name=_token value=" + u + "-t>") },
				"me":    func() struct{ Name string } { return struct{ Name string }{u} },
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.WithValue(context.Background(), fnUserKey{}, "ann")
	page := &fnPage{Names: []string{"bo"}}
	s, _ := newSession(e, page)
	out, err := s.renderRoot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got := stripMarkers(out)
	for _, want := range []string{"<p>hi ann|edit|<input name=_token value=ann-t>|X|ann</p>", "<li>BO</li>", "<nav>ann</nav>", "<i>ann</i>"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %s in %s", want, got)
		}
	}
	if p := s.RenderContext(ctx); !strings.Contains(fmtTrees(p), "ann-t") {
		t.Errorf("join render: %+v", p)
	}
	p := s.Event(context.WithValue(context.Background(), fnUserKey{}, "cy"), "Add", nil)
	if p.Error != "" {
		t.Fatal(p.Error)
	}
	// The event's render gets the event's context.
	if got := fmtTrees(p); !strings.Contains(got, "cy-t") || !strings.Contains(got, "DEE") || strings.Contains(got, "edit") {
		t.Errorf("event patch: %s", got)
	}
	// Funcs win over ContextFuncs and PureFuncs of the same name.
	e2, err := New(Config{Templates: fsys, PureFuncs: template.FuncMap{"shout": strings.ToUpper},
		ContextFuncs: func(context.Context) template.FuncMap {
			return template.FuncMap{"user": func() any { return "ctx" }, "auth": func() bool { return true }, "can": func(string) bool { return false }, "token": func() string { return "" }, "me": func() struct{ Name string } { return struct{ Name string }{} }}
		},
		Funcs: template.FuncMap{"user": func() any { return "app" }}})
	if err != nil {
		t.Fatal(err)
	}
	html, err := e2.render(&fnPage{})
	if err != nil || !strings.Contains(html, "hi app") {
		t.Errorf("Funcs override: %v %s", err, html)
	}
}

// A part that calls a pure function stays tracked; one that calls
// another function doesn't.
func TestPureFuncsTracked(t *testing.T) {
	src := `{{range .Names}}{{shout .}}{{end}}{{range .Names}}{{other .}}{{end}}`
	trees, err := parse.Parse("p", src, "{{", "}}", map[string]any{"shout": 1, "other": 1})
	if err != nil {
		t.Fatal(err)
	}
	nodes := trees["p"].Root.Nodes
	tr := tracker{pure: map[string]bool{"shout": true}}
	if _, ok := tr.readsOf(nodes[:1], nil); !ok {
		t.Error("a part calling a pure function isn't tracked")
	}
	if _, ok := tr.readsOf(nodes[1:], nil); ok {
		t.Error("a part calling another function is tracked")
	}
}

func fmtTrees(p Patch) string { return fmt.Sprint(p.Trees) }
