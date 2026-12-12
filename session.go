package live

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"unicode"
)

// verifyTracking renders every tracked update again in full and checks
// the result: on in tests and with LIVE_VERIFY=1.
var verifyTracking = testing.Testing() || os.Getenv("LIVE_VERIFY") == "1"

// Session is one visitor's live page: its state, its event handlers and
// the HTML the browser holds.
type Session struct {
	track bool // this render may skip parts the browser holds (track.go)
	e     *Engine
	id    string
	page  any

	mu sync.Mutex
	sh *shadow // what the browser holds
	js []Command

	emits   []emitted
	streams map[*streamCore]bool  // streams the last render wrote
	comps   map[string]*liveEntry // live components by identity path
	byCID   map[string]string     // DOM id -> path
	nextC   int
	joined  bool // a browser has joined: Connected has run
	// suspended says a render showed a <Suspense> fallback, which the
	// page renders again once a browser joins.
	suspended atomic.Bool
	// deferred are the deferred methods' values (defer.go).
	deferMu  sync.Mutex
	deferred map[string]any

	v   int           // the version of the trees the browser holds after the last reply
	req *http.Request // the page's request, for patches
	tr  string        // the transport the page starts with

	hmu       sync.Mutex  // HTTP messages run one at a time
	lastRef   int         // the last HTTP message's ref
	lastReply []serverMsg // and its reply, sent again for a retry

	outMu  sync.Mutex
	out    []serverMsg   // messages for the browser outside a reply (SSE, poll)
	outSig chan struct{} // signalled when out grows
}

// Command is a client-side command a handler pushes with Push.
type Command struct {
	Op     string `json:"op"`
	Target string `json:"target,omitempty"`
	Arg    any    `json:"arg,omitempty"`
}

// Patch is the answer to an event: the render trees that changed, as
// changes to the trees the browser holds.
type Patch struct {
	// Trees has an entry per live instance whose tree changed, parents
	// first; the page is "c0".
	Trees []TreeEntry `json:"trees,omitempty"`
	// JS are commands pushed while handling the event.
	JS []Command `json:"js,omitempty"`
	// Error is the visitor-safe text of a failed event.
	Error string `json:"error,omitempty"`
	// V is the version of the trees after this patch, Base the version
	// it changes: a browser holding another version asks for a resync.
	// A full render has no Base.
	V    int `json:"v,omitempty"`
	Base int `json:"base,omitempty"`
	// URL is the page's new address after a patch.
	URL string `json:"url,omitempty"`
}

type sessionKey struct{}

func newSession(e *Engine, page any) (*Session, error) {
	if reflect.TypeOf(page).Kind() != reflect.Pointer {
		return nil, fmt.Errorf("page %T must be a pointer", page)
	}
	return &Session{e: e, id: newID(), page: page, comps: map[string]*liveEntry{}, streams: map[*streamCore]bool{}, byCID: map[string]string{}, sh: newShadow(&e.statics), outSig: make(chan struct{}, 1)}, nil
}

// ID is the session's id, written into the page's root element.
func (s *Session) ID() string { return s.id }

// Page is the session's page instance.
func (s *Session) Page() any { return s.page }

func (s *Session) renderRoot(ctx context.Context) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out, err := s.e.renderPage(ctx, s, s.page)
	if err != nil {
		return "", err
	}
	s.tr = s.e.transportFor(s)
	return s.wrap(stripMarkers(out)), nil
}

// pageTrees are a page render's trees, in render order.
func pageTrees(out string) (map[string]*tframe, []string) {
	root, insts, order := parseTree(out)
	insts["c0"] = root
	return insts, append([]string{"c0"}, order...)
}

// componentTrees are a live component render's trees, in render order.
func componentTrees(out string) (map[string]*tframe, []string) {
	_, insts, order := parseTree(out)
	return insts, order
}

// html is the page's HTML, rendered again: the session keeps no HTML.
func (s *Session) html() string {
	out, err := s.e.renderPage(context.Background(), s, s.page)
	if err != nil {
		return "live: " + err.Error()
	}
	return stripMarkers(out)
}

