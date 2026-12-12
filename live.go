// Package live serves LiveView-style pages from any Go web program.
//
// A page is a Go struct rendered by an html/template: its exported
// fields are state and its exported methods are events. The first
// request renders plain HTML; the browser then joins over a websocket,
// and every event re-renders the page on the server and sends the
// browser only what changed.
//
//	type Counter struct{ Count int }
//
//	func (c *Counter) Add(ctx context.Context, n int) error { c.Count += n; return nil }
//
//	lv, _ := live.New(live.Config{Templates: os.DirFS("views")})
//	mux.Handle("/counter", lv.Page(func() any { return &Counter{} }))
//	mux.Handle("/_live/", lv.Runtime())
package live

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"net/http"
	"net/url"
	"reflect"
	"sort"
	"strings"
	"sync"
	"time"
)

// Mounter is implemented by a page that loads its state from the
// request before the first render. Mount may leave out the context, the
// request or the error: see hooks.
type Mounter interface {
	Mount(ctx context.Context, r *http.Request) error
}

// Templater names the template a page renders. Without it, a page of
// type *Counter renders the template named "counter".
type Templater interface {
	Template() string
}

// Config configures an Engine.
type Config struct {
	// Templates holds the pages' templates; every *.html file is parsed.
	Templates fs.FS

	// Funcs are added to the templates' function map. A part of a page
	// that calls one runs on every render (see PureFuncs).
	Funcs template.FuncMap

	// PureFuncs are added like Funcs, for functions whose result depends
	// on their arguments only, such as formatting: a part that calls
	// them is still skipped while its values don't change.
	PureFuncs template.FuncMap

	// ContextFuncs makes functions that need the render's context, such
	// as a CSRF token or the signed-in user: a render calls them as
	// ContextFuncs(ctx) returns them, with the page request's context on
	// the first render and the socket's on events. Where a template
	// can't tell its render (a {{template}} called with another dot than
	// the page's or component's), they get context.Background(). Funcs
	// win over PureFuncs and ContextFuncs of the same name.
	ContextFuncs func(ctx context.Context) template.FuncMap

	// Layout names the component that wraps a page on its first render,
	// like "AppLayout": one embedding live.Layout. Empty uses the one
	// component that does, else a minimal built-in document. The page is
	// its Children, the page's Title() its Title (if it has one), and the
	// page's scripts go in its <head>, before its own (after an import
	// map). Its own scripts stay where they are. Empty uses the component Layout if there
	// is one, else a minimal built-in document.
	Layout string

	// Prefix is where Runtime is mounted; "/_live" when empty.
	Prefix string

	// SessionTTL is how long a rendered page waits for its browser to
	// join before its state is dropped; 1 minute when zero.
	SessionTTL time.Duration

	// ErrorText decides the text a visitor sees for a failed event.
	// Nil shows PublicError messages and a generic text for the rest.
	ErrorText func(error) string

	// Dev re-parses templates on every render.
	Dev bool

	// NoTracking renders every part of a page on each event. By default
	// a part whose values haven't changed since the browser got it is
	// skipped (see docs/reference.md).
	NoTracking bool

	// Vite says the app's Vite build includes the laravel-go-liveview
	// plugin, which builds component scripts: they may then use
	// TypeScript, npm packages and imported islands, and the engine
	// doesn't serve them itself.
	Vite bool

	// IslandAssets are the files an island loads, for the
	// <link rel="modulepreload"> written before it: the browser then
	// fetches its code with the page, not once the app's script runs.
	// livelaravel reads them from the Vite manifest.
	IslandAssets func(name string) []string

	// Public is the app's public directory, embedded (//go:embed all:*
	// in public/), for a binary deployed without it: livelaravel reads
	// the Vite manifest from it when public/ has no build or dev server.
	Public fs.FS

	// Owner names who a request comes from, such as a session id plus a
	// user id. A page's socket joins only from a request with the same
	// owner as the request that rendered it. Nil accepts any owner.
	Owner func(r *http.Request) string

	// Transport pins how browsers reach their sessions: "websocket",
	// "sse" (server-sent events plus HTTP POST) or "http" (POST only).
	// Empty picks by use: a page with live components uses the
	// websocket, one with a Connected hook SSE, any other HTTP; a
	// websocket that can't open falls back to SSE. Diffs are the same on
	// every transport.
	Transport string

	// SameRoute reports whether two URLs are the same route, so going
	// from one to the other keeps the page (a patch, see HandleParams).
	// Nil compares paths only: /users?page=2 patches /users, /users/8
	// is a navigate from /users/7.
	SameRoute func(a, b *url.URL) bool

	// Within runs each callback after the first render (an event, a
	// patch, Connected) inside a request to the page's address, as the
	// host builds one: its middleware, its services, its signed-in user.
	// base is the transport's request (the POST, or the websocket's
	// upgrade), w its response (nil on a websocket), u the page's
	// address. Within calls run with that request's context; when the
	// request answers before reaching the page (a redirect to sign in, a
	// 403), it doesn't, and returns where the browser goes instead. Nil
	// runs callbacks on the transport's own context.
	Within func(w http.ResponseWriter, base *http.Request, u string, run func(ctx context.Context)) (visit string)

	// Go runs work the engine starts in the background, such as
	// Connected after a page shows; nil starts a goroutine.
	Go func(ctx context.Context, work func(ctx context.Context))

	// Inject fills a page's or component's dependencies from ctx: before
	// Mount and Init, and again at the start of every callback.
	Inject func(ctx context.Context, v any)
}

