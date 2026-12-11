package live

import (
	"context"
	"fmt"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"
)

type Branch struct {
	Component
	Levels []int
}

var _ = Register[Branch]()

type nestingPage struct{ Levels []int }

func (nestingPage) Template() string { return "nesting" }

// A component imports the components it uses, and may use itself.
func TestComponentImports(t *testing.T) {
	files := map[string]string{
		"shop.html": `<script setup>import Card from "./components/card"</script><Card title="a">x</Card>`,
		// A component importing another, on one line with a semicolon.
		"components/card.html": `<section>{{.Title}}{{.Children}}<Badge n="7" /></section>
<script setup>import Badge from "./form/badge"; </script>`,
		"components/button.html":     shopComponents["components/button.html"],
		"components/form/badge.html": shopComponents["components/form/badge.html"],
	}
	got := renderPage(t, files, &shop{})
	if want := `<section>ax<b>7</b></section>`; !strings.Contains(got, want) {
		t.Errorf("got %s, want %s", got, want)
	}
	if strings.Contains(got, "data-lv-setup") {
		t.Errorf("an imports-only setup marked the root: %s", got)
	}

	got = renderPage(t, map[string]string{
		"nesting.html": `<script setup>import Branch from "./branch"</script><Branch :levels=".Levels" />`,
		"branch.html":  `<i>{{len .Levels}}{{if .Levels}}<Branch :levels="slice .Levels 1" />{{end}}</i>`,
	}, &nestingPage{Levels: []int{1, 2}})
	if want := `<i>2<i>1<i>0</i></i></i>`; !strings.Contains(got, want) {
		t.Errorf("recursion: got %s, want %s", got, want)
	}
}

func TestComponentImportErrors(t *testing.T) {
	cases := map[string]string{
		`<x-card title="a">x</x-card>`: `shop.html:1: <x-card>: components are imported; write <Card> and add import Card from "./components/card" to <script setup>`,
		`<x-nope />`:                   `<x-nope>: components are imported; write <Name>`,
		`<Card title="a">x</Card>`:     `shop.html:1: <Card> is not imported; add import Card from "./components/card" to <script setup>`,
		`<script setup>import Card from "./components/card"</script><p></p>`:                                                  `shop.html:1: import Card from "./components/card" is unused; write <Card>, or remove the import`,
		`<script setup>import Box from "./components/card"</script><Box title="a" />`:                                         `import Box from "./components/card": that is the Card component; import it as Card`,
		`<script setup>import Card from "./components/crad"</script><Card title="a" />`:                                       `no component components/crad.html (did you mean ./components/card?)`,
		"<script setup>\nimport Card from \"./components/card\"\nconsole.log(1)\n</script><Card title=\"a\" />":               `shop.html:1: a page's or layout's <script setup> holds only imports`,
		`<script setup>import Card from "./components/card"; import Card from "./components/card"</script><Card title="a" />`: `Card is imported twice`,
		`<script setup>import Star from "./star.vue"</script><Star />`:                                                        `importing an island needs the Vite plugin (Config.Vite)`,
		// Messages spell tags the way the file does.
		"<script setup>import Card from \"./components/card\"</script>\n<Card>x</Card>": `shop.html:2: <Card>: title is required`,
	}
	for src, want := range cases {
		files := map[string]string{"shop.html": src}
		for k, v := range shopComponents {
			files[k] = v
		}
		if _, err := engineWith(t, files); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s:\n  got  %v\n  want %s", src, err, want)
		}
	}
	// A plain script on a page stays in the page, actions and all.
	files := map[string]string{"shop.html": `<p></p><script>let t = {{.Title}}</script>`}
	if _, err := engineWith(t, files); err != nil {
		t.Error(err)
	}
}

