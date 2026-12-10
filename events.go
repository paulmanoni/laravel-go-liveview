package live

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"unicode"
)

// Event attributes, Vue style, compiled to the lv-* attributes the
// client reads:
//
//	@click="Add(1)"               lv-click="Add" lv-click-args="[1]"
//	@click="Delete(.ID)"          the argument is a template expression
//	@input.debounce.300ms="Find"  lv-input="Find" lv-input-mods="debounce:300"
//	@keydown.enter="Add"          only on Enter
//	@click="js.toggle('#menu')"   a client command, no round trip
//	@click="js.hide('#m'); Save"  commands, then the event
//
// lv:click is an alias of @click.

// handlerUse is a handler a template names, for checking at Page.
type handlerUse struct {
	name  string
	nargs int // -1: no parentheses, the client sends what it has
	file  string
	line  int
}

var domEvents = map[string]bool{
	"click": true, "dblclick": true, "submit": true, "change": true, "input": true,
	"keydown": true, "keyup": true, "focus": true, "blur": true,
	"mouseenter": true, "mouseleave": true,
}

var jsOps = map[string]string{
	"show": "show", "hide": "hide", "toggle": "toggle", "focus": "focus",
	"addClass": "add_class", "removeClass": "remove_class",
	"dispatch": "dispatch", "navigate": "navigate",
}

var keyMods = map[string]bool{
	"enter": true, "escape": true, "esc": true, "space": true, "tab": true,
	"up": true, "down": true, "left": true, "right": true, "delete": true, "backspace": true,
}

func knownMod(m string) bool {
	switch m {
	case "prevent", "stop", "self", "once", "debounce", "throttle":
		return true
	}
	return keyMods[m] || len(m) == 1 && isLetter(m[0])
}

// isEventAttr reports whether an attribute is @event or lv:event.
func isEventAttr(name string) bool {
	return strings.HasPrefix(name, "@") || strings.HasPrefix(name, "lv:")
}

// eventAttrs compiles one @event attribute to lv-* attributes.
func (c *compiler) eventAttrs(a tagAttr, ln int) ([]tagAttr, error) {
	spec := strings.TrimPrefix(strings.TrimPrefix(a.name, "@"), "lv:")
	parts := strings.Split(spec, ".")
	event := parts[0]
	if !domEvents[event] {
		names := make([]string, 0, len(domEvents))
		for n := range domEvents {
			names = append(names, n)
		}
		return nil, fmt.Errorf("%s:%d: %s: no event %q%s", c.file, ln, a.name, event, didYouMean(event, names))
	}
	var mods []string
	for i := 1; i < len(parts); i++ {
		m := parts[i]
		switch m {
		case "debounce", "throttle":
			ms := "300"
			if i+1 < len(parts) && !knownMod(parts[i+1]) {
				ms = strings.TrimSuffix(parts[i+1], "ms")
				i++
			}
			if _, err := strconv.Atoi(ms); err != nil {
				return nil, fmt.Errorf("%s:%d: %s: %q is not a duration like 300ms", c.file, ln, a.name, parts[i])
			}
			mods = append(mods, m+":"+ms)
		case "":
			return nil, fmt.Errorf("%s:%d: %s: empty modifier", c.file, ln, a.name)
		default:
			if !knownMod(m) {
				names := []string{"prevent", "stop", "self", "once", "debounce", "throttle"}
				for k := range keyMods {
					names = append(names, k)
				}
				return nil, fmt.Errorf("%s:%d: %s: no modifier %q%s", c.file, ln, a.name, m, didYouMean(m, names))
			}
			mods = append(mods, m)
		}
	}

	var out []tagAttr
	var cmds []Command
	handler := ""
	for _, stmt := range splitTop(a.value, ';') {
		stmt = strings.TrimSpace(stmt)
		if stmt == "" {
			continue
		}
		if rest, ok := strings.CutPrefix(stmt, "js."); ok {
			cmd, err := parseJS(rest)
			if err != nil {
				return nil, fmt.Errorf("%s:%d: %s=%q: %v", c.file, ln, a.name, a.value, err)
			}
			cmds = append(cmds, cmd)
			continue
		}
		if handler != "" {
			return nil, fmt.Errorf("%s:%d: %s: one event per attribute (%s and %s)", c.file, ln, a.name, handler, stmt)
		}
		name, args, hasParens, err := splitCall(stmt)
		if err != nil {
			return nil, fmt.Errorf("%s:%d: %s=%q: %v", c.file, ln, a.name, a.value, err)
		}
		handler = name
		nargs := -1
		if hasParens {
			nargs = len(args)
		}
		c.handlers = append(c.handlers, handlerUse{name: name, nargs: nargs, file: c.file, line: ln})
		out = append(out, tagAttr{name: "lv-" + event, value: name, hasValue: true})
		if hasParens {
			exprs := make([]string, len(args))
			for i, arg := range args {
				exprs[i] = "(" + templateLiteral(arg) + ")"
			}
			v := "[]"
			if len(exprs) > 0 {
				v = "{{json (list " + strings.Join(exprs, " ") + ")}}"
			}
			out = append(out, tagAttr{name: "lv-" + event + "-args", value: v, hasValue: true})
		}
	}
	if len(cmds) > 0 {
		b, _ := json.Marshal(cmds)
		out = append(out, tagAttr{name: "lv-" + event + "-js", value: string(b), hasValue: true})
		if handler == "" {
			out = append(out, tagAttr{name: "lv-" + event, value: "", hasValue: true})
		}
	}
	if len(mods) > 0 {
		out = append(out, tagAttr{name: "lv-" + event + "-mods", value: strings.Join(mods, " "), hasValue: true})
	}
	if handler == "" && len(cmds) == 0 {
		return nil, fmt.Errorf("%s:%d: %s: name a handler, like %s=\"Save\"", c.file, ln, a.name, a.name)
	}
	return out, nil
}

