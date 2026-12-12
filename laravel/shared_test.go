package livelaravel_test

import (
	"context"
	"fmt"
	"html/template"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"

	livelaravel "github.com/paulmanoni/laravel-go-liveview/laravel"
	"go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/laraveltest"
	"go.laravel.com/routing"
	"go.laravel.com/view"
	"go.laravel.com/web"
)

type visitKey struct{}

var visits atomic.Int64

// share stands for a middleware that shares values with every view, as
// a layout's navigation or flash messages.
func share(r *web.Request, next web.Next) *web.Response {
	n := visits.Add(1)
	r = view.Share(r, "seen", fmt.Sprint("seen ", n))
	return next(r.WithContext(context.WithValue(r.Context(), visitKey{}, n)))
}

type Shared struct{ Qty int }

func (s *Shared) Add(ctx context.Context) error { s.Qty++; return nil }

// Values a middleware shares, the app's own helpers and the request
// reach live templates on every render, events included, and the app's
// plain views.
func TestSharedAndAppHelpers(t *testing.T) {
	visits.Store(0)
	lv := livelaravel.New(livelaravel.Config{
		Templates: os.DirFS("testdata"),
		Transport: "http",
		ContextFuncs: func(ctx context.Context) template.FuncMap {
			return template.FuncMap{"visit": func() string {
				n, _ := ctx.Value(visitKey{}).(int64)
				return fmt.Sprint("visit ", n)
			}}
		},
	})
	a, err := laravel.New(laravel.Options{
		Config:   laraveltest.Config(),
		Env:      config.NewEnv(nil),
		Views:    os.DirFS("testdata/plain"),
		Packages: []laravel.Package{lv},
		Routes: laravel.Routes{Web: func(route *routing.Router, _ *config.Config) {
			route.Middleware(web.MiddlewareFunc(share)).Get("/shared", livelaravel.Page(&Shared{})).Name("shared.page")
			route.Middleware(web.MiddlewareFunc(share)).Get("/plain", func(r *web.Request) *web.Response { return web.View("visit", nil) }).Name("plain.page")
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

	body := get(t, client, srv.URL+"/shared")
	if !strings.Contains(body, "<p>0|seen 1|visit 1|/shared|named|is|/shared|cannot</p>") {
		t.Fatalf("first render: %s", body)
	}
	sid := regexp.MustCompile(`data-lv-session="([^"]+)"`).FindStringSubmatch(body)[1]
	post := func(msg map[string]any) string {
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
		return fmt.Sprint(out[len(out)-1])
	}
	post(map[string]any{"t": "join", "s": sid})
	if r := post(map[string]any{"t": "event", "ref": 1, "name": "Add"}); !strings.Contains(r, "seen 2") || !strings.Contains(r, "visit 2") || !strings.Contains(r, "named") {
		t.Fatalf("event: %s", r)
	}
	if body := get(t, client, srv.URL+"/plain"); !strings.Contains(body, "<p>seen 3|visit 3|/plain|named|/plain|cannot</p>") {
		t.Fatalf("plain view: %s", body)
	}
}