// With the templates at resources/views, pages sit in any folder, @/
// imports from the root, and another package's views load as long as
// live doesn't render them.
func TestViewsRoot(t *testing.T) {
	files := map[string]string{
		"live/shop.html":             `<script setup>import Card from "@/components/card"</script><Card title="a"><Badge n="1" /></Card><script setup>import Badge from "../components/form/badge"</script>`,
		"app.html":                   `<html>{{viteReactRefresh}}{{.Body}}</html>`,
		"components/button.html":     shopComponents["components/button.html"],
		"components/card.html":       shopComponents["components/card.html"],
		"components/form/badge.html": shopComponents["components/form/badge.html"],
		"components/old_thing.html":  `<p>no struct, never imported</p>`,
	}
	_, err := engineWith(t, files)
	if err == nil || !strings.Contains(err.Error(), "a component has one <script setup>") {
		t.Fatalf("two setups: %v", err)
	}
	files["live/shop.html"] = `<script setup>import Card from "@/components/card"; import Badge from "../components/form/badge"</script><Card title="a"><Badge n="1" /></Card>`
	got := renderPage(t, files, &shop{})
	if want := `<section class="card"><h2>a</h2><b>1</b></section>`; !strings.Contains(got, want) {
		t.Errorf("got %s, want %s", got, want)
	}
	fsys := fstest.MapFS{}
	for k, v := range files {
		fsys[k] = &fstest.MapFile{Data: []byte(v)}
	}
	e, err := New(Config{Templates: fsys})
	if err != nil {
		t.Fatal(err)
	}
	const why = `app.html: template: app.html:1: function "viteReactRefresh" not defined`
	if _, err := e.render(&appPage{}); err == nil || !strings.Contains(err.Error(), why) {
		t.Errorf("rendering another package's view: %v", err)
	}
	func() {
		defer func() {
			if r := recover(); r == nil || !strings.Contains(fmt.Sprint(r), why) {
				t.Errorf("Page of another package's view: %v", r)
			}
		}()
		e.Page(func() any { return &appPage{} })
	}()
	files["live/shop.html"] = `<script setup>import Card from "@/components/crad"</script><Card title="a" />`
	if _, err := engineWith(t, files); err == nil || !strings.Contains(err.Error(), `no component components/crad.html`) {
		t.Errorf("@/ typo: %v", err)
	}
	files["live/shop.html"], files["shop.html"] = `<p></p>`, `<p></p>`
	if _, err := engineWith(t, files); err == nil || !strings.Contains(err.Error(), `are both the page shop`) {
		t.Errorf("two shops: %v", err)
	}
}

type appPage struct{}

func (appPage) Template() string { return "app" }

// Beside Go files, only the .html of a struct (or one defining
// templates) is a page.
func TestPagesBesideStructs(t *testing.T) {
	fsys := fstest.MapFS{
		"live/order_edit.go":   {Data: []byte("package live\n\ntype OrderEdit struct {\n\tID int\n}\n")},
		"live/order_edit.html": {Data: []byte(`<p>{{.ID}}</p>`)},
		"live/partials.html":   {Data: []byte(`{{define "row"}}<tr></tr>{{end}}`)},
		"live/notes.html":      {Data: []byte(`{{someoneElsesFunc}} <x-card>`)},
	}
	e, err := New(Config{Templates: fsys})
	if err != nil {
		t.Fatal(err)
	}
	if len(e.broken) != 0 {
		t.Errorf("notes.html is no page: %v", e.broken)
	}
	if _, ok := e.handlers["order_edit.html"]; !ok {
		t.Errorf("order_edit.html is OrderEdit's page")
	}
}

type AppLayout struct {
	Layout
	Title    string `default:"App"`
	Children Node
}

var _ = Register[AppLayout]()

