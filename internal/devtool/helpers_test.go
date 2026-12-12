package devtool

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHelperCompletionAndHover(t *testing.T) {
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "go.mod"), []byte("module app\n\nrequire github.com/paulmanoni/laravel-go-liveview/laravel v0.11.0\n"), 0o644)
	s := &lsp{root: root}

	text := `<a {{if request.Ro}}aria-current="page"{{end}}>`
	off := strings.Index(text, "Ro") + 2
	items, ok := s.helperMemberCompletion(text, off)
	if !ok || len(items) == 0 {
		t.Fatalf("no members after request.: %v %v", items, ok)
	}
	found := false
	for _, it := range items {
		if it["label"] == "RouteIs" {
			found = true
		}
	}
	if !found {
		t.Fatal("RouteIs isn't offered")
	}
	if _, ok := s.helperMemberCompletion(`{{.Order.Ro}}`, 10); ok {
		t.Fatal("a field chain isn't a helper")
	}

	text = `{{if request.RouteIs "orders.*"}}{{route "orders.index" false}}{{end}}`
	v, _, _, ok := s.helperHover(text, strings.Index(text, "RouteIs")+2)
	if !ok || !strings.Contains(v, "RouteIs(patterns ...string) bool") {
		t.Fatalf("hover on RouteIs: %q", v)
	}
	v, _, _, ok = s.helperHover(text, strings.Index(text, "request")+2)
	if !ok || !strings.Contains(v, "*web.Request") || !strings.Contains(v, "RouteIs") {
		t.Fatalf("hover on request: %q", v)
	}
	v, _, _, ok = s.helperHover(text, strings.Index(text, "route ")+1)
	if !ok || !strings.Contains(v, "relative") {
		t.Fatalf("hover on route: %q", v)
	}
	if _, _, _, ok := s.helperHover(`<p>request</p>`, 5); ok {
		t.Fatal("hover outside an action")
	}
}
