package live

import (
	"context"
	"fmt"
	"html/template"
	"reflect"
	"sort"
	"strings"
	"sync"
	"unicode"
)

// Component is embedded by a stateless component: a struct whose fields
// are its props and whose template is <name>.html, beside it
// or under components/.
//
//	type Button struct {
//		live.Component
//		Variant string `default:"secondary"`
//		Children live.Node
//	}
//
//	var _ = live.Register[Button]()
type Component struct {
	extra []attrKV
	cid   string // a live component's DOM id
}

// LiveComponent is embedded by a component that keeps state and handles
// its own events.
type LiveComponent struct{ Component }

// Layout is embedded by the component every page renders in on its
// first load: a whole document, with the page as its Children.
//
//	type AppLayout struct {
//		live.Layout
//		Title    string `default:"My app"`
//		Children live.Node
//	}
type Layout struct{ Component }

// Node is rendered markup passed into a component: the field named
// Children (or tagged live:"default") gets the tag's children, other Node
// fields are named slots, <x-slot:footer> for Footer. An empty Node is
// false in {{if}}.
type Node = template.HTML

// Attrs is a field that accepts any attribute the caller sets that isn't
// a prop, for components that forward arbitrary attributes.
type Attrs map[string]string

type attrKV struct {
	name  string
	value any
}

// LiveAttrs renders the caller's extra attributes merged over the
// element's own; templates get it from the compiler, not by hand.
func (c *Component) LiveAttrs(own ...any) (template.HTMLAttr, error) {
	var callerOrder []string
	caller := map[string]any{}
	if c != nil {
		for _, a := range c.extra {
			if _, seen := caller[a.name]; !seen {
				callerOrder = append(callerOrder, a.name)
			}
			caller[a.name] = a.value
		}
	}
	if c != nil && c.cid != "" {
		own = append([]any{"data-lv-c", c.cid}, own...)
	}
	a, err := renderAttrs(map[string]any{"$attrs": caller, "$order": callerOrder}, own)
	if a != "" {
		a = " " + a // the compiler writes <tag{{$.LiveAttrs}}>
	}
	return a, err
}

// LiveClass is the caller's class attribute, with a leading space, for a
// root element whose own class is computed with {{if}}.
func (c *Component) LiveClass() string {
	var out string
	if c != nil {
		for _, a := range c.extra {
			if a.name == "class" && a.value != nil {
				out = " " + fmt.Sprint(a.value)
			}
		}
	}
	return out
}

func (c *Component) liveComponent() *Component { return c }

type componentHolder interface{ liveComponent() *Component }

// componentType is a registered component.
type componentType struct {
	tag      string // "cart-item"
	typ      reflect.Type
	live     bool
	layout   bool           // embeds Layout
	base     *componentType // the component it embeds, which wraps its template
	baseIdx  int
	props    map[string]propField // by attribute name
	order    []string
	slots    map[string]int // slot name ("" default) -> field index
	attrs    int            // Attrs field index, or -1
	defaults []func(v reflect.Value) error
}

type propField struct {
	index    int
	required bool
	typ      reflect.Type
}

var registry = struct {
	sync.Mutex
	byTag map[string]*componentType
}{byTag: map[string]*componentType{}}

// Register makes T, a struct embedding Component or LiveComponent,
// available to templates that import it: CartItem is <CartItem> after
// import CartItem from "./cart_item" in <script setup>. Call it next
// to the type, once: var _ = live.Register[CartItem]()
//
// Register panics when T is not a component, or when another type
// already took its tag.
func Register[T any]() struct{} {
	t := reflect.TypeFor[T]()
	ct, err := describe(t)
	if err != nil {
		panic(err)
	}
	registry.Lock()
	defer registry.Unlock()
	if prev, ok := registry.byTag[ct.tag]; ok {
		if prev.typ == t {
			return struct{}{}
		}
		panic(fmt.Sprintf("live: %s and %s both have the template %s.html; rename one", typeName(prev.typ), typeName(t), strings.ReplaceAll(ct.tag, "-", "_")))
	}
	registry.byTag[ct.tag] = ct
	return struct{}{}
}

func typeName(t reflect.Type) string { return t.PkgPath() + "." + t.Name() }

var (
	componentT     = reflect.TypeFor[Component]()
	liveComponentT = reflect.TypeFor[LiveComponent]()
	layoutT        = reflect.TypeFor[Layout]()
	slotT          = reflect.TypeFor[Node]()
	holderT        = reflect.TypeFor[componentHolder]()
	attrsT         = reflect.TypeFor[Attrs]()
)

