package live

import (
	"strings"
	"testing"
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
		"<script setup>\nimport Card from \"./components/card\"\nconsole.log(1)\n</script><Card title=\"a\" />":               `shop.html:1: a page's <script setup> holds only imports`,
		`<script setup>import Card from "./components/card"; import Card from "./components/card"</script><Card title="a" />`: `Card is imported twice`,
		`<script setup>import Star from "./star.vue"</script><Star />`:                                                        `a page's <script setup> imports components`,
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
