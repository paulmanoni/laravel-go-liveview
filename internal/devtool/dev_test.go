package devtool

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A Go file under resources/ changes what unwatched reports, and nudge
// rewrites go.mod with the same content.
func TestUnwatchedNudge(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "resources", "views", "live")
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(root, "go.mod"), []byte("module app\n"), 0o644)
	before := unwatched(root)
	os.WriteFile(filepath.Join(dir, "card.html"), []byte("<div></div>"), 0o644)
	if unwatched(root) != before {
		t.Fatal("a template changed unwatched")
	}
	os.WriteFile(filepath.Join(dir, "card.go"), []byte("package live\n"), 0o644)
	if unwatched(root) == before {
		t.Fatal("a Go file under resources/ went unseen")
	}
	old, _ := os.Stat(filepath.Join(root, "go.mod"))
	time.Sleep(10 * time.Millisecond)
	nudge(root)
	now, _ := os.Stat(filepath.Join(root, "go.mod"))
	b, _ := os.ReadFile(filepath.Join(root, "go.mod"))
	if string(b) != "module app\n" || !now.ModTime().After(old.ModTime()) {
		t.Fatalf("go.mod %q, %v -> %v", b, old.ModTime(), now.ModTime())
	}
	if _, err := os.Stat(filepath.Join(root, "go.mod.live")); err == nil {
		t.Fatal("left go.mod.live")
	}
}