func describe(t reflect.Type) (*componentType, error) {
	if t.Kind() != reflect.Struct {
		return nil, fmt.Errorf("live: Register[%s]: a component is a struct", t)
	}
	if err := checkHooks(reflect.PointerTo(t), false); err != nil {
		return nil, err
	}
	ct := &componentType{tag: kebab(t.Name()), typ: t, props: map[string]propField{}, slots: map[string]int{}, attrs: -1}
	embeds := false
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if f.Anonymous && (f.Type == componentT || f.Type == liveComponentT || f.Type == layoutT) {
			embeds, ct.live, ct.layout = true, f.Type == liveComponentT, f.Type == layoutT
			continue
		}
		if f.Anonymous && f.Type.Kind() == reflect.Struct && reflect.PointerTo(f.Type).Implements(holderT) {
			// Another component: its template wraps this one's, which
			// is its Children.
			base, err := describe(f.Type)
			if err != nil {
				return nil, err
			}
			if base.live {
				return nil, fmt.Errorf("live: %s embeds %s, a live component; embed a stateless one, or use it as a tag", t.Name(), f.Type.Name())
			}
			if _, ok := base.slots[""]; !ok {
				return nil, fmt.Errorf("live: %s embeds %s, which has no Children live.Node field to hold %s's template", t.Name(), f.Type.Name(), t.Name())
			}
			embeds, ct.base, ct.baseIdx, ct.layout = true, base, i, base.layout
			for _, d := range base.defaults {
				idx, d := i, d
				ct.defaults = append(ct.defaults, func(s reflect.Value) error { return d(s.Field(idx)) })
			}
			continue
		}
		if !f.IsExported() {
			continue
		}
		tag := f.Tag.Get("live")
		if tag == "-" {
			continue // not a prop
		}
		name, opts, _ := strings.Cut(tag, ",")
		if name == "" || name == "required" || name == "default" || name == "client" {
			if name != "" {
				opts = name + "," + opts
			}
			name = kebab(f.Name)
		}
		switch f.Type {
		case slotT:
			if f.Name == "Children" || hasTagOption(opts, "default") {
				ct.slots[""] = i
			} else {
				ct.slots[name] = i
			}
			continue
		case attrsT:
			ct.attrs = i
			continue
		}
		ct.props[name] = propField{index: i, required: hasTagOption(opts, "required"), typ: f.Type}
		ct.order = append(ct.order, name)
		if def, ok := f.Tag.Lookup("default"); ok {
			v, err := convert(f.Type, def)
			if err != nil {
				return nil, fmt.Errorf("live: %s.%s: default %q: %v", t.Name(), f.Name, def, err)
			}
			idx := i
			ct.defaults = append(ct.defaults, func(s reflect.Value) error { s.Field(idx).Set(v); return nil })
		}
	}
	if !embeds {
		return nil, fmt.Errorf("live: Register[%s]: embed live.Component (stateless), live.LiveComponent (stateful) or live.Layout", t.Name())
	}
	if ct.base != nil && ct.live {
		return nil, fmt.Errorf("live: %s embeds %s, so it is stateless: it can't also embed live.LiveComponent", t.Name(), ct.base.typ.Name())
	}
	if _, ok := ct.slots[""]; ct.layout && !ok {
		return nil, fmt.Errorf("live: %s embeds live.Layout, so it has a Children live.Node field, where the page goes", t.Name())
	}
	if !ct.live {
		pt := reflect.PointerTo(t)
		for i := 0; i < pt.NumMethod(); i++ {
			m := pt.Method(i)
			if _, hook := hooks[false][m.Name]; !hook && !deferred(m) && m.Type.NumIn() >= 2 && m.Type.In(1) == ctxType {
				return nil, fmt.Errorf("live: %s.%s handles events, so %s embeds live.LiveComponent, not live.Component", t.Name(), m.Name, t.Name())
			}
		}
	}
	return ct, nil
}

// registered is a snapshot of the registry.
func registered() map[string]*componentType {
	registry.Lock()
	defer registry.Unlock()
	out := make(map[string]*componentType, len(registry.byTag))
	for k, v := range registry.byTag {
		out[k] = v
	}
	return out
}

// newInstance builds a component for one use: defaults, Init, then props.
func (ct *componentType) newInstance(ctx context.Context) (reflect.Value, error) {
	v := reflect.New(ct.typ)
	for _, d := range ct.defaults {
		if err := d(v.Elem()); err != nil {
			return v, err
		}
	}
	if f, ok := ctx.Value(injectKey{}).(func(context.Context, any)); ok {
		f(ctx, v.Interface())
	}
	return v, callHook(v, "Init", ctx, nil)
}

// kebab turns CartItem into cart-item and HTMLView into html-view.
func kebab(s string) string {
	var b strings.Builder
	rs := []rune(s)
	for i, r := range rs {
		if unicode.IsUpper(r) {
			if i > 0 && (unicode.IsLower(rs[i-1]) || i+1 < len(rs) && unicode.IsLower(rs[i+1])) {
				b.WriteByte('-')
			}
			r = unicode.ToLower(r)
		}
		b.WriteRune(r)
	}
	return b.String()
}

func sortedTags(m map[string]*componentType) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, "x-"+k)
	}
	sort.Strings(out)
	return out
}
