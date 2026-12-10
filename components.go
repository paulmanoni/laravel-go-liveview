package live

import (
	"bytes"
	"fmt"
	"html/template"
	"io/fs"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"text/template/parse"
)

// runtimeFunc finds the component funcs that take the component's data,
// written without it in a component file.
var runtimeFunc = regexp.MustCompile(`(^|[\s(|{])(slot|hasSlot|attrs)\b`)

// Components are markup tags compiled to html/template:
//
//	components/button.html          <x-button variant="primary">Save</x-button>
//	components/form/input.html      <x-form.input :value=".Email" />
//
// A component file declares its props with defaults ({{props "variant"
// "secondary"}}), renders the caller's children with {{slot}} and a named
// slot with {{slot "footer"}}, and puts the caller's other attributes
// where {{attrs}} stands. A plain attribute is a string; a ":" attribute
// is a template expression evaluated in the caller.

// component is what the engine knows about a component file before
// rewriting call sites.
type component struct {
	name     string // "button", "form.input"
	file     string
	props    map[string]any // defaults
	order    []string       // declared order, for messages
	attrs    bool           // uses {{attrs}}: undeclared attributes fall through
	rewrites string         // the file after its own rewrite
}

// templateSet is the engine's parsed templates and the funcs that need them.
type templateSet struct {
	t     *template.Template
	comps map[string]*component
}

// loadTemplates reads pages (*.html at the root) and components
// (components/**/*.html), compiles component tags, and parses the result.
func loadTemplates(fsys fs.FS, funcs ...template.FuncMap) (*template.Template, map[string][]handlerUse, error) {
	handlers := map[string][]handlerUse{}
	set := &templateSet{}
	t := template.New("").Funcs(builtinFuncs).Funcs(set.funcs())
	for _, f := range funcs {
		t = t.Funcs(f)
	}

	comps := map[string]*component{}
	if err := fs.WalkDir(fsys, "components", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p == "components" {
				return fs.SkipDir // no components directory
			}
			return err
		}
		if d.IsDir() || path.Ext(p) != ".html" {
			return nil
		}
		src, err := fs.ReadFile(fsys, p)
		if err != nil {
			return err
		}
		name := strings.ReplaceAll(strings.TrimSuffix(strings.TrimPrefix(p, "components/"), ".html"), "/", ".")
		c := &component{name: name, file: p, props: map[string]any{}}
		if err := c.scan(string(src)); err != nil {
			return err
		}
		comps[name] = c
		return nil
	}); err != nil {
		return nil, nil, fmt.Errorf("live: %w", err)
	}

	type file struct{ name, src string }
	var files []file
	for _, c := range comps {
		files = append(files, file{c.file, c.rewrites})
	}
	pages, err := fs.Glob(fsys, "*.html")
	if err != nil {
		return nil, nil, err
	}
	for _, p := range pages {
		src, err := fs.ReadFile(fsys, p)
		if err != nil {
			return nil, nil, err
		}
		files = append(files, file{p, string(src)})
	}
	sort.Slice(files, func(i, j int) bool { return files[i].name < files[j].name })

	for _, f := range files {
		c := &compiler{file: f.name, comps: comps}
		out, err := c.compile(f.src)
		if err != nil {
			return nil, nil, fmt.Errorf("live: %w", err)
		}
		handlers[f.name] = c.handlers
		for _, b := range c.binds {
			b.nargs = bindUse
			handlers[f.name] = append(handlers[f.name], b)
		}
		var body string
		switch {
		case strings.HasPrefix(f.name, "components/"):
			body = `{{define "x-` + strings.ReplaceAll(strings.TrimSuffix(strings.TrimPrefix(f.name, "components/"), ".html"), "/", ".") + `"}}` + strings.TrimSpace(out) + `{{end}}`
		case strings.Contains(f.src, "{{define"):
			body = out
		default:
			body = `{{define "` + strings.TrimSuffix(f.name, ".html") + `"}}` + out + `{{end}}`
		}
		body += c.slots.String()
		if _, err := t.New(f.name).Parse(body); err != nil {
			return nil, nil, fmt.Errorf("live: %s: %w", f.name, err)
		}
	}
	set.t, set.comps = t, comps
	return t, handlers, nil
}

