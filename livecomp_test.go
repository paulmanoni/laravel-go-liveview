package live

import (
	"context"
	"strings"
	"testing"
)

type Stepper struct {
	LiveComponent
	Label    string `live:",required"`
	Step     int    `default:"1"`
	N        int
	Mounted  int `live:"-"`
	Updated  int
	Children Node
}

func (c *Stepper) Mount(ctx context.Context) error  { c.Mounted++; return nil }
func (c *Stepper) Update(ctx context.Context) error { c.Updated++; return nil }
func (c *Stepper) Inc(ctx context.Context) error    { c.N += c.Step; return nil }
func (c *Stepper) Add(ctx context.Context, n int) error {
	c.N += n
	return nil
}

var _ = Register[Stepper]()

type board struct {
	Rows  []item
	Title string
	Hits  int
}

func (b *board) Template() string { return "board" }
func (b *board) Drop(ctx context.Context, id int) error {
	for i, r := range b.Rows {
		if r.ID == id {
			b.Rows = append(b.Rows[:i], b.Rows[i+1:]...)
		}
	}
	return nil
}
func (b *board) Rename(ctx context.Context, t string) error { b.Title = t; return nil }
func (b *board) Hit(ctx context.Context) error              { b.Hits++; return nil }

var stepperFiles = map[string]string{
	"components/stepper.html": `<div class="stepper">{{.Label}}: <b>{{.N}}</b> <button @click="Inc">+</button> <button @click="Add(10)">+10</button>{{.Children}}</div>`,
	"board.html":              `<h1>{{.Title}}</h1><ul>{{range .Rows}}<li id="r{{.ID}}"><x-stepper key="{{.ID}}" :label=".Name"><a @click="Hit">hit</a></x-stepper></li>{{end}}</ul><p>{{.Hits}}</p>`,
}

func TestLiveComponents(t *testing.T) {
	e, err := engineWith(t, stepperFiles)
	if err != nil {
		t.Fatal(err)
	}
	e.Page(Proto(&board{}))
	page := &board{Title: "T", Rows: []item{{1, "a"}, {2, "b"}}}
	s, _ := newSession(e, page)
	html, err := s.renderRoot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`<div data-lv-c="c1" class="stepper">a: <b>0</b>`,
		`<div data-lv-c="c2" class="stepper">b: <b>0</b>`,
		// slot contents keep the page's scope inside the component
		`<a lv-click="Hit" lv-scope="">hit</a>`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("missing %s in\n%s", want, html)
		}
	}

	// An event on c2 runs on that instance and patches only it.
	p := s.ComponentEvent(context.Background(), "c2", "Inc", nil)
	if p.Error != "" || p.C != "c2" || len(p.Ops) != 1 {
		t.Fatalf("patch: %+v", p)
	}
	if op := p.Ops[0]; op[0] != "t" || op[2] != "1" {
		t.Fatalf("op: %v", op)
	}
	if p := s.ComponentEvent(context.Background(), "c2", "Add", map[string]any{"$args": []any{10.0}}); p.Error != "" {
		t.Fatal(p.Error)
	}
	if !strings.Contains(s.last, `b: <b>11</b>`) {
		t.Fatalf("last not updated: %s", s.last)
	}

	// A page render keeps the instance's state; a changed prop updates it.
	page.Rows[1].Name = "B"
	p = s.Event(context.Background(), "Rename", map[string]any{"$args": []any{"U"}})
	if p.Error != "" {
		t.Fatal(p.Error)
	}
	st := s.comps[s.byCID["c2"]].inst.Interface().(*Stepper)
	if st.N != 11 || st.Label != "B" || st.Mounted != 1 || st.Updated != 1 {
		t.Fatalf("state: %+v", st)
	}
	if !strings.Contains(s.last, `B: <b>11</b>`) {
		t.Fatalf("page render: %s", s.last)
	}

	// Removing a row unmounts its component.
	if p := s.Event(context.Background(), "Drop", map[string]any{"$args": []any{2.0}}); p.Error != "" {
		t.Fatal(p.Error)
	}
	if len(s.comps) != 1 || s.byCID["c2"] != "" {
		t.Fatalf("not unmounted: %v", s.byCID)
	}
	if p := s.ComponentEvent(context.Background(), "c2", "Inc", nil); !strings.Contains(p.Error, "gone") {
		t.Fatalf("event on a gone component: %+v", p)
	}
}

func TestLiveComponentErrors(t *testing.T) {
	cases := map[string][2]string{
		"no key":       {`{{range .Rows}}<x-stepper label="x" />{{end}}`, `inside {{range}}: give it key=`},
		"event on tag": {`<x-stepper label="x" @click="Hit" />`, `its events are its own`},
	}
	for name, c := range cases {
		files := map[string]string{"board.html": c[0], "components/stepper.html": stepperFiles["components/stepper.html"]}
		if _, err := engineWith(t, files); err == nil || !strings.Contains(err.Error(), c[1]) {
			t.Errorf("%s: got %v, want %s", name, err, c[1])
		}
	}
	for name, c := range map[string][2]string{
		"two roots":   {`<b>{{.N}}</b><i></i>`, `its template is one element`},
		"bad handler": {`<div><button @click="Incc">+</button></div>`, `has no method Incc (did you mean Inc?)`},
		"arg count":   {`<div><button @click="Add">+</button><button @click="Inc(1)">+</button></div>`, `Inc takes 0 arguments, the template passes 1`},
	} {
		files := map[string]string{"board.html": `<x-stepper label="x" />`, "components/stepper.html": c[0]}
		if _, err := engineWith(t, files); err == nil || !strings.Contains(err.Error(), c[1]) {
			t.Errorf("%s: got %v, want %s", name, err, c[1])
		}
	}
}
