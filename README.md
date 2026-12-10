# laravel-go-liveview

Live pages for Go: a Go struct plus an `html/template`. Exported fields are
state, exported methods are events. The server renders, the browser joins
over a websocket, and each event sends back only what changed.

```go
type Counter struct{ Count int }

func (c *Counter) Add(ctx context.Context, n int) error { c.Count += n; return nil }
```

```html
{{define "counter"}}
<h1>Count: {{.Count}}</h1>
<button lv-click="Add" lv-value-n="1">+1</button>
{{end}}
```

```go
lv, _ := live.New(live.Config{Templates: os.DirFS("views")})
mux.Handle("/", lv.Page(func() any { return &Counter{} }))
mux.Handle("/_live/", lv.Runtime())
```

Run the example:

```sh
go run ./examples/counter
```

`go run ./examples/table` shows a live 1,000-row table.

## In a go.laravel.com app

```go
lv := livelaravel.New(livelaravel.Config{Templates: os.DirFS("resources/views/live")})

laravel.Run(laravel.Options{
    Packages: []laravel.Package{lv},
    Routes: laravel.Routes{Web: func(route *routing.Router, cfg *config.Config) {
        lv.Routes(route).Get("/orders/{order}", &Order{}).Name("orders.show")
    }},
})
```

`go run ./laravel/example serve` runs it. Pages are the framework's
routes (`.Name`, `.Middleware`, `route:list`), pages and events run
through the web middleware, `livelaravel.Request(ctx)` is the framework
request (session, user), and a page's socket joins only from the browser
session, and signed-in user, that rendered it. `APP_DEBUG` turns on
template reloading and full error text.

## Components

A file in `components/` is a tag: `components/button.html` is
`<x-button>`, `components/form/input.html` is `<x-form.input>`.

```html
{{props "variant" "secondary"}}
<button {{attrs "class" (print "btn btn-" .variant)}}>{{slot}}</button>
```

```html
<x-card :title=".Title">
  <x-button variant="primary" lv-click="Add" lv-value-n="1">+1</x-button>
  <x-slot:footer>Updated {{.When}}</x-slot:footer>
</x-card>
```

- `{{props}}` declares props and defaults; they are fields of the
  component's dot (`.variant`).
- A plain attribute is a string (`id="row-{{.ID}}"` works); a `:` attribute
  is a template expression in the caller (`:title=".Title"`).
- Attributes that aren't props land where `{{attrs}}` stands: `class` is
  appended, the rest replace the defaults. Without `{{attrs}}`, an
  undeclared attribute is an error. `on*` attributes never fall through.
- `{{slot}}` renders the tag's children with the caller's dot;
  `<x-slot:footer>` fills `{{slot "footer"}}`, and `{{hasSlot "footer"}}`
  tests for it. Variables like `$i` from the caller's `range` aren't
  visible in a slot; use the dot.
- A page file without `{{define}}` is the template of the page it is
  named after (`counter.html` is `Counter`'s).
- Unknown components and props fail at load, with the file, line and a
  did-you-mean.

## Events

| Attribute | Sends |
| --- | --- |
| `lv-click="Name"` | `lv-value-*` attributes of the element |
| `lv-submit="Name"` | the form's fields, plus `lv-value-*` |
| `lv-change` / `lv-input` | the field's value under its `name` |

A handler is an exported method `func(ctx context.Context[, arg T]) error`.
A struct `T` binds values by field name (or `live:"key"` tag); any other
`T` takes the single value sent. `live.Push(ctx, live.Command{...})` runs a
client command (`show`, `hide`, `toggle`, `focus`, `add_class`,
`remove_class`, `dispatch`, `navigate`) after the patch.

## Islands

Mount a Vue (or any) client component inside a live page:

```html
{{island "Week" "days" .Days "picked" (bind "Picked" .Picked) "onBook" (event "Book")}}
```

```js
import { createApp, h, reactive } from "vue";
import { vueIsland } from "/_live/vue.js";
Live.island("Week", vueIsland({ createApp, h, reactive }, Week));
```

Props update in place when the server renders them differently. An
`event` prop is a function that sends that event. A `bind` prop works
with `v-model` and writes the field back, but only a field tagged
`live:"client"`: what the browser may write is declared on the struct.
`go run ./examples/islands` shows all three.

Any framework works through `Live.island(name, (el, props, live) => ...)`:
return `{update(props), destroy()}`, and call `live.set(prop, value)` or
`live.push(event, args)`.

## Reference

- `Mount(ctx, *http.Request) error` loads state before the first render.
- `Template() string` names the template; default is the lower-cased type name.
- `Title() string` sets the default layout's `<title>`.
- `live.Errorf` returns an error whose text the visitor sees; other errors
  show a generic message (full text with `Config.Dev`).
- **Patches.** After an event the server diffs the new HTML against what
  the browser holds and sends DOM ops (a changed text, attributes, an
  appended row). A one-cell change in a 1,000-row table is a 71-byte
  frame. When the ops would be larger than the page, it sends the page.
- Give list items an `id`: a reordered keyed list is replaced as a whole
  instead of patched row by row.
- Don't change the DOM inside a live page from other JavaScript, except
  under an element marked `lv-ignore`; if a patch no longer fits the DOM,
  the client asks for the whole page again.
- `Config.Owner` ties a page's socket to whoever rendered it (the Laravel
  package sets it to the session and user).
- Status: early. Sessions are held in memory on one node.
