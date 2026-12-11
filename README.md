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

```shell
go get github.com/paulmanoni/laravel-go-liveview/laravel
```

```go
// bootstrap/app.go
laravel.Options{
    Packages: []laravel.Package{livelaravel.New()}, // templates in resources/views/live
}

// routes/web.go
livelaravel.Live("/counter", &live.Counter{})
```

A page and its components live side by side in `resources/views/live/`,
each `.html` next to its `.go` struct:

```text
resources/views/live/
  counter.go    type Counter struct{ Count int }        (a page)
  counter.html  <h1>{{.Count}}</h1> <x-data title="Hi" />
  data.go       type Data struct{ live.Component; Title string }
  data.html     <p>{{.Title}}</p>
```

```shell
laravel live:dev
```

- `laravel live:dev` is `laravel dev` with every component registered
  through a build overlay: no `live.Register` lines, no generated files,
  no extra install. It also rebuilds when a `.go` file under
  `resources/` changes, which `laravel dev` alone leaves to Vite.
- `Live` routes at the top of the web routes. Inside `route.Prefix` or
  `route.Group`, use `route.Get("/orders/{order}", livelaravel.Page(&OrderShow{}))`.
- Pages are the framework's routes (`.Name`, `.Middleware`,
  `route:list`), and pages and events run through the web middleware.
  `livelaravel.Request(ctx)` is the framework request (session, user). A
  page's socket joins only from the browser session, and signed-in user,
  that rendered it.
- `APP_DEBUG` turns on template reloading and full error text. An error
  is printed by both the server and the queue worker, since `laravel dev`
  runs your app twice.
- `go run ./laravel/example serve` runs the example (with an `APP_KEY`;
  open `http://localhost:8000`).

## Editor support (VS Code)

