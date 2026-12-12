package live

import (
	"bytes"
	"context"
	"fmt"
	"html/template"
	"reflect"
	"strings"
	"sync"
)

// A render is one execution of a page's or a live component's template.
// Template funcs reach it through $, the template's root data: the page,
// or a component instance, each registered here while the render runs.
type renderPass struct {
	ctx  context.Context
	s    *Session // nil outside a session: live components start fresh
	dots []any    // the callers' dots while their slots render
	// slotLive is, per slot being rendered, whether it lands in a live
	// component, where its events need the caller's scope.
	slotLive []bool
	seen     map[string]bool
	count    map[string]int
	owners   []any
	occ      map[occKey]int   // per instance and tracked part, how often it ran
	ctxFns   template.FuncMap // Config.ContextFuncs for ctx, made on first use
}

// renders maps a template root ($) to its render and live scope.
var renders sync.Map // any -> *frame

type frame struct {
	r    *renderPass
	path string // the live component's identity path; "" for the page
	cid  string // its DOM id; "" for the page
	// owner is the page or component instance rendering, and key where
	// the session keeps its deferred values.
	owner any
	key   string
}

func (r *renderPass) enter(owner any, path, cid string) {
	r.enterAs(owner, &frame{r: r, path: path, cid: cid, owner: owner, key: path})
}

// enterAs registers the frame fr under at, a template root.
func (r *renderPass) enterAs(at any, fr *frame) {
	renders.Store(at, fr)
	r.owners = append(r.owners, at)
}

func (r *renderPass) done() {
	for _, o := range r.owners {
		renders.Delete(o)
	}
}

func frameOf(root any) (*frame, error) {
	if hashable(root) {
		if v, ok := renders.Load(root); ok {
			return v.(*frame), nil
		}
	}
	return nil, fmt.Errorf("live: a component rendered outside a live page or component (inside {{template}} called with another dot than the page's or component's, make the partial a component)")
}

// hashable reports whether v can key a map: $ in a {{template}} called
// with a struct holding a slice can't.
func hashable(v any) (ok bool) {
	defer func() {
		if recover() != nil {
			ok = false
		}
	}()
	_ = map[any]bool{v: true}
	return true
}

// execute runs template name with root as its data, as a render.
func (e *Engine) execute(t *template.Template, r *renderPass, name string, root any, path, cid string) (string, error) {
	r.enter(root, path, cid)
	defer r.done()
	var buf bytes.Buffer
	if err := executeTo(t, &buf, name, root); err != nil {
		return "", err
	}
	return buf.String(), nil
}

