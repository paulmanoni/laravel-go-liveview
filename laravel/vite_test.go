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
	fn := withVite(nil)["vite"].(func(...string) (template.HTML, error))
	got, err := fn("resources/js/app.js")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), "http://localhost:5173/resources/js/app.js") {
		t.Fatal(got)
	}
	mine := func() string { return "mine" }
	if f := withVite(template.FuncMap{"vite": mine})["vite"]; reflect.ValueOf(f).Pointer() != reflect.ValueOf(mine).Pointer() {
		t.Fatal("the app's own vite func was replaced")
	}
}