Completion of `<x-…>` tags and their props, `@click` and the other
events, the handler names in `@click="…"`, and the fields in `{{.Clicks}}`
(inside `{{range}}`, the element's); hover with the Go field or
method and its doc; go-to-definition from a tag, prop or handler to its
Go code; a ghost `ctx` in `Add(ctx, 1)` for the context passed for you;
and the load-time errors (unknown component, handler or field, missing
required prop, a handler without `ctx`) as you type.

```shell
go install github.com/paulmanoni/laravel-go-liveview/cmd/live@latest
cd editors/vscode && npm install
```

Then in VS Code run **Developer: Install Extension from Location…** and
pick `editors/vscode`. The extension starts `live lsp`, which reads the
components from your module's Go source, so a new field shows up on
save. Other editors can run `live lsp` as an HTML language server.

## Components

A component is a Go struct and a template. Its fields are its props.

```go
type Button struct {
	live.Component                    // live.LiveComponent once it keeps state
	Variant  string `default:"secondary"`
	Children live.Node
}

var _ = live.Register[Button]()
```

```html
<!-- button.html, beside the Button struct -->
<button class="btn btn-{{.Variant}}" type="button">{{.Children}}</button>
```

```html
<x-card :title=".Title">
  <x-button variant="primary" class="sm" @click="Add(1)">+1</x-button>
  <x-slot:footer>Updated {{.When}}</x-slot:footer>
</x-card>
```

- With the `live` command, the `Register` line is optional: it finds every
  struct embedding `live.Component` and registers it through a build
  overlay, without writing into your project. Use it in place of `go`:
  `live dev`, `live build`, `live test ./...`.
- `Button` is `<x-button>` (`CartItem` is `<x-cart-item>`), and its
  template is `button.html`, in any folder (beside the struct, or under
  `components/`). Other top-level templates are pages.
- Props are exported fields, in kebab case (`MaxLen` is `max-len`).
  `default:"…"` sets a default, `live:",required"` makes one required, and
  an `Init()` method runs before props are set.
- A plain attribute is a string converted to the field's type
  (`id="row-{{.ID}}"` works); a `:` attribute is a template expression in
  the caller (`:title=".Title"`).
- `Children live.Node` gets the tag's children; any other `live.Node`
  field is a named slot (`Footer` is `<x-slot:footer>`). An empty Node is
  false in `{{if}}`. Slots render with the caller's dot.
- Other attributes fall through to the template's root element: `class` is
  appended, the rest replace. With several root elements, mark one with
  `attrs`. An attribute the root element can't take is an error, unless
  the struct has a `live.Attrs` field to collect them. `on*` attributes
  never fall through.
- Unknown components, props and slots, bad static values and missing
  required props fail at load, with the file, line and a did-you-mean.
- A page file without `{{define}}` is the template of the page it is
  named after (`counter.html` is `Counter`'s).

### Live components

A component that embeds `live.LiveComponent` keeps its state in the
session and handles its own events. An event re-renders that component
alone.

```go
type CartItem struct {
	live.LiveComponent
	Item Product `live:",required"` // a prop: set by the parent
	Qty  int                        // not passed: the instance's own state
}

func (c *CartItem) Mount(ctx context.Context) error { c.Qty = 1; return nil }
func (c *CartItem) Inc(ctx context.Context) error   { c.Qty++; return nil }
```

```html
<!-- cart_item.html, beside the CartItem struct -->
<div class="line">{{.Item.Name}} × {{.Qty}} <button @click="Inc">+</button></div>
```

```html
{{range .Items}}<x-cart-item key="{{.ID}}" :item="." />{{end}}
```

- `@click="Inc"` in its template calls `CartItem.Inc` on that instance.
  Handlers are checked against the struct when templates load.
- `Mount(ctx)` runs once, before the first render. `Update(ctx)` runs when
  the parent passes props that differ from last time.
- An instance is found again by its place in the page. Inside `{{range}}`
  it needs a `key` (a load-time error says so). When its key or place
  disappears, the instance is dropped.
- `live.Emit(ctx, "removed", c.Item.ID)` in its handler tells the parent:
  `<x-cart-item @removed="Remove">` runs the parent's
  `Remove(ctx, id int)` with the emitted values. An event the parent
  doesn't handle is ignored.
- Its template is one element. DOM events on its tag (`@click`) are
  refused: they belong inside its template. Events in slot content still
  go to the caller.
- `go run ./examples/cart` shows it.

## The live command

```shell
go install github.com/paulmanoni/laravel-go-liveview/cmd/live@latest
live dev
```

- `live dev` runs `laravel dev` in a go.laravel.com app (the package's
  `laravel live:dev` does the same), with the overlay
  in `GOFLAGS` so every rebuild sees it, or builds and restarts your
  app on save otherwise.
- `live build`, `run`, `test`, `vet`, `install` and `list` run the same go
  command with `-overlay`. `live overlay` prints the overlay file, for
  `GOFLAGS=-overlay=$(live overlay)` in scripts and CI.
- The overlay is one small directory per project in the user cache
  directory. Files are rewritten only when a registration changes, so the
  go build cache doesn't grow; `live dev`'s binary is overwritten in place;
  overlays of deleted projects are removed. `live clean` removes this
  project's.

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
- On `<x-…>` tags, events fall through to the component's root element.

## Streams

A feed, a chat or a log grows without bound. Make it a `live.Stream`:
the browser keeps the items, the session drops them once sent.

```go
type Feed struct{ Posts live.Stream[Post] }

func (f *Feed) Mount()                                 { f.Posts.Append(latest()...) }
func (f *Feed) Remove(ctx context.Context, id int) error { f.Posts.Delete(fmt.Sprint("post-", id)); return nil }
```

```html
<ul>{{range stream .Posts}}<li id="post-{{.ID}}">{{.Text}}</li>{{end}}</ul>
```

`go run ./examples/feed` runs it.

- Each item needs an `id` on its first element. `Delete` takes that id;
  appending an item whose id the browser holds replaces it in place.
- `Append`, `Prepend`, `Delete(id)`, `Reset(items...)` and `Limit(n)`
  (the browser keeps at most n, dropping from the far end).
- After a reconnect the browser keeps what it has.

## Islands

An island is a client component (Vue, or any JavaScript) inside a live
page. It renders in the browser; the server sends its props.

```html
<island:week :days=".Days" bind:picked="Picked" @book="Book" />

<script type="module">
  import { createApp, h, reactive } from "vue";
  import { vueIsland } from "/_live/vue.js";
  Live.island("Week", vueIsland({ createApp, h, reactive }, Week));
</script>
```

- `<island:week>` mounts the island registered as `Week`. `:days` is a
  template expression, a plain attribute a string.
- `bind:picked="Picked"` lets the island write the field back; the field
  needs the `live:"client"` tag.
- `@book="Book"` gives the island an `onBook` function that sends the
  event with whatever the island passes.
- Props update in place when the server renders them differently.
  `go run ./examples/islands` shows it with Vue.

## Reference

- `Mount(ctx, *http.Request) error` loads state before the first render.
  It, and a component's `Init`, `Mount` and `Update(ctx) error`, may leave
  out any argument and the error: `Mount()` works. A built-in method that
  fits none of its forms is an error at startup, not a method that never
  runs.
- `Template() string` names the template; default is the lower-cased type name.
- `Title() string` sets the default layout's `<title>`.
- `live.Errorf` returns an error whose text the visitor sees; other errors
  show a generic message (full text with `Config.Dev`).
- **Patches.** Templates render to trees: the static markup, sent once
  per connection, and the dynamic values. After an event the server sends
  only the values that changed. Loops send keep, skip, move and new-item
  steps; long strings are sent once and then referred to by id, or patched
  by tokens when they change a little. A one-cell change in a 1,000-row
  table is a 70-byte frame. Each live component has its own tree, so an
  event in one re-sends nothing of the others.
- Give list items an `id` (or `key`) on their first element: a reordered
  list then moves its items instead of re-sending them.
- The server keeps no rendered HTML: what the browser holds is kept as
  hashes, and the static markup once per process. A joined 1,000-row table
  costs about 140 KB per tab, the rows' own 44 KB included.
- **Skipped parts.** Each `if`, `with` and `range` of a template, and each
  item of a range, is skipped on an event when the fields it reads are
  the same as when the browser got it. Changing one row of a 1,000-row
  table runs that row only. A part that calls a method, a template or a
  function of yours always runs. Tests (and `LIVE_VERIFY=1`) render in
  full after each event and fail if a skip was wrong; `Config.NoTracking`
  turns skipping off.
- The browser morphs only the components whose trees changed. Don't change
  the DOM inside a live page from other JavaScript, except under an
  element marked `lv-ignore`.
- **Reconnects.** When the socket drops, the client joins again with
  backoff; the server keeps the session for `Config.SessionTTL` and sends
  every tree as it now is. Events made while offline are sent after it
  rejoins. If the session is gone (a restart), the page reloads.
- `Config.Owner` ties a page's socket to whoever rendered it (the Laravel
  package sets it to the session and user).
- Status: early. Sessions are held in memory on one node.
