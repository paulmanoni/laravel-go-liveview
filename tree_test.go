package live

import (
	"context"
	"fmt"
	"math/rand"
	"os"
	"strconv"
	"strings"
	"testing"
)

type trow struct {
	ID   int
	Name string
	Hot  bool
}

type treePage struct {
	Title string
	Rows  []trow
	Tags  []string
	Sel   string
	Long  string
	Mid   string
	Stop  int
}

func (p *treePage) Template() string { return "tree" }

const treeTpl = `<h1>{{.Title}}</h1>
<table>{{range .Rows}}<tr id="r{{.ID}}"><td>{{.Name}}</td>{{if .Hot}}<b>hot</b>{{else}}<i>cold</i>{{end}}</tr>{{end}}</table>
<ul>{{range .Tags}}<li>{{.}}</li>{{else}}<li>none</li>{{end}}</ul>
{{with .Sel}}<p class="sel">{{.}}</p>{{end}}
<pre>{{.Long}}</pre><q>{{.Mid}}</q>
<ol>{{range $i, $r := .Rows}}{{if eq $i $.Stop}}{{break}}{{end}}{{if $r.Hot}}{{continue}}{{end}}<li>{{$r.Name}}</li>{{end}}</ol>`

// Random changes, each patch applied by the browser model, must leave
// the browser with the server's HTML.
func TestTreeRandom(t *testing.T) {
	e, err := engineWith(t, map[string]string{"tree.html": `{{define "tree"}}` + treeTpl + `{{end}}`})
	if err != nil {
		t.Fatal(err)
	}
	seed := int64(1)
	if v := os.Getenv("TREE_SEED"); v != "" {
		seed, _ = strconv.ParseInt(v, 10, 64)
	}
	rng := rand.New(rand.NewSource(seed))
	page := &treePage{Title: "T", Long: strings.Repeat("<i>x</i> ", 200), Mid: strings.Repeat("m", 80)}
	next := 0
	for i := 0; i < 5; i++ {
		next++
		page.Rows = append(page.Rows, trow{ID: next, Name: fmt.Sprint("n", next)})
	}
	s, _ := newSession(e, page)
	if _, err := s.renderRoot(context.Background()); err != nil {
		t.Fatal(err)
	}
	b := newBrowser()
	b.apply(t, s.Render().Trees)
	b.same(t, s)
	for step := 0; step < 2000; step++ {
		switch rng.Intn(11) {
		case 0:
			page.Title = fmt.Sprint("T", rng.Intn(5))
		case 1: // insert
			next++
			at := rng.Intn(len(page.Rows) + 1)
			page.Rows = append(page.Rows[:at], append([]trow{{ID: next, Name: fmt.Sprint("n", next)}}, page.Rows[at:]...)...)
		case 2: // remove
			if len(page.Rows) > 0 {
				at := rng.Intn(len(page.Rows))
				page.Rows = append(page.Rows[:at], page.Rows[at+1:]...)
			}
		case 3: // move
			if len(page.Rows) > 1 {
				a, c := rng.Intn(len(page.Rows)), rng.Intn(len(page.Rows))
				page.Rows[a], page.Rows[c] = page.Rows[c], page.Rows[a]
			}
		case 4: // edit
			if len(page.Rows) > 0 {
				r := &page.Rows[rng.Intn(len(page.Rows))]
				r.Name += "!"
				r.Hot = !r.Hot
			}
		case 5:
			page.Tags = nil
			for n := rng.Intn(4); n > 0; n-- {
				page.Tags = append(page.Tags, fmt.Sprint("t", rng.Intn(3)))
			}
		case 6:
			if page.Sel == "" {
				page.Sel = fmt.Sprint("s", rng.Intn(3))
			} else {
				page.Sel = ""
			}
		case 7:
			page.Long = strings.Replace(page.Long, "x", fmt.Sprint("y", rng.Intn(9)), 1)
		case 8:
			page.Mid = strings.Repeat(fmt.Sprint(rng.Intn(9)), 70+rng.Intn(3))
		case 9:
			page.Stop = rng.Intn(6)
		case 10:
			rng.Shuffle(len(page.Rows), func(i, j int) { page.Rows[i], page.Rows[j] = page.Rows[j], page.Rows[i] })
		}
		p := s.Event(context.Background(), "Noop", nil)
		if p.Error != "" {
			t.Fatal(p.Error)
		}
		b.apply(t, p.Trees)
		b.same(t, s)
		want, _ := e.render(page)
		if s.html() != want {
			t.Fatalf("session HTML is not a plain render:\n%s\n%s", s.html(), want)
		}
	}
}

func (p *treePage) Noop(ctx context.Context) error { return nil }

type bigTable struct{ Rows []trow }

func (p *bigTable) Template() string                      { return "big" }
func (p *bigTable) Edit(ctx context.Context, i int) error { p.Rows[i].Name = "changed"; return nil }

// A one-cell change in a 1,000-row table is a small patch.
func TestTablePatchIsSmall(t *testing.T) {
	e, err := engineWith(t, map[string]string{"big.html": `{{define "big"}}<table>{{range .Rows}}<tr id="r{{.ID}}"><td>{{.Name}}</td><td>{{.Hot}}</td></tr>{{end}}</table>{{end}}`})
	if err != nil {
		t.Fatal(err)
	}
	page := &bigTable{}
	for i := 0; i < 1000; i++ {
		page.Rows = append(page.Rows, trow{ID: i, Name: fmt.Sprint("row ", i)})
	}
	s, _ := newSession(e, page)
	s.renderRoot(context.Background())
	b := newBrowser()
	b.apply(t, s.Render().Trees)
	p := s.Event(context.Background(), "Edit", map[string]any{"$args": []any{500.0}})
	got := jsonOf(p.Trees)
	if len(got) > 100 {
		t.Fatalf("%d bytes: %s", len(got), got)
	}
	b.apply(t, p.Trees)
	b.same(t, s)
	t.Logf("%d bytes: %s", len(got), got)
}

type nestPage struct{ Kids []nestPage }

func (p *nestPage) Template() string { return "nest" }

// A frame nested in one of its own kind: the outer, first in the JSON,
// carries the statics.
func TestTreeNestedStatics(t *testing.T) {
	e, err := engineWith(t, map[string]string{"nest.html": `{{define "nest"}}<i>{{range .Kids}}{{template "nest" .}}{{end}}</i>{{end}}`})
	if err != nil {
		t.Fatal(err)
	}
	s, _ := newSession(e, &nestPage{Kids: []nestPage{{Kids: []nestPage{{}}}}})
	s.renderRoot(context.Background())
	b := newBrowser()
	b.apply(t, s.Render().Trees)
	b.same(t, s)
}