// scan reads a component's {{props}} declaration and rewrites its
// {{props}}, {{slot}}, {{hasSlot}} and {{attrs}} actions to pass the
// component's root data ($).
func (c *component) scan(src string) error {
	var out strings.Builder
	for i := 0; i < len(src); {
		j := strings.Index(src[i:], "{{")
		if j < 0 {
			out.WriteString(src[i:])
			break
		}
		out.WriteString(src[i : i+j])
		i += j
		k := strings.Index(src[i:], "}}")
		if k < 0 {
			return fmt.Errorf("%s:%d: unclosed action", c.file, line(src, i))
		}
		action := src[i : i+k+2]
		i += k + 2
		inner := strings.TrimSpace(strings.Trim(strings.TrimSuffix(strings.TrimPrefix(action, "{{"), "}}"), "-"))
		word, rest, _ := strings.Cut(inner, " ")
		switch word {
		case "props":
			if err := c.declare(rest, line(src, i)); err != nil {
				return err
			}
			i += len(src[i:]) - len(strings.TrimLeft(src[i:], " \t\r\n"))
			continue // the declaration renders nothing
		}
		if runtimeFunc.MatchString(action) {
			c.attrs = c.attrs || strings.Contains(action, "attrs")
			action = runtimeFunc.ReplaceAllString(action, "$1$2 $$")
		}
		out.WriteString(action)
	}
	c.rewrites = out.String()
	return nil
}

func (c *component) declare(args string, ln int) error {
	tree, err := parse.Parse("props", "{{props "+args+"}}", "{{", "}}", map[string]any{"props": func() {}})
	if err != nil {
		return fmt.Errorf("%s:%d: {{props}}: %v", c.file, ln, err)
	}
	cmd := tree["props"].Root.Nodes[0].(*parse.ActionNode).Pipe.Cmds[0]
	vals := cmd.Args[1:]
	if len(vals)%2 != 0 {
		return fmt.Errorf("%s:%d: {{props}} takes name, default pairs", c.file, ln)
	}
	for i := 0; i < len(vals); i += 2 {
		name, ok := vals[i].(*parse.StringNode)
		if !ok {
			return fmt.Errorf("%s:%d: {{props}}: prop name %s is not a string", c.file, ln, vals[i])
		}
		var def any
		switch v := vals[i+1].(type) {
		case *parse.StringNode:
			def = v.Text
		case *parse.BoolNode:
			def = v.True
		case *parse.NumberNode:
			switch {
			case v.IsInt:
				def = int(v.Int64)
			default:
				def = v.Float64
			}
		case *parse.NilNode:
		default:
			return fmt.Errorf("%s:%d: {{props}}: default of %s must be a literal", c.file, ln, name.Text)
		}
		c.props[name.Text] = def
		c.order = append(c.order, name.Text)
	}
	return nil
}

// compiler rewrites one file's component tags into template calls.
type compiler struct {
	file     string
	comps    map[string]*component
	handlers []handlerUse
	binds    []handlerUse // bound fields, checked like handlers
	slots    bytes.Buffer // {{define}}s of the file's slot contents
	n        int
}

func line(src string, i int) int { return strings.Count(src[:i], "\n") + 1 }

// compile rewrites src; offset is src's position in the file, for line
// numbers.
func (c *compiler) compile(src string) (string, error) { return c.compileAt(src, src, 0) }