// send is what changed for the browser in the trees of a render.
func (s *Session) send(insts map[string]*tframe, order []string) []TreeEntry {
	e := s.sh.entries(insts, order)
	s.sh.forget()
	return e
}

func (s *Session) wrap(html string) string {
	tr := ""
	if s.tr != "" {
		tr = ` data-lv-transport="` + s.tr + `"`
	}
	return `<div data-lv-root data-lv-session="` + s.id + `"` + tr + `>` + html + `</div>`
}

// Push queues a client command from inside an event handler.
func Push(ctx context.Context, cmd Command) {
	if s, ok := ctx.Value(sessionKey{}).(*Session); ok {
		s.js = append(s.js, cmd)
	}
}

// Event runs the page's handler name with args, renders the page again
// and returns what changed. Calls run one at a time.
func (s *Session) Event(ctx context.Context, name string, args map[string]any) Patch {
	return s.ComponentEvent(ctx, "", name, args)
}

// ComponentEvent runs handler name of the live component whose DOM id is
// cid ("" for the page), renders that component again and returns what
// changed in it.
func (s *Session) ComponentEvent(ctx context.Context, cid, name string, args map[string]any) Patch {
	return s.within(ctx, s.address(), func(ctx context.Context) Patch {
		return s.componentEvent(ctx, cid, name, args)
	})
}

func (s *Session) componentEvent(ctx context.Context, cid, name string, args map[string]any) Patch {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.injectAll(ctx)
	s.js, s.emits = nil, nil
	ctx = context.WithValue(ctx, sessionKey{}, s)
	target := s.page
	var entry *liveEntry
	path := ""
	if cid != "" {
		path = s.byCID[cid]
		entry = s.comps[path]
		if entry == nil {
			return Patch{Error: s.e.errorText(&PublicError{Msg: "live: that component is gone; reload the page"})}
		}
		target = entry.inst.Interface()
		ctx = context.WithValue(ctx, componentKey{}, path)
	}
	var err error
	if name == SetEvent {
		field, _ := args["field"].(string)
		err = setField(target, field, args["value"])
	} else {
		err = s.call(ctx, target, name, args)
	}
	if err != nil {
		return Patch{Error: s.e.errorText(err), JS: s.js}
	}
	// Emitted events run their parents' handlers; the render then starts
	// at the outermost component whose state may have changed.
	for n := 0; len(s.emits) > 0; n++ {
		if n == 64 {
			return Patch{Error: s.e.errorText(errors.New("live: emitted events keep emitting")), JS: s.js}
		}
		em := s.emits[0]
		s.emits = s.emits[1:]
		from := s.comps[em.from]
		if from == nil {
			continue
		}
		h, ok := from.on[em.name]
		if !ok {
			continue // nobody listens
		}
		var parent any = s.page
		pctx := context.WithValue(ctx, componentKey{}, "")
		if from.parent != "" {
			pe := s.comps[from.parent]
			if pe == nil {
				continue
			}
			parent = pe.inst.Interface()
			pctx = context.WithValue(ctx, componentKey{}, from.parent)
		}
		if err := s.call(pctx, parent, h, map[string]any{"$args": em.args}); err != nil {
			return Patch{Error: s.e.errorText(err), JS: s.js}
		}
		if len(from.parent) < len(path) {
			path = from.parent
		}
	}
	if path == "" {
		entry = nil
	} else {
		entry = s.comps[path]
	}
	trees, err := s.update(ctx, path, entry)
	if err != nil {
		return Patch{Error: s.e.errorText(err), JS: s.js}
	}
	return s.stamp(Patch{Trees: trees, JS: s.js})
}

// stamp versions a patch of changes; s.mu is held.
func (s *Session) stamp(p Patch) Patch {
	if len(p.Trees) > 0 {
		p.Base = s.v
		s.v++
		p.V = s.v
	}
	return p
}

// connected runs the page's Connected hook the first time a browser
// joins, and returns what it changed; false when there is nothing to send.
func (s *Session) connected(ctx context.Context) (Patch, bool) {
	s.mu.Lock()
	if s.joined || !s.waits() {
		s.joined = true
		s.mu.Unlock()
		return Patch{}, false
	}
	s.mu.Unlock()
	sent := false
	p := s.within(ctx, s.address(), func(ctx context.Context) Patch {
		p, ok := s.connectedIn(ctx)
		sent = ok
		return p
	})
	return p, sent || p.JS != nil
}

