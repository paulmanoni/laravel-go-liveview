package live

import (
	"context"
	"os"
	"strings"
	"testing"
)

type planner struct {
	Days   []string
	Picked string `live:"client"`
	Note   string
}

func (p *planner) Template() string { return "planner" }

func (p *planner) Book(ctx context.Context, day string) error { p.Picked = day; return nil }

func TestIsland(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(dir+"/planner.html", []byte(`{{define "planner"}}<p>{{.Picked}}</p>{{island "Week" "days" .Days "picked" (bind "Picked" .Picked) "onBook" (event "Book")}}{{end}}`), 0o644)
	e, err := New(Config{Templates: os.DirFS(dir)})
	if err != nil {
		t.Fatal(err)
	}
	s, _ := newSession(e, &planner{Days: []string{"mon", "tue"}})
	html, err := s.renderRoot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`data-lv-island="Week"`,
		`data-lv-props="{&#34;days&#34;:[&#34;mon&#34;,&#34;tue&#34;],&#34;picked&#34;:&#34;&#34;}"`,
		`data-lv-bind="{&#34;picked&#34;:&#34;Picked&#34;}"`,
		`data-lv-events="{&#34;onBook&#34;:&#34;Book&#34;}"`,
		`lv-ignore`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("missing %s in %s", want, html)
		}
	}
	ctx := context.Background()
	b := newBrowser()
	b.apply(t, s.Render().Trees)
	p := s.Event(ctx, SetEvent, map[string]any{"field": "Picked", "value": "tue"})
	if p.Error != "" || len(p.Trees) == 0 {
		t.Fatalf("set: %+v", p)
	}
	// The island's props change with the field.
	if b.apply(t, p.Trees); !strings.Contains(b.html("c0"), `&#34;picked&#34;:&#34;tue&#34;`) {
		t.Fatalf("props not patched: %s", b.html("c0"))
	}
	b.same(t, s)
	for _, field := range []string{"Note", "Days", "missing", ""} {
		if p := s.Event(ctx, SetEvent, map[string]any{"field": field, "value": "x"}); !strings.Contains(p.Error, "not writable") {
			t.Fatalf("set %q: %+v", field, p)
		}
	}
	if s.page.(*planner).Note != "" {
		t.Fatal("untagged field written")
	}
}

// Children are a fallback the server renders until the island mounts;
// load, class and style go on the island's element.
func TestIslandFallback(t *testing.T) {
	e, err := engineWith(t, map[string]string{
		"planner.html": `<script setup>import Badge from "./badge"</script><island:week :days=".Days" load="visible" class="h-{{len .Days}}"><p>Loading {{len .Days}} days</p><Badge n="3" /></island:week><i>after</i>`,
		"badge.html":   `<em>{{.N}}</em>`,
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := e.render(&planner{Days: []string{"mon", "tue"}})
	if err != nil {
		t.Fatal(err)
	}
	want := `<div lv-ignore data-lv-island="Week" data-lv-load="visible" class="h-2" data-lv-props="{&#34;days&#34;:[&#34;mon&#34;,&#34;tue&#34;]}" data-lv-bind="{}" data-lv-events="{}"><p>Loading 2 days</p><em>3</em></div><i>after</i>`
	if got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}

func TestIslandTag(t *testing.T) {
	files := map[string]string{
		"planner.html": `<p>{{.Picked}}</p><island:week :days=".Days" bind:picked="Picked" @book="Book" size="lg" />`,
	}
	e, err := engineWith(t, files)
	if err != nil {
		t.Fatal(err)
	}
	e.Page(Proto(&planner{}))
	got, err := e.render(&planner{Days: []string{"mon"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`data-lv-island="Week"`,
		`data-lv-props="{&#34;days&#34;:[&#34;mon&#34;],&#34;picked&#34;:&#34;&#34;,&#34;size&#34;:&#34;lg&#34;}"`,
		`data-lv-bind="{&#34;picked&#34;:&#34;Picked&#34;}"`,
		`data-lv-events="{&#34;onBook&#34;:&#34;Book&#34;}"`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %s in %s", want, got)
		}
	}
	for src, want := range map[string]string{
		`<island:week load="soon" />`:           `load is eager, visible or idle`,
		`<island:week @book="Book(1)" />`:       `the island passes the arguments`,
		`<island:week bind:picked="Note" />`:    `not writable from the browser`,
		`<island:week bind:picked=".Picked" />`: `name an exported field`,
		`<island:week @book="Bok" />`:           `has no method Bok (did you mean Book?)`,
	} {
		e, err := engineWith(t, map[string]string{"planner.html": src})
		if err == nil {
			err = func() (err error) {
				defer func() {
					if r := recover(); r != nil {
						err = r.(error)
					}
				}()
				e.Page(Proto(&planner{}))
				return nil
			}()
		}
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v, want %s", src, err, want)
		}
	}
}

// Config.IslandAssets: the island's files are preloaded before it.
func TestIslandPreload(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(dir+"/planner.html", []byte(`{{define "planner"}}{{island "Week" "days" .Days}}<island:week><i>…</i></island:week>{{island "Other"}}{{end}}`), 0o644)
	e, err := New(Config{Templates: os.DirFS(dir), IslandAssets: func(name string) []string {
		if name == "Week" {
			return []string{"/build/assets/Week-1.js", "/build/assets/Week-2.css"}
		}
		return nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	s, _ := newSession(e, &planner{})
	html, err := s.renderRoot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	pre := `<link rel="modulepreload" href="/build/assets/Week-1.js"><link rel="preload" as="style" href="/build/assets/Week-2.css"><div lv-ignore data-lv-island="Week"`
	if strings.Count(html, pre) != 2 || strings.Count(html, "<link") != 4 {
		t.Fatalf("each Week preloads its files, Other nothing: %s", html)
	}
}
