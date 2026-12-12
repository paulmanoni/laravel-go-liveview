# laravel-go-liveview

Live, server-rendered pages for Go, in the style of Phoenix LiveView.

A page is a Go struct and an HTML template. Its fields are its state, and
its methods handle events. After each event the server sends only what
changed, over HTTP, server-sent events or a websocket. You don't need a
JavaScript build step.

```go
type Counter struct{ Count int }

func (c *Counter) Add(ctx context.Context, n int) error {
	c.Count += n
	return nil
}
```

```html
<!-- views/counter.html -->
<h1>Count: {{.Count}}</h1>
<button @click="Add(1)">+1</button>
```

```go
lv, err := live.New(live.Config{Templates: os.DirFS("views")})
if err != nil {
	log.Fatal(err)
}
http.Handle("/", lv.Page(func() any { return &Counter{} }))
http.Handle("/_live/", lv.Runtime()) // the client script and its transports
http.ListenAndServe(":8080", nil)
```

```sh
go get github.com/paulmanoni/laravel-go-liveview
```

Every option, rule and edge case is in the
[reference](docs/reference.md).

## Events

```html
<button @click="Delete(.ID)">Delete</button>     <!-- inside {{range}} -->
<form @submit="Save">…</form>                     <!-- sends the form's fields -->
<input name="q" @input.debounce.300ms="Search">   <!-- sends the value -->
<input bind:value="Query">                        <!-- two-way, live:"client" field -->
```

```go
func (p *Page) Delete(ctx context.Context, id int) error                  { … }
func (p *Page) Save(ctx context.Context, f struct{ Title string }) error { … }
```

A missing handler or a wrong argument count fails at startup, with the
file, the line and a did-you-mean.

## Components

A component is a struct and a template with the same name. Its fields are
its props. A template imports the components it uses.

```go
type Card struct {
	live.Component
	Title    string `live:",required"`
	Children live.Node
}
```

```html
<!-- components/card.html -->
<section class="card"><h2>{{.Title}}</h2>{{.Children}}</section>
```

```html
<!-- counter.html -->
<script setup>
  import Card from "./components/card"
</script>

<Card :title=".Name" class="wide">
  <p>{{.Count}}</p>
</Card>
```

- Import by path without `.html`, relative or from the templates root
  (`@/components/card`). The name is the struct's.
- `:title` is a Go template expression; `title="…"` is a string.
- `Children` gets the tag's content, other `live.Node` fields are named
  slots (`<slot:footer>`, or `<x-slot:footer>`), and other attributes land
  on the root element.

### Beside the struct

Put each template beside the Go file that declares it, in any folder.
Pages are components too: embed `live.Component` for a stateless page and
`live.LiveComponent` for one with events.

```
handlers/pages/admin/dashboard.go       type Dashboard struct{ live.LiveComponent … }
handlers/pages/admin/dashboard.html
handlers/components/empty_state.go      type EmptyState struct{ live.Component … }
handlers/components/empty_state.html
```

```html
<!-- handlers/pages/admin/dashboard.html -->
<script setup>
  import EmptyState from "../../components/empty_state"
</script>
```

The live command registers each package's templates (`//go:embed *.html`
and `live.Files`). From then on the library is strict. Loading fails,
naming both paths, when:

- an `.html` has no struct of its name beside it;
- a component's template is somewhere else;
- a page isn't a component.

