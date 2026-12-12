package live

import (
	"encoding/json"
	"fmt"
	"html/template"
	"reflect"
	"strconv"
	"strings"
	"unicode"
)

// Bound is a prop an island may write back: bind "Picked" .Picked.
type Bound struct {
	Field string
	Value any
}

// Handler is a prop an island calls as a function to send an event:
// event "Book".
type Handler struct{ Name string }

// island renders the mount point of a client component:
//
//	{{island "Week" "days" .Days "picked" (bind "Picked" .Picked) "onBook" (event "Book")}}
//
// The component's JavaScript registers itself with Live.island(name,
// mount). Plain props are sent as JSON and update in place when the
// server renders them differently; a bound prop is also writable from
// the island, into a field tagged `live:"client"`; an event prop is a
// function that sends the named event.
func island(name string, kv ...any) (template.HTML, error) {
	open, err := islandOpen(name, kv...)
	if err != nil {
		return "", err
	}
	return open + "</div>", nil
}

// islandFuncs are island and lvIsland, each writing the preload links
// of the island's files first.
func islandFuncs(assets func(string) []string) template.FuncMap {
	pre := func(name string, out template.HTML, err error) (template.HTML, error) {
		if err != nil {
			return "", err
		}
		return preloadLinks(assets(name)) + out, nil
	}
	return template.FuncMap{
		"island": func(name string, kv ...any) (template.HTML, error) {
			out, err := island(name, kv...)
			return pre(name, out, err)
		},
		"lvIsland": func(name string, kv ...any) (template.HTML, error) {
			out, err := islandOpen(name, kv...)
			return pre(name, out, err)
		},
	}
}

// preloadLinks fetch an island's files ahead: modules, and stylesheets.
func preloadLinks(urls []string) template.HTML {
	var sb strings.Builder
	for _, u := range urls {
		u = template.HTMLEscapeString(u)
		if strings.HasSuffix(strings.SplitN(u, "?", 2)[0], ".css") {
			sb.WriteString(`<link rel="preload" as="style" href="` + u + `">`)
		} else {
			sb.WriteString(`<link rel="modulepreload" href="` + u + `">`)
		}
	}
	return template.HTML(sb.String())
}

// islandOpen is an island's opening tag: <island:x>fallback</island:x>
// writes the fallback the server renders until the island mounts, then
// </div>. $load, $class and $style are the tag's own attributes.
func islandOpen(name string, kv ...any) (template.HTML, error) {
	if len(kv)%2 != 0 {
		return "", fmt.Errorf("live: island %q: props come in name, value pairs", name)
	}
	props := map[string]any{}
	binds := map[string]string{}
	events := map[string]string{}
	scope, own := "", ""
	for i := 0; i < len(kv); i += 2 {
		k, ok := kv[i].(string)
		if !ok {
			return "", fmt.Errorf("live: island %q: prop name %v is not a string", name, kv[i])
		}
		switch k {
		case "$scope":
			if sc, ok := kv[i+1].(string); ok {
				scope = ` lv-scope="` + template.HTMLEscapeString(sc) + `"`
			}
			continue
		case "$load", "$class", "$style":
			attr := map[string]string{"$load": "data-lv-load", "$class": "class", "$style": "style"}[k]
			own += ` ` + attr + `="` + template.HTMLEscapeString(fmt.Sprint(kv[i+1])) + `"`
			continue
		}
		switch v := kv[i+1].(type) {
		case Bound:
			props[k] = v.Value
			binds[k] = v.Field
		case Handler:
			events[k] = v.Name
		default:
			props[k] = v
		}
	}
	attr := func(k string, v any) (string, error) {
		b, err := json.Marshal(v)
		if err != nil {
			return "", fmt.Errorf("live: island %q: %w", name, err)
		}
		return ` ` + k + `="` + template.HTMLEscapeString(string(b)) + `"`, nil
	}
	var sb strings.Builder
	sb.WriteString(`<div lv-ignore data-lv-island="` + template.HTMLEscapeString(name) + `"` + scope + own)
	for _, a := range []struct {
		k string
		v any
	}{{"data-lv-props", props}, {"data-lv-bind", binds}, {"data-lv-events", events}} {
		s, err := attr(a.k, a.v)
		if err != nil {
			return "", err
		}
		sb.WriteString(s)
	}
	sb.WriteString(`>`)
	return template.HTML(sb.String()), nil
}

