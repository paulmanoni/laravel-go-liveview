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

```html
<button @click="Add(1)">+1</button>
<button @click="Delete(.ID)">Delete</button>          <!-- inside {{range}} -->
<form @submit="Save">…</form>                          <!-- the form's fields -->
<input name="q" @input.debounce.300ms="Search">        <!-- the field's value -->
<input name="title" @keydown.enter="Add">
<button @click="js.toggle('#menu')">Menu</button>      <!-- no round trip -->
```

- `Handler(args)` passes arguments by position; each is a template
  expression evaluated at render (`.ID`, `1`, `'text'`). Without `(…)`, a
  form sends its fields and a field sends its value, bound to a struct
  argument by name (or `live:"key"` tag).
- A handler is an exported method `func(ctx context.Context, args...) error`.
  A missing handler or a wrong argument count fails when the page is
  registered, with the file, line and a did-you-mean.
- Modifiers: `prevent`, `stop`, `self`, `once`, `debounce.300ms`,
  `throttle.300ms`, and keys (`enter`, `escape`, `space`, `tab`, arrows,
  `delete`, `backspace`, single letters).
- Events: `click`, `dblclick`, `submit`, `change`, `input`, `keydown`,
  `keyup`, `focus`, `blur`, `mouseenter`, `mouseleave`. `lv:click` is an
  alias of `@click`.
- Client commands: `js.show`, `js.hide`, `js.toggle`, `js.focus` (a
  selector), `js.addClass` / `js.removeClass` (selector, class),
  `js.dispatch` (selector, event), `js.navigate` (url). Several, then a
  handler: `@click="js.hide('#menu'); Save"`.
- While an event is in flight its element has `aria-busy="true"` and the
  `lv-busy` class.
- `live.Push(ctx, live.Command{...})` runs the same commands from a handler.
- On `<x-…>` tags, events fall through to the element where `{{attrs}}`
  stands.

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