func (c *compiler) compileAt(file, src string, offset int) (string, error) {
	var out strings.Builder
	for i := 0; i < len(src); {
		switch {
		case strings.HasPrefix(src[i:], "{{"):
			k := strings.Index(src[i:], "}}")
			if k < 0 {
				return "", fmt.Errorf("%s:%d: unclosed action", c.file, line(file, offset+i))
			}
			out.WriteString(src[i : i+k+2])
			i += k + 2
		case strings.HasPrefix(src[i:], "<island:"):
			tag, err := readTag(src, i)
			if err != nil {
				return "", fmt.Errorf("%s:%d: %v", c.file, line(file, offset+i), err)
			}
			end := tag.end
			if !tag.selfClosing {
				close, after, err := findClose(src, tag.end, tag.name)
				if err != nil {
					return "", fmt.Errorf("%s:%d: <%s>: %v", c.file, line(file, offset+i), tag.name, err)
				}
				if strings.TrimSpace(src[tag.end:close]) != "" {
					return "", fmt.Errorf("%s:%d: <%s>: an island renders in the browser and takes no children; write <%s … />", c.file, line(file, offset+i), tag.name, tag.name)
				}
				end = after
			}
			call, err := c.islandCall(tag, line(file, offset+i))
			if err != nil {
				return "", err
			}
			out.WriteString(call)
			i = end
		case strings.HasPrefix(src[i:], "<x-"):
			tag, err := readTag(src, i)
			if err != nil {
				return "", fmt.Errorf("%s:%d: %v", c.file, line(file, offset+i), err)
			}
			if strings.HasPrefix(tag.name, "x-slot:") {
				return "", fmt.Errorf("%s:%d: <%s> belongs directly inside a component tag", c.file, line(file, offset+i), tag.name)
			}
			end := tag.end
			var children string
			childAt := end
			if !tag.selfClosing {
				close, after, err := findClose(src, end, tag.name)
				if err != nil {
					return "", fmt.Errorf("%s:%d: <%s>: %v", c.file, line(file, offset+i), tag.name, err)
				}
				children, end = src[tag.end:close], after
			}
			call, err := c.call(file, tag, children, offset+childAt, line(file, offset+i))
			if err != nil {
				return "", err
			}
			out.WriteString(call)
			i = end
		case src[i] == '<' && i+1 < len(src) && isLetter(src[i+1]):
			tag, err := readTag(src, i)
			if err != nil {
				out.WriteByte(src[i]) // not a tag after all, as in a<b
				i++
				continue
			}
			lower := strings.ToLower(tag.name)
			if lower == "script" || lower == "style" {
				end := strings.Index(strings.ToLower(src[tag.end:]), "</"+lower)
				if end < 0 {
					end = len(src) - tag.end
				}
				out.WriteString(src[i : tag.end+end])
				i = tag.end + end
				continue
			}
			if !hasEventAttr(tag) {
				out.WriteString(src[i:tag.end])
				i = tag.end
				continue
			}
			attrs, err := c.compileAttrs(tag, line(file, offset+i))
			if err != nil {
				return "", err
			}
			out.WriteString("<" + tag.name)
			for _, a := range attrs {
				if a.raw != "" {
					out.WriteString(" " + a.raw)
					continue
				}
				out.WriteString(" " + a.name)
				if a.hasValue {
					q := `"`
					if strings.Contains(a.value, `"`) && !strings.Contains(a.value, "{{") {
						q = "'"
					}
					out.WriteString("=" + q + a.value + q)
				}
			}
			if tag.selfClosing {
				out.WriteString(" />")
			} else {
				out.WriteString(">")
			}
			i = tag.end
		default:
			out.WriteByte(src[i])
			i++
		}
	}
	return out.String(), nil
}

func isLetter(b byte) bool { return 'a' <= b && b <= 'z' || 'A' <= b && b <= 'Z' }

func hasEventAttr(t *tagToken) bool {
	for _, a := range t.attrs {
		if isEventAttr(a.name) || strings.HasPrefix(a.name, "bind:") {
			return true
		}
	}
	return false
}

// compileAttrs replaces a tag's @event attributes with lv-* ones.
func (c *compiler) compileAttrs(t *tagToken, ln int) ([]tagAttr, error) {
	var out []tagAttr
	for _, a := range t.attrs {
		if strings.HasPrefix(a.name, "bind:") {
			b, err := c.bindAttrs(t, a, ln)
			if err != nil {
				return nil, err
			}
			out = append(out, b...)
			continue
		}
		if !isEventAttr(a.name) {
			out = append(out, a)
			continue
		}
		ev, err := c.eventAttrs(a, ln)
		if err != nil {
			return nil, err
		}
		out = append(out, ev...)
	}
	return out, nil
}

