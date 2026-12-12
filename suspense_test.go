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

type suspPage struct{}

func TestSuspense(t *testing.T) {
	e, err := New(Config{Templates: fstest.MapFS{
		"components/slow_tile.html": {Data: []byte(`<b>{{.N}}</b>`)},
		"susp_page.html": {Data: []byte(`<script setup>import SlowTile from "./components/slow_tile"</script>
<div><Suspense>
  <SlowTile />
  <x-slot:fallback><i>wait</i></x-slot:fallback>
</Suspense></div>`)},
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
	if !strings.Contains(string(body), "<i>wait</i>") || strings.Contains(string(body), "<b>") || slowTileInits.Load() != 0 {
		t.Fatalf("first paint shows the fallback, and runs no Init (%d): %s", slowTileInits.Load(), body)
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
	if !strings.Contains(got, "<b>7</b>") || strings.Contains(got, "wait") || slowTileInits.Load() == 0 {
		t.Fatalf("the content after the join (%d inits): %s", slowTileInits.Load(), got)
	}
}

func TestExpandSuspense(t *testing.T) {
	for _, c := range []struct{ in, want, err string }{
		{`<Suspense><A /><x-slot:fallback>…</x-slot:fallback></Suspense>`, `{{if lvReady $}}<A />{{else}}…{{end}}`, ""},
		{`<Suspense><x-slot:fallback>…</x-slot:fallback><A /></Suspense>`, `{{if lvReady $}}<A />{{else}}…{{end}}`, ""},
		{`<Suspense><A /></Suspense>`, `{{if lvReady $}}<A />{{else}}{{end}}`, ""},
		{`<Suspense><Suspense>x</Suspense></Suspense>`, `{{if lvReady $}}{{if lvReady $}}x{{else}}{{end}}{{else}}{{end}}`, ""},
		{`<Suspense>x`, "", "never closed"},
		{`<Suspense fallback="x">y</Suspense>`, "", "takes no attributes"},
		{`x</Suspense>`, "", "closes no"},
	} {
		got, err := expandSuspense("p.html", c.in)
		if c.err != "" {
			if err == nil || !strings.Contains(err.Error(), c.err) {
				t.Errorf("%s: err = %v, want %q", c.in, err, c.err)
			}
			continue
		}
		if err != nil || got != c.want {
			t.Errorf("%s:\n got %q %v\nwant %q", c.in, got, err, c.want)
		}
	}
}
