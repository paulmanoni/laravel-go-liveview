package livelaravel_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	livelaravel "github.com/paulmanoni/laravel-go-liveview/laravel"
	"go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/laraveltest"
	"go.laravel.com/routing"
)

type Helpers struct {
	ID   int
	Name string
	Note string
	Qty  int
}

func (h *Helpers) Mount() { h.ID, h.Name = 7, "ann" }

func (h *Helpers) Add(ctx context.Context) error { h.Qty++; return nil }

// The framework's view helpers work in live templates, on the first
// render and on events.
func TestFrameworkHelpers(t *testing.T) {
	lv := livelaravel.New(livelaravel.Config{Templates: os.DirFS("testdata")})
	a, err := laravel.New(laravel.Options{
		Config:   laraveltest.Config(),
		Env:      config.NewEnv(nil),
		Packages: []laravel.Package{lv},
		Routes: laravel.Routes{Web: func(route *routing.Router, _ *config.Config) {
			livelaravel.Live("/orders/{order}", &Order{})
			livelaravel.Live("/helpers", &Helpers{})
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	srv := httptest.NewServer(a)
	t.Cleanup(srv.Close)
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}
	res, err := client.Get(srv.URL + "/helpers")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(res.Body)
	res.Body.Close()
	body := string(b)
	if res.StatusCode != 200 {
		t.Fatalf("%d: %s", res.StatusCode, body)
	}
	want := regexp.MustCompile(`<p>http://[^/]+/orders/7\|[^|]*/about\|ANN\|1,2,3\|none\|<input type="hidden" name="_token" value="[^"]+" autocomplete="off">\|ann\|\|out\|guest\|\|0\|<pre class="dump">7</pre></p><title>Helpers · [^<]*</title>`)
	if !want.MatchString(body) {
		t.Fatalf("helpers: %s", body)
	}
	sid := regexp.MustCompile(`data-lv-session="([^"]+)"`).FindStringSubmatch(body)[1]
	ctx := context.Background()
	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/_live/ws", &websocket.DialOptions{HTTPClient: client})
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	var reply map[string]any
	_ = wsjson.Write(ctx, c, map[string]any{"t": "join", "s": sid})
	if err := wsjson.Read(ctx, c, &reply); err != nil || reply["error"] != nil {
		t.Fatalf("join: %v %v", reply, err)
	}
	_ = wsjson.Write(ctx, c, map[string]any{"t": "event", "ref": 1, "name": "Add"})
	if err := wsjson.Read(ctx, c, &reply); err != nil || reply["error"] != nil || !strings.Contains(fmt.Sprint(reply["trees"]), "1") {
		t.Fatalf("event: %v %v", reply, err)
	}
}