// LayoutData is what the layout template receives.
type LayoutData struct {
	Title   string
	Content template.HTML
	Script  template.HTML
}

// PublicError is an error whose message is safe to show a visitor.
type PublicError struct{ Msg string }

func (e *PublicError) Error() string { return e.Msg }

// Errorf returns a PublicError.
func Errorf(format string, a ...any) error { return &PublicError{Msg: fmt.Sprintf(format, a...)} }

// Engine renders live pages and runs their sessions.
type Engine struct {
	cfg Config

	mu   sync.RWMutex
	tmpl *template.Template
	// deferNames are the pages' deferred methods (defer.go), which
	// the templates read with the context.
	deferMu    sync.Mutex
	deferNames map[string]bool

	pending sync.Map // session id -> *pendingSession

	layouts layoutCache // recent layouts, for navigates (navigate.go)
	sockets sync.Map    // session id -> *pendingSession, while a websocket holds it

	handlers map[string][]handlerUse // file -> the @event handlers it names

	statics staticTable // every frame's statics, once per process

	scriptsMu sync.Mutex
	layout    *componentType // nil: the built-in document
	layoutErr error          // several layouts, none named: each page names its own
	brokenMu  sync.Mutex
	broken    map[string]error // pages that did not load, by name
	scripts   *scriptBundle    // the component scripts, served under Prefix
	colocated bool             // templates sit beside their structs (live.Files)
}

type pendingSession struct {
	s       *Session
	owner   string
	expires time.Time
}

// New parses the templates and returns an Engine.
func New(cfg Config) (*Engine, error) {
	if cfg.Templates == nil && len(colocatedPackages()) == 0 {
		return nil, errors.New("live: Config.Templates is nil, and no package has co-located templates (live.Files)")
	}
	if cfg.Prefix == "" {
		cfg.Prefix = "/_live"
	}
	cfg.Prefix = strings.TrimSuffix(cfg.Prefix, "/")
	if cfg.SessionTTL == 0 {
		cfg.SessionTTL = time.Minute
	}
	e := &Engine{cfg: cfg, colocated: len(colocatedPackages()) > 0}
	t, err := e.parse()
	if err != nil {
		return nil, err
	}
	e.layout, e.layoutErr = layoutOf("Config.Layout", cfg.Layout, func(tag string) bool { return t.Lookup("x-"+tag) != nil })
	if e.layoutErr != nil && (cfg.Layout != "" || !errors.Is(e.layoutErr, errLayouts)) {
		return nil, e.layoutErr
	}
	e.tmpl = t
	go e.sweep()
	return e, nil
}