// call is the template call of one component tag.
func (c *compiler) call(file string, tag *tagToken, children string, childOffset, ln int) (string, error) {
	name := strings.TrimPrefix(tag.name, "x-")
	comp, ok := c.comps[name]
	if !ok {
		names := make([]string, 0, len(c.comps))
		for n := range c.comps {
			names = append(names, "x-"+n)
		}
		return "", fmt.Errorf("%s:%d: <%s>: no component %q in components/%s", c.file, ln, tag.name, name, didYouMean(tag.name, names))
	}

	// Named slots are <x-slot:name> children; the rest is the default slot.
	slots := map[string]string{}
	var def strings.Builder
	for i := 0; i < len(children); {
		j := strings.Index(children[i:], "<x-slot:")
		if j < 0 {
			def.WriteString(children[i:])
			break
		}
		def.WriteString(children[i : i+j])
		i += j
		st, err := readTag(children, i)
		if err != nil {
			return "", fmt.Errorf("%s:%d: %v", c.file, line(file, childOffset+i), err)
		}
		slot := strings.TrimPrefix(st.name, "x-slot:")
		close, after, err := findClose(children, st.end, st.name)
		if err != nil {
			return "", fmt.Errorf("%s:%d: <%s>: %v", c.file, line(file, childOffset+i), st.name, err)
		}
		body, err := c.compileAt(file, children[st.end:close], childOffset+st.end)
		if err != nil {
			return "", err
		}
		slots[slot] = c.define(body)
		i = after
	}
	if body := def.String(); strings.TrimSpace(body) != "" {
		compiled, err := c.compileAt(file, body, childOffset)
		if err != nil {
			return "", err
		}
		slots[""] = c.define(compiled)
	}

	attrs, err := c.compileAttrs(tag, ln)
	if err != nil {
		return "", err
	}
	var args []string
	for _, a := range attrs {
		key := a.name
		expr := ""
		switch {
		case strings.HasPrefix(key, ":"):
			key = key[1:]
			if strings.TrimSpace(a.value) == "" {
				return "", fmt.Errorf("%s:%d: <%s> %s: an expression is empty", c.file, ln, tag.name, a.name)
			}
			expr = "(" + a.value + ")"
		case !a.hasValue:
			expr = "true"
		default:
			expr = interpolate(a.value)
		}
		if _, isProp := comp.props[key]; !isProp && !comp.attrs && strings.HasPrefix(key, "lv-") {
			return "", fmt.Errorf("%s:%d: <%s>: events need the component to place {{attrs}} on an element", c.file, ln, tag.name)
		}
		if _, isProp := comp.props[key]; !isProp && !comp.attrs {
			return "", fmt.Errorf("%s:%d: <%s %s>: no prop %q (props: %s)%s", c.file, ln, tag.name, a.name, key,
				strings.Join(comp.order, ", "), didYouMean(key, comp.order))
		}
		args = append(args, strconv.Quote(key), expr)
	}
	for _, s := range sortedKeys(slots) {
		args = append(args, strconv.Quote("$slot:"+s), strconv.Quote(slots[s]))
	}
	return `{{template "x-` + name + `" (component . "` + name + `" ` + strings.Join(args, " ") + `)}}`, nil
}

func (c *compiler) define(body string) string {
	c.n++
	name := fmt.Sprintf("slot:%s:%d", c.file, c.n)
	fmt.Fprintf(&c.slots, "{{define %q}}%s{{end}}", name, body)
	return name
}

// interpolate turns an attribute value with {{actions}} into one
// template expression: "row-{{.ID}}" is (print "row-" .ID).
func interpolate(v string) string {
	if !strings.Contains(v, "{{") {
		return strconv.Quote(v)
	}
	var parts []string
	for v != "" {
		i := strings.Index(v, "{{")
		if i < 0 {
			parts = append(parts, strconv.Quote(v))
			break
		}
		if i > 0 {
			parts = append(parts, strconv.Quote(v[:i]))
		}
		j := strings.Index(v[i:], "}}")
		if j < 0 {
			parts = append(parts, strconv.Quote(v[i:]))
			break
		}
		parts = append(parts, "("+strings.TrimSpace(v[i+2:i+j])+")")
		v = v[i+j+2:]
	}
	return "(print " + strings.Join(parts, " ") + ")"
}

