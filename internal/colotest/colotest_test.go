// Package colotest checks co-located templates in a binary of its own:
// live.Files makes the whole app co-located.
package colotest

import (
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	live "github.com/paulmanoni/laravel-go-liveview"
	_ "github.com/paulmanoni/laravel-go-liveview/internal/colotest/components"
	"github.com/paulmanoni/laravel-go-liveview/internal/colotest/pages"
)

func get(t *testing.T, e *live.Engine, page func() any) string {
	t.Helper()
	rec := httptest.NewRecorder()
	e.Page(page).ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	b, _ := io.ReadAll(rec.Result().Body)
	if rec.Code != 200 {
		t.Fatalf("status %d: %s", rec.Code, b)
	}
	return string(b)
}

func TestColocatedPages(t *testing.T) {
	for _, dev := range []bool{false, true} {
		e, err := live.New(live.Config{Dev: dev})
		if err != nil {
			t.Fatal(err)
		}
		body := get(t, e, func() any { return &pages.Dashboard{Count: 2} })
		for _, want := range []string{">2</button>", `<p class="empty">No orders</p>`} {
			if !strings.Contains(body, want) {
				t.Errorf("dev=%v: dashboard lacks %q:\n%s", dev, want, body)
			}
		}
		if body := get(t, e, func() any { return &pages.About{Title: "Hi"} }); !strings.Contains(body, "<h1>Hi</h1>") {
			t.Errorf("dev=%v: about:\n%s", dev, body)
		}
	}
}

type loose struct{}

func TestColocatedPageMustBeAComponent(t *testing.T) {
	e, err := live.New(live.Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		r := recover()
		if r == nil || !strings.Contains(r.(error).Error(), "embed live.Component") {
			t.Fatalf("panic = %v", r)
		}
	}()
	e.Page(func() any { return &loose{} })
}
