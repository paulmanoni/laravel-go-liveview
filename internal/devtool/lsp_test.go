package devtool

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type client struct {
	t   *testing.T
	in  io.Writer
	out chan []byte
	id  int
}

func (c *client) notify(method string, params any) {
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
	fmt.Fprintf(c.in, "Content-Length: %d\r\n\r\n%s", len(b), b)
}

// call sends a request and returns its result, collecting the
// notifications that arrive before it.
func (c *client) call(method string, params any, notes *[]map[string]any) json.RawMessage {
	c.id++
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": c.id, "method": method, "params": params})
	fmt.Fprintf(c.in, "Content-Length: %d\r\n\r\n%s", len(b), b)
	for {
		body, ok := <-c.out
		if !ok {
			c.t.Fatal("server closed")
		}
		var m map[string]json.RawMessage
		json.Unmarshal(body, &m)
		if _, ok := m["id"]; !ok {
			var n map[string]any
			json.Unmarshal(body, &n)
			if notes != nil {
				*notes = append(*notes, n)
			}
			continue
		}
		return m["result"]
	}
}

func TestLSP(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "resources", "views", "live")
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(root, "go.mod"), []byte("module app\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "data.go"), []byte(`package live

import live "github.com/paulmanoni/laravel-go-liveview"

// Data shows a title.
type Data struct {
	live.Component
	Title string `+"`live:\",required\"`"+` // the heading
	Size  int    `+"`default:\"2\"`"+`
	Children live.Node
}
`), 0o644)

	c := start(t, root)

	os.MkdirAll(filepath.Join(dir, "components"), 0o755)
	os.WriteFile(filepath.Join(dir, "components", "data.html"), []byte("<h1>{{.Title}}</h1>"), 0o644)
	uri := pathURI(filepath.Join(dir, "counter.html"))
	text := "Hello\n<Data size=\"3\" />\n<Dta />\n<Data title=\"a\" s\n<x-data />"
	var notes []map[string]any
	c.notify("textDocument/didOpen", map[string]any{"textDocument": map[string]any{"uri": uri, "languageId": "html", "version": 1, "text": text}})

	// Tag completion after "<D" adds the import.
	res := c.call("textDocument/completion", map[string]any{"textDocument": map[string]any{"uri": uri}, "position": position{1, 2}}, &notes)
	if !strings.Contains(string(res), `"label":"Data"`) || !strings.Contains(string(res), `"newText":"\u003cscript setup\u003e\n  import Data from \"./components/data\"\n\u003c/script\u003e\n\n"`) {
		t.Fatalf("tag completion: %s", res)
	}
	diags := fmt.Sprint(notes)
	for _, want := range []string{
		"<Data>: title is required",
		"<Dta>: no component Dta (did you mean Data?)",
		`<Data> is not imported; add import Data from "./components/data" to <script setup>`,
		`<x-data>: components are imported; write <Data> and add import Data from "./components/data" to <script setup>`,
	} {
		if !strings.Contains(diags, want) {
			t.Fatalf("diagnostics: want %s in %s", want, diags)
		}
	}

	// Prop completion at the end: title is set, so size is offered.
	res = c.call("textDocument/completion", map[string]any{"textDocument": map[string]any{"uri": uri}, "position": position{3, 17}}, nil)
	if !strings.Contains(string(res), `"label":"size"`) || strings.Contains(string(res), `"label":"title"`) {
		t.Fatalf("prop completion: %s", res)
	}

	// Hover on size shows its Go field.
	res = c.call("textDocument/hover", map[string]any{"textDocument": map[string]any{"uri": uri}, "position": position{1, 7}}, nil)
	if !strings.Contains(string(res), "Size int") || !strings.Contains(string(res), `Default`) {
		t.Fatalf("hover: %s", res)
	}

	// Definition of the tag is the struct.
	res = c.call("textDocument/definition", map[string]any{"textDocument": map[string]any{"uri": uri}, "position": position{1, 3}}, nil)
	if !strings.Contains(string(res), "data.go") || !strings.Contains(string(res), `"line":5`) {
		t.Fatalf("definition: %s", res)
	}

	// With the import, the tag is known and the import is used; an
	// unused one is reported.
	notes = nil
	text = "<script setup>\n  import Data from \"./components/data\"\n  import Other from \"./other\"\n</script>\n<Data title=\"a\" />"
	c.notify("textDocument/didChange", map[string]any{"textDocument": map[string]any{"uri": uri, "version": 2}, "contentChanges": []map[string]any{{"text": text}}})
	c.call("textDocument/hover", map[string]any{"textDocument": map[string]any{"uri": uri}, "position": position{4, 2}}, &notes)
	diags = fmt.Sprint(notes)
	if strings.Contains(diags, "<Data") || !strings.Contains(diags, `import Other from "./other" is unused`) {
		t.Fatalf("diagnostics with imports: %s", diags)
	}
	c.call("shutdown", nil, nil)
	c.notify("exit", nil)
}