type tagAttr struct {
	name, value string
	hasValue    bool
	raw         string // written as is, in place of name="value"
}

type tagToken struct {
	name        string
	attrs       []tagAttr
	selfClosing bool
	end         int // index after '>'
}

// readTag reads the start tag at src[i] ('<'), whose attribute values
// may hold {{actions}}.
func readTag(src string, i int) (*tagToken, error) {
	j := i + 1
	for j < len(src) && !isSpace(src[j]) && src[j] != '>' && !strings.HasPrefix(src[j:], "/>") {
		j++
	}
	t := &tagToken{name: src[i+1 : j]}
	for {
		for j < len(src) && isSpace(src[j]) {
			j++
		}
		if j >= len(src) {
			return nil, fmt.Errorf("<%s>: unclosed tag", t.name)
		}
		if src[j] == '>' {
			t.end = j + 1
			return t, nil
		}
		if strings.HasPrefix(src[j:], "/>") {
			t.selfClosing, t.end = true, j+2
			return t, nil
		}
		k := j
		for k < len(src) && !isSpace(src[k]) && src[k] != '=' && src[k] != '>' && !strings.HasPrefix(src[k:], "/>") {
			k++
		}
		a := tagAttr{name: src[j:k]}
		j = k
		if j < len(src) && src[j] == '=' {
			j++
			if j >= len(src) || (src[j] != '"' && src[j] != '\'') {
				return nil, fmt.Errorf("<%s %s>: quote the value", t.name, a.name)
			}
			q := src[j]
			k = j + 1
			for k < len(src) && src[k] != q {
				if strings.HasPrefix(src[k:], "{{") {
					if e := strings.Index(src[k:], "}}"); e >= 0 {
						k += e + 2
						continue
					}
				}
				k++
			}
			if k >= len(src) {
				return nil, fmt.Errorf("<%s %s>: unclosed value", t.name, a.name)
			}
			a.value, a.hasValue = src[j+1:k], true
			j = k + 1
		}
		t.attrs = append(t.attrs, a)
	}
}

// findClose finds the </name> matching a start tag ending at from,
// counting nested tags of the same name.
func findClose(src string, from int, name string) (close, after int, err error) {
	depth := 1
	for i := from; i < len(src); {
		switch {
		case strings.HasPrefix(src[i:], "{{"):
			if k := strings.Index(src[i:], "}}"); k >= 0 {
				i += k + 2
				continue
			}
			i++
		case strings.HasPrefix(src[i:], "</"+name+">"):
			depth--
			if depth == 0 {
				return i, i + len(name) + 3, nil
			}
			i += len(name) + 3
		case strings.HasPrefix(src[i:], "<"+name) && i+len(name)+1 < len(src) && (isSpace(src[i+len(name)+1]) || src[i+len(name)+1] == '>' || src[i+len(name)+1] == '/'):
			t, err := readTag(src, i)
			if err != nil {
				return 0, 0, err
			}
			if !t.selfClosing {
				depth++
			}
			i = t.end
		default:
			i++
		}
	}
	return 0, 0, fmt.Errorf("no </%s>", name)
}

func isSpace(b byte) bool { return b == ' ' || b == '\n' || b == '\t' || b == '\r' }

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// didYouMean suggests the closest of names to s.
func didYouMean(s string, names []string) string {
	best, bestD := "", 3
	for _, n := range names {
		if d := distance(s, n); d < bestD {
			best, bestD = n, d
		}
	}
	if best == "" {
		return ""
	}
	return fmt.Sprintf(" (did you mean %s?)", best)
}

func distance(a, b string) int {
	prev := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur := make([]int, len(b)+1)
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev = cur
	}
	return prev[len(b)]
}

