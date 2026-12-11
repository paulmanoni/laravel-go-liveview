package live

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// writeDocument writes the document a page renders in, for tests.
func (e *Engine) writeDocument(ctx context.Context, w http.ResponseWriter, ct *componentType, page any, content string) error {
	doc, err := e.document(ctx, ct, page, content)
	if err != nil {
		return err
	}
	_, err = io.WriteString(w, doc)
	return err
}

func applySteps(old string, steps []any) string {
	toks := tokens(old)
	var b strings.Builder
	cur := 0
	for _, s := range steps {
		switch s := s.(type) {
		case string:
			b.WriteString(s)
		case int:
			if s > 0 {
				b.WriteString(strings.Join(toks[cur:cur+s], ""))
				cur += s
			} else {
				cur -= s
			}
		case float64:
			n := int(s)
			if n > 0 {
				b.WriteString(strings.Join(toks[cur:cur+n], ""))
				cur += n
			} else {
				cur -= n
			}
		}
	}
	return b.String()
}

func TestLayoutPatch(t *testing.T) {
	nav := func(cur int) string {
		var b strings.Builder
		b.WriteString(`<html><head><title>T</title></head><body><nav>`)
		for i := 0; i < 200; i++ {
			attr := ""
			if i == cur {
				attr = ` aria-current="page"`
			}
			b.WriteString(`<a href="/p` + itoa(i) + `"` + attr + `>Page ` + itoa(i) + `</a>`)
		}
		b.WriteString("</nav>\x00</body></html>")
		return b.String()
	}
	for _, c := range [][2]string{
		{nav(3), nav(150)},
		{nav(3), nav(3)},
		{"", "<p>x</p>"},
		{"<p>x</p>", ""},
		{"<a>1</a><b>2</b>", "<b>2</b><a>1</a>"},
	} {
		steps := layoutPatch(c[0], c[1])
		if got := applySteps(c[0], steps); got != c[1] {
			t.Fatalf("patch %v\napplied: %q\nwant:    %q", steps, got, c[1])
		}
	}
	// Moving aria-current costs two small edits, not the 147 links between.
	if steps := layoutPatch(nav(3), nav(150)); size(steps) > 200 {
		t.Fatalf("patch is %d bytes: %v", size(steps), steps)
	}
}

// titled pages change their layout: the document's title.
type titled struct {
	Count int
	Name  string
}

func (p *titled) Template() string { return "counter" }
func (p *titled) Title() string    { return p.Name }

func TestNavigateReply(t *testing.T) {
	e := engine(t)
	page := func(name string) http.Handler { return e.Page(func() any { return &counter{Count: len(name)} }) }
	get := func(h http.Handler, held string) (*httptest.ResponseRecorder, navReply) {
		req := httptest.NewRequest("GET", "/", nil)
		if held != "-" {
			req.Header.Set("X-Live-Navigate", "1")
			req.Header.Set("X-Live-Layout", held)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		var r navReply
		if held != "-" {
			if err := json.Unmarshal(rec.Body.Bytes(), &r); err != nil {
				t.Fatalf("navigate reply: %v %s", err, rec.Body)
			}
		}
		return rec, r
	}
	// A full load marks the root with its layout's key.
	rec, _ := get(page("a"), "-")
	if !strings.Contains(rec.Body.String(), `<div data-lv-root `) || rec.Header().Get("Content-Type") != "text/html; charset=utf-8" {
		t.Fatalf("full load: %s", rec.Body)
	}
	// A first navigate gets the layout's text; one holding it gets none.
	_, first := get(page("bb"), "")
	if first.Text == "" || !strings.Contains(first.Text, "\x00") || !strings.Contains(first.Root, "<p>2</p>") || !strings.HasPrefix(first.Root, `<div data-lv-root `) {
		t.Fatalf("first navigate: %+v", first)
	}
	_, same := get(page("ccc"), first.Layout)
	if same.Text != "" || same.Ops != nil || !strings.Contains(same.Root, "<p>3</p>") {
		t.Fatalf("same layout: %+v", same)
	}
	// A changed layout comes as a patch of the one the browser holds.
	_, moved := get(e.Page(func() any { return &titled{Name: "Orders"} }), first.Layout)
	if moved.Text != "" || moved.Ops == nil || !strings.Contains(applySteps(first.Text, moved.Ops), "<title>Orders</title>") {
		t.Fatalf("changed layout: %+v", moved)
	}
	// An unknown key gets the text again.
	if _, r := get(page("dddd"), "gone"); r.Text != first.Text {
		t.Fatalf("unknown layout: %+v", r)
	}
}
