package livelaravel

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"unsafe"

	"go.laravel.com"
	"go.laravel.com/web"
)

// Every live callback after the first render (an event, a patch,
// Connected) runs inside a request to the page's address, dispatched
// in-process through the app: the global middleware, the web group and
// the route's own. So the callback sees what a page load sees, fresh
// for each message: the signed-in user, the session (saved when the
// message ends), the services, the route's parameters and what its
// middleware load. When the middleware answer instead (a redirect to
// sign in, a 403), the browser goes there.

type withinKey struct{}

// dispatcher is the app's routes behind its global middleware, built
// once the routes are all registered.
type dispatcher struct {
	once   sync.Once
	kernel *web.Kernel
	err    error
}

func (p *Package) dispatch() (*web.Kernel, error) {
	d := &p.disp
	d.once.Do(func() {
		if p.web == nil {
			d.err = fmt.Errorf("livelaravel: no web routes to run live messages through")
			return
		}
		h, err := p.web.Handler()
		if err != nil {
			d.err = err
			return
		}
		handler := web.Handler(h)
		if p.mw != nil {
			handler = handler.Through(p.mw.Global...)
		}
		d.kernel = &web.Kernel{
			Config:  p.appCfg,
			Handler: handler,
			// The message's context already carries the application
			// (the transport's request went through the app).
			Scope: func(r *web.Request) context.Context { return r.Context() },
			Background: func(ctx context.Context, work func(ctx context.Context)) {
				laravel.Background(ctx, func(ctx context.Context) error {
					work(ctx)
					return nil
				})
			},
		}
	})
	return d.kernel, d.err
}

// within is the engine's Config.Within.
func (p *Package) within(w http.ResponseWriter, base *http.Request, u string, run func(ctx context.Context)) string {
	k, err := p.dispatch()
	if err != nil {
		slog.ErrorContext(base.Context(), "livelaravel: live messages run without the route's middleware", "error", err)
		run(base.Context())
		return ""
	}
	target, err := url.Parse(u)
	if err != nil {
		return u
	}
	ran := false
	marker := func(ctx context.Context) {
		ran = true
		run(ctx)
	}
	hr := base.Clone(context.WithValue(context.WithoutCancel(base.Context()), withinKey{}, marker))
	hr.Method = http.MethodGet
	hr.URL = &url.URL{Path: target.Path, RawPath: target.RawPath, RawQuery: target.RawQuery}
	hr.RequestURI = target.RequestURI()
	hr.Body, hr.ContentLength = http.NoBody, 0
	hr.Header = base.Header.Clone()
	for name := range hr.Header {
		switch n := strings.ToLower(name); {
		case n == "upgrade", n == "connection", n == "content-type", n == "content-length",
			strings.HasPrefix(n, "sec-websocket-"), strings.HasPrefix(n, "x-live-"), n == "origin":
			hr.Header.Del(name)
		}
	}
	hr.Header.Set("Accept", "text/html")
	rec := &recorder{header: http.Header{}}
	k.ServeHTTP(rec, hr)
	if ran {
		if w != nil {
			for _, c := range rec.header.Values("Set-Cookie") {
				w.Header().Add("Set-Cookie", c) // a session saved by the message
			}
		}
		return ""
	}
	if rec.status >= 300 && rec.status < 400 && rec.header.Get("Location") != "" {
		return rec.header.Get("Location")
	}
	return u
}

// recorder keeps a message's response: its status and headers.
type recorder struct {
	header http.Header
	status int
}

func (r *recorder) Header() http.Header { return r.header }
func (r *recorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	return len(b), nil
}
func (r *recorder) WriteHeader(status int) {
	if r.status == 0 {
		r.status = status
	}
}

// runMessage runs a live message's callback when r is one, dispatched by
// within; false for any other request.
func runMessage(r *web.Request) bool {
	run, ok := r.Context().Value(withinKey{}).(func(context.Context))
	if !ok {
		return false
	}
	run(context.WithValue(r.Context(), requestKey{}, r))
	return true
}

// goBackground is the engine's Config.Go: work the app's shutdown waits
// for, whose errors and panics are reported.
func goBackground(ctx context.Context, work func(ctx context.Context)) {
	defer func() {
		if recover() != nil { // no application on ctx
			go work(ctx)
		}
	}()
	laravel.Background(ctx, func(ctx context.Context) error {
		work(ctx)
		return nil
	})
}

// Dependency injection: a page's or component's fields whose type is
// one of the app's services (a services value, or one of its fields)
// are filled before Mount and Init, and again for every message.

// Services names where the app's services come from, such as the app's
// services.From; each value's own type and its fields' types are
// injected into pages and components by type.
func (p *Package) Services(from ...func(ctx context.Context) any) *Package {
	p.services = append(p.services, from...)
	return p
}

type injection struct {
	field []int // index path into the page struct
	src   int   // which services value
	in    []int // field of that value; nil for the value itself
}

func (p *Package) inject(ctx context.Context, v any) {
	if len(p.services) == 0 {
		return
	}
	rv := reflect.ValueOf(v)
	if rv.Kind() != reflect.Pointer || rv.Elem().Kind() != reflect.Struct {
		return
	}
	vals := make([]reflect.Value, len(p.services))
	for i, from := range p.services {
		vals[i] = serviceValue(ctx, from)
		if !vals[i].IsValid() {
			return // a context without the application, such as a test's
		}
	}
	plan := p.plan(rv.Elem().Type(), vals)
	for _, in := range plan {
		src := vals[in.src]
		if in.in != nil {
			src = reflect.Indirect(src).FieldByIndex(in.in)
		}
		f := rv.Elem().FieldByIndex(in.field)
		reflect.NewAt(f.Type(), unsafe.Pointer(f.UnsafeAddr())).Elem().Set(src)
	}
}

func serviceValue(ctx context.Context, from func(context.Context) any) (v reflect.Value) {
	defer func() {
		if recover() != nil {
			v = reflect.Value{}
		}
	}()
	return reflect.ValueOf(from(ctx))
}

// plan is the fields of t to fill, worked out once per type.
func (p *Package) plan(t reflect.Type, vals []reflect.Value) []injection {
	if cached, ok := p.plans.Load(t); ok {
		return cached.([]injection)
	}
	type source struct {
		src int
		in  []int
		at  string
	}
	by := map[reflect.Type][]source{}
	for i, v := range vals {
		by[v.Type()] = append(by[v.Type()], source{src: i, at: v.Type().String()})
		st := v.Type()
		if st.Kind() == reflect.Pointer {
			st = st.Elem()
		}
		if st.Kind() != reflect.Struct {
			continue
		}
		for j := 0; j < st.NumField(); j++ {
			f := st.Field(j)
			if !f.IsExported() || f.Type.Kind() != reflect.Pointer && f.Type.Kind() != reflect.Interface {
				continue
			}
			by[f.Type] = append(by[f.Type], source{src: i, in: f.Index, at: st.String() + "." + f.Name})
		}
	}
	var plan []injection
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if f.Anonymous {
			continue
		}
		srcs := by[f.Type]
		switch {
		case len(srcs) == 1:
			plan = append(plan, injection{field: f.Index, src: srcs[0].src, in: srcs[0].in})
		case len(srcs) > 1:
			names := make([]string, len(srcs))
			for k, s := range srcs {
				names[k] = s.at
			}
			slog.Warn(fmt.Sprintf("livelaravel: %s.%s is not injected: %s match its type; give it a type only one of them has", t, f.Name, strings.Join(names, " and ")))
		}
	}
	p.plans.Store(t, plan)
	return plan
}
