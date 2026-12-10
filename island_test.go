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
	p := s.Event(ctx, SetEvent, map[string]any{"field": "Picked", "value": "tue"})
	if p.Error != "" || len(p.Ops) == 0 {
		t.Fatalf("set: %+v", p)
	}
	// The island's props attribute changes with the field.
	if !strings.Contains(opsString(p.Ops), "data-lv-props") {
		t.Fatalf("props not patched: %v", p.Ops)
	}
	for _, field := range []string{"Note", "Days", "missing", ""} {
		if p := s.Event(ctx, SetEvent, map[string]any{"field": field, "value": "x"}); !strings.Contains(p.Error, "not writable") {
			t.Fatalf("set %q: %+v", field, p)
		}
	}
	if s.page.(*planner).Note != "" {
		t.Fatal("untagged field written")
	}
}

func opsString(ops []Op) string {
	var sb strings.Builder
	for _, op := range ops {
		for _, x := range op {
			if m, ok := x.(map[string]string); ok {
				for k := range m {
					sb.WriteString(k + " ")
				}
			}
		}
	}
	return sb.String()
}
