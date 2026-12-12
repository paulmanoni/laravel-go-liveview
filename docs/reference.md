# Reference

Everything the [README](../README.md) leaves out: every option, rule and
edge case, by topic.

- [How it works](#how-it-works)
- [Events](#events)
- [Components](#components)
- [Live components](#live-components)
- [Component scripts](#component-scripts)
- [Streams](#streams)
- [Islands](#islands)
- [In a go.laravel.com app](#in-a-golaravelcom-app)
- [The live command](#the-live-command)
- [Editor support](#editor-support-vs-code)
- [Config](#config)
- [Event options](#event-options)
- [Navigation](#navigation)
- [Component rules](#component-rules)
- [Layouts](#layouts)
- [Component script rules](#component-script-rules)
- [Performance](#performance)
- [Browser and reconnects](#browser-and-reconnects)
- [Transports](#transports)

## How it works

1. **First request.** The page renders to plain HTML, so it works and can
   be indexed before any JavaScript runs.
2. **Connect.** The client script joins the page's session, which holds
   your struct: over HTTP, server-sent events or a websocket, picked by
   what the page uses (see [Transports](#transports)).
3. **Event.** `@click="Add(1)"` sends the event. The server calls
   `Add(ctx, 1)`, renders again and sends only the values that changed.
   The browser patches the DOM in place.

Lifecycle methods are optional, and each may leave out any argument and
the error:

```go
func (c *Counter) Mount(ctx context.Context, r *http.Request) error // before the first render
func (c *Counter) HandleParams(ctx context.Context, u *url.URL) error // after Mount, and on each patch
func (c *Counter) Title() string                                     // the page's <title>
func (c *Counter) Template() string                                  // template name; default "counter"
```

A method that has a built-in name but the wrong signature is an error at
startup, so it can't silently never run.

To show an error to the visitor, return `live.Errorf("…")`. Other errors
show a generic message, or the full text with `Config.Dev`.

## Events

```html
<button @click="Add(1)">+1</button>
<button @click="Delete(.ID)">Delete</button>          <!-- inside {{range}} -->
<form @submit="Save">…</form>                          <!-- sends the form's fields -->
<input name="q" @input.debounce.300ms="Search">        <!-- sends the field's value -->
<input name="title" @keydown.enter="Add">
<button @click="js.toggle('#menu')">Menu</button>      <!-- no round trip -->
```

```go
func (p *Page) Delete(ctx context.Context, id int) error           { … }
func (p *Page) Save(ctx context.Context, f struct{ Title string }) error { … }
```

- A handler is an exported method `func(ctx context.Context, args...) error`.
- `Handler(args)` passes arguments by position. Each argument is a
  template expression, evaluated when the page renders (`.ID`, `1`,
  `'text'`).
- Without `(…)`, a form sends its fields and an input sends its value.
  They bind to a struct argument by field name, or by a `live:"key"` tag.
- A missing handler or a wrong argument count fails when the page is
  registered, with the file, the line and a did-you-mean.

To bind an input to a field in both directions, use `bind:`. The field
needs the `live:"client"` tag, because it marks the field as writable
from the browser:

```html
<input bind:value.debounce.150ms="Query">
<input type="checkbox" bind:checked="ActiveOnly">
```

```go
type Search struct {
	Query      string `live:"client"`
	ActiveOnly bool   `live:"client"`
}
```

## Components

A component is a Go struct plus a template with the same name. Its
exported fields are its props.

```go
type Button struct {
	live.Component
	Variant  string `default:"secondary"`
	Children live.Node
}

var _ = live.Register[Button]() // optional with the live command
```

```html
<!-- button.html, beside the Button struct -->
<button class="btn btn-{{.Variant}}" type="button">{{.Children}}</button>
```

```html
<!-- counter.html -->
<script setup>
  import Card from "./components/card"
  import Button from "./components/button"
</script>

<Card :title=".Title">
  <Button variant="primary" class="sm" @click="Add(1)">+1</Button>
  <x-slot:footer>Updated {{.When}}</x-slot:footer>
</Card>
```

- A template imports each component it uses, by the path of its template
  without `.html`: relative (`./card`), or from the templates' root
  (`@/components/card`). `<Button>` then exists in that file only, so a file's
  imports list what it depends on.
- The import's name is the struct's name: `CartItem` for `cart_item.html`.
  A component may use its own tag without importing itself.
- Props are kebab case, so `MaxLen` is `max-len`. A plain attribute is a
  string converted to the field's type (`id="row-{{.ID}}"`). A `:`
  attribute is a template expression in the caller (`:title=".Title"`).
- `Children live.Node` receives the tag's children. Any other `live.Node`
  field is a named slot (`Footer` is `<x-slot:footer>`).
- Other attributes, such as `class` or `@click`, fall through to the
  component's root element.
- Mistakes fail when templates load, with the file, the line and a
  did-you-mean. That covers a tag without its import, an unused import,
  unknown props and slots, and missing required props.

### Beside the struct

Put each template beside the Go file that declares its struct, in any
folder. Pages are components too: embed `live.Component` for a page
without events of its own, `live.LiveComponent` for one with them.

```
handlers/pages/admin/dashboard.go     type Dashboard struct{ live.LiveComponent … }
handlers/pages/admin/dashboard.html
handlers/components/empty_state.go    type EmptyState struct{ live.Component … }
handlers/components/empty_state.html
```

```html
<!-- handlers/pages/admin/dashboard.html -->
<script setup>
  import EmptyState from "../../components/empty_state"
</script>
```

The live command (`laravel live:dev`, `live:build`) writes each package's
registration, which hands its templates over with `live.Files`:

```go
//go:embed *.html
var _liveFiles embed.FS

var _ = live.Files(_liveFiles)
```

Once one package does, the app is co-located, and strictly. Loading the
templates fails, naming both paths, when:

- an `.html` beside Go files has no struct of its name in that package;
- a component's template is in another folder, or in `Config.Templates`;
- a component has no template beside it;
- a page passed to `Page` doesn't embed `live.Component` or
  `live.LiveComponent`, or names another template with `Template()`.

`Config.Templates` then holds only what isn't a component, such as the
document the framework's views use. Relative imports work across
folders; `@/` is still `Config.Templates`. In `Config.Dev` the templates
are read from their folders, so an edit shows without a rebuild. Names
stay unique across the app: two structs named `Dashboard` are an error,
whatever their folders.

## Live components

Embed `live.LiveComponent` instead, and the component keeps its own state
in the session and handles its own events. An event in it re-renders that
component alone.

```go
type CartItem struct {
	live.LiveComponent
	Item Product `live:",required"` // a prop, set by the parent
	Qty  int                        // not passed in: the instance's own state
}

func (c *CartItem) Mount(ctx context.Context) error { c.Qty = 1; return nil }
func (c *CartItem) Inc(ctx context.Context) error   { c.Qty++; return nil }
```

```html
<!-- cart_item.html -->
<div class="line">{{.Item.Name}} × {{.Qty}} <button @click="Inc">+</button></div>
```

```html
{{range .Items}}<CartItem key="{{.ID}}" :item="." />{{end}}
```

- `Mount(ctx)` runs once, before the first render. `Update(ctx)` runs when
  the parent passes props that differ from last time.
- Inside `{{range}}` each instance needs a `key`. An instance whose key or
  place disappears is dropped.
- `live.Emit(ctx, "removed", c.Item.ID)` tells the parent:
  `<CartItem @removed="Remove">` calls the parent's `Remove(ctx, id int)`.

## Component scripts

A component's browser code goes below its markup. `<script setup>` runs
for each instance when it appears; a plain `<script>` runs once per page.

```html
<!-- sparkline.html, beside the Sparkline struct -->
<canvas width="120" height="32"></canvas>

<script setup>
  import { drawSparkline } from "./lib/sparkline.js";

  const chart = drawSparkline(el, props.points);
  onUpdate(() => chart.redraw(props.points));
  onDestroy(() => chart.dispose());
</script>
```

```html
{{range .Products}}<Sparkline key="{{.ID}}" :points=".Sales" />{{end}}
```

- Setup runs on the first load, and again for each instance an event adds.
  `onUpdate` runs after a patch changes the instance, `onDestroy` when a
  patch removes it.
- `props` is the component's props as JSON, kept current: `Points` is
  `props.points`, or the field's `json` name.
- `push("Select", { id })` sends an event, like `@click`.
- The page downloads a component's script the first time it shows that
  component, and never inlines it, so a strict CSP needs no nonces.
- Mistakes fail when templates load: `{{.Points}}` inside a script,
  `props.piont`, `push("Selct")`, or Vue's `onMounted`.

### With Vite

With the [Vite plugin](#islands) set up, set `live.Config{Vite: true}`.
Component scripts are then built by Vite: npm packages,
`<script setup lang="ts">`, and islands you import.

```html
<!-- product_card.html -->
<div>
  <h3>{{.Name}}</h3>
  <StarRating :value=".Rating" load="visible" @rate="Rate" />
</div>

<script setup lang="ts">
  import StarRating from "../islands/star-rating.vue";
  import { Chart } from "chart.js";
</script>
```

- The `StarRating` tag exists only in components that import it. Anywhere
  else it is an error that names the import to add.
- Each component's script and each imported island is its own chunk. A
  page downloads them only when it shows that component or island.

### Types

`live types` generates a `.d.ts` file per component in `.live/types`. Each
file holds `Props` (from the Go struct), `Root` (the root element's type)
and `Events`. To get full TypeScript IntelliSense, move setup into a file
next to the template:

```html
<canvas width="120" height="32"></canvas>
<script setup src="./sparkline.ts"></script>
```

```ts
// sparkline.ts
import type { Setup } from "../../.live/types/sparkline";

export default (({ el, props, onUpdate }) => {
  const ctx = el.getContext("2d"); // el is an HTMLCanvasElement
  onUpdate(() => ctx?.fillText(props.title, 0, 16));
}) satisfies Setup;
```

`.ts` needs the Vite plugin. Without Vite, write `sparkline.js` and
type it with a `/** @type {import("../../.live/types/sparkline").Setup} */`
comment. The template still checks the file's `props.x` reads when it
loads.

## Streams

A feed, a chat or a log can grow without bound. Make it a `live.Stream`:
the browser keeps the items, and the session drops them once they're sent.

```go
type Feed struct{ Posts live.Stream[Post] }

func (f *Feed) Mount() { f.Posts.Append(latest()...) }

func (f *Feed) Remove(ctx context.Context, id int) error {
	f.Posts.Delete(fmt.Sprint("post-", id))
	return nil
}
```

```html
<ul>{{range stream .Posts}}<li id="post-{{.ID}}">{{.Text}}</li>{{end}}</ul>
```

- Each item needs an `id` on its first element. `Delete` takes that id.
  Appending an item whose id the browser already holds replaces it in place.
- The methods are `Append`, `Prepend`, `Delete(id)`, `Reset(items...)` and
  `Limit(n)`. With a limit, the browser keeps at most n items and drops
  them from the far end.
- After a reconnect, the browser keeps the items it has.

## Islands

An island is a client component, written in React or Vue, inside a live
page. It renders in the browser, and the server sends it props. In a
go.laravel.com app, the component file is the whole setup:

```text
resources/views/live/
  rating.go     type Rating struct{ Stars int `live:"client"` }
  rating.html   <island:stars :max="5" bind:stars="Stars" @submit="Submit" />
  stars.jsx     export default function Stars({ max, stars, onStarsChange, onSubmit }) { … }
```

Once, add the plugin and load the app's scripts in the live layout:

```sh
npm i -D github:paulmanoni/laravel-go-liveview react react-dom   # or vue
```

```js
// vite.config.js
import live from "laravel-go-liveview/vite";
export default { plugins: [laravel({ input: ["resources/js/app.js"] }), live()] };
```

```html
{{vite "resources/js/app.js"}} {{.Script}}   <!-- in the live layout's <head> -->
```

- `stars.jsx` is `<island:stars>`, and `DatePicker.vue` is
  `<island:date-picker>`. Each island is its own chunk, fetched only when
  a page shows it.
- Props are the framework's own: `bind:stars` gives a React component
  `stars` and `onStarsChange(value)`, and a Vue component
  `v-model:stars` (`defineModel("stars")`). `@submit` is `onSubmit` in
  React and `emit("submit")` in Vue. The field a bind writes needs the
  `live:"client"` tag.
- Templates are checked against the file when they load: an unknown
  island, prop or event, or a `bind:` the component can't write back, is
  an error with a did-you-mean.

### Loading and fallback

The tag's children render on the server and show until the island
mounts. `load="visible"` or `load="idle"` delays loading the island;
`class` and `style` go on its element, so you can reserve its space:

```html
<island:chart :data=".Sales" load="visible" class="h-64">
  <p>Loading chart…</p>
</island:chart>
```

Islands don't flicker:

- Without a fallback, an island holds the height it last had on that page
  (kept for the browser session) until it mounts.
- A navigation keeps an island the next page shows too, also once its
  `<Suspense>` content arrives: the same mounted component hears the new
  page's props, instead of mounting again. So it must follow its props
  (a Vue `watch`, not a value copied once into a `ref`).
- With `IslandAssets` set, a `<link rel="modulepreload">` before the island
  fetches its code with the page. livelaravel reads them from the Vite
  build, or in dev from `public/live-islands.json`, which the Vite plugin
  writes (add it to `.gitignore`).
- A React island's first render is synchronous (the Vite plugin passes
  `flushSync`), so the fallback and the component swap in one frame.

### Islands without Vite

Register the island yourself, with the adapter from `/_live/`:

```html
<island:week :days=".Days" bind:picked="Picked" @book="Book" />

<script type="module">
  import { createApp, h, reactive } from "vue";
  import { vueIsland } from "/_live/vue.js";
  Live.island("Week", vueIsland({ createApp, h, reactive }, Week));
</script>
```

React works the same way through `/_live/react.js`. A bound prop arrives
as a controlled value: `bind:stars` gives the component `stars` and
`onStarsChange(value)`.

```js
import { createElement } from "react";
import { createRoot } from "react-dom/client";
import { reactIsland } from "/_live/react.js";
Live.island("Stars", reactIsland({ createElement, createRoot }, Stars));
```

`Live.lazyIsland("Chart", () => import("./chart.js"))` fetches the
island's code only when a page shows it. For any other library, register
a function that mounts the island and returns how to update and remove it:

```js
Live.island("Stars", (el, props, live) => {
  // render into el; live.set("stars", n) writes a bound field
  return { update(props) { /* render again */ }, destroy() { /* clean up */ } };
});
```

## In a go.laravel.com app

```sh
go get github.com/paulmanoni/laravel-go-liveview/laravel
```

```go
// bootstrap/app.go
laravel.Options{
	Packages: []laravel.Package{livelaravel.New()}, // templates in resources/views
}

// routes/web.go
livelaravel.Live("/counter", &live.Counter{})
```

Templates are read from `resources/views`, in any folder. Here each page
and component sits in `live/`, with its `.html` next to its `.go` struct:

```text
resources/views/live/
  counter.go    type Counter struct{ Count int }        (a page)
  counter.html  <h1>{{.Count}}</h1> <Data title="Hi" />, importing ./data
  data.go       type Data struct{ live.Component; Title string }
  data.html     <p>{{.Title}}</p>
```

```sh
laravel live:dev
```

- `laravel live:dev` is `laravel dev` with every component registered for
  you. There are no `live.Register` lines and no generated files. It also
  rebuilds when a `.go` file under `resources/` changes, and Ctrl+C stops
  both the dev server and your app.
- `laravel dev` runs the app's `npm run dev` (Vite, for islands and
  component scripts). Without the laravel CLI, live:dev runs it itself
  when `package.json` has a `dev` script and no Vite dev server answers at
  `public/hot`; Ctrl+C stops it too.
  Everything `laravel dev` starts (air, a queue worker) builds with the
  components registered, so `.air.toml` needs nothing.
- In a module that requires vuka, whose `go` shim builds with an overlay
  of its own, both commands write the registrations as
  `zz_live_register.go` files in the packages instead. Commit them: any
  build, `air` and `go test` included, then registers the components.
- `laravel live:build -o bin/app` is `go build` with the same
  registration, for the binary you deploy. It runs `npm run build` first
  (`-no-assets` skips it), so a `public/` package that embeds the build
  (`//go:embed all:*`) carries the current assets. Pass that FS as
  `Config.Public` and the binary needs neither `public/` nor Node on the
  server:

  ```go
  livelaravel.New(livelaravel.Config{Templates: resources.Views, Vite: true, Public: public.FS()})
  ```
- Pages are ordinary framework routes, so `.Name`, `.Middleware` and
  `route:list` work, and pages and events run through the web middleware.
  Inside `route.Prefix` or `route.Group`, use
  `route.Get("/orders/{order}", livelaravel.Page(&OrderShow{}))`.
- An Inertia visit to a live page (a `<Link>`, or the redirect after an
  Inertia form such as a sign-in) loads it in full: the page answers
  409 with `X-Inertia-Location`.
- `livelaravel.Request(ctx)` returns the framework request, with its
  session and user. A page's socket only joins from the browser session,
  and signed-in user, that rendered it.
- Templates have the framework's view helpers, as its own views do:
  `{{route "orders.show" "order" .ID}}`, `{{url "/about"}}`,
  `{{csrfField}}`, `{{old "name" .Name}}`, `{{error "name"}}`,
  `{{if auth}}`, `{{with user}}`, `{{if can (updatePost .)}}`,
  `{{feature "billing_v2"}}`, `{{.Name | upper}}`, `{{date "Jan 2" .At}}`,
  `{{forHumans .At}}` and the list helpers. They read the page's request
  on the first render and each message's own request on events, as do `{{head "Orders"}}`
  and `{{dump .Order}}` (with `APP_DEBUG`). Live's own `json` and `list`
  stay. Your `Funcs` win.
- `{{request}}` is the framework request, as Laravel's `request()`:
  `{{if request.RouteIs "orders.*"}}`, `{{if request.Is "admin/users*"}}`,
  `{{request.URL.Path}}`. `{{if can "orders.edit"}}` takes a permission
  name and asks the signed-in user's `Can(string) bool`; a guest has
  none. `{{route "orders.show" "order" .ID false}}` is the path alone, as
  Laravel's `route(name, [], false)`. All work in the app's plain views too.
- Values a middleware shares with `view.Share(r, "team", team)` read as
  `{{with shared "team"}}{{.Name}}{{end}}`, fresh on every event, so a
  layout's menu or flash messages need no page field.
- The app's own helpers go in `ContextFuncs`, which also registers them
  for its plain views, so one set serves both:

  ```go
  livelaravel.New(livelaravel.Config{
      ContextFuncs: func(ctx context.Context) template.FuncMap {
          return template.FuncMap{
              "perm": func(p string) auth.Ability[models.User] { return policies.Perm(p) },
          }
      },
  })
  ```

  `{{if can (perm "users.edit")}}`. Read the request from `ctx` inside
  each helper, not before returning the map.
- `APP_DEBUG` turns on template reloading and full error text.
- `go run ./laravel/example serve` runs the example. It needs an `APP_KEY`;
  then open `http://localhost:8000`.

### Auth and services in every callback

An event, a patch and `Connected` each run as a request to the page's
route: its middleware run first, on any transport. So page code reads
the user, the services and the session as a controller does:

```go
type Levels struct {
	Rows   []models.Level
	levels *catalog.Levels // injected from the app's services
}

func (p *Levels) Delete(ctx context.Context, id int) error {
	r := livelaravel.Request(ctx) // this message's request
	if err := auth.Authorize(r, policies.DeleteLevel(id)); err != nil {
		return err
	}
	r.Session().Flash("status", "Deleted") // saved when the message ends
	return p.levels.Delete(ctx, id)
}
```

```go
livelaravel.New().Services(func(ctx context.Context) any { return services.From(ctx) })
```

- The route's middleware guard every message, not only the first load:
  a user who signed out, or lost a gate, is sent where the middleware
  say (the sign-in page, a 403).
- `livelaravel.Request(ctx)` has the route's parameters, and what the
  route's middleware put on the context is there.
- `Services` names where your services come from. A page's or
  component's field whose type is a services value, or one of its
  fields' types, is filled before `Mount` and `Init` and again for each
  message; unexported fields too. The user and the session stay on
  `ctx`.
- Work the engine starts in the background, such as `Connected` after a
  navigate, runs through `laravel.Background`: shutdown waits for it,
  and its errors are reported.
- On a websocket, a session the message saves keeps its cookie; a
  sign-in or sign-out changes the page's owner, and the page reloads.

## The live command

```sh
go install github.com/paulmanoni/laravel-go-liveview/cmd/live@latest
live dev
```

`live` wraps the go command and registers every component through a build
overlay, so the `live.Register` lines are optional. Nothing is written
into your project.

- `live dev` runs `laravel dev` in a go.laravel.com app. In any other
  project it builds your app and restarts it on save.
- `live build`, `run`, `test`, `vet`, `install` and `list` run the same go
  command with the overlay.
- `live overlay` prints the overlay file, for
  `GOFLAGS=-overlay=$(live overlay)` in scripts and CI.
- `live clean` removes this project's overlay.
- `live types` writes TypeScript types for component scripts into
  `.live/types` (gitignored), and `live dev` keeps them current from then
  on. See [Types](#types).

## Editor support (VS Code)

```sh
go install github.com/paulmanoni/laravel-go-liveview/cmd/live@latest
cd editors/vscode && npm install
```

In VS Code, run **Developer: Install Extension from Location…** and pick
`editors/vscode`. The extension gives you:

- completion for component tags (adding the import) and their props,
  events, handler names, `{{.Fields}}` (inside `{{range}}`, the item's
  fields, also for `range stream`), template functions and keywords;
- hover and go-to-definition, from the template to the Go code;
- in `<script setup>`: the keys of `props` with their types, handler names
  in `push("…")`, and the names in scope;
- the load-time errors as you type, plus `range stream` over a field that
  isn't a `live.Stream`, and `range` over one that is.

Other editors can run `live lsp` as an HTML language server.

## Config

| Field | Default | Meaning |
|---|---|---|
| `Templates` | required | an `fs.FS`; every `*.html` file is parsed |
| `Funcs` | none | extra template functions; they win over the two below |
| `PureFuncs` | none | functions whose result depends on their arguments only: a part calling them is still skipped while its values don't change |
| `ContextFuncs` | none | `func(ctx) template.FuncMap`: functions that need the render's context (the page's request, or each message's on events); livelaravel registers them for the app's plain views too |
| `Layout` | the one component embedding `live.Layout`, else a minimal document | the component that wraps a page on its first render (see below) |
| `Prefix` | `/_live` | where `Runtime()` is mounted |
| `SessionTTL` | 1 minute | how long a session waits for its browser to join, or to rejoin |
| `ErrorText` | `PublicError` text, else a generic message | the text a visitor sees for a failed event |
| `Dev` | false | re-parses templates on every render and shows full errors |
| `Owner` | none | ties a page's socket to whoever rendered it (the Laravel package sets it to the session and user) |
| `NoTracking` | false | turns off skipping unchanged parts (see Performance) |
| `Transport` | by use | pins `"websocket"`, `"sse"` or `"http"` (see Transports) |
| `SameRoute` | same path | `func(a, b *url.URL) bool`: which addresses patch instead of navigate |
| `Within` | none (livelaravel: the page's route) | runs each callback after the first render inside a request to the page's address; returns where to send the browser when that request answers instead |
| `Go` | a goroutine (livelaravel: `laravel.Background`) | runs work the engine starts in the background, such as `Connected` |
| `Inject` | none (livelaravel: `Services`) | fills a page's or component's dependencies before `Mount`/`Init` and on each callback |

## Event options

- Modifiers: `prevent`, `stop`, `self`, `once`, `debounce.300ms`,
  `throttle.300ms`, and keys (`enter`, `escape`, `space`, `tab`, arrows,
  `delete`, `backspace`, single letters).
- Events: `click`, `dblclick`, `submit`, `change`, `input`, `keydown`,
  `keyup`, `focus`, `blur`, `mouseenter`, `mouseleave`. `lv:click` is an
  alias of `@click`.
- Client commands: `js.show`, `js.hide`, `js.toggle`, `js.focus` (each
  takes a selector), `js.addClass` / `js.removeClass` (a selector and a
  class), `js.dispatch` (a selector and an event), `js.navigate` (a URL).
  You can chain several, then a handler:
  `@click="js.hide('#menu'); Save"`.
- `live.Push(ctx, live.Command{...})` runs the same commands from a handler.
  `live.PushPatch(ctx, url)` and `live.PushNavigate(ctx, url)` move like an
  `lv-navigate` link (see [Navigation](#navigation)).
- While an event is in flight, its element has `aria-busy="true"` and the
  `lv-busy` class.

## Navigation

Put `lv-navigate` on a link, a GET form or any element around them, such
as the layout's `<body>`, and moving between pages needs no page load:

```html
<nav lv-navigate>
  <a href="/users?page={{.Next}}">Next</a>   <!-- same page: a patch -->
  <a href="/orders">Orders</a>              <!-- another live page: a navigate -->
</nav>
```

```go
func (p *Users) HandleParams(u *url.URL) { p.Page, _ = strconv.Atoi(u.Query().Get("page")) }
```

- **Patch:** on a page with `HandleParams`, an address with the page's
  path keeps the page and its state. `HandleParams` runs, and only what
  changed is sent; the route's middleware doesn't run again. The address
  changes once the reply is applied. A page without it is navigated to.
- **Navigate:** another live page that loads no script or style this one
  lacks is fetched in place; its route's middleware runs as on any
  request. The page's root is swapped in whole, and the layout around it
  is morphed: its nodes stay, so a sidebar keeps its scroll and an input
  its text. The new page renders into the session the browser already
  has, whatever its transport, so the reply is a diff like an event's:
  markup the browser was sent before (a page header, a table's rows)
  costs only its values. The layout comes as its changes from the last
  navigate (a new title, a moved `aria-current`), or whole on the first.
  The old page's live components go and the new page's mount, as on a
  load; a page needing another transport gets a session of its own.
  Anything else is a full load.
- Back and forward work, and restore the scroll position.
  `lv-navigate="replace"` replaces the history entry; `lv-navigate="off"`
  opts a link out. Modified clicks, `target` and `download` keep the
  browser's behaviour.
- While a navigate takes over 150 ms, `<html>` has the `lv-navigating`
  class and a 2px `.lv-progress` bar shows.

### Page transitions

A navigation fades the page out and the next one in. Name another
transition with `lv-transition`, on the page's top element or anything
around it in the layout, and write its classes as for Vue's
`<Transition>`:

```html
<main lv-transition="slide">…</main>

<style>
  .slide-enter-active, .slide-leave-active { transition: all .2s ease }
  .slide-enter-from { opacity: 0; transform: translateX(16px) }
  .slide-leave-to { opacity: 0; transform: translateX(-16px) }
</style>
```

- The classes are `NAME-leave-from`, `-active`, `-to` on the old page while
  the next one loads, then `NAME-enter-from`, `-active`, `-to` on the new.
- JavaScript hooks instead of classes:
  `Live.transition("slide", { leave(el, done) { … }, enter(el, done) { … } })`
  (or return a promise).
- `lv-transition="none"` turns it off. The default, `lv-page`, is off when
  the user prefers reduced motion; restyle it with `.lv-page-enter-active`
  and the rest.

## Loading after the first paint

A page's `Connected(ctx)` runs once, when its browser joins, and what it
changes is sent as a patch. Load slow data there, and show a placeholder
until it arrives:

```go
func (p *Report) Connected(ctx context.Context) error {
	rows, err := slowQuery(ctx)
	p.Rows, p.Loaded = rows, true
	return err
}
```

```html
{{if .Loaded}}{{range .Rows}}…{{end}}{{else}}<div class="skeleton"></div>{{end}}
```

It doesn't run again when a dropped connection rejoins.

### Suspense

`<Suspense>` is built in, so it needs no import. On the first paint it
shows its fallback. Once the browser joins, the page renders again with
the content, so the components inside run their `Init` only then. Each
component loads its own data, and the page needs no `Loaded` flag.

```html
<Suspense>
  <OrdersTable />
  <slot:fallback><div class="skeleton"></div></slot:fallback>
  <slot:error><p>Couldn't load the orders.</p></slot:error>
</Suspense>
```

If the content fails, the error slot shows instead: a component's `Init`
returned an error, or a method returned one. A method that returns
`(string, error)` shows its string (`{{.Total}}`) and fails on its error.
The error is logged. Without an error slot, the page fails as it would
without Suspense.

- The fallback stays invisible for its first 200ms, keeping its space:
  content that loads sooner replaces it without a flash of skeleton.
- Slots are spelled `<slot:name>` or `<x-slot:name>`. Without a fallback,
  nothing shows until the join.
- Suspense blocks nest, and a component's template can use them.
- Outside a live page, such as in a plain view, the content renders at
  once.

### Deferred values

A method that takes a `context.Context` and returns a value and an
error is read in the template as a field. Inside `<Suspense>` it runs
after the browser joins.

```go
func (p *Dashboard) Stats(ctx context.Context) (Stats, error) {
	return loadStats(ctx, p.UserID)
}
```

```html
<Suspense>
  {{with .Stats}}<p>{{.Users}} users</p>{{end}}
  <slot:fallback><div class="skeleton"></div></slot:fallback>
  <slot:error><p>Couldn't load the stats.</p></slot:error>
</Suspense>
```

The value is loaded once per session and kept across events. To load it
again, call `live.Reload` in a handler:

```go
func (p *Dashboard) Refresh(ctx context.Context) error {
	live.Reload(ctx, "Stats") // no names: all of them
	return nil
}
```

- The page's deferred values load in parallel after the join. A
  component's load when it renders.
- An error shows the nearest error slot and isn't kept, so the next
  render tries again. A panic is an error.
- Outside `<Suspense>` the method runs during the render, so it delays
  the first paint.
- A stateless component's values are kept per place and props: other
  props load them again.
- Read it as `.Stats` or `$.Stats`; a value in a variable (`$p.Stats`)
  isn't deferred.
- The page must be one `Page` names, or a registered component. Methods
  run concurrently, so they shouldn't write the struct.

## Component rules

- `default:"…"` sets a prop's default, and `live:",required"` makes it
  required. An `Init()` method runs before props are set.
- An empty `live.Node` is false in `{{if}}`. Slots render with the
  caller's dot.
- Fallthrough: `class` is appended to the root element's, and other
  attributes replace. With several root elements, mark one with `attrs`.
  An attribute the root element can't take is an error, unless the struct
  has a `live.Attrs` field to collect it. `on*` attributes never fall
  through.
- Pages sit in any folder except a `components` one, named by their base
  name. Beside Go files, an `.html` is a page only if a struct there owns
  it (`counter.html` and `Counter`) or it defines templates, as a layout
  does; other views are left alone. Elsewhere, a template that fails to
  load and imports no component (like an Inertia `app.html`) is skipped,
  and routing it as a live page reports its error at startup.
- Imports: a page may hold a `<script setup>` of imports only, of
  components and (with the Vite plugin) islands. With the
  Vite plugin, an `@/` path that is no template is left to Vite's alias. Slot
  content uses the imports of the file it's written in. An `<x-card>` tag
  is an error that names the import to add.
- A page file is the template of the page it's named after, so
  `counter.html` belongs to `Counter` and `order_edit.html` to
  `OrderEdit`. As in html/template, its `{{define}}`s are templates of
  their own, and the text outside them is the page: a page may render a
  layout with `{{template "layout" .}}` and define its blocks. A file of
  `{{define}}`s alone (layouts, partials) is no page. Other top-level
  templates are pages too.
- Everything html/template parses works, and stays right as events
  change the data: `{{template}}`, `{{block}}`, variables and `=`,
  `{{break}}`/`{{continue}}`, `{{else if}}`/`{{else with}}`, ranging over
  ints and iterator funcs, `{{- trim -}}`, comments, and literal braces
  for Vue (`` {{`{{ x }}`}} ``). A `<Tag>` inside an action, a
  `<script>`, a `<style>` or a `<textarea>` is not a component.
- A partial called with any dot (`{{template "row" .}}` inside a
  `{{range}}`) may hold components, slots, `@events` and the context
  functions; its `.` and `$` are the call's data, as in Go. A component's
  template may hold `{{define}}`s and `{{block}}`s too, and a prop takes
  any pipeline (`:items="slice .Rows 0 3"`).
- A page in a folder also answers to its dotted path, as the framework's
  views do: `{{template "posts.teaser" .}}` renders `posts/teaser.html`.
  `dict` passes several values: `(dict "Post" . "Compact" true)`.
  `{{dump .}}` writes a value as Go does, with `Config.Dev` only.
- Field typos are caught when the templates load: `{{.Titel}}` in a
  page's or a component's template (on its own dot or `$`) is
  "OrderShow has no field or method Titel (did you mean Title?)". With
  `Config.Dev` it stops the app; without it, it is logged as a warning.
  Paths through maps, interfaces and `{{range}}`/`{{with}}` bodies are
  left to the render.
- A live component's template is one element. DOM events on its tag
  (`@click`) are refused, because they belong inside its template. Events
  in slot content still go to the caller.
- An event that a parent doesn't handle with `@name` is ignored.

## Layouts

A layout is a component that embeds `live.Layout`. Its template is a
whole document. The page is its `Children`, and its `Title`, if it has
one, is the page's `Title()`.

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
<body><Nav />{{.Children}}</body>
</html>

<script setup>import Nav from "@/components/nav"</script>
```

- The one layout is used without config. With several, `Config.Layout`
  names the one pages use, like `"AppLayout"`, and a page with a
  `Layout() string` method picks its own:
  `func (*Dashboard) Layout() string { return "AdminLayout" }`. A name
  that is no layout fails when the page is routed, with a did-you-mean.
- A layout's `Init(ctx)` gets the request's context, so it can read the
  signed-in user (in a go.laravel.com app, `livelaravel.Request(ctx)`).
- live's scripts go in `<head>` before the layout's own, after an import
  map. A layout's `<script>` tags stay where they are; its `<script
  setup>` holds imports only.
- The layout renders once, on the first load; events re-render the page.

A component can embed another instead of `live.Component`: it renders its
own template, then the embedded component's around it, as its
`Children`. A kit's layout extends that way:

```go
type Layout struct {
	kit.Layout                       // kit.Layout embeds live.Layout
	Title      string `default:"My app"`
	Children   live.Node
}
```

```html
<!-- layout.html: rendered as <kit.Layout><Card>…</Card></kit.Layout> -->
<Card :title=".Title">{{.Children}}</Card>
```

- Fields of the same name and type as the embedded component's props
  (`Title`) pass down to it. Its defaults apply too.
- The embedded component's root element takes the caller's attributes.
- A layout another layout embeds is never picked on its own. The embedded
  component also still works as a tag: `<Shell title="…">…</Shell>`.

## Component script rules

- In scope in `<script setup>`: `el` (the root element), `props`,
  `onMount(fn)` (a function it returns runs on destroy), `onUpdate(fn)`,
  `onDestroy(fn)`, `onDisconnect(fn)`, `onReconnect(fn)`
  and `push(event, args)`. Variables belong to the instance.
- Setup needs one root element, the one attributes fall through to.
- Imports at the top of setup are hoisted into the module. Without Vite,
  relative imports of `.js` files resolve beside the template and are
  served under `/_live/f/`; a package name needs an import map in the
  layout. The plugin's `views` option (`resources/views`) is where it
  looks for templates.
- A patch leaves the attributes a script set on its root element. Mark
  the root `lv-ignore` when the script owns its children too.
- A script with `src`, a non-JavaScript `type`, or `inline` stays in the
  HTML. Scripts in page templates and the layout are not moved.
- A component has at most one `<script setup>` and one plain `<script>`.

## Performance

These are measured on a 1,000-row table where one cell changes.

| | |
|---|---|
| Bytes sent | about 70 |
| Server time per event | 1.7 ms |
| Memory per open tab | about 140 KB, of which 44 KB is the rows' own data |

- **Patches.** Templates render to trees. The static markup is sent once
  per connection, then only the values that changed. Loops send keep,
  skip, move and new-item steps. Long strings are sent once and then
  referred to by id, or patched by tokens when they change a little. Each
  live component has its own tree, so an event in one sends nothing for
  the others.
- **Keys.** Give list items an `id` (or `key`) on their first element. A
  reordered list then moves its items instead of sending them again.
- **Memory.** The server keeps no rendered HTML. What the browser holds is
  kept as hashes, and the static markup is kept once per process.
- **Skipped parts.** Each `if`, `with` and `range`, and each item of a
  range, is skipped on an event when the fields it reads haven't changed.
  A part that calls a method, a template or one of your functions always
  runs. Tests, and runs with `LIVE_VERIFY=1`, render in full after each
  event and fail if a skip was wrong. `Config.NoTracking` turns skipping
  off.

## Browser and reconnects

- The browser morphs only the components whose trees changed. Don't
  change the DOM inside a live page from other JavaScript, except under an
  element marked `lv-ignore`.
- When the socket drops, the client joins again with backoff. The server
  keeps the session for `Config.SessionTTL` and sends every tree as it now
  is. Events made while offline are sent after the client rejoins. If the
  session is gone, after a server restart for example, the page reloads.

## Transports

Every transport carries the same messages and the same diffs; the server
keeps what the browser holds, and versions on each patch let the browser
ask for every tree again if a reply went missing.

| The page has | Transport |
|---|---|
| live components | websocket; if it can't open, SSE, retrying the websocket in the background |
| a `Connected` hook | SSE for what the server sends unasked, HTTP POST for events |
| neither | HTTP POST: each event's reply carries its diff |

- `Config.Transport` pins one. A proxy that holds back server-sent events
  falls back to long polling.
- Messages go one at a time. A POST that fails is sent again with its
  ref, and the server answers it from its last reply instead of running
  the handler twice.
- POSTs need a same-origin `Origin` and a JSON body, and pass the same
  owner check as the socket. The client sends the `XSRF-TOKEN` cookie as
  `X-XSRF-TOKEN`, as Axios does.
- Runtime serves them under `Prefix`: `POST /s/{id}`, `GET /s/{id}/events`
  and `GET /s/{id}/poll`.