// funcs are the component runtime: component builds a component's
// data, slot and attrs render from it.
func (s *templateSet) funcs() template.FuncMap {
	return template.FuncMap{
		"component": func(caller any, name string, kv ...any) (map[string]any, error) {
			comp := s.comps[name]
			if comp == nil {
				return nil, fmt.Errorf("live: no component %q", name)
			}
			data := map[string]any{"$caller": caller}
			for k, v := range comp.props {
				data[k] = v
			}
			slots := map[string]string{}
			attrs := map[string]any{}
			var order []string
			for i := 0; i+1 < len(kv); i += 2 {
				k := kv[i].(string)
				if slot, ok := strings.CutPrefix(k, "$slot:"); ok {
					slots[slot] = kv[i+1].(string)
					continue
				}
				if _, isProp := comp.props[k]; isProp {
					data[k] = kv[i+1]
					continue
				}
				attrs[k] = kv[i+1]
				order = append(order, k)
			}
			data["$slots"], data["$attrs"], data["$order"] = slots, attrs, order
			return data, nil
		},
		"slot": func(data map[string]any, name ...string) (template.HTML, error) {
			n := ""
			if len(name) > 0 {
				n = name[0]
			}
			tname, ok := data["$slots"].(map[string]string)[n]
			if !ok {
				return "", nil
			}
			var buf bytes.Buffer
			if err := s.t.ExecuteTemplate(&buf, tname, data["$caller"]); err != nil {
				return "", err
			}
			return template.HTML(buf.String()), nil
		},
		"hasSlot": func(data map[string]any, name string) bool {
			_, ok := data["$slots"].(map[string]string)[name]
			return ok
		},
		"props": func(...any) string { return "" },
		"attrs": func(data map[string]any, defaults ...any) (template.HTMLAttr, error) {
			return renderAttrs(data, defaults)
		},
	}
}

// renderAttrs renders the caller's fallthrough attributes over the
// component's defaults: class is appended to, the rest replace. A true
// value is a bare attribute; false and nil leave it out.
func renderAttrs(data map[string]any, defaults []any) (template.HTMLAttr, error) {
	if len(defaults)%2 != 0 {
		return "", fmt.Errorf("live: attrs takes name, value pairs")
	}
	vals := map[string]any{}
	var order []string
	for i := 0; i < len(defaults); i += 2 {
		k, ok := defaults[i].(string)
		if !ok {
			return "", fmt.Errorf("live: attrs: name %v is not a string", defaults[i])
		}
		if _, seen := vals[k]; !seen {
			order = append(order, k)
		}
		vals[k] = defaults[i+1]
	}
	caller, _ := data["$attrs"].(map[string]any)
	callerOrder, _ := data["$order"].([]string)
	for _, k := range callerOrder {
		v := caller[k]
		if _, seen := vals[k]; !seen {
			order = append(order, k)
			vals[k] = v
			continue
		}
		if k == "class" {
			vals[k] = strings.TrimSpace(fmt.Sprint(vals[k]) + " " + fmt.Sprint(v))
			continue
		}
		vals[k] = v
	}
	var sb strings.Builder
	for _, k := range order {
		if !validAttrName(k) {
			return "", fmt.Errorf("live: attrs: %q is not an attribute name", k)
		}
		switch v := vals[k].(type) {
		case nil:
		case bool:
			if v {
				sb.WriteString(" " + k)
			}
		default:
			sb.WriteString(" " + k + `="` + template.HTMLEscapeString(fmt.Sprint(v)) + `"`)
		}
	}
	return template.HTMLAttr(strings.TrimPrefix(sb.String(), " ")), nil
}

func validAttrName(k string) bool {
	if k == "" || strings.HasPrefix(strings.ToLower(k), "on") {
		return false // event handler attributes would run script
	}
	for _, r := range k {
		if !(r == '-' || r == '_' || r == ':' || r == '.' || r == '@' || '0' <= r && r <= '9' || 'a' <= r && r <= 'z' || 'A' <= r && r <= 'Z') {
			return false
		}
	}
	return true
}
