package live

import (
	"context"
	"fmt"
	"html/template"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"text/template/parse"
)

// Deferred methods. A method that takes the request's context and
// returns a value and an error is a deferred value of its page or
// component:
//
//	func (p *Dashboard) Stats(ctx context.Context) (Stats, error)
//
// The template reads it as a field, {{.Stats.Users}}: the engine calls
// it with the render's context, once per session, and keeps the value
// until Reload names it. Inside <Suspense> it runs after the browser
// joins (the page's in parallel); an error shows the nearest error slot.

// deferred reports whether m, a method of a pointer type, is a deferred
// value: func (ctx context.Context) (V, error).
func deferred(m reflect.Method) bool {
	mt := m.Type
	return mt.NumIn() == 2 && mt.In(1) == ctxType && mt.NumOut() == 2 && mt.Out(1) == errType &&
		!reservedMethods[m.Name]
}

// deferredNames are the deferred methods of the registered types.
func deferredNames(comps map[string]*componentType) map[string]bool {
	names := map[string]bool{}
	for _, ct := range comps {
		if ct.typ == nil {
			continue
		}
		pt := reflect.PointerTo(ct.typ)
		for i := 0; i < pt.NumMethod(); i++ {
			if m := pt.Method(i); deferred(m) {
				names[m.Name] = true
			}
		}
	}
	return names
}

var hasDeferredCache sync.Map // reflect.Type -> bool

// hasDeferred reports whether *t has a deferred method.
func hasDeferred(t reflect.Type) bool {
	if v, ok := hasDeferredCache.Load(t); ok {
		return v.(bool)
	}
	pt, has := reflect.PointerTo(t), false
	for i := 0; i < pt.NumMethod() && !has; i++ {
		has = deferred(pt.Method(i))
	}
	hasDeferredCache.Store(t, has)
	return has
}

// propsKey is the props passed to a stateless instance, for its
// deferred values' key: other props load them again.
func propsKey(sv reflect.Value, ct *componentType, passed []string) string {
	names := append([]string(nil), passed...)
	sort.Strings(names)
	var b strings.Builder
	for _, n := range names {
		fmt.Fprintf(&b, "%s=%#v;", n, sv.Field(ct.props[n].index).Interface())
	}
	return b.String()
}

// pageDeferNames is a copy of the pages' deferred names.
func (e *Engine) pageDeferNames() map[string]bool {
	e.deferMu.Lock()
	defer e.deferMu.Unlock()
	out := make(map[string]bool, len(e.deferNames))
	for n := range e.deferNames {
		out[n] = true
	}
	return out
}

