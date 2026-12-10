package live

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
)

func TestDiffHTML(t *testing.T) {
	cases := []struct {
		name, old, new string
		want           string
	}{
		{"same", `<p>a</p>`, `<p>a</p>`, `null`},
		{"text", `<h1>Count: <span>1</span></h1>`, `<h1>Count: <span>2</span></h1>`, `[["t",[0,1,0],"2"]]`},
		{"attr", `<a href="/a" class="x">a</a>`, `<a href="/b">a</a>`, `[["a",[0],{"href":"/b"},["class"]]]`},
		{"tag", `<p>a</p>`, `<div>a</div>`, `[["r",[0],"<div>a</div>"]]`},
		{"append", `<ul><li>a</li></ul>`, `<ul><li>a</li><li>b</li></ul>`, `[["+",[0],"<li>b</li>"]]`},
		{"trim", `<ul><li>a</li><li>b</li></ul>`, `<ul><li>a</li></ul>`, `[["-",[0],1]]`},
		{"keyed reorder", `<ul><li id="a">a</li><li id="b">b</li></ul>`, `<ul><li id="b">b</li><li id="a">a</li></ul>`,
			`[["h",[0],"<li id=\"b\">b</li><li id=\"a\">a</li>"]]`},
		{"ignore", `<div lv-ignore><p>a</p></div>`, `<div lv-ignore><p>b</p></div>`, `null`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ops, ok := diffHTML(c.old, c.new)
			if !ok {
				t.Fatal("parse failed")
			}
			var sb strings.Builder
			enc := json.NewEncoder(&sb)
			enc.SetEscapeHTML(false)
			enc.Encode(ops)
			got := strings.TrimSpace(sb.String())
			if got != c.want {
				t.Fatalf("got  %s\nwant %s", got, c.want)
			}
		})
	}
}

type table struct{ Rows []string }

func (t *table) Template() string { return "table" }

func (t *table) Edit(ctx context.Context, f struct {
	Row   int
	Value string
}) error {
	t.Rows[f.Row] = f.Value
	return nil
}

func TestTablePatchIsSmall(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(dir+"/table.html", []byte(`{{define "table"}}<h1>Rows</h1><table>{{range $i, $r := .Rows}}<tr id="r{{$i}}"><td>{{$i}}</td><td>{{$r}}</td></tr>{{end}}</table>{{end}}`), 0o644)
	e, err := New(Config{Templates: os.DirFS(dir)})
	if err != nil {
		t.Fatal(err)
	}
	page := &table{}
	for i := range 1000 {
		page.Rows = append(page.Rows, fmt.Sprintf("row %d", i))
	}
	s, _ := newSession(e, page)
	full, _ := s.renderRoot(context.Background())
	p := s.Event(context.Background(), "Edit", map[string]any{"Row": "500", "Value": "changed"})
	b, _ := json.Marshal(p)
	if p.HTML != "" || len(b) > 100 {
		t.Fatalf("patch is %d bytes (page %d): %s", len(b), len(full), b)
	}
	t.Logf("page %d bytes, patch %d bytes: %s", len(full), len(b), b)
	if !reflect.DeepEqual(page.Rows[500], "changed") || !strings.Contains(s.Resync().HTML, "changed") {
		t.Fatal("resync lost the change")
	}
}
