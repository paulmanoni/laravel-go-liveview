package live

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

var slowTileInits atomic.Int32

// SlowTile loads in Init, which a <Suspense> holds until the join.
type SlowTile struct {
	Component
	N int
}

func (c *SlowTile) Init(ctx context.Context) error {
	slowTileInits.Add(1)
	c.N = 7
	return nil
}

var _ = Register[SlowTile]()

// BadTile fails to load.
type BadTile struct{ Component }

func (c *BadTile) Init(ctx context.Context) error { return fmt.Errorf("no orders") }

var _ = Register[BadTile]()

type suspPage struct{}

// Total and Broken return (string, error): the template shows the string,
// and an error goes to the error slot.
func (*suspPage) Total() (string, error)  { return "T42", nil }
func (*suspPage) Broken() (string, error) { return "", fmt.Errorf("no total") }

func TestSuspense(t *testing.T) {
	e, err := New(Config{Templates: fstest.MapFS{
		"components/slow_tile.html": {Data: []byte(`<b>{{.N}}</b>`)},
		"components/bad_tile.html":  {Data: []byte(`<b>bad</b>`)},
		"susp_page.html": {Data: []byte(`<script setup>import SlowTile from "./components/slow_tile"; import BadTile from "./components/bad_tile"</script>
<div><p>{{.Total}}</p><Suspense>
  <SlowTile />
  <slot:fallback><i>wait</i></slot:fallback>
</Suspense><Suspense><BadTile /><slot:fallback><i>wait2</i></slot:fallback><slot:error><em>failed</em></slot:error></Suspense>
<Suspense><u>{{.Total}}</u><slot:error>never</slot:error></Suspense>
<Suspense><s>{{.Broken}}</s><slot:error><em>no total</em></slot:error></Suspense></div>`)},
	}})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle("/", e.Page(func() any { return &suspPage{} }))
	mux.Handle("/_live/", e.Runtime())
	srv := httptest.NewServer(mux)
	defer srv.Close()
	slowTileInits.Store(0)
	res, err := http.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if !strings.Contains(string(body), "<p>T42</p>") || !strings.Contains(string(body), "<i>wait</i>") || strings.Contains(string(body), "<b>") || slowTileInits.Load() != 0 {
		t.Fatalf("first paint shows the fallback, and runs no Init (%d): %s", slowTileInits.Load(), body)
	}
	if !strings.Contains(string(body), fallbackOpen+"<i>wait</i></lv-fallback>") {
		t.Fatalf("the fallback shows after a delay: %s", body)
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
	if !strings.Contains(got, "<b>7</b>") || !strings.Contains(got, "<em>failed</em>") || !strings.Contains(got, "<u>T42</u>") || !strings.Contains(got, "<em>no total</em>") || strings.Contains(got, "<s>") || strings.Contains(got, "wait") || slowTileInits.Load() == 0 {
		t.Fatalf("the content after the join (%d inits): %s", slowTileInits.Load(), got)
	}
}

func TestExpandSuspense(t *testing.T) {
	in := `<Suspense><A /><slot:fallback>…</slot:fallback></Suspense>`
	if got, want := expandSuspense(in), `<x-suspense><A /><x-slot:fallback>…</x-slot:fallback></x-suspense>`; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}