See the [reference](docs/reference.md#beside-the-struct).

Embed `live.LiveComponent` instead, and the component keeps its own state
and handles its own events:

```go
type CartItem struct {
	live.LiveComponent
	Item Product `live:",required"`
	Qty  int
}

func (c *CartItem) Inc(ctx context.Context) error { c.Qty++; return nil }
```

## Layouts

A layout is a component that embeds `live.Layout`. The page is its
`Children`.

```go
type Layout struct {
	live.Layout
	Title    string `default:"My app"`
	Children live.Node
}
```

```html
<!-- layout.html -->
<!doctype html>
<html>
<head><title>{{.Title}}</title></head>
<body>{{.Children}}</body>
</html>
```

With several layouts, a page names its own:
`func (*Dashboard) Layout() string { return "AdminLayout" }`.

## Loading after the first paint

`<Suspense>` is built in. It shows its fallback on the first paint, then
its content once the browser joins, so the components inside load their
data in `Init` without holding up the page. If the content fails, the
error slot shows instead.

```html
<Suspense>
  <OrdersTable />
  <slot:fallback><div class="skeleton"></div></slot:fallback>
  <slot:error><p>Couldn't load the orders.</p></slot:error>
</Suspense>
```

A method that returns `(string, error)` works anywhere in a template:
`{{.Total}}` shows the string. Its error fails the render, or shows the
error slot inside `<Suspense>`.

A method that takes a context, `Stats(ctx context.Context) (Stats, error)`,
is read the same way (`{{with .Stats}}`). The engine loads it once per
session, after the join inside `<Suspense>`, and `live.Reload(ctx, "Stats")`
loads it again. See [deferred values](docs/reference.md#deferred-values).

## Streams

A feed or a log can grow without bound. The browser keeps a
`live.Stream`'s items, and the server forgets them once they're sent.

```go
type Feed struct{ Posts live.Stream[Post] }

func (f *Feed) Mount() { f.Posts.Append(latest()...) }
```

```html
<ul>{{range stream .Posts}}<li id="post-{{.ID}}">{{.Text}}</li>{{end}}</ul>
```

## Browser code

A component's `<script setup>` runs for each instance, with `el`, `props`
and `onUpdate` in scope:

```html
<canvas></canvas>

<script setup>
  import { draw } from "./lib/chart.js";
  const chart = draw(el, props.points);
  onUpdate(() => chart.redraw(props.points));
</script>
```

React and Vue components work as islands. With the
[Vite plugin](docs/reference.md#islands), import one and use it as a tag:

```html
<script setup>import StarRating from "../islands/star-rating.vue"</script>

<StarRating :value=".Rating" @rate="Rate" />
```

An island's code is preloaded with the page, a navigation keeps an island
the next page also shows, and an island holds its last height until it
mounts, so pages don't flicker.

## In a go.laravel.com app

```sh
go get github.com/paulmanoni/laravel-go-liveview/laravel
```

```go
laravel.Options{Packages: []laravel.Package{livelaravel.New()}} // bootstrap/app.go
livelaravel.Live("/counter", &live.Counter{})                     // routes/web.go
```

Pages, layouts and components keep their `.html` beside their `.go`
struct (see [Beside the struct](#beside-the-struct)). `resources/views`
holds what isn't a component, such as the document the framework's views
use. Templates have the framework's view helpers. Live pages and plain
views share them. `route … false` gives a relative URL, and `can` takes
a permission name or a policy ability:

```html
<a href='{{route "orders.index" false}}'
   {{if request.RouteIs "orders.*"}}aria-current="page"{{end}}>Orders</a>
{{if can "orders.create"}}<button>New order</button>{{end}}
{{with session "status"}}<p role="status">{{.}}</p>{{end}}
{{user.Email}} · {{config.App.Name}} · {{shared "team"}}
```

`laravel live:dev` runs the app and registers your components and their
templates for you, and starts `npm run dev` unless Vite already runs. `laravel live:build` builds it the same way. Restart
`live:dev` after upgrading the library, so the new generator writes the
registration files.

## Tools

- `go install github.com/paulmanoni/laravel-go-liveview/cmd/live@latest`
  gives `live dev`, which builds and restarts on save, and registers
  components without `live.Register` lines.
- The VS Code extension in `editors/vscode` completes tags, props, fields,
  handlers and helpers (`request.` lists `RouteIs`, `Is`, `URL`…). Hover
  shows a helper's signature and docs. It also shows the startup errors
  as you type. Other editors can run `live lsp`.

## Examples

```sh
go run ./examples/counter    # events, components, slots
go run ./examples/cart       # live components
go run ./examples/feed       # a stream
go run ./examples/islands    # a Vue island and a layout
go run ./examples/search     # bind:
go run ./examples/table      # a live 1,000-row table
```

Sessions are held in memory on one server.
