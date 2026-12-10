package live

import (
	"context"
	"strings"
	"testing"
)

type filter struct {
	Query string `live:"client"`
	Done  bool   `live:"client"`
	Size  string `live:"client"`
	Total int
}

func (f *filter) Template() string { return "filter" }

func TestBind(t *testing.T) {
	e, err := engineWith(t, map[string]string{"filter.html": `<input name="q" bind:value.debounce.200ms="Query">
<input type="checkbox" bind:checked="Done">
<input type="radio" value="m" bind:value="Size"><select bind:value="Size"><option>s</option></select>
<p>{{.Query}}</p>`})
	if err != nil {
		t.Fatal(err)
	}
	e.Page(Proto(&filter{}))
	s, _ := newSession(e, &filter{Query: `a"b`, Done: true, Size: "m"})
	html, err := s.renderRoot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`<input name="q" lv-bind="Query" lv-bind-value="a&#34;b" lv-bind-mods="debounce:200" value="a&#34;b">`,
		`<input type="checkbox" lv-bind="Done" lv-bind-value="true" checked>`,
		`<input type="radio" value="m" lv-bind="Size" lv-bind-value="m">`,
		`<select lv-bind="Size" lv-bind-value="m">`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("missing\n  %s\nin\n  %s", want, html)
		}
	}
	p := s.Event(context.Background(), SetEvent, map[string]any{"field": "Query", "value": "pen"})
	if p.Error != "" || s.page.(*filter).Query != "pen" {
		t.Fatalf("set: %+v", p)
	}
	if p := s.Event(context.Background(), SetEvent, map[string]any{"field": "Done", "value": false}); p.Error != "" || s.page.(*filter).Done {
		t.Fatalf("set bool: %+v", p)
	}
}

func TestBindErrors(t *testing.T) {
	load := map[string]string{
		`<input bind:valu="Query">`:        `bind value or checked (did you mean value?)`,
		`<div bind:value="Query">`:         `bind works on input, textarea and select`,
		`<input bind:value=".Query">`:      `name a field of the page`,
		`<input bind:value.lazzy="Query">`: `no modifier "lazzy" (did you mean lazy?)`,
	}
	for src, want := range load {
		_, err := engineWith(t, map[string]string{"filter.html": src})
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s:\n  got  %v\n  want %s", src, err, want)
		}
	}
	page := map[string]string{
		`<input bind:value="Total">`: "filter.html:1: bind: *live.filter.Total is not writable from the browser; tag it `live:\"client\"`",
		`<input bind:value="Qery">`:  `*live.filter has no field Qery (did you mean Query?)`,
	}
	for src, want := range page {
		e, err := engineWith(t, map[string]string{"filter.html": src})
		if err != nil {
			t.Fatal(err)
		}
		func() {
			defer func() {
				r := recover()
				if r == nil || !strings.Contains(r.(error).Error(), want) {
					t.Errorf("%s:\n  got  %v\n  want %s", src, r, want)
				}
			}()
			e.Page(Proto(&filter{}))
		}()
	}
}