// setField writes a client-writable field: one tagged `live:"client"`.
func setField(page any, field string, raw any) error {
	v := reflect.ValueOf(page).Elem()
	f, ok := v.Type().FieldByName(field)
	if !ok || !f.IsExported() || len(f.Index) != 1 || !hasTagOption(f.Tag.Get("live"), "client") {
		return &PublicError{Msg: fmt.Sprintf("live: %s is not writable from the browser (tag it `live:\"client\"`)", field)}
	}
	val, err := convert(f.Type, raw)
	if err != nil {
		return &PublicError{Msg: fmt.Sprintf("live: %s: %v", field, err)}
	}
	v.FieldByIndex(f.Index).Set(val)
	return nil
}

func hasTagOption(tag, opt string) bool {
	for _, p := range strings.Split(tag, ",") {
		if strings.TrimSpace(p) == opt {
			return true
		}
	}
	return false
}

// islandCall compiles <island:week :days=".Days" bind:picked="Picked"
// @book="Book" /> to an {{island}} call. The island registers as
// "Week": the tag's name in PascalCase.
func (c *compiler) islandCall(t *tagToken, ln int) (string, error) {
	name := pascal(strings.TrimPrefix(t.name, "island:"))
	if name == "" {
		return "", fmt.Errorf("%s:%d: <%s>: name the island, like <island:date-picker />", c.file, ln, t.name)
	}
	if err := c.checkIsland(strings.TrimPrefix(t.name, "island:"), t, ln); err != nil {
		return "", err
	}
	args := []string{strconv.Quote(name)}
	for _, a := range t.attrs {
		switch {
		case strings.HasPrefix(a.name, ":"):
			if strings.TrimSpace(a.value) == "" {
				return "", fmt.Errorf("%s:%d: <%s> %s: an expression is empty", c.file, ln, t.name, a.name)
			}
			args = append(args, strconv.Quote(a.name[1:]), "("+a.value+")")
		case strings.HasPrefix(a.name, "bind:"):
			field := strings.TrimSpace(a.value)
			if field == "" || !unicode.IsUpper(rune(field[0])) || strings.ContainsAny(field, ". ()") {
				return "", fmt.Errorf("%s:%d: <%s %s=%q>: name an exported field of the page or component", c.file, ln, t.name, a.name, a.value)
			}
			c.binds = append(c.binds, handlerUse{name: field, file: c.file, line: ln})
			args = append(args, strconv.Quote(strings.TrimPrefix(a.name, "bind:")), "(bind "+strconv.Quote(field)+" ."+field+")")
		case isEventAttr(a.name):
			ev := strings.TrimPrefix(strings.TrimPrefix(a.name, "@"), "lv:")
			handler, callArgs, parens, err := splitCall(strings.TrimSpace(a.value))
			if err != nil {
				return "", fmt.Errorf("%s:%d: <%s %s=%q>: %v", c.file, ln, t.name, a.name, a.value, err)
			}
			if parens || len(callArgs) > 0 {
				return "", fmt.Errorf("%s:%d: <%s %s>: the island passes the arguments; write %s=%q", c.file, ln, t.name, a.name, a.name, handler)
			}
			c.handlers = append(c.handlers, handlerUse{name: handler, nargs: -1, file: c.file, line: ln})
			args = append(args, strconv.Quote("on"+pascal(ev)), "(event "+strconv.Quote(handler)+")")
		case a.name == "load":
			if a.value != "eager" && a.value != "visible" && a.value != "idle" {
				return "", fmt.Errorf("%s:%d: <%s load=%q>: load is eager, visible or idle", c.file, ln, t.name, a.value)
			}
			args = append(args, strconv.Quote("$load"), strconv.Quote(a.value))
		case a.name == "class" || a.name == "style":
			args = append(args, strconv.Quote("$"+a.name), interpolate(a.value))
		case !a.hasValue:
			args = append(args, strconv.Quote(a.name), "true")
		default:
			args = append(args, strconv.Quote(a.name), interpolate(a.value))
		}
	}
	if c.inSlot > 0 {
		args = append(args, strconv.Quote("$scope"), "(liveScope $)")
	}
	return "{{island " + strings.Join(args, " ") + "}}", nil
}
