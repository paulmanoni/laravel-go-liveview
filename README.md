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
- `Children` gets the tag's content, and other attributes land on the
  root element.

Templates can also sit beside their structs, in any folder, pages
included: `dashboard.go` and `dashboard.html` side by side. The live
command registers them, and the library then holds every component to it
([reference](docs/reference.md#beside-the-struct)).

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

## In a go.laravel.com app

```sh
go get github.com/paulmanoni/laravel-go-liveview/laravel
```

```go
laravel.Options{Packages: []laravel.Package{livelaravel.New()}} // bootstrap/app.go
livelaravel.Live("/counter", &live.Counter{})                     // routes/web.go
```

Templates live in `resources/views`, each `.html` beside its `.go` struct,
and have the framework's view helpers (`route`, `csrfField`, `old`, `can`, `upper`, …).
`laravel live:dev` runs the app and registers your components for you;
`laravel live:build` builds it the same way.

## Tools

- `go install github.com/paulmanoni/laravel-go-liveview/cmd/live@latest`
  gives `live dev`, which builds and restarts on save, and registers
  components without `live.Register` lines.
- The VS Code extension in `editors/vscode` completes tags, props, fields
  and handlers, and shows the startup errors as you type. Other editors
  can run `live lsp`.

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
