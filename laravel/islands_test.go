package livelaravel

import (
	"os"
	"reflect"
	"testing"
)

func TestIslandAssets(t *testing.T) {
	t.Chdir(t.TempDir())
	os.MkdirAll("public/build/.vite", 0o755)
	os.WriteFile("public/build/.vite/manifest.json", []byte(`{
  "resources/js/app.js": {"file": "assets/app-1.js", "isEntry": true, "dynamicImports": ["resources/js/islands/Crud.vue"]},
  "resources/js/islands/Crud.vue": {"file": "assets/Crud-2.js", "isDynamicEntry": true, "imports": ["_vue-3.js"], "css": ["assets/Crud-4.css"]},
  "resources/js/islands/date_picker.tsx": {"file": "assets/date_picker-5.js", "isDynamicEntry": true, "imports": ["_vue-3.js"]},
  "_vue-3.js": {"file": "assets/vue-3.js"}
}`), 0o644)
	a := &islandAssets{public: func() string { return "public" }}
	if got, want := a.files("Crud"), []string{"/build/assets/Crud-2.js", "/build/assets/Crud-4.css", "/build/assets/vue-3.js"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if got := a.files("DatePicker"); len(got) != 2 {
		t.Fatalf("DatePicker: %v", got)
	}
	if got := a.files("Nope"); got != nil {
		t.Fatalf("an unknown island: %v", got)
	}
	// The dev server serves the sources: the plugin's map names them.
	os.WriteFile("public/hot", []byte("http://localhost:5173\n"), 0o644)
	if got := a.files("Crud"); got != nil {
		t.Fatalf("with the dev server, before the plugin's map: %v", got)
	}
	os.WriteFile("public/live-islands.json", []byte(`{"Crud": "/resources/js/islands/Crud.vue"}`), 0o644)
	if got, want := a.files("Crud"), []string{"http://localhost:5173/resources/js/islands/Crud.vue"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("with the dev server: got %v, want %v", got, want)
	}
}

func TestIslandName(t *testing.T) {
	for in, want := range map[string]string{"a/Crud.vue": "Crud", "date_picker.tsx": "DatePicker", "DatePicker.vue": "DatePicker", "star-rating.jsx": "StarRating", "HTMLView.vue": "HtmlView"} {
		if got := islandName(in); got != want {
			t.Errorf("%s: got %s, want %s", in, got, want)
		}
	}
}
