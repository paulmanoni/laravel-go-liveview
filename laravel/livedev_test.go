package livelaravel_test

import (
	"bytes"
	"context"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	livelaravel "github.com/paulmanoni/laravel-go-liveview/laravel"
	"go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/console"
	"go.laravel.com/laraveltest"
	"go.laravel.com/routing"
)

type Board struct{}

// A component that is not registered fails the app with a hint, except
// under live:dev, which starts laravel dev with the overlay instead.
func TestLiveDev(t *testing.T) {
	views := fstest.MapFS{
		"board.html":        {Data: []byte(`<script setup>import Unregistered from "./unregistered"</script><div><Unregistered /></div>`)},
		"unregistered.html": {Data: []byte(`<i></i>`)},
	}
	build := func() (*laravel.App, error) {
		return laravel.New(laravel.Options{
			Config:   laraveltest.Config(),
			Env:      config.NewEnv(nil),
			Packages: []laravel.Package{livelaravel.New(livelaravel.Config{Templates: views})},
			Routes: laravel.Routes{Web: func(*routing.Router, *config.Config) {
				livelaravel.Live("/", &Board{})
			}},
		})
	}
	if _, err := build(); err == nil || !strings.Contains(err.Error(), "laravel live:dev") {
		t.Fatalf("no hint: %v", err)
	}

	args := os.Args
	t.Cleanup(func() { os.Args = args })
	os.Args = []string{"app", "live:dev"}
	a, err := build()
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if res := httptest.NewRecorder(); true {
		a.ServeHTTP(res, httptest.NewRequest("GET", "/", nil))
		if res.Code != 503 {
			t.Fatalf("live:dev served a page: %d", res.Code)
		}
	}

	// A stand-in laravel CLI records the GOFLAGS laravel dev gets.
	bin, out := t.TempDir(), filepath.Join(t.TempDir(), "flags")
	script := "#!/bin/sh\necho \"$1 $GOFLAGS\" > " + out + "\n"
	if err := os.WriteFile(filepath.Join(bin, "laravel"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	var stdout bytes.Buffer
	if err := a.Call(context.Background(), console.New(nil, &stdout, &stdout), "live:dev"); err != nil {
		t.Fatalf("live:dev: %v\n%s", err, stdout.String())
	}
	got, _ := os.ReadFile(out)
	if !strings.HasPrefix(string(got), "dev -overlay=") || !strings.Contains(string(got), "overlay.json") {
		t.Fatalf("laravel got %q", got)
	}
}

// live:build runs go build with the overlay, so the binary registers
// every component.
func TestLiveBuild(t *testing.T) {
	args := os.Args
	t.Cleanup(func() { os.Args = args })
	os.Args = []string{"app", "live:build"}
	a, err := laravel.New(laravel.Options{
		Config:   laraveltest.Config(),
		Env:      config.NewEnv(nil),
		Packages: []laravel.Package{livelaravel.New(livelaravel.Config{Templates: fstest.MapFS{"x.html": {Data: []byte(`<script setup>import Unregistered from "./unregistered"</script><Unregistered />`)}, "unregistered.html": {Data: []byte(`<i></i>`)}}})},
	})
	if err != nil {
		t.Fatalf("live:build boots without components: %v", err)
	}
	defer a.Close()

	// A stand-in go records the build's arguments.
	real, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go command")
	}
	bin, out := t.TempDir(), filepath.Join(t.TempDir(), "args")
	script := "#!/bin/sh\nif [ \"$1\" = env ]; then exec " + real + " \"$@\"; fi\necho \"$@\" > " + out + "\n"
	if err := os.WriteFile(filepath.Join(bin, "go"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	var stdout bytes.Buffer
	if err := a.Call(context.Background(), console.New(nil, &stdout, &stdout), "live:build", "-o", "bin/app"); err != nil {
		t.Fatalf("live:build: %v\n%s", err, stdout.String())
	}
	got, _ := os.ReadFile(out)
	if !strings.HasPrefix(string(got), "build -overlay=") || !strings.HasSuffix(strings.TrimSpace(string(got)), "-o bin/app .") {
		t.Fatalf("go got %q", got)
	}
}
