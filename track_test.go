package live

import (
	"context"
	"strings"
	"testing"
	"testing/fstest"
)

// kept counts the parts a tracked render of the page skipped.
func kept(t *testing.T, s *Session) int {
	t.Helper()
	s.track = true
	defer func() { s.track = false }()
	out, err := s.e.renderPage(context.Background(), s, s.page)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Count(out, mKeep)
}

// A one-row change runs that row's part only.
func TestTrackOneRow(t *testing.T) {
	s := tableSession(t, nil, 10)
	b := newBrowser()
	b.apply(t, s.Render().Trees)
	if n := kept(t, s); n != 1 {
		t.Fatalf("an unchanged page keeps %d parts, want the table's 1", n)
	}
	s.page.(*bigTable).Rows[5].Hot = true
	if n := kept(t, s); n != 9 {
		t.Fatalf("a one-row change keeps %d rows, want 9", n)
	}
	p := s.Event(context.Background(), "Toggle", map[string]any{"$args": []any{3.0}})
	if p.Error != "" {
		t.Fatal(p.Error)
	}
	b.apply(t, p.Trees)
	b.same(t, s)
}

type trackPage struct {
	Rows []trow
	Sel  string
	n    int
}

func (p *trackPage) Template() string { return "track" }
func (p *trackPage) Label() string    { return strings.Repeat("*", p.n) }
func (p *trackPage) Bump(ctx context.Context) error {
	p.n++
	return nil
}

// Parts that read a method, call a template or set an outside variable
// always run.
func TestTrackUntracked(t *testing.T) {
	e, err := engineWith(t, map[string]string{"track.html": `{{define "track"}}` +
		`{{range .Rows}}<i>{{$.Label}}</i>{{end}}` +
		`{{range .Rows}}<b>{{template "cell" .}}</b>{{end}}` +
		`{{$last := ""}}{{if .Sel}}{{$last = .Sel}}{{end}}<p>{{$last}}{{$.Label}}</p>` +
		`{{end}}{{define "cell"}}{{$.Name}}{{end}}`})
	if err != nil {
		t.Fatal(err)
	}
	page := &trackPage{Rows: []trow{{ID: 1, Name: "a"}, {ID: 2, Name: "b"}}, Sel: "x"}
	s, _ := newSession(e, page)
	s.renderRoot(context.Background())
	b := newBrowser()
	b.apply(t, s.Render().Trees)
	for i := 0; i < 3; i++ {
		p := s.Event(context.Background(), "Bump", nil)
		if p.Error != "" {
			t.Fatal(p.Error)
		}
		b.apply(t, p.Trees)
		b.same(t, s)
	}
	if !strings.Contains(s.html(), "<i>***</i>") || !strings.Contains(s.html(), "<p>x***</p>") {
		t.Fatal(s.html())
	}
}

// A kept part the browser doesn't hold where expected renders the
// instance again in full.
func TestTrackStale(t *testing.T) {
	s := tableSession(t, nil, 10)
	b := newBrowser()
	b.apply(t, s.Render().Trees)
	// Forget the rows' hashes, as if the browser held other rows.
	tbl := s.sh.trees["c0"].kids[0].(*hblock)
	for _, it := range tbl.items {
		it.dep = 0
	}
	tbl.dep = 0
	p := s.Event(context.Background(), "Toggle", map[string]any{"$args": []any{3.0}})
	if p.Error != "" {
		t.Fatal(p.Error)
	}
	b.apply(t, p.Trees)
	b.same(t, s)
}

// With NoTracking, nothing is wrapped.
func TestNoTracking(t *testing.T) {
	e, err := New(Config{Templates: fstest.MapFS{"big.html": {Data: []byte(bigTpl)}}, NoTracking: true})
	if err != nil {
		t.Fatal(err)
	}
	s := tableSession(t, e, 3)
	if n := kept(t, s); n != 0 {
		t.Fatalf("kept %d", n)
	}
}
