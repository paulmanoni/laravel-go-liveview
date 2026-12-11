package live

import (
	"fmt"
	"strings"
	"testing"
	"testing/fstest"
)

// A field typo is a startup error with Config.Dev, with a did-you-mean.
func TestFieldTypos(t *testing.T) {
	page := func(src string) fstest.MapFS {
		return fstest.MapFS{
			"orders.html":               {Data: []byte(src)},
			"components/tpl_panel.html": {Data: []byte(`<section>{{.Heading}}</section>`)},
		}
	}
	for src, want := range map[string]string{
		`<p>{{.Titel}}</p>`: "live: orders.html:1:",
		`{{range .Rows}}{{.Nmae}}{{end}}{{$.Scores.x}}{{(index .Rows 0).Nope}}{{with .Note}}{{.Len}}{{end}}{{.Seq}}{{if .Rows}}{{$.Titel}}{{end}}`: "tplPage has no field or method Titel (did you mean Title?)",
		`{{.Title.Len}}`: "", // a string's methods aren't fields: left to the render
	} {
		e, err := New(Config{Templates: page(src), Dev: true})
		if err != nil {
			t.Fatal(err)
		}
		got := func() (msg string) {
			defer func() { msg = fmt.Sprint(recover()) }()
			e.Page(func() any { return &tplPage{} })
			return ""
		}()
		if want == "" {
			if got != "<nil>" {
				t.Errorf("%s: %s", src, got)
			}
			continue
		}
		if !strings.Contains(got, "tplPage has no field or method Titel (did you mean Title?)") || !strings.Contains(got, want) {
			t.Errorf("%s: got %s, want %s", src, got, want)
		}
	}
	// Without Dev, a warning: the page still serves.
	e, err := New(Config{Templates: page(`<p>{{.Titel}}</p>`)})
	if err != nil {
		t.Fatal(err)
	}
	e.Page(func() any { return &tplPage{} })

	// A component's template is checked against its struct.
	files := page(`<script setup>import TplPanel from "./components/tpl_panel"</script><TplPanel heading="a" />`)
	files["components/tpl_panel.html"] = &fstest.MapFile{Data: []byte(`<section>{{.Headng}}</section>`)}
	if _, err := New(Config{Templates: files, Dev: true}); err == nil || !strings.Contains(err.Error(), "TplPanel has no field or method Headng (did you mean Heading?)") {
		t.Errorf("component: %v", err)
	}
}