// splitCall splits "Move(.ID, 1)" into Move and its arguments.
func splitCall(s string) (name string, args []string, parens bool, err error) {
	open := strings.IndexByte(s, '(')
	if open < 0 {
		name = s
	} else {
		if !strings.HasSuffix(s, ")") {
			return "", nil, false, fmt.Errorf("unclosed (")
		}
		name, parens = strings.TrimSpace(s[:open]), true
		inner := strings.TrimSpace(s[open+1 : len(s)-1])
		if inner != "" {
			for _, a := range splitTop(inner, ',') {
				a = strings.TrimSpace(a)
				if a == "" {
					return "", nil, false, fmt.Errorf("empty argument")
				}
				args = append(args, a)
			}
		}
	}
	for i, r := range name {
		if !(unicode.IsLetter(r) || r == '_' || i > 0 && unicode.IsDigit(r)) {
			return "", nil, false, fmt.Errorf("%q is not a method name", name)
		}
	}
	if name == "" || !unicode.IsUpper(rune(name[0])) {
		return "", nil, false, fmt.Errorf("%q is not an exported method name", name)
	}
	return name, args, parens, nil
}

// splitTop splits s at sep outside quotes and parentheses.
func splitTop(s string, sep byte) []string {
	var out []string
	depth, start := 0, 0
	var quote byte
	for i := 0; i < len(s); i++ {
		ch := s[i]
		switch {
		case quote != 0:
			if ch == '\\' {
				i++
			} else if ch == quote {
				quote = 0
			}
		case ch == '"' || ch == '\'' || ch == '`':
			quote = ch
		case ch == '(':
			depth++
		case ch == ')':
			depth--
		case ch == sep && depth == 0:
			out = append(out, s[start:i])
			start = i + 1
		}
	}
	return append(out, s[start:])
}

// templateLiteral turns a JS-style 'string' into a Go one.
func templateLiteral(arg string) string {
	if len(arg) >= 2 && arg[0] == '\'' && arg[len(arg)-1] == '\'' {
		return strconv.Quote(strings.ReplaceAll(arg[1:len(arg)-1], `\'`, `'`))
	}
	return arg
}

// parseJS parses toggle('#menu') or addClass('#m', 'open').
func parseJS(s string) (Command, error) {
	name, rawArgs, _, err := splitCallAny(s)
	if err != nil {
		return Command{}, err
	}
	op, ok := jsOps[name]
	if !ok {
		names := make([]string, 0, len(jsOps))
		for n := range jsOps {
			names = append(names, n)
		}
		return Command{}, fmt.Errorf("no command js.%s%s", name, didYouMean(name, names))
	}
	var args []string
	for _, a := range rawArgs {
		lit := templateLiteral(a)
		v, err := strconv.Unquote(lit)
		if err != nil {
			return Command{}, fmt.Errorf("js.%s: arguments are string literals, not %s", name, a)
		}
		args = append(args, v)
	}
	cmd := Command{Op: op}
	switch {
	case op == "navigate" && len(args) == 1:
		cmd.Arg = args[0]
	case (op == "add_class" || op == "remove_class" || op == "dispatch") && len(args) == 2:
		cmd.Target, cmd.Arg = args[0], args[1]
	case len(args) == 1 && op != "navigate" && op != "add_class" && op != "remove_class" && op != "dispatch":
		cmd.Target = args[0]
	default:
		return Command{}, fmt.Errorf("js.%s: wrong number of arguments", name)
	}
	return cmd, nil
}