// A layout is a component embedding live.Layout: the page is its Children, and the page's
// scripts end its <head>.
func TestLayoutComponent(t *testing.T) {
	fsys := fstest.MapFS{
		"shop.html": {Data: []byte(`<p>{{.Title}}</p>`)},
		"app_layout.html": {Data: []byte(`<!doctype html>
<html><head><title>{{.Title}}</title><script type="module">x()</script></head>
<body><Nav />{{.Children}}</body></html>
<script setup>import Nav from "./components/form/badge"</script>`)},
		"components/form/badge.html": {Data: []byte(`<nav>{{.N}}</nav>`)},
	}
	_, err := New(Config{Templates: fsys, Layout: "AppLayout"})
	if err == nil || !strings.Contains(err.Error(), "import Nav from \"./components/form/badge\": that is the Badge component; import it as Badge") {
		t.Fatalf("misnamed import: %v", err)
	}
	fsys["app_layout.html"].Data = []byte(strings.ReplaceAll(string(fsys["app_layout.html"].Data), "Nav", "Badge"))
	e, err := New(Config{Templates: fsys}) // the one layout with a template
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	w := httptest.NewRecorder()
	if err := e.writeDocument(context.Background(), w, e.layout, &appPage{}, `<p>Pens</p>`); err != nil {
		t.Fatal(err)
	}
	b.WriteString(w.Body.String())
	got := b.String()
	for _, want := range []string{`<title>Pens</title><script defer src="/_live/live.js"></script><script type="module">x()</script>`, `<body><nav>0</nav><p>Pens</p></body>`, `<script type="module">x()</script>`} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %s in\n%s", want, got)
		}
	}
	for layout, want := range map[string]string{
		"AppLayot": `Config.Layout "AppLayot": no component AppLayot (did you mean AppLayout?)`,
		"Badge":    `Badge is a component, not a layout; embed live.Layout instead`,
	} {
		if _, err := New(Config{Templates: fsys, Layout: layout}); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v, want %s", layout, err, want)
		}
	}
}

func (appPage) Title() string { return "Pens" }

type bareLayout struct{ Layout }

type SideLayout struct {
	Layout
	Children Node
}

var _ = Register[SideLayout]()

func TestLayoutMarker(t *testing.T) {
	if _, err := describe(reflect.TypeFor[bareLayout]()); err == nil || !strings.Contains(err.Error(), "embeds live.Layout, so it has a Children live.Node field") {
		t.Errorf("no Children: %v", err)
	}
	fsys := fstest.MapFS{
		"shop.html":        {Data: []byte(`<p></p>`)},
		"app_layout.html":  {Data: []byte(`<html><body>{{.Children}}</body></html>`)},
		"side_layout.html": {Data: []byte(`<html><body><aside></aside>{{.Children}}</body></html>`)},
	}
	// With two layouts, each page names its own.
	e, err := New(Config{Templates: fsys})
	if err != nil {
		t.Fatal(err)
	}
	panics := func(page any) (msg string) {
		defer func() { msg = fmt.Sprint(recover()) }()
		e.Page(func() any { return page })
		return ""
	}
	if msg := panics(&shop{}); !strings.Contains(msg, "page *live.shop: AppLayout, SideLayout all embed live.Layout: name the one pages use in Config.Layout, or give the page a Layout() string method") {
		t.Errorf("a page naming none: %s", msg)
	}
	if msg := panics(&sidePage{"SideLayot"}); !strings.Contains(msg, `sidePage.Layout() "SideLayot": no component SideLayot (did you mean SideLayout?)`) {
		t.Errorf("a misspelt layout: %s", msg)
	}
	w := httptest.NewRecorder()
	e.Page(func() any { return &sidePage{"SideLayout"} }).ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
	if !strings.Contains(w.Body.String(), "<aside></aside><div data-lv-root") {
		t.Errorf("a page in its layout: %s", w.Body.String())
	}
	e, err = New(Config{Templates: fsys, Layout: "SideLayout"})
	if err != nil || e.layout.typ.Name() != "SideLayout" {
		t.Errorf("picked: %v", err)
	}
}

type sidePage struct{ layout string }

func (p *sidePage) Template() string { return "shop" }
func (p *sidePage) Layout() string   { return p.layout }

// Shell is a layout of a kit: a whole document.
type Shell struct {
	Layout
	Title    string `default:"Kit"`
	Children Node
}

// SiteLayout embeds it: its own template renders, then Shell's around it,
// as if written <Shell><Card>…</Card></Shell>.
type SiteLayout struct {
	Shell
	Title    string `default:"My app"`
	Children Node
}