func (s *templateSet) funcs() template.FuncMap {
	return template.FuncMap{
		// lvCtx calls a Config.ContextFuncs function with the render's
		// context (see passContext).
		"lvCtx": func(root any, name string, args ...any) (any, error) {
			fn, err := s.ctxFunc(root, name)
			if err != nil {
				return nil, err
			}
			return callFunc(name, fn, args)
		},
		// lvDefer reads a deferred method (see passDefer).
		"lvDefer": s.lvDefer,
		"slotDot": func(root any) ([]any, error) {
			f, err := frameOf(root)
			if err != nil {
				return nil, err
			}
			if len(f.r.dots) == 0 {
				return nil, fmt.Errorf("live: a slot rendered outside its component")
			}
			return []any{f.r.dots[len(f.r.dots)-1]}, nil
		},
		// liveScope is the caller's scope for events in slot contents
		// that land inside a live component; nil when they don't.
		"liveScope": func(root any) (any, error) {
			f, err := frameOf(root)
			if err != nil {
				return nil, err
			}
			if n := len(f.r.slotLive); n == 0 || !f.r.slotLive[n-1] {
				return nil, nil
			}
			return f.cid, nil
		},
		"liveScopeAttr": func(root any) (template.HTMLAttr, error) {
			f, err := frameOf(root)
			if err != nil {
				return "", err
			}
			if n := len(f.r.slotLive); n == 0 || !f.r.slotLive[n-1] {
				return "", nil
			}
			return template.HTMLAttr(`lv-scope="` + f.cid + `"`), nil
		},
		"xnew": s.xnew,
		// lvBase renders the component's own template and hands it, as
		// Children, to the component it embeds, which it returns.
		"lvBase": func(root any, tag string) (any, error) {
			f, err := frameOf(root)
			if err != nil {
				return nil, err
			}
			ct := s.comps[tag]
			var buf bytes.Buffer
			if err := executeTo(s.t, &buf, "x-"+tag+":own", root); err != nil {
				return nil, err
			}
			rv := reflect.ValueOf(root).Elem()
			bv := rv.Field(ct.baseIdx)
			// The embedded component's props take the values of fields
			// of the same name and type, set on the outer one.
			for _, p := range ct.base.props {
				bf := ct.base.typ.Field(p.index)
				if of, ok := ct.typ.FieldByName(bf.Name); ok && len(of.Index) == 1 && of.Type == bf.Type {
					if v := rv.Field(of.Index[0]); !v.IsZero() {
						bv.Field(p.index).Set(v)
					}
				}
			}
			bv.Field(ct.base.slots[""]).SetString(buf.String())
			b := bv.Addr().Interface()
			f.r.enter(b, f.path, f.cid)
			return b, nil
		},
		// lvC and lvE mark a live component's render, for its own tree.
		"lvC": func(root any) (template.HTML, error) {
			f, err := frameOf(root)
			if err != nil {
				return "", err
			}
			return template.HTML(mInst + f.cid + "\x00"), nil
		},
		"lvE": func() template.HTML { return template.HTML(mInstEnd) },
	}
}

