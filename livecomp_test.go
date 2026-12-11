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

func (c *Stepper) Done(ctx context.Context) error  { return Emit(ctx, "done", c.Label, c.N) }
func (c *Stepper) Shout(ctx context.Context) error { return Emit(ctx, "unheard") }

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
func (b *board) Finish(ctx context.Context, label string, n int) error {
	b.Title = label + " done"
	b.Hits = n
	return nil
}

var stepperFiles = map[string]string{
	"components/stepper.html": `<div class="stepper">{{.Label}}: <b>{{.N}}</b> <button @click="Inc">+</button> <button @click="Add(10)">+10</button><button @click="Done">done</button><button @click="Shout">!</button>{{.Children}}</div>`,
	"board.html":              `<script setup>import Stepper from "./components/stepper"</script><h1>{{.Title}}</h1><ul>{{range .Rows}}<li id="r{{.ID}}"><Stepper key="{{.ID}}" :label=".Name" @done="Finish"><a @click="Hit">hit</a></Stepper></li>{{end}}</ul><p>{{.Hits}}</p>`,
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
		`data-lv-transport="websocket"`, // live components use the websocket
		`<div data-lv-c="c1" class="stepper">a: <b>0</b>`,
		`<div data-lv-c="c2" class="stepper">b: <b>0</b>`,
		// slot contents keep the page's scope inside the component
		`<a lv-click="Hit" lv-scope="">hit</a>`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("missing %s in\n%s", want, html)
		}
	}

	b := newBrowser()
	b.apply(t, s.Render().Trees)

	// An event on c2 runs on that instance and patches only its tree.
	p := s.ComponentEvent(context.Background(), "c2", "Inc", nil)
	if p.Error != "" || len(p.Trees) != 1 || p.Trees[0].ID != "c2" || !strings.Contains(jsonOf(p.Trees), `"1"`) {
		t.Fatalf("patch: %s %+v", jsonOf(p.Trees), p)
	}
	b.apply(t, p.Trees)
	b.same(t, s)
	p = s.ComponentEvent(context.Background(), "c2", "Add", map[string]any{"$args": []any{10.0}})
	if p.Error != "" {
		t.Fatal(p.Error)
	}
	b.apply(t, p.Trees)
	if !strings.Contains(s.html(), `b: <b>11</b>`) {
		t.Fatalf("not updated: %s", s.html())
	}
	b.same(t, s)

	// A page render keeps the instance's state; a changed prop updates it.
	page.Rows[1].Name = "B"
	p = s.Event(context.Background(), "Rename", map[string]any{"$args": []any{"U"}})
	if p.Error != "" {
		t.Fatal(p.Error)
	}
	b.apply(t, p.Trees)
	b.same(t, s)
	st := s.comps[s.byCID["c2"]].inst.Interface().(*Stepper)
	if st.N != 11 || st.Label != "B" || st.Mounted != 1 || st.Updated != 1 {
		t.Fatalf("state: %+v", st)
	}
	if !strings.Contains(s.html(), `B: <b>11</b>`) {
		t.Fatalf("page render: %s", s.html())
	}

	// An emitted event runs the page's handler with its values, and the
	// page renders; an event nobody handles renders the component only.
	p = s.ComponentEvent(context.Background(), "c1", "Done", nil)
	if p.Error != "" || len(p.Trees) == 0 || p.Trees[0].ID != "c0" || !strings.Contains(s.html(), "<h1>a done</h1>") || !strings.Contains(s.html(), "<p>0</p>") {
		t.Fatalf("emit: %+v\n%s", p, s.html())
	}
	b.apply(t, p.Trees)
	b.same(t, s)
	p = s.ComponentEvent(context.Background(), "c1", "Shout", nil)
	if p.Error != "" || len(p.Trees) > 1 || len(p.Trees) == 1 && p.Trees[0].ID != "c1" {
		t.Fatalf("unheard emit: %s", jsonOf(p.Trees))
	}
	b.apply(t, p.Trees)
	b.same(t, s)
	if err := Emit(context.Background(), "x"); err == nil {
		t.Fatal("Emit outside a handler")
	}

	// Removing a row unmounts its component.
	p = s.Event(context.Background(), "Drop", map[string]any{"$args": []any{2.0}})
	if p.Error != "" {
		t.Fatal(p.Error)
	}
	b.apply(t, p.Trees)
	b.same(t, s)
	if len(s.comps) != 1 || s.byCID["c2"] != "" {
		t.Fatalf("not unmounted: %v", s.byCID)
	}
	if p := s.ComponentEvent(context.Background(), "c2", "Inc", nil); !strings.Contains(p.Error, "gone") {
		t.Fatalf("event on a gone component: %+v", p)
	}
}

func TestLiveComponentErrors(t *testing.T) {
	cases := map[string][2]string{
		"no key":       {`{{range .Rows}}<Stepper label="x" />{{end}}`, `inside {{range}}: give it key=`},
		"event on tag": {`<Stepper label="x" @click="Hit" />`, `its DOM events are its own`},
		"emit handler": {`<Stepper label="x" @done="finish()" />`, `name a handler, as @done="Drop"`},
	}
	for name, c := range cases {
		files := map[string]string{"board.html": `<script setup>import Stepper from "./components/stepper"</script>` + c[0], "components/stepper.html": stepperFiles["components/stepper.html"]}
		if _, err := engineWith(t, files); err == nil || !strings.Contains(err.Error(), c[1]) {
			t.Errorf("%s: got %v, want %s", name, err, c[1])
		}
	}
	for name, c := range map[string][2]string{
		"two roots":   {`<b>{{.N}}</b><i></i>`, `its template is one element`},
		"bad handler": {`<div><button @click="Incc">+</button></div>`, `has no method Incc (did you mean Inc?)`},
		"arg count":   {`<div><button @click="Add">+</button><button @click="Inc(1)">+</button></div>`, `Inc takes 0 arguments, the template passes 1`},
	} {
		files := map[string]string{"board.html": `<script setup>import Stepper from "./components/stepper"</script><Stepper label="x" />`, "components/stepper.html": c[0]}
		if _, err := engineWith(t, files); err == nil || !strings.Contains(err.Error(), c[1]) {
			t.Errorf("%s: got %v, want %s", name, err, c[1])
		}
	}
}
