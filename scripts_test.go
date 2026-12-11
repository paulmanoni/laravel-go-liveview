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
		"spark.html":           {Data: []byte(`<script setup>import Sparkline from "./sparkline"</script><main>{{range .Sales}}<Sparkline :points="list ." />{{end}}<script src="/x.js"></script><script type="application/json">{"a":1}</script></main>`)},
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
		"export default ({ el, props, onMount, onUpdate, onDestroy, onDisconnect, onReconnect, push }) => {",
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
		`<i></i><script setup>onMounted(() => {})</script>`:              `onMounted: did you mean onMount?`,
		`<i></i><script setup>onUpdated(() => {})</script>`:              `onUpdated: did you mean onUpdate?`,
		`<i></i><script setup></script><script setup></script>`:          `a component has one <script setup>`,
		`<i></i><b></b><script setup>el</script>`:                        `a component's <script setup> loads with its root element, and the template has several`,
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

type ProductCard struct {
	Component
	Rating int
}

var _ = Register[ProductCard]()

type cardPage struct{}

func (p *cardPage) Template() string { return "cards" }

func TestImportedIslands(t *testing.T) {
	fsys := fstest.MapFS{
		"cards.html":              {Data: []byte(`<script setup>import ProductCard from "./components/product_card"</script><main><ProductCard :rating="4" /></main>`)},
		"islands/star-rating.vue": {Data: []byte(`<script setup>defineProps(["value"]); defineEmits(["rate"])</script>`)},
		"product_card.html": {Data: []byte(`<div><StarRating :value=".Rating" load="visible"><b>{{.Rating}}</b></StarRating></div>
<script setup lang="ts">
  import StarRating from "../islands/star-rating.vue";
</script>`)},
	}
	fsys["components/product_card.html"] = fsys["product_card.html"]
	delete(fsys, "product_card.html")
	e, err := New(Config{Templates: fsys, Vite: true})
	if err != nil {
		t.Fatal(err)
	}
	html, err := e.render(&cardPage{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(html, `<div><div lv-ignore data-lv-island="StarRating" data-lv-load="visible" data-lv-props="{&#34;value&#34;:4}"`) {
		t.Errorf("render:\n%s", html)
	}
	if strings.Contains(html, "data-lv-setup") {
		t.Errorf("a setup with only island imports marked the root:\n%s", html)
	}
	if e.bundle().index != "" {
		t.Errorf("with Vite the engine serves no scripts")
	}
	// A page imports an island too.
	fsys["rated.html"] = &fstest.MapFile{Data: []byte(`<script setup>import StarRating from "./islands/star-rating.vue"</script><StarRating :value="5" />`)}
	pe, err := New(Config{Templates: fsys, Vite: true})
	if err != nil {
		t.Fatal(err)
	}
	if html, err := pe.render(&ratedPage{}); err != nil || !strings.Contains(html, `data-lv-island="StarRating"`) {
		t.Errorf("a page's island: %v\n%s", err, html)
	}
	delete(fsys, "rated.html")

	bad := map[string]string{
		`<div><StarRating :valu=".Rating" /></div><script setup>import StarRating from "../islands/star-rating.vue"</script>`: `has no prop valu`,
		`<div><StarRating :value=".Rating" /></div>`: `components/product_card.html:1: <StarRating> is not imported; add import StarRating from "../islands/star-rating.vue" to <script setup>`,
		`<div><Widget /></div>`:                      `<Widget> is not imported; components and islands are imported in <script setup>`,
		`<DIV><SPAN></SPAN></DIV>`:                   ``,
	}
	for src, want := range bad {
		fsys["components/product_card.html"] = &fstest.MapFile{Data: []byte(src)}
		_, err := New(Config{Templates: fsys, Vite: true})
		switch {
		case want == "" && err != nil:
			t.Errorf("%q: %v", src, err)
		case want != "" && (err == nil || !strings.Contains(err.Error(), want)):
			t.Errorf("%q: got %v, want %s", src, err, want)
		}
	}
	fsys["components/product_card.html"] = &fstest.MapFile{Data: []byte(`<div><StarRating /></div><script setup>import StarRating from "../islands/star-rating.vue"</script>`)}
	if _, err := New(Config{Templates: fsys}); err == nil || !strings.Contains(err.Error(), "importing an island needs the Vite plugin") {
		t.Errorf("without Vite: %v", err)
	}
}

func TestPlainScriptMarksRoot(t *testing.T) {
	fsys := scriptFS("<i></i><script>window.x = 1</script>")
	e, err := New(Config{Templates: fsys})
	if err != nil {
		t.Fatal(err)
	}
	html, _ := e.render(&sparkPage{Sales: []float64{1}})
	if !strings.Contains(html, `<i data-lv-setup="sparkline"></i>`) {
		t.Errorf("render:\n%s", html)
	}
	if !strings.Contains(e.bundle().modules["sparkline"], "window.x = 1\nexport default null;") {
		t.Errorf("module:\n%s", e.bundle().modules["sparkline"])
	}
}

func TestRelPath(t *testing.T) {
	for _, c := range [][3]string{{"components", "islands/a.vue", "../islands/a.vue"}, {".", "a.vue", "./a.vue"}, {"a/b", "a/c.vue", "../c.vue"}, {"a", "a/x/c.vue", "./x/c.vue"}} {
		if got := relPath(c[0], c[1]); got != c[2] {
			t.Errorf("%v: %s", c, got)
		}
	}
}

func TestSetupSrc(t *testing.T) {
	fsys := scriptFS("<canvas></canvas>\n<script setup src=\"./sparkline.js\"></script>\n<script>const shared = 1</script>")
	fsys["sparkline.js"] = &fstest.MapFile{Data: []byte("/** @type {import('./.live/types/sparkline').Setup} */\nexport default ({ el, props }) => { el.title = props.title; };\n")}
	e, err := New(Config{Templates: fsys})
	if err != nil {
		t.Fatal(err)
	}
	mod := e.bundle().modules["sparkline"]
	if !strings.Contains(mod, "const shared = 1\nexport { default } from \"/_live/f/sparkline.js\";") || e.bundle().files["sparkline.js"] == "" {
		t.Errorf("module:\n%s", mod)
	}
	html, _ := e.render(&sparkPage{Sales: []float64{1}})
	if !strings.Contains(html, `<canvas data-lv-setup="sparkline" data-lv-props=`) {
		t.Errorf("render:\n%s", html)
	}

	fsys["sparkline.js"] = &fstest.MapFile{Data: []byte("export default ({ el, props }) => {\n  props.titel;\n};\n")}
	if _, err := New(Config{Templates: fsys}); err == nil || !strings.Contains(err.Error(), "sparkline.js:2: props.titel: Sparkline has no prop titel (did you mean title?)") {
		t.Errorf("checks the file: %v", err)
	}
	for src, want := range map[string]string{
		`<i></i><script setup src="./sparkline.ts"></script>`:  `a .js file, or with the Vite plugin`,
		`<i></i><script setup src="sparkline.js"></script>`:    `name a file beside the template`,
		`<i></i><script setup src="./missing.js"></script>`:    `missing.js is not in the templates`,
		`<i></i><script setup src="./sparkline.js">x</script>`: `has code inside`,
	} {
		fsys := scriptFS(src)
		fsys["sparkline.js"] = &fstest.MapFile{Data: []byte("export default () => {}")}
		if _, err := New(Config{Templates: fsys}); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %s", src, err, want)
		}
	}
}

type ratedPage struct{}

func (ratedPage) Template() string { return "rated" }