func (s *Session) connectedIn(ctx context.Context) (Patch, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.joined {
		return Patch{}, false
	}
	s.injectAll(ctx)
	s.joined = true
	pv := reflect.ValueOf(s.page)
	hook := pv.MethodByName("Connected").IsValid()
	if !hook && !s.suspended.Load() {
		return Patch{}, false
	}
	s.js, s.emits = nil, nil
	ctx = context.WithValue(ctx, sessionKey{}, s)
	if hook {
		if err := connectedHook(pv, ctx); err != nil {
			return Patch{Error: s.e.errorText(err), JS: s.js}, true
		}
	}
	if s.suspended.Load() {
		s.prefetch(ctx)
	}
	trees, err := s.update(ctx, "", nil)
	if err != nil {
		return Patch{Error: s.e.errorText(err), JS: s.js}, true
	}
	return s.stamp(Patch{Trees: trees, JS: s.js}), true
}

// waits reports whether the page renders again once a browser joins:
// it has a Connected hook, or showed a <Suspense> fallback.
func (s *Session) waits() bool {
	return s.suspended.Load() || reflect.ValueOf(s.page).MethodByName("Connected").IsValid()
}

// connectedHook runs Connected, which runs outside a request's handler,
// so a panic is its error instead of the process's end.
func connectedHook(pv reflect.Value, ctx context.Context) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("live: Connected panicked: %v", r)
			log.Print(err)
		}
	}()
	return callHook(pv, "Connected", ctx, nil)
}

// update renders the live component at path (the page for a nil entry)
// again and returns what changed. Parts whose values the browser already
// holds are skipped; if the diff finds a skipped part out of place, the
// render runs again in full.
func (s *Session) update(ctx context.Context, path string, entry *liveEntry) ([]TreeEntry, error) {
	render := func(track bool) (map[string]*tframe, []string, error) {
		s.track = track
		defer func() { s.track = false }()
		if entry != nil {
			out, err := s.renderComponent(ctx, path, entry)
			if err != nil {
				return nil, nil, err
			}
			insts, order := componentTrees(out)
			return insts, order, nil
		}
		out, err := s.e.renderPage(ctx, s, s.page)
		if err != nil {
			return nil, nil, err
		}
		insts, order := pageTrees(out)
		return insts, order, nil
	}
	track := !s.e.cfg.NoTracking
	clear(s.streams)
	snap := s.sh.snapshot()
	insts, order, err := render(track)
	if err != nil {
		return nil, err
	}
	trees := s.send(insts, order)
	if s.sh.stale {
		s.sh.restore(snap)
		if insts, order, err = render(false); err != nil {
			return nil, err
		}
		trees = s.send(insts, order)
	}
	if track && verifyTracking {
		// Render in full and check the browser holds the same.
		full, order, err := render(false)
		if err != nil {
			return nil, err
		}
		if id := s.sh.differs(full, order); id != "" {
			err := fmt.Errorf("live: change tracking skipped a part of %s that changed; set Config.NoTracking and report it", id)
			log.Print(err)
			return nil, err
		}
	}
	s.streamsSent()
	return trees, nil
}

// streamsSent drops the stream items the browser now holds.
func (s *Session) streamsSent() {
	for c := range s.streams {
		c.sent()
	}
	clear(s.streams)
}

// renderComponent renders one live component again.
func (s *Session) renderComponent(ctx context.Context, path string, en *liveEntry) (string, error) {
	t, err := s.e.templates()
	if err != nil {
		return "", err
	}
	r := &renderPass{ctx: ctx, s: s, seen: map[string]bool{path: true}, count: map[string]int{}}
	out, err := s.e.execute(t, r, "x-"+en.ct.tag, en.inst.Interface(), path, en.cid)
	if err != nil {
		return "", err
	}
	s.drop(path, r.seen)
	return out, nil
}

type componentKey struct{}

type emitted struct {
	from string // the emitting component's path
	name string
	args []any
}