func (e *Engine) parse() (*template.Template, error) {
	fsys, pkgs := templateFS(e.cfg.Templates, e.cfg.Dev)
	t, handlers, scripts, broken, err := loadTemplates(fsys, !e.cfg.NoTracking, e.cfg.Vite, funcOptions{funcs: e.cfg.Funcs, pure: e.cfg.PureFuncs, context: e.cfg.ContextFuncs, dev: e.cfg.Dev, pkgs: pkgs, deferNames: e.pageDeferNames(), islandAssets: e.cfg.IslandAssets})
	if err != nil {
		return nil, err
	}
	e.brokenMu.Lock()
	e.broken = broken
	e.brokenMu.Unlock()
	if e.handlers == nil {
		e.handlers = handlers
	}
	if e.cfg.Vite {
		scripts = nil // the Vite plugin builds them
	}
	b, err := bundleScripts(e.cfg.Prefix, fsys, scripts)
	if err != nil {
		return nil, fmt.Errorf("live: %w", err)
	}
	e.scriptsMu.Lock()
	e.scripts = b
	e.scriptsMu.Unlock()
	return t, nil
}

// bundle is the component scripts as the templates last loaded them.
func (e *Engine) bundle() *scriptBundle {
	e.scriptsMu.Lock()
	defer e.scriptsMu.Unlock()
	return e.scripts
}

var builtinFuncs = template.FuncMap{
	"json":     func(v any) (template.JS, error) { return jsonJS(v) },
	"island":   island,
	"lvIsland": islandOpen,
	"lvProps":  setupProps,
	"bind":     func(field string, v any) Bound { return Bound{Field: field, Value: v} },
	"list":     func(v ...any) []any { return v },
	"dict":     dict,
	"event":    func(name string) Handler { return Handler{Name: name} },
	"stream":   streamItems,
	"lvStream": lvStream,
	"lvBroken": func(msg string) (string, error) { return "", errors.New(msg) },
}

// dict makes a map of names and values, to pass several to a
// {{template}}: (dict "Post" . "Compact" true).
func dict(pairs ...any) (map[string]any, error) {
	if len(pairs)%2 != 0 {
		return nil, fmt.Errorf("dict takes names and values in pairs, but has %d arguments", len(pairs))
	}
	m := make(map[string]any, len(pairs)/2)
	for i := 0; i < len(pairs); i += 2 {
		name, ok := pairs[i].(string)
		if !ok {
			return nil, fmt.Errorf("dict's argument %d is a name, so it must be a string, not %T", i+1, pairs[i])
		}
		m[name] = pairs[i+1]
	}
	return m, nil
}