// addDeferred adds page's deferred methods to the names the templates
// read with the context, parsing them again for a new one. Pages are
// known after New, when Page names them.
func (e *Engine) addDeferred(page any) error {
	pt := reflect.TypeOf(page)
	if pt == nil || pt.Kind() != reflect.Pointer {
		return nil
	}
	e.deferMu.Lock()
	added := false
	for i := 0; i < pt.NumMethod(); i++ {
		if m := pt.Method(i); deferred(m) && !e.deferNames[m.Name] {
			if e.deferNames == nil {
				e.deferNames = map[string]bool{}
			}
			e.deferNames[m.Name], added = true, true
		}
	}
	e.deferMu.Unlock()
	if !added || e.cfg.Dev {
		return nil // Dev parses them on each render
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	t, err := e.parse()
	if err != nil {
		return err
	}
	e.tmpl = t
	return nil
}

// deferUses maps a parsed template set to the deferred names its
// templates read, which a page loads in parallel once a browser joins.
var deferUses sync.Map // *template.Template -> map[string]bool

// passDefer rewrites each read of a deferred name, .Stats or $.Stats,
// into lvDefer $ . "Stats", which calls the method with the render's
// context. A read on a value without such a method is the field's.
func passDefer(t *template.Template, names map[string]bool) {
	used := map[string]bool{}
	deferUses.Store(t, used)
	if len(names) == 0 {
		return
	}
	for _, tt := range t.Templates() {
		if tt.Tree == nil || tt.Tree.Root == nil {
			continue
		}
		walk(tt.Tree.Root, true, func(n parse.Node, _ bool) {
			cmd, ok := n.(*parse.CommandNode)
			if !ok {
				return
			}
			for i, a := range cmd.Args {
				var dot parse.Node
				var idents []string
				switch a := a.(type) {
				case *parse.FieldNode:
					dot, idents = &parse.DotNode{NodeType: parse.NodeDot, Pos: a.Pos}, a.Ident
				case *parse.VariableNode:
					if a.Ident[0] != "$" || len(a.Ident) < 2 {
						continue
					}
					dot, idents = &parse.VariableNode{NodeType: parse.NodeVariable, Pos: a.Pos, Ident: []string{"$"}}, a.Ident[1:]
				default:
					continue
				}
				if !names[idents[0]] || i == 0 && len(cmd.Args) > 1 {
					continue // not deferred, or a method called with arguments
				}
				used[idents[0]] = true
				pos := a.Position()
				call := []parse.Node{
					&parse.IdentifierNode{NodeType: parse.NodeIdentifier, Pos: pos, Ident: "lvDefer"},
					&parse.VariableNode{NodeType: parse.NodeVariable, Pos: pos, Ident: []string{"$"}},
					dot,
					&parse.StringNode{NodeType: parse.NodeString, Pos: pos, Quoted: strconv.Quote(idents[0]), Text: idents[0]},
				}
				if i == 0 && len(idents) == 1 {
					cmd.Args = call
					break
				}
				var v parse.Node = &parse.PipeNode{NodeType: parse.NodePipe, Pos: pos,
					Cmds: []*parse.CommandNode{{NodeType: parse.NodeCommand, Pos: pos, Args: call}}}
				if len(idents) > 1 {
					v = &parse.ChainNode{NodeType: parse.NodeChain, Pos: pos, Node: v, Field: idents[1:]}
				}
				cmd.Args[i] = v
			}
		})
	}
}

// lvDefer is dot's name: a deferred method's value, cached in the
// session, or else the field or method as the template reads it.
func (s *templateSet) lvDefer(root, dot any, name string) (any, error) {
	v := reflect.ValueOf(dot)
	if !v.IsValid() {
		return nil, fmt.Errorf("can't evaluate field %s of nil", name)
	}
	m, ok := methodOf(v, name)
	if !ok || !deferred(m) {
		return fieldOf(v, name)
	}
	recv := v
	if recv.Kind() != reflect.Pointer {
		recv = addressable(v)
	}
	f, err := frameOf(root)
	if err != nil {
		// Outside a render: no cache.
		return callDeferred(context.Background(), recv, name)
	}
	ctx := withSession(f.r.ctx, f.r.s)
	if f.r.s == nil || !f.owns(dot) {
		return callDeferred(ctx, recv, name)
	}
	key := f.key + "\x00" + name
	if val, ok := f.r.s.deferGet(key); ok {
		return val, nil
	}
	val, err := callDeferred(ctx, recv, name)
	if err != nil {
		return nil, err // tried again on the next render
	}
	f.r.s.deferPut(key, val)
	return val, nil
}

// owns reports whether dot is the instance the frame renders, whose
// deferred values the session keeps under f.key.
func (f *frame) owns(dot any) bool {
	return f.owner != nil && hashable(dot) && f.owner == dot
}

func methodOf(v reflect.Value, name string) (reflect.Method, bool) {
	t := v.Type()
	if t.Kind() != reflect.Pointer {
		t = reflect.PointerTo(t)
	}
	return t.MethodByName(name)
}

// addressable is a pointer to a copy of v, for a pointer method.
func addressable(v reflect.Value) reflect.Value {
	if v.CanAddr() {
		return v.Addr()
	}
	p := reflect.New(v.Type())
	p.Elem().Set(v)
	return p
}

func callDeferred(ctx context.Context, recv reflect.Value, name string) (val any, err error) {
	if recv.Kind() == reflect.Pointer && recv.IsNil() {
		return nil, fmt.Errorf("nil pointer evaluating %s.%s", recv.Type(), name)
	}
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("live: %s.%s panicked: %v", typeLabel(recv.Type()), name, r)
		}
	}()
	out := recv.MethodByName(name).Call([]reflect.Value{reflect.ValueOf(&ctx).Elem()})
	if e := out[1].Interface(); e != nil {
		return nil, fmt.Errorf("%s: %w", name, e.(error))
	}
	return out[0].Interface(), nil
}