// Emit raises event name on the live component whose handler is
// running: the parent's @name="Handler" on its tag gets args. An event
// the parent doesn't handle is ignored. Emit works only in a live
// component's event handler.
func Emit(ctx context.Context, name string, args ...any) error {
	s, _ := ctx.Value(sessionKey{}).(*Session)
	path, _ := ctx.Value(componentKey{}).(string)
	if s == nil || path == "" {
		return errors.New("live: Emit outside a live component's event handler")
	}
	if args == nil {
		args = []any{}
	}
	s.emits = append(s.emits, emitted{from: path, name: name, args: args})
	return nil
}

// drop forgets the live components under path that the last render of
// path didn't reach.
func (s *Session) drop(path string, seen map[string]bool) {
	for p, en := range s.comps {
		if strings.HasPrefix(p, path+"/") && !seen[p] {
			delete(s.comps, p)
			delete(s.byCID, en.cid)
		}
	}
}

// Render returns every instance's whole tree, for a browser that joins
// (or joins again): what it was sent before is forgotten. The page is
// rendered again, since the session keeps no rendered trees.
func (s *Session) Render() Patch { return s.RenderContext(context.Background()) }

// RenderContext is Render with the request's context, which the
// templates' Config.ContextFuncs get.
func (s *Session) RenderContext(ctx context.Context) Patch {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sh = newShadow(&s.e.statics)
	clear(s.streams)
	out, err := s.e.renderPage(context.WithValue(ctx, sessionKey{}, s), s, s.page)
	if err != nil {
		return Patch{Error: s.e.errorText(err)}
	}
	insts, order := pageTrees(out)
	trees := s.sh.entries(insts, order)
	s.streamsSent()
	s.v++
	return Patch{Trees: trees, V: s.v}
}

var (
	ctxType = reflect.TypeOf((*context.Context)(nil)).Elem()
	errType = reflect.TypeOf((*error)(nil)).Elem()
)

// call runs a handler. A handler is an exported method taking a
// context.Context and at most one more argument, and returning nothing
// or an error. A struct argument binds args by field name (or `live`
// tag); any other argument takes the only value in args.
func (s *Session) call(ctx context.Context, target any, name string, args map[string]any) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("live: %s panicked: %v", name, r)
		}
	}()
	if name == "" || !unicode.IsUpper(rune(name[0])) || reservedMethods[name] {
		return &NoHandlerError{Name: name, Page: fmt.Sprintf("%T", target)}
	}
	m := reflect.ValueOf(target).MethodByName(name)
	if !m.IsValid() {
		return &NoHandlerError{Name: name, Page: fmt.Sprintf("%T", target)}
	}
	mt := m.Type()
	if !isHandler(mt) {
		return &NoHandlerError{Name: name, Page: fmt.Sprintf("%T", target)}
	}
	in := []reflect.Value{reflect.ValueOf(ctx)}
	if pos, ok := args["$args"].([]any); ok {
		// @click="Move(.ID, 1)": arguments by position.
		if len(pos) != mt.NumIn()-1 {
			return &PublicError{Msg: fmt.Sprintf("live: %s takes %d arguments, got %d", name, mt.NumIn()-1, len(pos))}
		}
		for i, raw := range pos {
			v, err := convert(mt.In(i+1), raw)
			if err != nil {
				return &PublicError{Msg: fmt.Sprintf("live: %s argument %d: %v", name, i+1, err)}
			}
			in = append(in, v)
		}
	} else if mt.NumIn() > 2 {
		return &PublicError{Msg: fmt.Sprintf("live: %s takes %d arguments; pass them as @event=\"%s(…)\"", name, mt.NumIn()-1, name)}
	} else if mt.NumIn() == 2 {
		v, err := bindArg(mt.In(1), args)
		if err != nil {
			return &PublicError{Msg: fmt.Sprintf("live: %s: %v", name, err)}
		}
		in = append(in, v)
	}
	out := m.Call(in)
	if len(out) == 1 && !out[0].IsNil() {
		return out[0].Interface().(error)
	}
	return nil
}

// SetEvent is the event an island sends to write a bound prop's field:
// args "field" and "value".
const SetEvent = "$set"

