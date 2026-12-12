package livelaravel

import (
	"html/template"
	"os"
	"reflect"
	"strings"
	"testing"
)

// Live templates get the framework's vite func, which loads the app's
// entry (and the islands the Vite plugin adds to it).
func TestViteFunc(t *testing.T) {
	t.Chdir(t.TempDir())
	os.MkdirAll("public", 0o755)
	os.WriteFile("public/hot", []byte("http://localhost:5173"), 0o644)
	fn := withVite(nil, nil)["vite"].(func(...string) (template.HTML, error))
	got, err := fn("resources/js/app.js")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), "http://localhost:5173/resources/js/app.js") {
		t.Fatal(got)
	}
	// Without a build or a dev server, pages still render, as in tests.
	os.Remove("public/hot")
	if got, err := withVite(nil, nil)["vite"].(func(...string) (template.HTML, error))("resources/js/app.js"); err != nil || got != "<!-- Vite manifest not found -->" {
		t.Fatalf("no build: %q %v", got, err)
	}
	mine := func() string { return "mine" }
	if f := withVite(template.FuncMap{"vite": mine}, nil)["vite"]; reflect.ValueOf(f).Pointer() != reflect.ValueOf(mine).Pointer() {
		t.Fatal("the app's own vite func was replaced")
	}
}
