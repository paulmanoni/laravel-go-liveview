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
- Status: early. Sessions are held in memory on one node.
