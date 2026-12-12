package livelaravel

import (
	"cmp"
	"context"
	"fmt"
	"html/template"
	"net/url"
	"reflect"

	"go.laravel.com/head"
	"go.laravel.com/session"
	"go.laravel.com/validation"
	"go.laravel.com/view"
	"go.laravel.com/web"
)

// pureNames are the framework's view helpers whose result depends on
// their arguments only. Live keeps its own list and json.
var pureNames = []string{
	"upper", "lower", "title", "date", "default", "round",
	"join", "first", "last", "sort", "reverse", "unique", "pluck", "groupBy",
	"batch", "sum", "min", "max", "seq", "merge", "methodField",
}

// ctxNames are the framework's helpers that read the app or the
// request through their context, used as the framework defines them.
var ctxNames = []string{
	"route", "url", "config", "viteAsset", "vendorAsset", "cspNonce",
	"feature", "user", "shared", "forHumans", "compactForHumans", "now", "dump",
}

// pureFuncs are the framework's pure view helpers, for Config.PureFuncs.
func pureFuncs() template.FuncMap {
	all := view.Funcs(context.Background())
	out := template.FuncMap{}
	for _, n := range pureNames {
		if f, ok := all[n]; ok {
			out[n] = f
		}
	}
	return out
}

// contextFuncs are the helpers that need the render's request, for
// Config.ContextFuncs: the framework's own where they read only the
// context, and the same helpers over the request's session where the
// framework's need its view rendering.
func contextFuncs(ctx context.Context) template.FuncMap {
	all := view.Funcs(ctx)
	out := template.FuncMap{}
	for _, n := range ctxNames {
		if f, ok := all[n]; ok {
			out[n] = f
		}
	}
	sess := func(helper string) (*session.Session, error) {
		r := Request(ctx)
		if r == nil {
			return nil, fmt.Errorf("livelaravel: %s needs the request, but this render has none (in a {{template}} called with another dot than the page's, pass the value from the page instead)", helper)
		}
		if !r.HasSession() {
			return nil, nil
		}
		return r.Session(), nil
	}
	user := func() any {
		if f, ok := all["user"].(func() any); ok {
			return f()
		}
		return nil
	}
	token := func() (string, error) {
		s, err := sess("csrfToken")
		if s == nil {
			return "", err
		}
		return s.Token(), nil
	}
	oldInput := func(field string) (any, bool, error) {
		s, err := sess("old")
		if s == nil {
			return nil, false, err
		}
		v, ok := s.OldInput(field)
		return v, ok, nil
	}
	errs := func(bag ...string) (validation.Errors, error) {
		s, err := sess("errors")
		if s == nil {
			return nil, err
		}
		name := session.DefaultBag
		if len(bag) > 0 {
			name = cmp.Or(bag[0], session.DefaultBag)
		}
		return s.Errors(name), nil
	}
	chosen := func(field string, value, current any) (bool, error) {
		choice, ok, err := oldInput(field)
		if err != nil {
			return false, err
		}
		if !ok {
			if b, isBool := current.(bool); isBool {
				return b, nil
			}
			choice = current
		}
		want := display(value)
		if items := reflect.ValueOf(choice); items.Kind() == reflect.Slice && items.Type().Elem().Kind() != reflect.Uint8 {
			for i := range items.Len() {
				if display(items.Index(i).Interface()) == want {
					return true, nil
				}
			}
			return false, nil
		}
		return display(choice) == want, nil
	}
	can := func(ability any) (bool, error) {
		if name, ok := ability.(string); ok {
			return userCan(user(), name)
		}
		a, ok := ability.(interface {
			Allowed(ctx context.Context) (bool, error)
		})
		if !ok {
			return false, fmt.Errorf("livelaravel: can takes an auth.Ability or an auth.GuestAbility, such as a policy returns, or a permission name, not a %T", ability)
		}
		return a.Allowed(ctx)
	}

	if f, ok := all["route"].(func(string, ...any) (string, error)); ok {
		out["route"] = relativeRoute(f)
	}
	out["request"] = func() (*web.Request, error) {
		if r := Request(ctx); r != nil {
			return r, nil
		}
		return nil, fmt.Errorf("livelaravel: request needs the request, but this render has none (in a {{template}} called with another dot than the page's, pass the value from the page instead)")
	}
	out["csrfToken"] = token
	out["csrfField"] = func() (template.HTML, error) {
		t, err := token()
		if t == "" {
			return "", err
		}
		return template.HTML(`<input type="hidden" name="_token" value="` + template.HTMLEscapeString(t) + `" autocomplete="off">`), nil
	}
	out["old"] = func(field string, fallback ...any) (string, error) {
		v, ok, err := oldInput(field)
		if err != nil {
			return "", err
		}
		if ok {
			return display(v), nil
		}
		if len(fallback) > 0 {
			return display(fallback[0]), nil
		}
		return "", nil
	}
	out["selected"] = chosen
	out["checked"] = chosen
	out["errors"] = errs
	out["error"] = func(field string, bag ...string) (string, error) {
		e, err := errs(bag...)
		if m := e.Messages(field); len(m) > 0 {
			return m[0], err
		}
		return "", err
	}
	out["session"] = func(key string) (any, error) {
		s, err := sess("session")
		if s == nil {
			return nil, err
		}
		return s.Get(key), nil
	}
	out["head"] = func(title ...string) (h template.HTML, err error) {
		defer func() {
			if r := recover(); r != nil {
				err = fmt.Errorf("livelaravel: head needs the request, but this render has none")
			}
		}()
		var above []head.Head
		if len(title) > 0 {
			above = append(above, head.Head{Title: title[0]})
		}
		tags, err := head.Render(ctx, above...)
		return template.HTML(tags), err
	}
	out["auth"] = func() bool { return user() != nil }
	out["guest"] = func() bool { return user() == nil }
	out["can"] = can
	out["cannot"] = func(ability any) (bool, error) {
		ok, err := can(ability)
		return !ok, err
	}
	return out
}

