package live

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"
	"time"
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

type navA struct{ N int }

func (p *navA) Template() string { return "na" }
func (p *navA) Title() string    { return "A" }
func (p *navA) Add(ctx context.Context) error {
	p.N++
	return nil
}

type navB struct{ Rows []string }

func (p *navB) Template() string { return "nb" }
func (p *navB) Title() string    { return "B" }

// A navigate naming the browser's session renders the new page into it:
// the reply is the change to the trees the browser holds, and markup it
// was sent before costs only its values.
func TestNavigateInSession(t *testing.T) {
	header := `<header class="page-header"><div class="page-header__inner"><h1 class="page-header__title">{{.}}</h1><nav class="page-header__actions"><button class="btn btn-primary">New</button></nav></div></header>`
	e, err := New(Config{Templates: fstest.MapFS{
		"na.html": {Data: []byte(`{{define "na"}}{{template "header" "Users"}}<p>{{.N}}</p>{{end}}{{define "header"}}` + header + `{{end}}`)},
		"nb.html": {Data: []byte(`{{define "nb"}}{{template "header" "Orders"}}<table>{{range .Rows}}<tr><td>{{.}}</td></tr>{{end}}</table>{{end}}`)},
	}})
	if err != nil {
		t.Fatal(err)
	}
	a := e.Page(func() any { return &navA{N: 7} })
	b := e.Page(func() any { return &navB{Rows: []string{"x", "y"}} })
	get := func(h http.Handler, sid string) navReply {
		req := httptest.NewRequest("GET", "/", nil)
		req.Header.Set("X-Live-Navigate", "1")
		req.Header.Set("X-Live-Session", sid)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		var r navReply
		if err := json.Unmarshal(rec.Body.Bytes(), &r); err != nil {
			t.Fatalf("navigate reply: %v %s", err, rec.Body)
		}
		return r
	}
	first := get(a, "")
	sid := regexp.MustCompile(`data-lv-session="([^"]+)"`).FindStringSubmatch(first.Root)[1]
	s := e.borrow(sid, httptest.NewRequest("GET", "/", nil))
	if s == nil || first.Patch != nil {
		t.Fatalf("first navigate: %+v", first)
	}
	s.handle(context.Background(), clientMsg{T: "join"}) // the browser holds page A's trees

	toB := get(b, sid)
	if toB.Root != "" || toB.Patch == nil || len(toB.Patch.Trees) == 0 || toB.Patch.Base == 0 {
		t.Fatalf("navigate in session: %+v", toB)
	}
	body, _ := json.Marshal(toB.Patch)
	if strings.Contains(string(body), "page-header__title") {
		t.Errorf("the header's markup went again: %s", body)
	}
	if !strings.Contains(string(body), "Orders") || !strings.Contains(string(body), `u003ctable`) {
		t.Errorf("page B's own markup and values are missing: %s", body)
	}
	if _, ok := s.Page().(*navB); !ok {
		t.Fatalf("the session's page is %T", s.Page())
	}
	// Back to A: every static is held, so only values travel.
	back := get(a, sid)
	body, _ = json.Marshal(back.Patch)
	if back.Patch == nil || strings.Contains(string(body), `"s":`) {
		t.Errorf("back to A sent statics again: %s", body)
	}
	if p := s.Event(context.Background(), "Add", nil); p.Error != "" || s.Page().(*navA).N != 8 {
		t.Fatalf("event on the navigated page: %+v", p)
	}
	// Another owner's request, or an unknown session, gets a page of its own.
	e.cfg.Owner = func(*http.Request) string { return "someone else" }
	if r := get(b, sid); r.Patch != nil || r.Root == "" {
		t.Fatalf("another owner: %+v", r)
	}
}

type navUserKey struct{}

type navConnected struct {
	Count int
	User  string
}

func (p *navConnected) Template() string { return "counter" }
func (p *navConnected) Connected(ctx context.Context) error {
	p.User = ctx.Value(navUserKey{}).(string) // panics without the route's middleware
	return nil
}

// Connected after a navigate in a session sees what the route's
// middleware put in the request's context, and a panic in it is an
// error, not the process's end.
func TestNavigateConnectedContext(t *testing.T) {
	e := engine(t)
	page := e.Page(func() any { return &navConnected{} })
	withUser := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		page.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), navUserKey{}, "ada")))
	})
	get := func(h http.Handler, sid string) navReply {
		req := httptest.NewRequest("GET", "/", nil)
		req.Header.Set("X-Live-Navigate", "1")
		req.Header.Set("X-Live-Session", sid)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		var r navReply
		if err := json.Unmarshal(rec.Body.Bytes(), &r); err != nil {
			t.Fatalf("navigate reply: %v %s", err, rec.Body)
		}
		return r
	}
	first := get(withUser, "")
	sid := regexp.MustCompile(`data-lv-session="([^"]+)"`).FindStringSubmatch(first.Root)[1]
	s := e.borrow(sid, httptest.NewRequest("GET", "/", nil))
	s.handle(context.Background(), clientMsg{T: "join"})
	wait := func() []serverMsg {
		select {
		case <-s.outSig:
		case <-time.After(5 * time.Second):
			t.Fatal("Connected sent nothing")
		}
		return s.drain()
	}
	wait() // the join's Connected
	if r := get(withUser, sid); r.Patch == nil {
		t.Fatalf("navigate in session: %+v", r)
	}
	if msgs := wait(); len(msgs) != 1 || msgs[0].Error != "" || s.Page().(*navConnected).User != "ada" {
		t.Fatalf("Connected after navigate: %+v", msgs)
	}
	if r := get(page, sid); r.Patch == nil { // no middleware: Connected panics
		t.Fatalf("navigate in session: %+v", r)
	}
	if msgs := wait(); len(msgs) != 1 || !strings.Contains(msgs[0].Error, "panicked") && msgs[0].Error == "" {
		t.Fatalf("a panicking Connected: %+v", msgs)
	}
}