func splitCallAny(s string) (string, []string, bool, error) {
	open := strings.IndexByte(s, '(')
	if open < 0 || !strings.HasSuffix(s, ")") {
		return "", nil, false, fmt.Errorf("js.%s: call it like js.toggle('#menu')", s)
	}
	var args []string
	if inner := strings.TrimSpace(s[open+1 : len(s)-1]); inner != "" {
		for _, a := range splitTop(inner, ',') {
			args = append(args, strings.TrimSpace(a))
		}
	}
	return s[:open], args, true, nil
}

// bindUse marks a handlerUse that is a bound field, not a handler.
const bindUse = -2

// bindAttrs compiles bind:value="Query" (and bind:checked="Done") on a
// form field: the field renders with the value, and the browser writes
// it back on input (on change with .lazy, or for checkboxes, radios and
// selects). The field must be tagged live:"client".
func (c *compiler) bindAttrs(t *tagToken, a tagAttr, ln int) ([]tagAttr, error) {
	parts := strings.Split(strings.TrimPrefix(a.name, "bind:"), ".")
	prop := parts[0]
	if prop != "value" && prop != "checked" {
		return nil, fmt.Errorf("%s:%d: %s: bind value or checked%s", c.file, ln, a.name, didYouMean(prop, []string{"value", "checked"}))
	}
	tag := strings.ToLower(t.name)
	if tag != "input" && tag != "textarea" && tag != "select" {
		return nil, fmt.Errorf("%s:%d: <%s %s>: bind works on input, textarea and select", c.file, ln, t.name, a.name)
	}
	field := strings.TrimSpace(a.value)
	for i, r := range field {
		if !(unicode.IsLetter(r) || r == '_' || i > 0 && unicode.IsDigit(r)) {
			return nil, fmt.Errorf("%s:%d: %s=%q: name a field of the page, like %s=\"Query\"", c.file, ln, a.name, field, a.name)
		}
	}
	if field == "" || !unicode.IsUpper(rune(field[0])) {
		return nil, fmt.Errorf("%s:%d: %s=%q: name an exported field of the page", c.file, ln, a.name, field)
	}
	var mods []string
	for i := 1; i < len(parts); i++ {
		switch m := parts[i]; m {
		case "lazy":
			mods = append(mods, m)
		case "debounce", "throttle":
			ms := "300"
			if i+1 < len(parts) && strings.HasSuffix(parts[i+1], "ms") {
				ms = strings.TrimSuffix(parts[i+1], "ms")
				i++
			}
			if _, err := strconv.Atoi(ms); err != nil {
				return nil, fmt.Errorf("%s:%d: %s: %q is not a duration like 300ms", c.file, ln, a.name, parts[i])
			}
			mods = append(mods, m+":"+ms)
		default:
			return nil, fmt.Errorf("%s:%d: %s: no modifier %q%s", c.file, ln, a.name, m, didYouMean(m, []string{"lazy", "debounce", "throttle"}))
		}
	}
	c.binds = append(c.binds, handlerUse{name: field, file: c.file, line: ln})
	out := []tagAttr{
		{name: "lv-bind", value: field, hasValue: true},
		{name: "lv-bind-value", value: "{{." + field + "}}", hasValue: true},
	}
	if len(mods) > 0 {
		out = append(out, tagAttr{name: "lv-bind-mods", value: strings.Join(mods, " "), hasValue: true})
	}
	switch {
	case prop == "checked":
		out = append(out, tagAttr{raw: "{{if ." + field + "}}checked{{end}}"})
	case tag == "input" && !hasAttrNamed(t, "value") && !isChoice(t):
		out = append(out, tagAttr{name: "value", value: "{{." + field + "}}", hasValue: true})
	}
	return out, nil
}

func hasAttrNamed(t *tagToken, name string) bool {
	for _, a := range t.attrs {
		if a.name == name {
			return true
		}
	}
	return false
}

// isChoice reports a radio or checkbox input, whose value attribute is
// its own and not the bound field's.
func isChoice(t *tagToken) bool {
	for _, a := range t.attrs {
		if a.name == "type" && (a.value == "radio" || a.value == "checkbox") {
			return true
		}
	}
	return false
}