// display is a value as a form shows it.
func display(value any) string {
	switch value := value.(type) {
	case nil:
		return ""
	case string:
		return value
	}
	if v := reflect.ValueOf(value); v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return ""
		}
		return display(v.Elem().Interface())
	}
	return fmt.Sprint(value)
}

// userCan reports whether user, the signed-in user, holds the named
// permission: {{if can "orders.edit"}} asks its Can(string) bool. A
// guest holds none.
func userCan(user any, name string) (bool, error) {
	if user == nil {
		return false, nil
	}
	u, ok := user.(interface{ Can(string) bool })
	if !ok {
		return false, fmt.Errorf("livelaravel: can %q needs the user type %T to have a Can(string) bool method; pass an auth.Ability instead", name, user)
	}
	return u.Can(name), nil
}

// viewRequest puts the request on its context, for the request helper
// in the app's plain views.
func viewRequest(r *web.Request, next web.Next) *web.Response {
	return next(r.WithContext(context.WithValue(r.Context(), requestKey{}, r)))
}

// plainFuncs are the helpers live adds to the app's plain views, over
// the framework's: request, and can and cannot with a permission name.
func plainFuncs(ctx context.Context) template.FuncMap {
	all := view.Funcs(ctx)
	ability := func(ability any) (bool, error) {
		if name, ok := ability.(string); ok {
			f, _ := all["user"].(func() any)
			if f == nil {
				return false, nil
			}
			return userCan(f(), name)
		}
		f, _ := all["can"].(func(any) (bool, error))
		if f == nil {
			return false, fmt.Errorf("livelaravel: the framework has no can helper")
		}
		return f(ability)
	}
	out := template.FuncMap{
		"request": func() (*web.Request, error) {
			if r := Request(ctx); r != nil {
				return r, nil
			}
			return nil, fmt.Errorf("livelaravel: request needs the request, but this view isn't rendering for one")
		},
		"can": ability,
		"cannot": func(a any) (bool, error) {
			ok, err := ability(a)
			return !ok, err
		},
	}
	if f, ok := all["route"].(func(string, ...any) (string, error)); ok {
		out["route"] = relativeRoute(f)
	}
	return out
}

// relativeRoute is the framework's route helper, where a last argument
// of false asks for the path alone, as Laravel's route(name, [], false):
// {{route "orders.show" "order" .ID false}}.
func relativeRoute(route func(string, ...any) (string, error)) func(string, ...any) (string, error) {
	return func(name string, params ...any) (string, error) {
		n := len(params)
		if n%2 == 0 || params[n-1] != false {
			return route(name, params...)
		}
		abs, err := route(name, params[:n-1]...)
		if err != nil {
			return "", err
		}
		u, err := url.Parse(abs)
		if err != nil {
			return "", err
		}
		u.Scheme, u.Host, u.User = "", "", nil
		if u.Path == "" {
			u.Path = "/"
		}
		return u.String(), nil
	}
}
