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
	c.call("initialize", map[string]any{"rootUri": pathURI(root)}, nil)
	c.notify("initialized", map[string]any{})

	uri := pathURI(filepath.Join(dir, "counter.html"))
	text := "Hello\n<x-data size=\"3\" />\n<x-dta />\n<x-data title=\"a\" s"
	var notes []map[string]any
	c.notify("textDocument/didOpen", map[string]any{"textDocument": map[string]any{"uri": uri, "languageId": "html", "version": 1, "text": text}})

	// Tag completion after "<x-d".
	res := c.call("textDocument/completion", map[string]any{"textDocument": map[string]any{"uri": uri}, "position": position{1, 4}}, &notes)
	if !strings.Contains(string(res), `"label":"x-data"`) {
		t.Fatalf("tag completion: %s", res)
	}
	diags := fmt.Sprint(notes)
	if !strings.Contains(diags, "<x-data>: title is required") || !strings.Contains(diags, `no component "dta" (did you mean x-data?)`) {
		t.Fatalf("diagnostics: %s", diags)
	}

	// Prop completion at the end: title is set, so size is offered.
	res = c.call("textDocument/completion", map[string]any{"textDocument": map[string]any{"uri": uri}, "position": position{3, 19}}, nil)
	if !strings.Contains(string(res), `"label":"size"`) || strings.Contains(string(res), `"label":"title"`) {
		t.Fatalf("prop completion: %s", res)
	}

	// Hover on size shows its Go field.
	res = c.call("textDocument/hover", map[string]any{"textDocument": map[string]any{"uri": uri}, "position": position{1, 9}}, nil)
	if !strings.Contains(string(res), "Size int") || !strings.Contains(string(res), `Default`) {
		t.Fatalf("hover: %s", res)
	}

	// Definition of the tag is the struct.
	res = c.call("textDocument/definition", map[string]any{"textDocument": map[string]any{"uri": uri}, "position": position{1, 3}}, nil)
	if !strings.Contains(string(res), "data.go") || !strings.Contains(string(res), `"line":5`) {
		t.Fatalf("definition: %s", res)
	}
	c.call("shutdown", nil, nil)
	c.notify("exit", nil)
}
