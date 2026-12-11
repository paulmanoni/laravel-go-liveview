package livelaravel_test

import (
	"context"
	"encoding/json"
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

type Order struct {
	ID  string
	Qty int
}

func (o *Order) Mount(ctx context.Context, r *http.Request) error {
	o.ID = r.PathValue("order")
	if livelaravel.Request(ctx) == nil {
		panic("no framework request on the mount context")
	}
	return nil
}

func (o *Order) Add(ctx context.Context, n int) error {
	if livelaravel.Request(ctx) == nil {
		panic("no framework request on the event context")
	}
	o.Qty += n
	return nil
}

func app(t *testing.T) *httptest.Server {
	t.Helper()
	lv := livelaravel.New(livelaravel.Config{Templates: os.DirFS("testdata")})
	a, err := laravel.New(laravel.Options{
		Config:   laraveltest.Config(),
		Env:      config.NewEnv(nil),
		Packages: []laravel.Package{lv},
		Routes: laravel.Routes{Web: func(route *routing.Router, _ *config.Config) {
			livelaravel.Live("/orders/{order}", &Order{})
			route.Prefix("/admin").Get("/orders/{order}", livelaravel.Page(&Order{})).Name("admin.order")
			lv.Routes(route).Get("/old/orders/{order}", &Order{}).Name("old.order")
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	names := map[string]bool{}
	for _, r := range a.Routes() {
		names[r.Name] = true
	}
	if !names["order"] || !names["admin.order"] || !names["old.order"] {
		t.Fatalf("no route named order: %v", names)
	}
	srv := httptest.NewServer(a)
	t.Cleanup(srv.Close)
	return srv
}

func TestPageAndSocket(t *testing.T) {
	srv := app(t)
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}
	res, err := client.Get(srv.URL + "/orders/42")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 200 || !strings.Contains(string(body), "Order 42") || !strings.Contains(string(body), "/_live/live.js") {
		t.Fatalf("page %d: %s", res.StatusCode, body)
	}
	sid := regexp.MustCompile(`data-lv-session="([^"]+)"`).FindStringSubmatch(string(body))[1]

	// Page works inside a prefix group.
	if res, err := client.Get(srv.URL + "/admin/orders/7"); err != nil || res.StatusCode != 200 {
		t.Fatalf("admin page: %v %v", res.StatusCode, err)
	} else {
		res.Body.Close()
	}

	js, err := client.Get(srv.URL + "/_live/live.js")
	if err != nil || js.StatusCode != 200 {
		t.Fatalf("live.js: %v %v", js.StatusCode, err)
	}
	js.Body.Close()

	ctx := context.Background()
	ws := "ws" + strings.TrimPrefix(srv.URL, "http") + "/_live/ws"

	// A browser without the page's session cookie can't take it over.
	stranger, _, err := websocket.Dial(ctx, ws, nil)
	if err != nil {
		t.Fatal(err)
	}
	var reply map[string]any
	_ = wsjson.Write(ctx, stranger, map[string]any{"t": "join", "s": sid})
	if err := wsjson.Read(ctx, stranger, &reply); err != nil || reply["t"] != "reload" {
		t.Fatalf("stranger joined: %v %v", reply, err)
	}
	stranger.CloseNow()

	c, _, err := websocket.Dial(ctx, ws, &websocket.DialOptions{HTTPClient: client})
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	_ = wsjson.Write(ctx, c, map[string]any{"t": "join", "s": sid})
	if err := wsjson.Read(ctx, c, &reply); err != nil || (reply["t"] != "render" && reply["t"] != "ok") {
		t.Fatalf("join: %v %v", reply, err)
	}
	_ = wsjson.Write(ctx, c, map[string]any{"t": "event", "ref": 1, "name": "Add", "args": map[string]any{"n": "2"}})
	if err := wsjson.Read(ctx, c, &reply); err != nil || reply["error"] != nil {
		t.Fatalf("event: %v %v", reply, err)
	}
	// The count's new value, as a tree change ({"u":{…:"2"}}) or, from a
	// core before render trees, a text op.
	if got := fmt.Sprint(reply["trees"], reply["ops"]); !strings.Contains(got, "2") {
		t.Fatalf("event reply: %v", reply)
	}
}

// An Inertia visit to a live page becomes a full page load.
func TestInertiaVisit(t *testing.T) {
	srv := app(t)
	req, _ := http.NewRequest("GET", srv.URL+"/orders/42?x=1", nil)
	req.Header.Set("X-Inertia", "true")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusConflict || res.Header.Get("X-Inertia-Location") != "/orders/42?x=1" {
		t.Fatalf("%d %q", res.StatusCode, res.Header.Get("X-Inertia-Location"))
	}
}

// Without a websocket, a page's events go over HTTP POST through the
// framework's web middleware, CSRF included.
func TestHTTPTransport(t *testing.T) {
	srv := app(t)
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}
	res, err := client.Get(srv.URL + "/orders/42")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if !strings.Contains(string(body), `data-lv-transport="http"`) {
		t.Fatalf("transport: %s", body)
	}
	sid := regexp.MustCompile(`data-lv-session="([^"]+)"`).FindStringSubmatch(string(body))[1]
	post := func(msg string) []map[string]any {
		req, _ := http.NewRequest("POST", srv.URL+"/_live/s/"+sid, strings.NewReader(msg))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", srv.URL)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var out []map[string]any
		if err := json.NewDecoder(res.Body).Decode(&out); err != nil || res.StatusCode != 200 {
			t.Fatalf("post %s: %d %v", msg, res.StatusCode, err)
		}
		return out
	}
	if r := post(`{"t":"join","s":"` + sid + `"}`); r[0]["t"] != "render" {
		t.Fatalf("join: %v", r)
	}
	r := post(`{"t":"event","ref":1,"name":"Add","args":{"n":"2"}}`)
	if r[0]["error"] != nil || !strings.Contains(fmt.Sprint(r[0]["trees"]), "2") {
		t.Fatalf("event: %v", r)
	}
	// Order has no HandleParams, so even its own path loads anew,
	// through the route's middleware.
	if r = post(`{"t":"patch","ref":2,"url":"/orders/42?tab=items"}`); !strings.Contains(fmt.Sprint(r[0]["js"]), "visit") {
		t.Fatalf("patch without HandleParams: %v", r)
	}
	if r = post(`{"t":"patch","ref":3,"url":"/orders/43"}`); !strings.Contains(fmt.Sprint(r[0]["js"]), "visit") {
		t.Fatalf("patch to another order: %v", r)
	}
}
