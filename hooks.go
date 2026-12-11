package live

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"sort"
	"strings"
)

// Hooks are the methods the engine calls by name. Each may take any of its
// arguments, in order, and the ones that run code may return an error or
// nothing:
//
//	page       Mount(ctx, r *http.Request) error   Connected(ctx) error
//	           HandleParams(ctx, u *url.URL) error
//	           Template() string   Title() string   Layout() string
//	component  Init(ctx) error   Mount(ctx) error   Update(ctx) error
//
// So Mount(), Mount(ctx), Mount(r) and Mount(ctx, r) error all work on a
// page. A method of one of these names that fits none of its forms is an
// error from Page and Register, not a method that never runs.
type hookSpec struct {
	params []reflect.Type // the arguments it may take, in order
	result reflect.Type   // its one result; nil: an error or nothing
}

var (
	reqType    = reflect.TypeFor[*http.Request]()
	urlType    = reflect.TypeFor[*url.URL]()
	errorType  = reflect.TypeFor[error]()
	stringType = reflect.TypeFor[string]()
)

var hooks = map[bool]map[string]hookSpec{
	true: { // pages
		"Mount":     {params: []reflect.Type{ctxType, reqType}},
		"Template":  {result: stringType},
		"Title":     {result: stringType},
		"Layout":    {result: stringType},
		"Connected": {params: []reflect.Type{ctxType}},
		// HandleParams runs after Mount and on every patch: the page's
		// URL changed, the page stays.
		"HandleParams": {params: []reflect.Type{ctxType, urlType}},
	},
	false: { // components
		"Init":   {params: []reflect.Type{ctxType}},
		"Mount":  {params: []reflect.Type{ctxType}},
		"Update": {params: []reflect.Type{ctxType}},
	},
}

// fits reports whether mt is one of the spec's forms; its arguments start
// at first (1 to skip a receiver).
func (h hookSpec) fits(mt reflect.Type, first int) bool {
	at := 0
	for i := first; i < mt.NumIn(); i++ {
		for at < len(h.params) && h.params[at] != mt.In(i) {
			at++
		}
		if at == len(h.params) {
			return false
		}
		at++
	}
	if h.result != nil {
		return mt.NumOut() == 1 && mt.Out(0) == h.result
	}
	return mt.NumOut() == 0 || (mt.NumOut() == 1 && mt.Out(0) == errorType)
}

// form is the spec written out for an error message.
func (h hookSpec) form(name string) string {
	if h.result != nil {
		return name + "() " + h.result.String()
	}
	var in []string
	for _, p := range h.params {
		in = append(in, p.String())
	}
	return name + "(" + strings.Join(in, ", ") + ") error, each argument and the error optional"
}

// checkHooks reports a hook of pt, a pointer to a page or component
// struct, that fits none of its forms.
func checkHooks(pt reflect.Type, page bool) error {
	kind := "component"
	if page {
		kind = "page"
	}
	names := make([]string, 0, len(hooks[page]))
	for name := range hooks[page] {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		m, ok := pt.MethodByName(name)
		if !ok {
			continue
		}
		mt := m.Type
		var in, out []string
		for i := 1; i < mt.NumIn(); i++ {
			in = append(in, mt.In(i).String())
		}
		for i := 0; i < mt.NumOut(); i++ {
			out = append(out, mt.Out(i).String())
		}
		h := hooks[page][name]
		if h.fits(mt, 1) {
			continue
		}
		got := name + "(" + strings.Join(in, ", ") + ")"
		switch len(out) {
		case 0:
		case 1:
			got += " " + out[0]
		default:
			got += " (" + strings.Join(out, ", ") + ")"
		}
		return fmt.Errorf("live: %s.%s is %s, so it would never run; a %s's %s is %s", typeLabel(pt), name, got, kind, name, h.form(name))
	}
	return nil
}

// callHook calls v's hook name, if it has one, with the arguments it
// takes. checkHooks has vouched for its form.
func callHook(v reflect.Value, name string, ctx context.Context, r *http.Request) error {
	m := v.MethodByName(name)
	if !m.IsValid() {
		return nil
	}
	mt := m.Type()
	args := make([]reflect.Value, mt.NumIn())
	for i := range args {
		switch mt.In(i) {
		case ctxType:
			args[i] = reflect.ValueOf(&ctx).Elem()
		case reqType:
			args[i] = reflect.ValueOf(r)
		case urlType:
			var u *url.URL
			if r != nil {
				u = r.URL
			}
			args[i] = reflect.ValueOf(u)
		default:
			return fmt.Errorf("live: %s.%s takes a %s", typeLabel(v.Type()), name, mt.In(i))
		}
	}
	out := m.Call(args)
	if len(out) == 1 && mt.Out(0) == errorType && !out[0].IsNil() {
		return out[0].Interface().(error)
	}
	return nil
}