// isHandler reports whether a method type is an event handler: a
// context.Context, any arguments, and nothing or an error back.
func isHandler(mt reflect.Type) bool {
	return mt.NumIn() >= 1 && mt.In(0) == ctxType &&
		(mt.NumOut() == 0 || mt.NumOut() == 1 && mt.Out(0) == errType)
}

var reservedMethods = map[string]bool{"Mount": true, "Update": true, "Init": true, "Template": true, "Title": true, "Connected": true, "HandleParams": true}

// NoHandlerError is an event naming no handler of the page.
type NoHandlerError struct{ Name, Page string }

func (e *NoHandlerError) Error() string {
	return fmt.Sprintf("live: %s has no event handler %q (an exported method taking a context.Context)", e.Page, e.Name)
}

func bindArg(t reflect.Type, args map[string]any) (reflect.Value, error) {
	base := t
	if base.Kind() == reflect.Pointer {
		base = base.Elem()
	}
	if base.Kind() == reflect.Struct {
		v := reflect.New(base).Elem()
		for i := 0; i < base.NumField(); i++ {
			f := base.Field(i)
			if !f.IsExported() {
				continue
			}
			key := f.Tag.Get("live")
			if key == "" {
				key = f.Name
			}
			raw, ok := lookup(args, key)
			if !ok {
				continue
			}
			fv, err := convert(f.Type, raw)
			if err != nil {
				return reflect.Value{}, fmt.Errorf("field %s: %w", key, err)
			}
			v.Field(i).Set(fv)
		}
		if t.Kind() == reflect.Pointer {
			return v.Addr(), nil
		}
		return v, nil
	}
	if len(args) > 1 {
		return reflect.Value{}, errors.New("several values for one argument")
	}
	for _, raw := range args {
		return convert(t, raw)
	}
	return reflect.Zero(t), nil
}

func lookup(args map[string]any, key string) (any, bool) {
	if v, ok := args[key]; ok {
		return v, true
	}
	for k, v := range args {
		if strings.EqualFold(strings.ReplaceAll(k, "-", ""), key) {
			return v, true
		}
	}
	return nil, false
}

// convert turns a JSON value (attributes and form fields arrive as
// strings) into a value of type t.
func convert(t reflect.Type, raw any) (reflect.Value, error) {
	if str, ok := raw.(string); ok {
		switch t.Kind() {
		case reflect.String:
			return reflect.ValueOf(str).Convert(t), nil
		case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
			n, err := strconv.ParseInt(strings.TrimSpace(str), 10, t.Bits())
			if err != nil {
				return reflect.Value{}, fmt.Errorf("%q is not a whole number", str)
			}
			return reflect.ValueOf(n).Convert(t), nil
		case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
			n, err := strconv.ParseUint(strings.TrimSpace(str), 10, t.Bits())
			if err != nil {
				return reflect.Value{}, fmt.Errorf("%q is not a positive whole number", str)
			}
			return reflect.ValueOf(n).Convert(t), nil
		case reflect.Float32, reflect.Float64:
			n, err := strconv.ParseFloat(strings.TrimSpace(str), t.Bits())
			if err != nil {
				return reflect.Value{}, fmt.Errorf("%q is not a number", str)
			}
			return reflect.ValueOf(n).Convert(t), nil
		case reflect.Bool:
			switch strings.ToLower(str) {
			case "", "false", "off", "0":
				return reflect.ValueOf(false).Convert(t), nil
			}
			return reflect.ValueOf(true).Convert(t), nil
		}
	}
	if t.Kind() == reflect.String && raw != nil {
		if _, isStr := raw.(string); !isStr {
			if _, scalar := raw.(float64); scalar {
				return reflect.ValueOf(fmt.Sprint(raw)).Convert(t), nil
			}
			if _, scalar := raw.(bool); scalar {
				return reflect.ValueOf(fmt.Sprint(raw)).Convert(t), nil
			}
		}
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return reflect.Value{}, err
	}
	v := reflect.New(t)
	if err := json.Unmarshal(b, v.Interface()); err != nil {
		return reflect.Value{}, err
	}
	return v.Elem(), nil
}
