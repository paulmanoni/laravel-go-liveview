package live

import (
	"context"
	"strings"
	"testing"
	"testing/fstest"
)

func renderPage(t *testing.T, files map[string]string, page any) string {
	t.Helper()
	fsys := fstest.MapFS{}
	for k, v := range files {
		fsys[k] = &fstest.MapFile{Data: []byte(v)}
	}
	e, err := New(Config{Templates: fsys})
	if err != nil {
		t.Fatal(err)
	}
	html, err := e.render(page)
	if err != nil {
		t.Fatal(err)
	}
	return html
}

type shop struct {
	Title string
	Items []item
	Busy  bool
}

type item struct {
	ID   int
	Name string
}

func (s *shop) Template() string { return "shop" }

func (s *shop) Remove(ctx context.Context, id int) error { return nil }

var shopComponents = map[string]string{
	"components/button.html":     `{{props "variant" "secondary" "disabled" false}}<button {{attrs "class" (print "btn btn-" .variant) "type" "button"}}{{if .disabled}} disabled{{end}}>{{slot}}</button>`,
	"components/card.html":       `{{props "title" ""}}<section class="card"><h2>{{.title}}</h2>{{slot}}{{if hasSlot "footer"}}<footer>{{slot "footer"}}</footer>{{end}}</section>`,
	"components/form/badge.html": `{{props "n" 0}}<b>{{.n}}</b>`,
}

func TestComponents(t *testing.T) {
	files := map[string]string{
		"shop.html": `<x-card :title=".Title">
<ul>{{range .Items}}<li id="item-{{.ID}}">{{.Name}} <x-button variant="danger" class="sm" id="rm-{{.ID}}" lv-click="Remove" lv-value-id="{{.ID}}">Remove {{.Name}}</x-button></li>{{end}}</ul>
<x-slot:footer><x-button :disabled=".Busy">Save</x-button> <x-form.badge :n="len .Items" /></x-slot:footer>
</x-card>`,
	}
	for k, v := range shopComponents {
		files[k] = v
	}
	got := renderPage(t, files, &shop{Title: "Cart <1>", Items: []item{{1, "Pen"}, {2, "Ink"}}, Busy: true})
	for _, want := range []string{
		`<section class="card"><h2>Cart &lt;1&gt;</h2>`,
		`<li id="item-1">Pen <button class="btn btn-danger sm" type="button" id="rm-1" lv-click="Remove" lv-value-id="1">Remove Pen</button></li>`,
		`<footer><button class="btn btn-secondary" type="button" disabled>Save</button> <b>2</b></footer>`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing\n  %s\nin\n  %s", want, got)
		}
	}
}

func TestComponentErrors(t *testing.T) {
	cases := map[string]string{
		`<x-buton>Save</x-buton>`:                  `shop.html:1: <x-buton>: no component "buton" in components/ (did you mean x-button?)`,
		`<x-card titel="a">x</x-card>`:             `shop.html:1: <x-card titel>: no prop "titel" (props: title) (did you mean title?)`,
		"\n\n<x-card title=\"a\">x":                `shop.html:3: <x-card>: no </x-card>`,
		`<x-button :disabled="">x</x-button>`:      `an expression is empty`,
		`<x-slot:footer>x</x-slot:footer>`:         `belongs directly inside a component tag`,
		`<x-button :disabled=".Nope">x</x-button>`: `can't evaluate field Nope`,
	}
	for src, want := range cases {
		files := map[string]string{"shop.html": src}
		for k, v := range shopComponents {
			files[k] = v
		}
		fsys := fstest.MapFS{}
		for k, v := range files {
			fsys[k] = &fstest.MapFile{Data: []byte(v)}
		}
		e, err := New(Config{Templates: fsys})
		if err == nil {
			_, err = e.render(&shop{})
		}
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s:\n  got  %v\n  want %s", src, err, want)
		}
	}
}

func TestComponentAttrsSafety(t *testing.T) {
	files := map[string]string{"shop.html": `<x-button onclick="alert(1)">x</x-button>`}
	for k, v := range shopComponents {
		files[k] = v
	}
	fsys := fstest.MapFS{}
	for k, v := range files {
		fsys[k] = &fstest.MapFile{Data: []byte(v)}
	}
	e, err := New(Config{Templates: fsys})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.render(&shop{}); err == nil || !strings.Contains(err.Error(), "not an attribute name") {
		t.Fatalf("onclick fell through: %v", err)
	}
}