func start(t *testing.T, root string) *client {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	go ServeLSP(inR, outW)
	msgs := make(chan []byte, 100)
	go func() {
		defer close(msgs)
		br := bufio.NewReader(outR)
		for {
			b, err := readMessage(br)
			if err != nil {
				return
			}
			msgs <- b
		}
	}()
	c := &client{t: t, in: inW, out: msgs}
	init := c.call("initialize", map[string]any{"rootUri": pathURI(root)}, nil)
	// Every capability advertised is one the server answers: an editor
	// asks for an advertised one on every keystroke.
	for _, p := range []string{"codeActionProvider"} {
		if strings.Contains(string(init), p) {
			t.Fatalf("advertises %s, which it does not handle: %s", p, init)
		}
	}
	c.notify("initialized", map[string]any{})
	return c
}

func TestLSPHandlers(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "resources", "views", "live")
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(root, "go.mod"), []byte("module app\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "counter.go"), []byte(`package live

import "context"

type Counter struct{ N int }

// Add adds n.
func (c *Counter) Add(ctx context.Context, n int) error { c.N += n; return nil }

func (c *Counter) Reset(ctx context.Context) error { c.N = 0; return nil }

func (c *Counter) Bad() {}
`), 0o644)
	c := start(t, root)
	uri := pathURI(filepath.Join(dir, "counter.html"))
	text := "<button @click=\"Add(1)\" @dblclick=\"Bad\" @keyup=\"Rset; js.hide('#m')\">+</button>\n<b @cl></b>\n<i @click=\"R\"></i>\n<a lv-na></a>"
	var notes []map[string]any
	c.notify("textDocument/didOpen", map[string]any{"textDocument": map[string]any{"uri": uri, "languageId": "html", "version": 1, "text": text}})
	at := func(line, col int) map[string]any {
		return map[string]any{"textDocument": map[string]any{"uri": uri}, "position": position{line, col}}
	}

	// @cl completes to events.
	res := c.call("textDocument/completion", at(1, 6), &notes)
	if !strings.Contains(string(res), `"label":"@click"`) {
		t.Fatalf("events: %s", res)
	}
	if res := c.call("textDocument/completion", at(3, 8), nil); !strings.Contains(string(res), `"label":"lv-navigate"`) {
		t.Fatalf("lv-navigate: %s", res)
	}
	diags := fmt.Sprint(notes)
	if !strings.Contains(diags, "Counter.Bad needs ctx context.Context first") || !strings.Contains(diags, "Counter has no handler Rset (did you mean Reset?)") || strings.Contains(diags, "handler Add") || strings.Contains(diags, "handler js") {
		t.Fatalf("diagnostics: %s", diags)
	}

	// Inside the value: the handlers, Add with an argument snippet.
	res = c.call("textDocument/completion", at(2, 12), nil)
	if !strings.Contains(string(res), `"newText":"Add($1)"`) || !strings.Contains(string(res), `"newText":"Reset"`) || !strings.Contains(string(res), `"description":"needs ctx context.Context first"`) {
		t.Fatalf("handlers: %s", res)
	}

	// Hover and definition on Add.
	res = c.call("textDocument/hover", at(0, 17), nil)
	if !strings.Contains(string(res), "Add(ctx context.Context, n int) error") || !strings.Contains(string(res), "Add adds n.") {
		t.Fatalf("hover: %s", res)
	}
	res = c.call("textDocument/definition", at(0, 17), nil)
	if !strings.Contains(string(res), "counter.go") || !strings.Contains(string(res), `"line":7`) {
		t.Fatalf("definition: %s", res)
	}

	// Inlay hints show the ctx passed for you: Add(ctx, 1), Rset is unknown.
	res = c.call("textDocument/inlayHint", map[string]any{"textDocument": map[string]any{"uri": uri}, "range": rng{position{0, 0}, position{3, 0}}}, nil)
	if !strings.Contains(string(res), `"label":"ctx, ","position":{"line":0,"character":20}`) || strings.Count(string(res), `"label"`) != 1 {
		t.Fatalf("inlay hints: %s", res)
	}

	// Signature help inside Add( marks ctx and points at n.
	res = c.call("textDocument/signatureHelp", at(0, 20), nil)
	if !strings.Contains(string(res), `"label":"Add(ctx, n int)"`) || !strings.Contains(string(res), `"activeParameter":1`) {
		t.Fatalf("signature help: %s", res)
	}

}

func TestLSPFields(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "resources", "views", "live")
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(root, "go.mod"), []byte("module app\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "counter.go"), []byte(`package live

type Counter struct {
	Clicks int // how many times
	Title  string
	Items  []*Item
}

type Item struct {
	Name  string
	Price int
}
`), 0o644)
	c := start(t, root)
	uri := pathURI(filepath.Join(dir, "counter.html"))
	text := "{{.Clicks}} {{.Cliks}}\n{{range .Items}}{{.Name}}{{.Nme}}{{$.Title}}{{.}}{{end}}\n{{.Cl"
	var notes []map[string]any
	c.notify("textDocument/didOpen", map[string]any{"textDocument": map[string]any{"uri": uri, "languageId": "html", "version": 1, "text": text}})
	at := func(line, col int) map[string]any {
		return map[string]any{"textDocument": map[string]any{"uri": uri}, "position": position{line, col}}
	}
	res := c.call("textDocument/completion", at(2, 5), &notes)
	if !strings.Contains(string(res), `"label":"Clicks"`) || !strings.Contains(string(res), `"label":"Items"`) {
		t.Fatalf("root fields: %s", res)
	}
	diags := fmt.Sprint(notes)
	if !strings.Contains(diags, "Counter has no field or method Cliks (did you mean Clicks?)") || !strings.Contains(diags, "Item has no field or method Nme (did you mean Name?)") || strings.Count(diags, "has no field") != 2 {
		t.Fatalf("diagnostics: %s", diags)
	}
	// Inside range the dot is an Item.
	res = c.call("textDocument/completion", at(1, 19), nil)
	if !strings.Contains(string(res), `"label":"Price"`) || strings.Contains(string(res), `"label":"Clicks"`) {
		t.Fatalf("range fields: %s", res)
	}
	res = c.call("textDocument/hover", at(0, 5), nil)
	if !strings.Contains(string(res), "Clicks int") || !strings.Contains(string(res), "how many times") {
		t.Fatalf("hover: %s", res)
	}
	res = c.call("textDocument/definition", at(1, 20), nil)
	if !strings.Contains(string(res), "counter.go") || !strings.Contains(string(res), `"line":9`) {
		t.Fatalf("definition: %s", res)
	}
}

func TestLSPStreams(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "resources", "views")
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(root, "go.mod"), []byte("module app\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "feed.go"), []byte(`package views

import live "github.com/paulmanoni/laravel-go-liveview"

type Feed struct {
	Posts live.Stream[Post]
	Tags  []string
	Title string
}

type Post struct {
	Name string
	Age  int
}
`), 0o644)
	c := start(t, root)
	uri := pathURI(filepath.Join(dir, "feed.html"))
	text := "{{range stream .Posts}}<li>{{.Name}} {{.Ag}}</li>{{end}}\n{{range .Posts}}{{end}}{{range stream .Tags}}{{end}}\n{{range }}\n{{st"
	var notes []map[string]any
	c.notify("textDocument/didOpen", map[string]any{"textDocument": map[string]any{"uri": uri, "languageId": "html", "version": 1, "text": text}})
	at := func(line, col int) map[string]any {
		return map[string]any{"textDocument": map[string]any{"uri": uri}, "position": position{line, col}}
	}
	// Inside range stream the dot is a Post.
	res := c.call("textDocument/completion", at(0, 30), &notes)
	if !strings.Contains(string(res), `"label":"Age"`) || strings.Contains(string(res), `"label":"Title"`) {
		t.Fatalf("stream item fields: %s", res)
	}
	diags := fmt.Sprint(notes)
	for _, want := range []string{
		"Post has no field or method Ag (did you mean Age?)",
		".Posts is a live.Stream[Post]: range stream .Posts",
		"stream: .Tags is []string, not a live.Stream; range over it without stream",
	} {
		if !strings.Contains(diags, want) {
			t.Errorf("diagnostics lack %q: %s", want, diags)
		}
	}
	// After range: the stream first, then slices.
	res = c.call("textDocument/completion", at(2, 8), nil)
	if !strings.Contains(string(res), `"label":"stream .Posts"`) || !strings.Contains(string(res), `"label":".Tags"`) || strings.Contains(string(res), `"label":".Title"`) {
		t.Errorf("range completion: %s", res)
	}
	// A word at the start of an action: keywords and functions.
	res = c.call("textDocument/completion", at(3, 4), nil)
	for _, want := range []string{`"label":"stream"`, `"label":"range"`, `"label":"printf"`, `"label":"json"`} {
		if !strings.Contains(string(res), want) {
			t.Errorf("func completion lacks %s: %s", want, res)
		}
	}
}

// With livelaravel, the framework's helpers complete; {{template "
// completes template names; a define's dot is the call's, so it isn't
// checked against the page.
func TestLSPHelpersAndTemplates(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "resources", "views", "live")
	os.MkdirAll(filepath.Join(root, "resources", "views", "posts"), 0o755)
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(root, "go.mod"), []byte("module app\n\nrequire github.com/paulmanoni/laravel-go-liveview/laravel v0.5.0\n"), 0o644)
	os.WriteFile(filepath.Join(root, "resources", "views", "posts", "teaser.html"), []byte(`<b>{{.}}</b>{{define "orders.row"}}{{end}}`), 0o644)
	os.WriteFile(filepath.Join(dir, "counter.go"), []byte("package live\n\ntype Counter struct{ Clicks int }\n"), 0o644)
	c := start(t, root)
	uri := pathURI(filepath.Join(dir, "counter.html"))
	text := "{{cs}}\n{{template \"po\"}}\n{{define \"row\"}}{{.Name}}{{$.Nope}}{{end}}"
	var notes []map[string]any
	c.notify("textDocument/didOpen", map[string]any{"textDocument": map[string]any{"uri": uri, "languageId": "html", "version": 1, "text": text}})
	at := func(line, col int) map[string]any {
		return map[string]any{"textDocument": map[string]any{"uri": uri}, "position": position{line, col}}
	}
	res := c.call("textDocument/completion", at(0, 4), &notes)
	for _, want := range []string{`"label":"csrfField"`, `"label":"route"`, `"label":"dict"`, `"label":"dump"`} {
		if !strings.Contains(string(res), want) {
			t.Errorf("helpers lack %s: %s", want, res)
		}
	}
	res = c.call("textDocument/completion", at(1, 14), nil)
	for _, want := range []string{`"label":"posts.teaser"`, `"label":"orders.row"`, `"label":"teaser"`} {
		if !strings.Contains(string(res), want) {
			t.Errorf("template names lack %s: %s", want, res)
		}
	}
	if diags := fmt.Sprint(notes); strings.Contains(diags, "has no field") {
		t.Errorf("a define's fields were checked: %s", diags)
	}
}