func (e *Engine) templates() (*template.Template, error) {
	if e.cfg.Dev {
		return e.parse()
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.tmpl, nil
}

// templateOf is the template a page renders: templateName, or for a
// struct like OrderShow without an ordershow.html, order_show.html.
func (e *Engine) templateOf(t *template.Template, page any) string {
	n := templateName(page)
	if _, ok := page.(Templater); ok || t == nil {
		return n
	}
	e.brokenMu.Lock()
	_, broken := e.broken[n]
	e.brokenMu.Unlock()
	if broken || t.Lookup(n) != nil {
		return n
	}
	rt := reflect.TypeOf(page)
	for rt.Kind() == reflect.Pointer {
		rt = rt.Elem()
	}
	snake := strings.ReplaceAll(kebab(rt.Name()), "-", "_")
	e.brokenMu.Lock()
	_, broken = e.broken[snake]
	e.brokenMu.Unlock()
	if broken || t.Lookup(snake) != nil {
		return snake
	}
	return n
}

// templateName is the template a page renders.
func templateName(page any) string {
	if t, ok := page.(Templater); ok {
		return t.Template()
	}
	rt := reflect.TypeOf(page)
	for rt.Kind() == reflect.Pointer {
		rt = rt.Elem()
	}
	return strings.ToLower(rt.Name())
}

// render renders a page outside any session, as plain HTML.
func (e *Engine) render(page any) (string, error) {
	out, err := e.renderPage(context.Background(), nil, page)
	return stripMarkers(out), err
}

// renderPage renders page; with a session, its live components keep
// their instances, and the ones not rendered any more are dropped.
func (e *Engine) renderPage(ctx context.Context, s *Session, page any) (string, error) {
	t, err := e.templates()
	if err != nil {
		return "", err
	}
	r := &renderPass{ctx: ctx, s: s, seen: map[string]bool{}, count: map[string]int{}}
	html, err := e.execute(t, r, e.templateOf(t, page), page, "", "")
	if err != nil {
		return "", err
	}
	if s != nil {
		s.drop("", r.seen)
	}
	return html, nil
}

// Page returns the handler of a live page. newPage makes a fresh
// instance for each visitor.
//
// Page panics when the page's template names an @event handler the page
// doesn't have, or calls one with the wrong number of arguments.
func (e *Engine) Page(newPage func() any) http.Handler {
	if err := checkHooks(reflect.TypeOf(newPage()), true); err != nil {
		panic(err)
	}
	if err := e.checkHandlers(newPage()); err != nil {
		panic(err)
	}
	layout, err := e.layoutFor(newPage())
	if err != nil {
		panic(err)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		page := newPage()
		r = r.WithContext(e.injecting(r.Context()))
		e.inject(r.Context(), page)
		if err := callHook(reflect.ValueOf(page), "Mount", r.Context(), r); err != nil {
			http.Error(w, e.errorText(err), statusOf(err))
			return
		}
		if err := callHook(reflect.ValueOf(page), "HandleParams", r.Context(), r); err != nil {
			http.Error(w, e.errorText(err), statusOf(err))
			return
		}
		if r.Header.Get("X-Live-Navigate") != "" {
			if held := e.heldSession(r.Header.Get("X-Live-Session"), r); held != nil {
				if p, ok := held.navigate(r.Context(), page, r); ok {
					e.serveNavigate(w, r, layout, page, held, p)
					return
				}
			}
		}
		s, err := newSession(e, page)
		if err != nil {
			http.Error(w, "live: "+err.Error(), http.StatusInternalServerError)
			return
		}
		s.req = r.Clone(context.Background())
		html, err := s.renderRoot(r.Context())
		if err != nil {
			http.Error(w, e.errorText(err), http.StatusInternalServerError)
			return
		}
		doc, err := e.document(r.Context(), layout, page, html)
		if err != nil {
			http.Error(w, e.errorText(err), http.StatusInternalServerError)
			return
		}
		e.pending.Store(s.id, &pendingSession{s: s, owner: e.owner(r), expires: time.Now().Add(e.cfg.SessionTTL)})
		e.serveDocument(w, r, page, doc, html)
	})
}

// layoutFor is the layout page renders in: the one its Layout method
// names, else the engine's.
func (e *Engine) layoutFor(page any) (*componentType, error) {
	l, ok := page.(interface{ Layout() string })
	if !ok {
		if e.layoutErr != nil {
			return nil, fmt.Errorf("live: page %s: %s, or give the page a Layout() string method", typeLabel(reflect.TypeOf(page)), strings.TrimPrefix(e.layoutErr.Error(), "live: "))
		}
		return e.layout, nil
	}
	t, err := e.templates()
	if err != nil {
		return nil, err
	}
	return layoutOf(typeLabel(reflect.TypeOf(page))+".Layout()", l.Layout(), func(tag string) bool { return t.Lookup("x-"+tag) != nil })
}

// document is the page's first render inside its layout; ctx is the
// request's, for the layout's Init and its components.
func (e *Engine) document(ctx context.Context, ct *componentType, page any, content string) (string, error) {
	data := LayoutData{
		Title:   titleOf(page),
		Content: template.HTML(content),
		Script:  e.bundle().scriptTag(e.cfg.Prefix) + template.HTML(`<script defer src="`+template.HTMLEscapeString(e.cfg.Prefix)+`/live.js"></script>`),
	}
	if ct == nil {
		var b strings.Builder
		err := defaultLayout.Execute(&b, data)
		return b.String(), err
	}
	t, err := e.templates()
	if err != nil {
		return "", err
	}
	v, err := ct.newInstance(ctx)
	if err != nil {
		return "", err
	}
	sv := v.Elem()
	sv.Field(ct.slots[""]).SetString(content)
	if f := sv.FieldByName("Title"); f.IsValid() && f.Kind() == reflect.String && data.Title != "" {
		f.SetString(data.Title)
	}
	r := &renderPass{ctx: ctx, seen: map[string]bool{}, count: map[string]int{}}
	out, err := e.execute(t, r, "x-"+ct.tag, v.Interface(), "", "")
	if err != nil {
		return "", err
	}
	return withScripts(stripMarkers(out), string(data.Script)), nil
}

