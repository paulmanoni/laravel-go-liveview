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
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	livelaravel "github.com/paulmanoni/laravel-go-liveview/laravel"
	"go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/laraveltest"
	"go.laravel.com/routing"
	"go.laravel.com/web"
)

type gateKey struct{}

var deny atomic.Bool

// gate stands for a route's own middleware: auth.Via, a can: gate, a
// loader. It refuses with a redirect while deny is set.
func gate(r *web.Request, next web.Next) *web.Response {
	if deny.Load() {
		return web.Redirect("/login")
	}
	return next(r.WithContext(context.WithValue(r.Context(), gateKey{}, "passed")))
}

type Clock struct{ Name string }

type deskServices struct{ Clock *Clock }

type Desk struct {
	ID, Gate, Param, Clock string
	Qty                    int
	clock                  *Clock // injected
}

func (d *Desk) Mount(ctx context.Context, r *http.Request) error {
	d.ID = r.PathValue("desk")
	return nil
}

func (d *Desk) Add(ctx context.Context) error {
	d.Gate, _ = ctx.Value(gateKey{}).(string)
	d.Param = livelaravel.Request(ctx).PathValue("desk")
	if d.clock != nil {
		d.Clock = d.clock.Name
	}
	livelaravel.Request(ctx).Session().Put("desk", fmt.Sprint("added ", d.Qty+1))
	d.Qty++
	return nil
}

func deskApp(t *testing.T, transport string) *httptest.Server {
	t.Helper()
	lv := livelaravel.New(livelaravel.Config{Templates: os.DirFS("testdata"), Transport: transport}).
		Services(func(ctx context.Context) any { return laravel.ServicesOf[*deskServices](ctx) })
	a, err := laravel.New(laravel.Options{
		Config:   laraveltest.Config(),
		Env:      config.NewEnv(nil),
		Packages: []laravel.Package{lv},
		Services: laravel.BuildServices(func(*config.Env, *laravel.App) deskServices { return deskServices{Clock: &Clock{Name: "tick"}} }),
		Routes: laravel.Routes{Web: func(route *routing.Router, _ *config.Config) {
			route.Middleware(web.MiddlewareFunc(gate)).Get("/desks/{desk}", livelaravel.Page(&Desk{}))
			route.Get("/session", func(r *web.Request) *web.Response { return web.Text(fmt.Sprint(r.Session().Get("desk"))) })
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	srv := httptest.NewServer(a)
	t.Cleanup(srv.Close)
	return srv
}

// Every message runs through the page route's middleware, with the
// route's parameters, the app's services injected, and the session
// saved; a refusing middleware sends the browser where it says.
func TestMessagesRunThroughTheRoute(t *testing.T) {
	for _, tr := range []string{"http", "sse", "websocket"} {
		t.Run(tr, func(t *testing.T) {
			deny.Store(false)
			srv := deskApp(t, tr)
			jar, _ := cookiejar.New(nil)
			client := &http.Client{Jar: jar}
			res, err := client.Get(srv.URL + "/desks/7")
			if err != nil {
				t.Fatal(err)
			}
			body, _ := io.ReadAll(res.Body)
			res.Body.Close()
			m := regexp.MustCompile(`data-lv-session="([^"]+)"`).FindStringSubmatch(string(body))
			if m == nil {
				t.Fatalf("page %d: %s", res.StatusCode, body)
			}
			sid := m[1]
			var send func(msg map[string]any) map[string]any
			if tr == "websocket" {
				ctx := context.Background()
				c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/_live/ws", &websocket.DialOptions{HTTPClient: client})
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { c.CloseNow() })
				send = func(msg map[string]any) map[string]any {
					_ = wsjson.Write(ctx, c, msg)
					rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
					defer cancel()
					var reply map[string]any
					if err := wsjson.Read(rctx, c, &reply); err != nil {
						t.Fatal(err)
					}
					return reply
				}
			} else {
				send = func(msg map[string]any) map[string]any {
					b, _ := jsonOf(msg)
					req, _ := http.NewRequest("POST", srv.URL+"/_live/s/"+sid, strings.NewReader(b))
					req.Header.Set("Content-Type", "application/json")
					req.Header.Set("Origin", srv.URL)
					req.Header.Set("Sec-Fetch-Site", "same-origin")
					res, err := client.Do(req)
					if err != nil {
						t.Fatal(err)
					}
					defer res.Body.Close()
					var out []map[string]any
					if err := decode(res.Body, &out); err != nil || res.StatusCode != 200 {
						t.Fatalf("post: %d %v", res.StatusCode, err)
					}
					return out[len(out)-1]
				}
			}
			send(map[string]any{"t": "join", "s": sid})
			r := send(map[string]any{"t": "event", "ref": 1, "name": "Add"})
			if r["error"] != nil || !strings.Contains(fmt.Sprint(r["trees"]), "passed") || !strings.Contains(fmt.Sprint(r["trees"]), "tick") || !strings.Contains(fmt.Sprint(r["trees"]), "7") {
				t.Fatalf("event: %v", r)
			}
			if s := get(t, client, srv.URL+"/session"); s != "added 1" {
				t.Fatalf("session after the event: %q", s)
			}
			deny.Store(true)
			r = send(map[string]any{"t": "event", "ref": 2, "name": "Add"})
			if js := fmt.Sprint(r["js"]); !strings.Contains(js, "navigate") || !strings.Contains(js, "/login") {
				t.Fatalf("refused: %v", r)
			}
			deny.Store(false)
		})
	}
}

func get(t *testing.T, c *http.Client, u string) string {
	t.Helper()
	res, err := c.Get(u)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return string(b)
}

func jsonOf(v any) (string, error) {
	b, err := json.Marshal(v)
	return string(b), err
}

func decode(r io.Reader, v any) error { return json.NewDecoder(r).Decode(v) }
