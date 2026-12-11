package live

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

type msg struct {
	ID   int
	Text string
}

type chatPage struct {
	Msgs Stream[msg]
	N    int
}

func (p *chatPage) Template() string { return "chat" }

func (p *chatPage) Do(ctx context.Context, op string) error {
	switch op {
	case "append":
		p.Msgs.Append(msg{4, "d"}, msg{5, "e"})
	case "prepend":
		p.Msgs.Prepend(msg{0, "z"}, msg{9, "y"})
	case "delete":
		p.Msgs.Delete("m2")
	case "edit":
		p.Msgs.Append(msg{3, "C"})
	case "count":
		p.N++
	case "limit":
		p.Msgs.Limit(3)
		p.Msgs.Append(msg{6, "f"})
	case "reset":
		p.Msgs.Reset(msg{7, "g"})
	}
	return nil
}

func streamHTML(ids ...int) string {
	var b strings.Builder
	for _, id := range ids {
		fmt.Fprintf(&b, "<li id=\"m%d\">%s</li>", id, map[int]string{0: "z", 1: "a", 2: "b", 3: "c", 4: "d", 5: "e", 6: "f", 7: "g", 9: "y", -3: "C"}[id])
	}
	return b.String()
}

// A stream's items reach the browser once; the session keeps none.
func TestStream(t *testing.T) {
	e, err := engineWith(t, map[string]string{"chat.html": `{{define "chat"}}<ul>{{range stream .Msgs}}<li id="m{{.ID}}">{{.Text}}</li>{{end}}</ul><p>{{.N}}</p>{{end}}`})
	if err != nil {
		t.Fatal(err)
	}
	page := &chatPage{}
	page.Msgs.Append(msg{1, "a"}, msg{2, "b"}, msg{3, "c"})
	s, _ := newSession(e, page)
	html, err := s.renderRoot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(html, "<ul>"+streamHTML(1, 2, 3)+"</ul>") {
		t.Fatalf("first render: %s", html)
	}
	b := newBrowser()
	b.apply(t, s.Render().Trees)
	if len(page.Msgs.c.items) != 0 {
		t.Fatal("the session still holds the items")
	}
	check := func(want string, n int) {
		t.Helper()
		if got := b.html("c0"); got != "<ul>"+want+"</ul><p>"+fmt.Sprint(n)+"</p>" {
			t.Fatalf("browser: %s\nwant %s", got, want)
		}
	}
	check(streamHTML(1, 2, 3), 0)
	steps := []struct {
		op   string
		want string
		n    int
	}{
		{"append", streamHTML(1, 2, 3, 4, 5), 0},
		{"count", streamHTML(1, 2, 3, 4, 5), 1},
		{"prepend", streamHTML(0, 9, 1, 2, 3, 4, 5), 1},
		{"delete", streamHTML(0, 9, 1, 3, 4, 5), 1},
		{"edit", strings.Replace(streamHTML(0, 9, 1, 3, 4, 5), `"m3">c`, `"m3">C`, 1), 1},
		{"limit", streamHTML(4, 5, 6), 1},
		{"reset", streamHTML(7), 1},
	}
	for _, st := range steps {
		p := s.Event(context.Background(), "Do", map[string]any{"$args": []any{st.op}})
		if p.Error != "" {
			t.Fatal(st.op, p.Error)
		}
		if st.op == "count" && strings.Contains(jsonOf(p.Trees), `"st"`) {
			t.Fatalf("count resent the stream: %s", jsonOf(p.Trees))
		}
		b.apply(t, p.Trees)
		check(st.want, st.n)
	}
	// A rejoin keeps what the browser holds.
	b.apply(t, s.Render().Trees)
	check(streamHTML(7), 1)
}
