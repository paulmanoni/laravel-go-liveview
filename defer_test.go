package live

import (
	"context"
	"fmt"
	"html/template"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

type deferStats struct{ Users int }

var (
	deferCalls    = map[string]*atomic.Int32{"Stats": {}, "Orders": {}, "Inbox": {}, "Label": {}}
	deferInFlight atomic.Int32
	deferMaxPar   atomic.Int32
)

// slow is a deferred load that takes a while, counting calls and how
// many run at once.
func slow(name string) {
	deferCalls[name].Add(1)
	n := deferInFlight.Add(1)
	for {
		m := deferMaxPar.Load()
		if n <= m || deferMaxPar.CompareAndSwap(m, n) {
			break
		}
	}
	time.Sleep(60 * time.Millisecond)
	deferInFlight.Add(-1)
}

type deferPage struct{ users int }

func (p *deferPage) Stats(ctx context.Context) (deferStats, error) {
	slow("Stats")
	if sessionOf(ctx) == nil {
		return deferStats{}, fmt.Errorf("no session in ctx")
	}
	return deferStats{Users: 5 + p.users}, nil
}

func (p *deferPage) Orders(ctx context.Context) ([]string, error) {
	slow("Orders")
	return []string{"o1", "o2", "o3"}, nil
}

func (p *deferPage) Inbox(ctx context.Context) ([]string, error) {
	deferCalls["Inbox"].Add(1)
	return []string{"a", "b"}, nil
}

func (p *deferPage) Fail(ctx context.Context) (string, error) { return "", fmt.Errorf("down") }

func (p *deferPage) Bump(ctx context.Context) error { p.users++; return nil }

func (p *deferPage) Refresh(ctx context.Context) error {
	p.users++
	Reload(ctx, "Stats")
	return nil
}

// DeferTile is a stateless component with a deferred value.
type DeferTile struct {
	Component
	ID int
}

func (c *DeferTile) Label(ctx context.Context) (string, error) {
	deferCalls["Label"].Add(1)
	return fmt.Sprintf("L%d", c.ID), nil
}

var _ = Register[DeferTile]()

func sessionOf(ctx context.Context) *Session {
	s, _ := ctx.Value(sessionKey{}).(*Session)
	return s
}

func TestDefer(t *testing.T) {
	e, err := New(Config{Templates: fstest.MapFS{
		"components/defer_tile.html": {Data: []byte(`<q>{{.Label}}</q>`)},
		"defer_page.html": {Data: []byte(`<script setup>import DeferTile from "./components/defer_tile"</script>
<div><h1>{{len .Inbox}}</h1><Suspense>
  {{with .Stats}}<b>{{.Users}}</b>{{end}}<i>{{$.Stats.Users}}</i>{{range .Orders}}<o>{{.}}</o>{{end}}<DeferTile id="3" />
  <slot:fallback><i>wait</i></slot:fallback>
</Suspense><Suspense><s>{{.Fail}}</s><slot:error><em>failed</em></slot:error></Suspense>
<button @click="Bump">b</button><button @click="Refresh">r</button></div>`)},
	}})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle("/", e.Page(func() any { return &deferPage{} }))
	mux.Handle("/_live/", e.Runtime())
	srv := httptest.NewServer(mux)
	defer srv.Close()
	for _, c := range deferCalls {
		c.Store(0)
	}
	deferMaxPar.Store(0)
	calls := func() string {
		return fmt.Sprintf("Stats=%d Orders=%d Inbox=%d Label=%d", deferCalls["Stats"].Load(), deferCalls["Orders"].Load(), deferCalls["Inbox"].Load(), deferCalls["Label"].Load())
	}

	res, err := http.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if !strings.Contains(string(body), "<h1>2</h1>") || !strings.Contains(string(body), "<i>wait</i>") || calls() != "Stats=0 Orders=0 Inbox=1 Label=0" {
		t.Fatalf("first paint: outside <Suspense> loads, inside waits (%s): %s", calls(), body)
	}

	sid := regexp.MustCompile(`data-lv-session="([^"]+)"`).FindSubmatch(body)[1]
	ctx := context.Background()
	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/_live/ws", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	_ = wsjson.Write(ctx, c, clientMsg{T: "join", S: string(sid)})
	var reply serverMsg
	if err := wsjson.Read(ctx, c, &reply); err != nil || reply.T != "render" {
		t.Fatalf("join: %+v %v", reply, err)
	}
	reply = serverMsg{}
	if err := wsjson.Read(ctx, c, &reply); err != nil || reply.T != "ok" || len(reply.Trees) != 1 {
		t.Fatalf("the content after the join: %+v %v", reply, err)
	}
	got := fmt.Sprint(reply.Trees[0].Tree)
	if h := reply.Trees[0].HTML; h != nil {
		got = *h
	}
	for _, want := range []string{"<b>5</b>", "<i>5</i>", "<o>o3</o>", "<q>L3</q>", "<em>failed</em>"} {
		if !strings.Contains(got, want) {
			t.Fatalf("after the join, want %s: %s", want, got)
		}
	}
	if calls() != "Stats=1 Orders=1 Inbox=1 Label=1" {
		t.Fatalf("each deferred value loads once: %s", calls())
	}
	if deferMaxPar.Load() < 2 {
		t.Fatalf("the page's deferred values load in parallel after the join: at most %d at once", deferMaxPar.Load())
	}

	event := func(ref int, name string) serverMsg {
		_ = wsjson.Write(ctx, c, clientMsg{T: "event", Ref: ref, Name: name})
		var m serverMsg
		if err := wsjson.Read(ctx, c, &m); err != nil || m.Error != "" {
			t.Fatalf("%s: %+v %v", name, m, err)
		}
		return m
	}
	event(1, "Bump")
	if calls() != "Stats=1 Orders=1 Inbox=1 Label=1" {
		t.Fatalf("an event keeps the loaded values: %s", calls())
	}
	m := event(2, "Refresh")
	if calls() != "Stats=2 Orders=1 Inbox=1 Label=1" {
		t.Fatalf("Reload loads Stats again, and only it: %s", calls())
	}
	if s := fmt.Sprint(m.Trees); !strings.Contains(s, "7") {
		t.Fatalf("the reloaded Stats render: %s", s)
	}
}

func TestPassDefer(t *testing.T) {
	tm := template.Must(template.New("p").Funcs(template.FuncMap{"lvDefer": func(...any) any { return nil }}).Parse(
		`{{.Stats.Users}} {{$.Stats}} {{len .Stats}} {{with .Stats}}{{.Users}}{{end}} {{.Name}} {{.Stats 1}}`))
	passDefer(tm, map[string]bool{"Stats": true})
	got := tm.Tree.Root.String()
	want := `{{(lvDefer $ . "Stats").Users}} {{lvDefer $ $ "Stats"}} {{len (lvDefer $ . "Stats")}} {{with lvDefer $ . "Stats"}}{{.Users}}{{end}} {{.Name}} {{.Stats 1}}`
	if got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}
