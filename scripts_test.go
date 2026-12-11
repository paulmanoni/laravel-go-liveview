package live

import (
	"context"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

type Sparkline struct {
	Component
	Points []float64
	Label  string `json:"title"`
	URLKey string
}

var _ = Register[Sparkline]()

type Tally struct {
	LiveComponent
	N int
}

func (c *Tally) Inc(ctx context.Context) error { c.N++; return nil }

var _ = Register[Tally]()

type sparkPage struct{ Sales []float64 }

func (p *sparkPage) Template() string { return "spark" }

const sparklineHTML = `<canvas attrs width="120" class="spark"></canvas>
<script inline>window.a = 1</script>

<script setup>
  import { draw } from "./lib/draw.js";
  import "./lib/side.js";
  const chart = draw(el, props.points, props.title, props.urlKey);
  onUpdate(() => chart.redraw(props.points));
  onDestroy(() => chart.dispose());
</script>

<script>
  const shared = 1;
</script>
`

func scriptFS(spark string) fstest.MapFS {
	return fstest.MapFS{
		"spark.html":           {Data: []byte(`<main>{{range .Sales}}<x-sparkline :points="list ." />{{end}}<script src="/x.js"></script><script type="application/json">{"a":1}</script></main>`)},
		"sparkline.html":       {Data: []byte(spark)},
		"tally.html":           {Data: []byte(`<b>{{.N}}</b>`)},
		"lib/draw.js":          {Data: []byte(`import { util } from "./util.js"; export const draw = () => util;`)},
		"lib/util.js":          {Data: []byte(`export const util = {};`)},
		"lib/side.js":          {Data: []byte(`window.side = true;`)},
		"lib/not-imported.js":  {Data: []byte(`secret`)},
		"components/readme.md": {Data: []byte(``)},
	}
}

func TestComponentScripts(t *testing.T) {
	e, err := New(Config{Templates: scriptFS(sparklineHTML)})
	if err != nil {
		t.Fatal(err)
	}
	html, err := e.render(&sparkPage{Sales: []float64{1, 2}})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`<canvas data-lv-setup="sparkline" data-lv-props="{&#34;points&#34;:[1],&#34;title&#34;:&#34;&#34;,&#34;urlKey&#34;:&#34;&#34;}" width="120" class="spark">`,
		`<script>window.a = 1</script>`,
		`<script src="/x.js"></script>`,
		`<script type="application/json">`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("render lacks %s:\n%s", want, html)
		}
	}
	if strings.Contains(html, "onUpdate") || strings.Contains(html, "shared") {
		t.Errorf("component scripts left in the HTML:\n%s", html)
	}

	srv := httptest.NewServer(e.Runtime())
	defer srv.Close()
	get := func(p string) (int, string) {
		res, err := srv.Client().Get(srv.URL + p)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	_, index := get("/_live/components.js")
	if !strings.Contains(index, `"sparkline": () => import("/_live/c/sparkline.js?v=`) || strings.Contains(index, "tally") {
		t.Errorf("components.js:\n%s", index)
	}
	_, mod := get("/_live/c/sparkline.js")
	for _, want := range []string{
		"import { draw } from \"/_live/f/lib/draw.js\";\nimport \"/_live/f/lib/side.js\";\n",
		"const shared = 1;",
		"export default ({ el, props, onUpdate, onDestroy, onDisconnect, onReconnect, push }) => {",
		"onDestroy(() => chart.dispose());",
	} {
		if !strings.Contains(mod, want) {
			t.Errorf("module lacks %q:\n%s", want, mod)
		}
	}
	if strings.Count(mod, "import") != 2 {
		t.Errorf("imports not hoisted once:\n%s", mod)
	}
	for p, code := range map[string]int{"/_live/f/lib/draw.js": 200, "/_live/f/lib/util.js": 200, "/_live/f/lib/not-imported.js": 404, "/_live/c/nope.js": 404} {
		if got, _ := get(p); got != code {
			t.Errorf("%s: %d, want %d", p, got, code)
		}
	}
	if s := string(e.bundle().scriptTag("/_live")); !strings.Contains(s, `type="module" src="/_live/components.js?v=`) {
		t.Errorf("script tag %s", s)
	}
}

func TestComponentScriptErrors(t *testing.T) {
	cases := map[string]string{
		`<i></i><script setup>draw(el, {{.Points}})</script>`:            `sparkline.html:1: a component's script is shared by every instance, so it can't hold template actions; read .Points as props.points`,
		`<i></i><script>const p = {{json .Points}}</script>`:             `read server values from props in <script setup>`,
		"<i></i>\n<script setup>\n\nprops.point</script>":                `sparkline.html:4: props.point: Sparkline has no prop point (did you mean points?)`,
		`<i></i><script setup>onMounted(() => {})</script>`:              `onMounted: setup itself runs when the instance appears`,
		`<i></i><script setup>onUpdated(() => {})</script>`:              `onUpdated: did you mean onUpdate?`,
		`<i></i><script setup></script><script setup></script>`:          `a component has one <script setup>`,
		`<i></i><b></b><script setup>el</script>`:                        `<script setup> runs on the component's root element, and the template has several`,
		`<i></i><script setup lang="ts">el</script>`:                     `TypeScript needs the Vite plugin`,
		`<i></i><script setup>import x from "./lib/missing.js"</script>`: `import "./lib/missing.js": lib/missing.js is not in the templates`,
		`<i></i><script setup>import x from "./lib/x.css"</script>`:      `without the Vite plugin a script imports .js files`,
		`<i></i><script setup>// props.nope in a comment is fine
const onMounted = 1; onMounted(); props.points</script>`: ``,
	}
	for src, want := range cases {
		fsys := scriptFS(src)
		_, err := New(Config{Templates: fsys})
		switch {
		case want == "" && err != nil:
			t.Errorf("%q: %v", src, err)
		case want != "" && (err == nil || !strings.Contains(err.Error(), want)):
			t.Errorf("%q: got %v, want %s", src, err, want)
		}
	}
}

func TestComponentScriptPush(t *testing.T) {
	fsys := scriptFS(`<i></i>`)
	fsys["tally.html"] = &fstest.MapFile{Data: []byte("<b>{{.N}}</b>\n<script setup>\n  el.onclick = () => push(\"Incr\");\n</script>")}
	_, err := New(Config{Templates: fsys})
	if err == nil || !strings.Contains(err.Error(), `tally.html:3: *live.Tally has no method Incr (did you mean Inc?)`) {
		t.Fatalf("got %v", err)
	}
	fsys["tally.html"] = &fstest.MapFile{Data: []byte("<b>{{.N}}</b>\n<script setup>\n  el.onclick = () => push(\"Inc\");\n</script>")}
	if _, err := New(Config{Templates: fsys}); err != nil {
		t.Fatal(err)
	}
}

func TestLowerCamel(t *testing.T) {
	for in, want := range map[string]string{"Points": "points", "ID": "id", "URLPath": "urlPath", "x": "x", "HTMLView": "htmlView"} {
		if got := lowerCamel(in); got != want {
			t.Errorf("%s: %s, want %s", in, got, want)
		}
	}
}
