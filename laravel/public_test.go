package livelaravel

import (
	"html/template"
	"os"
	"strings"
	"testing"
	"testing/fstest"
)

// A binary deployed without public/ reads the manifest from the embedded
// public directory; public/ on disk, when there, wins.
func TestPublicEmbedded(t *testing.T) {
	t.Chdir(t.TempDir())
	embedded := fstest.MapFS{"build/.vite/manifest.json": {Data: []byte(`{
  "resources/js/app.js": {"file": "assets/app-1.js", "isEntry": true},
  "resources/js/islands/Crud.vue": {"file": "assets/Crud-2.js", "isDynamicEntry": true}
}`)}}
	pub := &publicDir{fsys: embedded}
	fn := withVite(nil, pub)["vite"].(func(...string) (template.HTML, error))
	got, err := fn("resources/js/app.js")
	if err != nil || !strings.Contains(string(got), `/build/assets/app-1.js`) {
		t.Fatalf("from the embedded manifest: %q %v", got, err)
	}
	a := &islandAssets{public: pub.dir}
	if got := a.files("Crud"); len(got) != 1 || got[0] != "/build/assets/Crud-2.js" {
		t.Fatalf("island assets from the embedded manifest: %v", got)
	}
	os.MkdirAll("public", 0o755)
	os.WriteFile("public/hot", []byte("http://localhost:5173"), 0o644)
	if got, _ := fn("resources/js/app.js"); !strings.Contains(string(got), "http://localhost:5173/resources/js/app.js") {
		t.Fatalf("the dev server on disk wins: %q", got)
	}
}