var (
	_ = Register[Shell]()
	_ = Register[SiteLayout]()
)

func TestEmbeddedComponent(t *testing.T) {
	fsys := fstest.MapFS{
		"shop.html":            {Data: []byte(`<p>page</p>`)},
		"shell.html":           {Data: []byte(`<!doctype html><html><head><title>{{.Title}}</title></head><body>{{.Children}}</body></html>`)},
		"site_layout.html":     {Data: []byte(`<Card :title=".Title">{{.Children}}</Card><script setup>import Card from "./components/card"</script>`)},
		"components/card.html": {Data: []byte(shopComponents["components/card.html"])},
		// The kit's layout also works as a tag.
		"tagged.html": {Data: []byte(`<script setup>import Shell from "./shell"</script><Shell title="T"><i>x</i></Shell>`)},
	}
	e, err := New(Config{Templates: fsys, Layout: "SiteLayout"})
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	if err := e.writeDocument(context.Background(), w, e.layout, &shop{}, `<p>page</p>`); err != nil {
		t.Fatal(err)
	}
	if want := `<title>My app</title><script defer src="/_live/live.js"></script></head><body><section class="card"><h2>My app</h2><p>page</p></section></body>`; !strings.Contains(w.Body.String(), want) {
		t.Errorf("got\n%s\nwant\n%s", w.Body.String(), want)
	}
	w = httptest.NewRecorder()
	if err := e.writeDocument(context.Background(), w, e.layout, &appPage{}, `<p>page</p>`); err != nil || !strings.Contains(w.Body.String(), `<title>Pens</title>`) {
		t.Errorf("the page's title reaches the kit's layout: %v\n%s", err, w.Body.String())
	}
	got, err := e.render(&taggedPage{})
	if err != nil || !strings.Contains(got, `<title>T</title></head><body><i>x</i></body>`) {
		t.Errorf("as a tag: %v %s", err, got)
	}
	// Without Config.Layout, SiteLayout is the one: Shell is inside it.
	if e, err := New(Config{Templates: fsys}); err != nil || e.layout.typ.Name() != "SiteLayout" {
		t.Errorf("default: %v", err)
	}
}

type taggedPage struct{}

func (taggedPage) Template() string { return "tagged" }

// UserLayout reads the request's context in Init, as a layout showing
// who is signed in does.
type UserLayout struct {
	Layout
	User     string
	Children Node
}

type userKey struct{}

func (l *UserLayout) Init(ctx context.Context) error {
	l.User, _ = ctx.Value(userKey{}).(string)
	return nil
}

var _ = Register[UserLayout]()

func TestLayoutSeesTheRequest(t *testing.T) {
	fsys := fstest.MapFS{
		"shop.html":        {Data: []byte(`<p></p>`)},
		"user_layout.html": {Data: []byte(`<html><body><b>{{.User}}</b>{{.Children}}</body></html>`)},
	}
	e, err := New(Config{Templates: fsys})
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("GET", "/", nil)
	r = r.WithContext(context.WithValue(r.Context(), userKey{}, "Ada"))
	w := httptest.NewRecorder()
	e.Page(func() any { return &shop{} }).ServeHTTP(w, r)
	if !strings.Contains(w.Body.String(), "<b>Ada</b>") {
		t.Errorf("the layout's Init has the request's context: %s", w.Body.String())
	}
}

type OrderEdit struct{ ID int }

func TestSnakeCasePageTemplate(t *testing.T) {
	e, err := New(Config{Templates: fstest.MapFS{"admin/order_edit.html": {Data: []byte(`<p>order {{.ID}}</p>`)}}})
	if err != nil {
		t.Fatal(err)
	}
	got, err := e.render(&OrderEdit{ID: 7})
	if err != nil || !strings.Contains(got, "<p>order 7</p>") {
		t.Errorf("OrderEdit renders order_edit.html: %v %s", err, got)
	}
}