// withScripts puts the page's scripts in a layout's <head>: before its
// first script that is no import map, so Live is there for it, else at
// the end.
func withScripts(doc, scripts string) string {
	lower := strings.ToLower(doc)
	end := strings.Index(lower, "</head>")
	if end < 0 {
		return scripts + doc
	}
	for i := strings.Index(lower, "<head"); i >= 0 && i < end; {
		k := strings.Index(lower[i+1:end], "<script")
		if k < 0 {
			break
		}
		i += 1 + k
		tagEnd := strings.IndexByte(lower[i:], '>')
		if tagEnd < 0 {
			break
		}
		if !strings.Contains(lower[i:i+tagEnd], "importmap") {
			return doc[:i] + scripts + doc[i:]
		}
	}
	return doc[:end] + scripts + doc[end:]
}

// errLayouts is several layouts and no name: pages name theirs.
var errLayouts = errors.New("name the one pages use in Config.Layout")

// layoutOf is the layout component name picks; "" is the one component
// embedding Layout whose template these templates have, if any, not
// counting a layout another one embeds.
func layoutOf(what, name string, has func(tag string) bool) (*componentType, error) {
	comps := registered()
	var layouts, names []string
	wrapped := map[string]bool{} // layouts another layout embeds
	for _, c := range comps {
		if c.base != nil {
			wrapped[c.base.tag] = true
		}
	}
	for _, c := range comps {
		names = append(names, c.typ.Name())
		if c.layout && has(c.tag) && !wrapped[c.tag] {
			layouts = append(layouts, c.typ.Name())
		}
	}
	sort.Strings(names)
	sort.Strings(layouts)
	if name == "" {
		switch len(layouts) {
		case 0:
			return nil, nil
		case 1:
			return comps[kebab(layouts[0])], nil
		}
		return nil, fmt.Errorf("live: %s all embed live.Layout: %w", strings.Join(layouts, ", "), errLayouts)
	}
	ct := comps[kebab(name)]
	if ct == nil || ct.typ.Name() != name {
		return nil, fmt.Errorf("live: %s %q: no component %s%s; a layout embeds live.Layout: type %s struct { live.Layout; Title string; Children live.Node }",
			what, name, name, didYouMean(name, names), pascal(name))
	}
	if !ct.layout {
		return nil, fmt.Errorf("live: %s %q: %s is a component, not a layout; embed live.Layout instead", what, name, name)
	}
	if !has(ct.tag) {
		return nil, fmt.Errorf("live: the layout %s has no template: add %s.html", name, strings.ReplaceAll(ct.tag, "-", "_"))
	}
	return ct, nil
}

var defaultLayout = template.Must(template.New("layout").Parse(`<!doctype html>
<html><head><meta charset="utf-8"><title>{{.Title}}</title>{{.Script}}</head>
<body>{{.Content}}</body></html>`))

func titleOf(page any) string {
	if t, ok := page.(interface{ Title() string }); ok {
		return t.Title()
	}
	return ""
}

func (e *Engine) owner(r *http.Request) string {
	if e.cfg.Owner == nil {
		return ""
	}
	return e.cfg.Owner(r)
}

// take hands a rendered page's session to the socket of r, once, when r
// comes from the page's owner.
func (e *Engine) take(id string, r *http.Request) *Session {
	v, ok := e.pending.Load(id)
	if !ok {
		return nil
	}
	p := v.(*pendingSession)
	if p.owner != e.owner(r) {
		return nil
	}
	if !e.pending.CompareAndDelete(id, v) || time.Now().After(p.expires) {
		return nil
	}
	e.sockets.Store(id, p)
	return p.s
}

// Proto returns a constructor that copies page, a pointer to a struct,
// for each visitor: Page(Proto(&Counter{Step: 1})).
func Proto(page any) func() any {
	v := reflect.ValueOf(page)
	if v.Kind() != reflect.Pointer || v.Elem().Kind() != reflect.Struct {
		panic(fmt.Sprintf("live: Proto(%T): want a pointer to a struct", page))
	}
	return func() any {
		c := reflect.New(v.Elem().Type())
		c.Elem().Set(v.Elem())
		return c.Interface()
	}
}

