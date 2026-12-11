package devtool

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const sparkGo = `package live

import (
	"context"

	live "github.com/paulmanoni/laravel-go-liveview"
)

// Sparkline draws points.
type Sparkline struct {
	live.Component
	Points []float64 // the values, oldest first
	Label  string    ` + "`json:\"title\"`" + `
	When   *int
	Meta   map[string]bool
	Rows   []Row
}

type Row struct{ N int }

type Picker struct {
	live.LiveComponent
	Picked string
}

func (p *Picker) Pick(ctx context.Context, id int) error { return nil }
`

func setupModule(t *testing.T) (string, string) {
	root := t.TempDir()
	dir := filepath.Join(root, "resources", "views")
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(root, "go.mod"), []byte("module app\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "sparkline.go"), []byte(sparkGo), 0o644)
	os.WriteFile(filepath.Join(dir, "sparkline.html"), []byte("<!-- a chart -->\n<canvas width=\"120\"></canvas>\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "picker.html"), []byte("<div attrs><b>{{.Picked}}</b></div>\n"), 0o644)
	return root, dir
}

func TestSetupInTheEditor(t *testing.T) {
	root, dir := setupModule(t)
	c := start(t, root)
	uri := pathURI(filepath.Join(dir, "sparkline.html"))
	text := "<canvas></canvas>\n<script setup>\n  draw(el, props.points, props.titel);\n  props.\n  on\n</script>\n"
	var notes []map[string]any
	c.notify("textDocument/didOpen", map[string]any{"textDocument": map[string]any{"uri": uri, "languageId": "html", "version": 1, "text": text}})

	res := c.call("textDocument/completion", map[string]any{"textDocument": map[string]any{"uri": uri}, "position": position{3, 8}}, &notes)
	for _, want := range []string{`{"detail":"number[]","documentation":"Sparkline.Points []float64`, `"label":"title"`, `{"detail":"number | null","documentation":"Sparkline.When *int","kind":10,"label":"when"}`, `"detail":"Record\u003cstring, boolean\u003e"`} {
		if !strings.Contains(string(res), want) {
			t.Errorf("props completion lacks %s: %s", want, res)
		}
	}
	if d := fmt.Sprint(notes); !strings.Contains(d, "props.titel: Sparkline has no prop titel (did you mean title?)") {
		t.Errorf("diagnostics: %s", d)
	}
	res = c.call("textDocument/completion", map[string]any{"textDocument": map[string]any{"uri": uri}, "position": position{4, 4}}, nil)
	if !strings.Contains(string(res), `"label":"onUpdate"`) || !strings.Contains(string(res), `"label":"push"`) {
		t.Errorf("scope completion: %s", res)
	}
	res = c.call("textDocument/hover", map[string]any{"textDocument": map[string]any{"uri": uri}, "position": position{2, 19}}, nil)
	if !strings.Contains(string(res), "(prop) points: number[]") || !strings.Contains(string(res), "Sparkline.Points []float64") {
		t.Errorf("hover: %s", res)
	}
	// Hover on a name in scope shows how to use it.
	res = c.call("textDocument/hover", map[string]any{"textDocument": map[string]any{"uri": uri}, "position": position{2, 8}}, nil)
	if !strings.Contains(string(res), "The component's root element") || !strings.Contains(string(res), "el.addEventListener") {
		t.Errorf("hover on el: %s", res)
	}
	res = c.call("textDocument/completion", map[string]any{"textDocument": map[string]any{"uri": uri}, "position": position{4, 4}}, nil)
	if !strings.Contains(string(res), `"label":"onMount"`) || !strings.Contains(string(res), `return () =\u003e clearInterval(id)`) {
		t.Errorf("onMount completion with an example: %s", res)
	}

	puri := pathURI(filepath.Join(dir, "picker.html"))
	ptext := "<div attrs></div>\n<script setup>\n  push(\"\n</script>\n"
	c.notify("textDocument/didOpen", map[string]any{"textDocument": map[string]any{"uri": puri, "languageId": "html", "version": 1, "text": ptext}})
	res = c.call("textDocument/completion", map[string]any{"textDocument": map[string]any{"uri": puri}, "position": position{2, 8}}, nil)
	if !strings.Contains(string(res), `"label":"Pick"`) {
		t.Errorf("push completion: %s", res)
	}

	c.call("shutdown", nil, nil)
	c.notify("exit", nil)
}

func TestWriteTypes(t *testing.T) {
	root, _ := setupModule(t)
	n, err := writeTypes(root)
	if err != nil || n != 2 {
		t.Fatalf("%d, %v", n, err)
	}
	b, _ := os.ReadFile(filepath.Join(root, ".live", "types", "sparkline.d.ts"))
	got := string(b)
	for _, want := range []string{
		"/** Sparkline.Points []float64: the values, oldest first */\n  points: number[];",
		"  title: string;",
		"  when: number | null;",
		"  rows: (any /* Row */)[];",
		`export type Root = HTMLElementTagNameMap["canvas"];`,
		"export type Events = string;",
		"export type Setup = (ctx: SetupContext<Props, Root, Events>) => void;",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("sparkline.d.ts lacks %q:\n%s", want, got)
		}
	}
	b, _ = os.ReadFile(filepath.Join(root, ".live", "types", "picker.d.ts"))
	if !strings.Contains(string(b), `export type Events = "Pick";`) || !strings.Contains(string(b), `HTMLElementTagNameMap["div"]`) {
		t.Errorf("picker.d.ts:\n%s", b)
	}
	if _, err := os.Stat(filepath.Join(root, ".live", "types", "env.d.ts")); err != nil {
		t.Error(err)
	}
}

func TestImportPathCompletion(t *testing.T) {
	root, dir := setupModule(t)
	os.MkdirAll(filepath.Join(dir, "components", "data"), 0o755)
	os.WriteFile(filepath.Join(dir, "components", "data", "table.html"), []byte("<table></table>\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "chart.vue"), []byte("<template></template>\n"), 0o644)
	c := start(t, root)
	uri := pathURI(filepath.Join(dir, "sparkline.html"))
	text := "<canvas></canvas>\n<script setup>\n  import A from \"\n  import B from \"./\n  import C from '@/components/\n  import D from \"@/components/data/t\n</script>\n"
	c.notify("textDocument/didOpen", map[string]any{"textDocument": map[string]any{"uri": uri, "languageId": "html", "version": 1, "text": text}})
	at := func(line, ch int) string {
		return string(c.call("textDocument/completion", map[string]any{"textDocument": map[string]any{"uri": uri}, "position": position{line, ch}}, nil))
	}
	if got := at(2, 17); !strings.Contains(got, `"label":"./"`) || !strings.Contains(got, `"label":"@/"`) || strings.Contains(got, "onMount") {
		t.Errorf("prefixes: %s", got)
	}
	got := at(3, 19)
	for _, want := range []string{`"label":"components/"`, `"label":"picker"`, `"label":"chart.vue"`} {
		if !strings.Contains(got, want) {
			t.Errorf("./ lacks %s: %s", want, got)
		}
	}
	if strings.Contains(got, `"label":"sparkline"`) || strings.Contains(got, `sparkline.go`) {
		t.Errorf("./ offers itself or a .go file: %s", got)
	}
	if got := at(4, 30); !strings.Contains(got, `"label":"data/"`) {
		t.Errorf("@/components/: %s", got)
	}
	if got := at(5, 36); !strings.Contains(got, `"label":"table"`) || !strings.Contains(got, `"character":35`) {
		t.Errorf("@/components/data/t: %s", got)
	}

	// Clicking an import's name or path opens the file it names.
	vuri := pathURI(filepath.Join(dir, "page.html"))
	vtext := "<Table></Table>\n<script setup>\n  import Table from \"@/components/data/table\"\n  import Chart from \"./chart.vue\"\n</script>\n"
	c.notify("textDocument/didOpen", map[string]any{"textDocument": map[string]any{"uri": vuri, "languageId": "html", "version": 1, "text": vtext}})
	def := func(line, ch int) string {
		return string(c.call("textDocument/definition", map[string]any{"textDocument": map[string]any{"uri": vuri}, "position": position{line, ch}}, nil))
	}
	if got := def(2, 10); !strings.Contains(got, "components/data/table.html") {
		t.Errorf("definition of an import's name: %s", got)
	}
	if got := def(3, 25); !strings.Contains(got, "chart.vue") {
		t.Errorf("definition of an import's path: %s", got)
	}
	c.call("shutdown", nil, nil)
	c.notify("exit", nil)
}
