package live

import (
	"context"
	"sort"
	"strings"
	"testing"
	"testing/fstest"
)

type todo struct {
	Items []item
	Query string
}

func (t *todo) Template() string                               { return "todo" }
func (t *todo) Move(ctx context.Context, id int, by int) error { return nil }
func (t *todo) Search(ctx context.Context, q string) error     { t.Query = q; return nil }
func (t *todo) Save(ctx context.Context) error                 { return nil }

func engineWith(t *testing.T, files map[string]string) (*Engine, error) {
	t.Helper()
	fsys := fstest.MapFS{}
	for k, v := range files {
		fsys[k] = &fstest.MapFile{Data: []byte(v)}
	}
	e, err := New(Config{Templates: fsys})
	if err != nil {
		return nil, err
	}
	// A page's own errors wait until it is used: use them all.
	names := make([]string, 0, len(e.broken))
	for name := range e.broken {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		return e, e.broken[name]
	}
	return e, nil
}

func TestEventAttrs(t *testing.T) {
	files := map[string]string{
		"todo.html": `<ul>{{range .Items}}<li><button @click="Move(.ID, -1)" class="up">up</button></li>{{end}}</ul>
<input @input.debounce.250ms="Search" name="q">
<button @click="js.toggle('#menu'); Save" @keydown.enter.prevent="Save">save</button>
<a lv:click="Move(1, 'two')">x</a>
<Button @click="Save">ok</Button>
<script setup>import Button from "./components/button"</script>
<script>if (a<b && c>d) { x = "@click" }</script>`,
	}
	for k, v := range shopComponents {
		files[k] = v
	}
	e, err := engineWith(t, files)
	if err != nil {
		t.Fatal(err)
	}
	got, err := e.render(&todo{Items: []item{{7, "a"}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`<button lv-click="Move" lv-click-args="[7,-1]" class="up">up</button>`,
		`<input lv-input="Search" lv-input-mods="debounce:250" name="q">`,
		`lv-click="Save" lv-click-js='[{"op":"toggle","target":"#menu"}]'`,
		`lv-keydown="Save" lv-keydown-mods="enter prevent"`,
		`<a lv-click="Move" lv-click-args="[1,&#34;two&#34;]">x</a>`,
		`<button class="btn btn-secondary" type="button" lv-click="Save">ok</button>`,
		`<script>if (a<b && c>d) { x = "@click" }</script>`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing\n  %s\nin\n  %s", want, got)
		}
	}
	// The page's handlers check out, and positional arguments convert.
	e.Page(Proto(&todo{}))
	s, _ := newSession(e, &todo{})
	s.renderRoot(context.Background())
	if p := s.Event(context.Background(), "Search", map[string]any{"$args": []any{"pen"}}); p.Error != "" {
		t.Fatal(p.Error)
	}
	if p := s.Event(context.Background(), "Move", map[string]any{"$args": []any{1.0}}); !strings.Contains(p.Error, "takes 2 arguments, got 1") {
		t.Fatalf("arg count: %+v", p)
	}
}

func TestEventErrors(t *testing.T) {
	cases := map[string]string{
		`<button @clik="Save">`:               `todo.html:1: @clik: no event "clik" (did you mean click?)`,
		`<button @click="save">`:              `"save" is not an exported method name`,
		`<button @click="js.togle('#m')">`:    `no command js.togle (did you mean toggle?)`,
		`<button @click="Save(">`:             `unclosed (`,
		`<input @input.debounce.fast="Save">`: `is not a duration`,
		`<input @keydown.entr="Save">`:        `no modifier "entr" (did you mean enter?)`,
	}
	for src, want := range cases {
		_, err := engineWith(t, map[string]string{"todo.html": src})
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s:\n  got  %v\n  want %s", src, err, want)
		}
	}
	page := map[string]string{
		`<button @click="Sav">`:     `todo.html:1: *live.todo has no method Sav (did you mean Save?)`,
		`<button @click="Move(1)">`: `Move takes 2 arguments, the template passes 1`,
	}
	for src, want := range page {
		e, err := engineWith(t, map[string]string{"todo.html": src})
		if err != nil {
			t.Fatal(err)
		}
		func() {
			defer func() {
				r := recover()
				if r == nil || !strings.Contains(r.(error).Error(), want) {
					t.Errorf("%s:\n  got  %v\n  want %s", src, r, want)
				}
			}()
			e.Page(Proto(&todo{}))
		}()
	}
}