func (e *Engine) sweep() {
	for range time.Tick(e.cfg.SessionTTL) {
		now := time.Now()
		e.pending.Range(func(k, v any) bool {
			if now.After(v.(*pendingSession).expires) {
				e.pending.Delete(k)
			}
			return true
		})
	}
}

func (e *Engine) errorText(err error) string {
	if e.cfg.ErrorText != nil {
		return e.cfg.ErrorText(err)
	}
	var pe *PublicError
	if errors.As(err, &pe) {
		return pe.Msg
	}
	if e.cfg.Dev {
		return err.Error()
	}
	return "Something went wrong."
}

func statusOf(err error) int {
	var pe *PublicError
	if errors.As(err, &pe) {
		return http.StatusBadRequest
	}
	return http.StatusInternalServerError
}

func newID() string {
	var b [18]byte
	_, _ = rand.Read(b[:])
	return base64.RawURLEncoding.EncodeToString(b[:])
}

// checkHandlers checks the @event handlers a page's template file names
// against the page's methods.
func (e *Engine) checkHandlers(page any) error {
	if err := e.addDeferred(page); err != nil {
		return err
	}
	t, err := e.templates()
	if err != nil {
		return err
	}
	if e.colocated {
		if err := colocatedPage(page); err != nil {
			return err
		}
	}
	name := e.templateOf(t, page)
	e.brokenMu.Lock()
	err = e.broken[name]
	e.brokenMu.Unlock()
	if err != nil {
		return err
	}
	if err := checkUses(reflect.TypeOf(page), e.handlers[name+".html"]); err != nil {
		return err
	}
	if tt := t.Lookup(name); tt != nil && tt.Tree != nil {
		return fieldProblem(checkFields(tt.Tree, reflect.TypeOf(page)), e.cfg.Dev)
	}
	return nil
}

// checkUses checks a template's handler and bind uses against pt, a
// pointer to the struct that handles them.
func checkUses(pt reflect.Type, uses []handlerUse) error {
	if len(uses) == 0 {
		return nil
	}
	page := typeLabel(pt)
	var methods []string
	for i := 0; i < pt.NumMethod(); i++ {
		if m := pt.Method(i); m.Type.NumIn() >= 2 && m.Type.In(1) == ctxType && !reservedMethods[m.Name] {
			methods = append(methods, m.Name)
		}
	}
	for _, u := range uses {
		if u.nargs == bindUse {
			f, ok := pt.Elem().FieldByName(u.name)
			if !ok || len(f.Index) != 1 {
				var fields []string
				for i := 0; i < pt.Elem().NumField(); i++ {
					fields = append(fields, pt.Elem().Field(i).Name)
				}
				return fmt.Errorf("live: %s:%d: bind: %s has no field %s%s", u.file, u.line, page, u.name, didYouMean(u.name, fields))
			}
			if !hasTagOption(f.Tag.Get("live"), "client") {
				return fmt.Errorf("live: %s:%d: bind: %s.%s is not writable from the browser; tag it `live:\"client\"`", u.file, u.line, page, u.name)
			}
			continue
		}
		m, ok := pt.MethodByName(u.name)
		if !ok || reservedMethods[u.name] {
			return fmt.Errorf("live: %s:%d: %s has no method %s%s", u.file, u.line, page, u.name, didYouMean(u.name, methods))
		}
		mt := m.Type // receiver first
		if mt.NumIn() < 2 || mt.In(1) != ctxType || mt.NumOut() > 1 || mt.NumOut() == 1 && mt.Out(0) != errType {
			return fmt.Errorf("live: %s:%d: %s.%s is not an event handler: it takes a context.Context first and returns nothing or an error", u.file, u.line, page, u.name)
		}
		if u.nargs >= 0 && u.nargs != mt.NumIn()-2 {
			return fmt.Errorf("live: %s:%d: %s takes %d arguments, the template passes %d", u.file, u.line, u.name, mt.NumIn()-2, u.nargs)
		}
	}
	return nil
}

func typeLabel(pt reflect.Type) string {
	if pt.Kind() == reflect.Pointer {
		return "*" + pt.Elem().String()
	}
	return pt.String()
}