// fieldOf is v's field, method or map entry name, as the template's
// .name reads it.
func fieldOf(v reflect.Value, name string) (any, error) {
	if v.Kind() != reflect.Pointer && v.Kind() != reflect.Interface {
		if m := addressable(v).MethodByName(name); m.IsValid() {
			return callField(m, name)
		}
	}
	for v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface {
		if v.Kind() == reflect.Pointer {
			if m := v.MethodByName(name); m.IsValid() {
				return callField(m, name)
			}
		}
		if v.IsNil() {
			return nil, fmt.Errorf("nil pointer evaluating %s.%s", v.Type(), name)
		}
		v = v.Elem()
	}
	if m := v.MethodByName(name); m.IsValid() {
		return callField(m, name)
	}
	switch v.Kind() {
	case reflect.Struct:
		if sf, ok := v.Type().FieldByName(name); ok && sf.IsExported() {
			fv, err := v.FieldByIndexErr(sf.Index)
			if err != nil {
				return nil, err
			}
			return fv.Interface(), nil
		}
	case reflect.Map:
		if v.Type().Key().Kind() == reflect.String {
			e := v.MapIndex(reflect.ValueOf(name).Convert(v.Type().Key()))
			if !e.IsValid() {
				return nil, nil
			}
			return e.Interface(), nil
		}
	}
	return nil, fmt.Errorf("can't evaluate field %s in type %s", name, v.Type())
}

func callField(m reflect.Value, name string) (any, error) {
	mt := m.Type()
	if mt.NumIn() != 0 {
		return nil, fmt.Errorf("%s takes %d arguments", name, mt.NumIn())
	}
	out := m.Call(nil)
	switch {
	case len(out) == 1:
		return out[0].Interface(), nil
	case len(out) == 2 && mt.Out(1) == errType:
		if e := out[1].Interface(); e != nil {
			return nil, e.(error)
		}
		return out[0].Interface(), nil
	}
	return nil, fmt.Errorf("%s returns %d values", name, len(out))
}

// The session's deferred values, by owner key and name.

const deferCap = 512 // values kept per session before it starts over

func (s *Session) deferGet(key string) (any, bool) {
	s.deferMu.Lock()
	defer s.deferMu.Unlock()
	v, ok := s.deferred[key]
	return v, ok
}

func (s *Session) deferPut(key string, v any) {
	s.deferMu.Lock()
	defer s.deferMu.Unlock()
	if s.deferred == nil || len(s.deferred) >= deferCap {
		s.deferred = map[string]any{}
	}
	s.deferred[key] = v
}

// prefetch loads the page's deferred values its templates read, in
// parallel, before the render after the join.
func (s *Session) prefetch(ctx context.Context) {
	t, err := s.e.templates()
	if err != nil {
		return
	}
	u, _ := deferUses.Load(t)
	used, _ := u.(map[string]bool)
	pv := reflect.ValueOf(s.page)
	if len(used) == 0 || pv.Kind() != reflect.Pointer || pv.IsNil() {
		return
	}
	var names []string
	for name := range used {
		if m, ok := pv.Type().MethodByName(name); ok && deferred(m) {
			if _, ok := s.deferGet("\x00" + name); !ok {
				names = append(names, name)
			}
		}
	}
	sort.Strings(names)
	ctx = withSession(ctx, s)
	var wg sync.WaitGroup
	for _, name := range names {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if v, err := callDeferred(ctx, pv, name); err == nil {
				s.deferPut("\x00"+name, v)
			} // an error comes again from the render, to its error slot
		}()
	}
	wg.Wait()
}

// Reload drops the session's deferred values named (all of them with
// no names), so the next render, the one after the event handler that
// calls it, loads them again.
//
//	func (p *Dashboard) Refresh(ctx context.Context) error {
//		live.Reload(ctx, "Stats")
//		return nil
//	}
func Reload(ctx context.Context, names ...string) {
	s, _ := ctx.Value(sessionKey{}).(*Session)
	if s == nil {
		return
	}
	s.deferMu.Lock()
	defer s.deferMu.Unlock()
	if len(names) == 0 {
		s.deferred = nil
		return
	}
	for key := range s.deferred {
		i := strings.LastIndexByte(key, 0)
		for _, n := range names {
			if key[i+1:] == n {
				delete(s.deferred, key)
			}
		}
	}
}
