package devtool

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestViteRunning(t *testing.T) {
	root := t.TempDir()
	if viteRunning(root) {
		t.Fatal("no public/hot")
	}
	os.MkdirAll(filepath.Join(root, "public"), 0o755)
	os.WriteFile(filepath.Join(root, "public", "hot"), []byte("http://127.0.0.1:1\n"), 0o644)
	if viteRunning(root) {
		t.Fatal("a stale public/hot, no server")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer srv.Close()
	os.WriteFile(filepath.Join(root, "public", "hot"), []byte(srv.URL+"\n"), 0o644)
	if !viteRunning(root) {
		t.Fatal("the dev server answers")
	}
}

func TestHasDevScript(t *testing.T) {
	root := t.TempDir()
	if hasDevScript(root) {
		t.Fatal("no package.json")
	}
	os.WriteFile(filepath.Join(root, "package.json"), []byte(`{"scripts": {"build": "vite build"}}`), 0o644)
	if hasDevScript(root) {
		t.Fatal("no dev script")
	}
	os.WriteFile(filepath.Join(root, "package.json"), []byte(`{"scripts": {"dev": "vite"}}`), 0o644)
	if !hasDevScript(root) {
		t.Fatal("a dev script")
	}
}

func TestBuildAssets(t *testing.T) {
	root := t.TempDir()
	if err := buildAssets(root); err != nil {
		t.Fatal("no package.json: nothing to build", err)
	}
	os.WriteFile(filepath.Join(root, "package.json"), []byte(`{"scripts": {"build": "node -e \"require('fs').writeFileSync('built', '1')\""}}`), 0o644)
	if err := buildAssets(root); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "built")); err != nil {
		t.Fatal("npm run build didn't run")
	}
}