// xnew makes the component for one use of its tag: a fresh instance for
// a stateless component, the session's instance for a live one.
func (s *templateSet) xnew(root, dot any, tag, site string, kv ...any) (any, error) {
	ct := s.comps[tag]
	if ct == nil {
		return nil, fmt.Errorf("live: no component %s", pascal(tag))
	}
	f, err := frameOf(root)
	if err != nil {
		return nil, err
	}
	r := f.r
	if ct == suspenseCT {
		return s.suspend(f, root, dot, kv)
	}

	var key any
	for i := 0; i+1 < len(kv); i += 2 {
		if kv[i] == "$key" {
			key = kv[i+1]
		}
	}

	var v reflect.Value
	var entry *liveEntry
	path, cid := f.path, f.cid
	if ct.live {
		id := f.path + "/" + site
		if key != nil {
			id += "#" + fmt.Sprint(key)
		} else {
			r.count[id]++
			id += fmt.Sprintf("@%d", r.count[id])
		}
		if r.seen[id] {
			return nil, fmt.Errorf("live: <%s key=%q> is used twice in one list; keys must be unique", ct.typ.Name(), fmt.Sprint(key))
		}
		r.seen[id] = true
		path = id
		if r.s != nil {
			entry = r.s.comps[id]
		}
		if entry == nil {
			nv, err := ct.newInstance(r.ctx)
			if err != nil {
				return nil, err
			}
			entry = &liveEntry{ct: ct, inst: nv, fresh: true}
			if r.s != nil {
				r.s.nextC++
				entry.cid = fmt.Sprintf("c%d", r.s.nextC)
				r.s.comps[id] = entry
				r.s.byCID[entry.cid] = id
			} else {
				entry.cid = "c0"
			}
		}
		v = entry.inst
		cid = entry.cid
	} else {
		nv, err := ct.newInstance(r.ctx)
		if err != nil {
			return nil, err
		}
		v = nv
	}
	sv := v.Elem()
	comp := v.Interface().(componentHolder).liveComponent()
	comp.extra = comp.extra[:0]
	comp.cid = ""
	if ct.live {
		comp.cid = cid
	}
	if ct.attrs >= 0 {
		sv.Field(ct.attrs).Set(reflect.Zero(sv.Field(ct.attrs).Type()))
	}
	var passed []string
	on := map[string]string{}
	for i := 0; i+1 < len(kv); i += 2 {
		k := kv[i].(string)
		val := kv[i+1]
		switch {
		case k == "$key":
		case strings.HasPrefix(k, "$on:"):
			if entry != nil {
				on[strings.TrimPrefix(k, "$on:")] = val.(string)
			}
		case strings.HasPrefix(k, "$slot:"):
			var buf bytes.Buffer
			r.dots = append(r.dots, dot)
			inLive := ct.live || len(r.slotLive) > 0 && r.slotLive[len(r.slotLive)-1]
			r.slotLive = append(r.slotLive, inLive)
			err := executeTo(s.t, &buf, val.(string), root)
			r.dots = r.dots[:len(r.dots)-1]
			r.slotLive = r.slotLive[:len(r.slotLive)-1]
			if err != nil {
				return nil, err
			}
			sv.Field(ct.slots[strings.TrimPrefix(k, "$slot:")]).SetString(buf.String())
		case strings.HasPrefix(k, "$extra:"):
			name := strings.TrimPrefix(k, "$extra:")
			comp.extra = append(comp.extra, attrKV{name, val})
			if ct.attrs >= 0 {
				f := sv.Field(ct.attrs)
				if f.IsNil() {
					f.Set(reflect.ValueOf(Attrs{}))
				}
				f.SetMapIndex(reflect.ValueOf(name), reflect.ValueOf(fmt.Sprint(val)))
			}
		default:
			p := ct.props[k]
			f := sv.Field(p.index)
			passed = append(passed, k)
			if val == nil {
				f.Set(reflect.Zero(f.Type()))
				continue
			}
			rv := reflect.ValueOf(val)
			if rv.Type().AssignableTo(f.Type()) {
				f.Set(rv)
				continue
			}
			cv, err := convert(f.Type(), val)
			if err != nil {
				return nil, fmt.Errorf("<%s %s>: a %s doesn't fit %s.%s, a %s", ct.typ.Name(), k, rv.Type(), ct.typ.Name(), ct.typ.Field(p.index).Name, f.Type())
			}
			f.Set(cv)
		}
	}
	if entry != nil {
		props := ct.propValues(sv, passed)
		switch {
		case entry.fresh:
			entry.fresh = false
			if err := callHook(v, "Mount", withSession(r.ctx, r.s), nil); err != nil {
				return nil, err
			}
		case !reflect.DeepEqual(props, entry.props):
			if err := callHook(v, "Update", withSession(r.ctx, r.s), nil); err != nil {
				return nil, err
			}
		}
		entry.props = props
		entry.on = on
		entry.parent = f.path
	}
	dkey := path
	if !ct.live && hasDeferred(ct.typ) {
		// A stateless instance is made again each render: its deferred
		// values are kept by place and props.
		at := f.key + "/" + site
		r.count["s:"+at]++
		dkey = fmt.Sprintf("%s@%d?%s", at, r.count["s:"+at], propsKey(sv, ct, passed))
	}
	r.enterAs(v.Interface(), &frame{r: r, path: path, cid: cid, owner: v.Interface(), key: dkey})
	return v.Interface(), nil
}

// liveEntry is a session's live component instance.
type liveEntry struct {
	ct     *componentType
	inst   reflect.Value // *T
	cid    string
	props  map[string]any
	fresh  bool
	on     map[string]string // emitted event -> the parent's handler
	parent string            // the parent's identity path; "" for the page
}

// propValues is what the parent passed: a live component's other
// fields are its own state, so changing them is no Update.
func (ct *componentType) propValues(sv reflect.Value, passed []string) map[string]any {
	out := make(map[string]any, len(passed))
	for _, name := range passed {
		out[name] = sv.Field(ct.props[name].index).Interface()
	}
	return out
}

func withSession(ctx context.Context, s *Session) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if s == nil {
		return ctx
	}
	return context.WithValue(ctx, sessionKey{}, s)
}
