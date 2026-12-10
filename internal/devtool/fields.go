package devtool

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// An action is one {{…}} of a template, with the type its dot has
// there: the template's struct, or a {{range}}/{{with}} element of it.
type action struct {
	at, to int // the content, inside the braces
	dot    *typeInfo
	known  bool // dot is a known struct (not a variable or an outside type)
	open   bool // no }} yet: still being typed
}

// actions walks a template's {{…}}, tracking the dot through range,
// with and end.
func actions(text string, root *typeInfo, ts map[string]*typeInfo) []action {
	stack := []dotCtx{{root, root != nil}}
	var out []action
	for i := 0; i < len(text); {
		k := strings.Index(text[i:], "{{")
		if k < 0 {
			break
		}
		at := i + k + 2
		end := strings.Index(text[at:], "}}")
		unclosed := end < 0
		if end < 0 {
			// Unclosed while typing: the action ends with its line.
			if end = strings.IndexByte(text[at:], '\n'); end < 0 {
				end = len(text) - at
			}
		}
		to := at + end
		i = to + 2
		top := stack[len(stack)-1]
		out = append(out, action{at, to, top.dot, top.known, unclosed})

		body := strings.TrimSpace(strings.Trim(strings.TrimSpace(text[at:to]), "-"))
		word, rest, _ := strings.Cut(body, " ")
		rest = strings.TrimSpace(rest)
		switch word {
		case "range":
			if _, after, ok := strings.Cut(rest, ":="); ok {
				rest = strings.TrimSpace(after)
			}
			el := top.elem(rest, root, ts)
			stack = append(stack, dotCtx{el, el != nil})
		case "with":
			t := top.typeOfExpr(rest, root, ts)
			stack = append(stack, dotCtx{t, t != nil})
		case "if", "block":
			stack = append(stack, top)
		case "define":
			stack = append(stack, dotCtx{root, root != nil})
		case "end":
			if len(stack) > 1 {
				stack = stack[:len(stack)-1]
			}
		}
	}
	return out
}

// dotCtx is what the dot is at a point of a template.
type dotCtx struct {
	dot   *typeInfo
	known bool
}

// typeOfExpr is the struct type a field chain like .Item.Product names.
func (d dotCtx) typeOfExpr(expr string, root *typeInfo, ts map[string]*typeInfo) *typeInfo {
	m := chainRe.FindStringSubmatch(" " + expr)
	if m == nil || strings.TrimSpace(expr) != m[2]+m[3] {
		return nil
	}
	t, ok := d.dot, d.known
	if m[2] == "$" {
		t, ok = root, root != nil
	}
	if !ok {
		return nil
	}
	for _, seg := range strings.Split(strings.TrimPrefix(m[3], "."), ".") {
		f, _, _ := member(t, seg, ts)
		if f == nil {
			return nil
		}
		if t = named(f.Type, ts); t == nil {
			return nil
		}
	}
	return t
}

// elem is the element type of a ranged expression: []Item is Item.
func (d dotCtx) elem(expr string, root *typeInfo, ts map[string]*typeInfo) *typeInfo {
	m := chainRe.FindStringSubmatch(" " + expr)
	if m == nil || strings.TrimSpace(expr) != m[2]+m[3] {
		return nil
	}
	start, ok := d.dot, d.known
	if m[2] == "$" {
		start, ok = root, root != nil
	}
	if !ok {
		return nil
	}
	segs := strings.Split(strings.TrimPrefix(m[3], "."), ".")
	t := start
	for i, seg := range segs {
		f, _, _ := member(t, seg, ts)
		if f == nil {
			return nil
		}
		if i == len(segs)-1 {
			typ := f.Type
			switch {
			case strings.HasPrefix(typ, "[]"):
				typ = typ[2:]
			case strings.HasPrefix(typ, "map["):
				if k := strings.Index(typ, "]"); k >= 0 {
					typ = typ[k+1:]
				}
			default:
				return nil
			}
			el := named(typ, ts)
			return el
		}
		if t = named(f.Type, ts); t == nil {
			return nil
		}
	}
	return nil
}

// named is the module struct a type expression names: *Item and Item
// are Item; a slice, map or outside type is none.
func named(typ string, ts map[string]*typeInfo) *typeInfo {
	typ = strings.TrimPrefix(typ, "*")
	if strings.ContainsAny(typ, "[]") || strings.Contains(typ, ".") {
		return nil
	}
	return ts[typ]
}

// member finds a field or method of t, through embedded module types;
// open is true when t embeds an outside type that may have it.
func member(t *typeInfo, name string, ts map[string]*typeInfo) (*fieldInfo, *methodInfo, bool) {
	seen := map[*typeInfo]bool{}
	var find func(t *typeInfo) (*fieldInfo, *methodInfo, bool)
	find = func(t *typeInfo) (*fieldInfo, *methodInfo, bool) {
		if t == nil || seen[t] {
			return nil, nil, false
		}
		seen[t] = true
		if f := t.Fields[name]; f != nil {
			return f, nil, false
		}
		if m := t.Methods[name]; m != nil {
			return nil, m, false
		}
		open := false
		for _, e := range t.Embeds {
			e = strings.TrimPrefix(e, "*")
			if strings.Contains(e, ".") {
				open = true
				continue
			}
			if f, m, o := find(ts[e]); f != nil || m != nil {
				return f, m, false
			} else if o {
				open = true
			}
		}
		return nil, nil, open
	}
	return find(t)
}

// members are the fields and template-callable methods of t.
func members(t *typeInfo, ts map[string]*typeInfo) ([]*fieldInfo, []*methodInfo) {
	fields := map[string]*fieldInfo{}
	methods := map[string]*methodInfo{}
	seen := map[*typeInfo]bool{}
	var walk func(t *typeInfo)
	walk = func(t *typeInfo) {
		if t == nil || seen[t] {
			return
		}
		seen[t] = true
		for n, f := range t.Fields {
			if _, ok := fields[n]; !ok {
				fields[n] = f
			}
		}
		for n, m := range t.Methods {
			if _, ok := methods[n]; !ok && !m.HasCtx && len(m.Params) == 0 && !reserved[n] {
				methods[n] = m
			}
		}
		for _, e := range t.Embeds {
			walk(ts[strings.TrimPrefix(e, "*")])
		}
	}
	walk(t)
	var fs []*fieldInfo
	for _, f := range fields {
		fs = append(fs, f)
	}
	var ms []*methodInfo
	for _, m := range methods {
		ms = append(ms, m)
	}
	sort.Slice(fs, func(i, j int) bool { return fs[i].Name < fs[j].Name })
	sort.Slice(ms, func(i, j int) bool { return ms[i].Name < ms[j].Name })
	return fs, ms
}

// chainRe finds field chains: .Item.Name, or $.Title from the root. A
// chain right after a name or a closing bracket ($x.Name, (f).Name) is
// not the dot's, so it is skipped.
var chainRe = regexp.MustCompile(`(^|[^A-Za-z0-9_$)\]"'` + "`" + `.])(\$?)((?:\.[A-Za-z_][A-Za-z0-9_]*)+)`)

type chain struct {
	root   bool
	segs   []string
	starts []int // offset of each segment's name
}

// chains are the field chains of an action, outside string literals.
func chains(text string, a action) []chain {
	body := text[a.at:a.to]
	masked := []byte(body)
	var quote byte
	for i := 0; i < len(masked); i++ {
		c := masked[i]
		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			} else {
				masked[i] = ' '
			}
		case c == '"' || c == '`' || c == '\'':
			quote = c
		}
	}
	var out []chain
	for _, m := range chainRe.FindAllSubmatchIndex(masked, -1) {
		c := chain{root: m[5] > m[4]}
		pos := m[6]
		for _, seg := range strings.Split(body[m[6]+1:m[7]], ".") {
			c.segs = append(c.segs, seg)
			c.starts = append(c.starts, a.at+pos+1)
			pos += 1 + len(seg)
		}
		out = append(out, c)
	}
	return out
}

// diagnoseFields reports fields the template's struct doesn't have.
func (s *lsp) diagnoseFields(uri, text string) []diag {
	root := s.ownerOf(uri)
	if root == nil {
		return nil
	}
	var out []diag
	for _, a := range actions(text, root, s.types) {
		if a.open {
			continue
		}
		for _, c := range chains(text, a) {
			t, known := a.dot, a.known
			if c.root {
				t, known = root, true
			}
			for i, seg := range c.segs {
				if !known || t == nil {
					break
				}
				f, m, open := member(t, seg, s.types)
				if f == nil && m == nil {
					if !open {
						fs, ms := members(t, s.types)
						var names []string
						for _, f := range fs {
							names = append(names, f.Name)
						}
						for _, m := range ms {
							names = append(names, m.Name)
						}
						msg := fmt.Sprintf("%s has no field or method %s", t.Name, seg)
						if dm := didYouMean(seg, names); dm != "" {
							msg += fmt.Sprintf(" (did you mean %s?)", dm)
						}
						out = append(out, diag{c.starts[i], c.starts[i] + len(seg), msg})
					}
					break
				}
				if m != nil {
					break // a method's result: not followed further
				}
				t = named(f.Type, s.types)
			}
		}
	}
	return out
}

// fieldAt is the field or method a chain names under the cursor.
func (s *lsp) fieldAt(uri string, off int) (*fieldInfo, *methodInfo, int, int) {
	text := s.docs[uri]
	root := s.ownerOf(uri)
	if root == nil {
		return nil, nil, 0, 0
	}
	for _, a := range actions(text, root, s.types) {
		if off < a.at || off > a.to {
			continue
		}
		for _, c := range chains(text, a) {
			t, known := a.dot, a.known
			if c.root {
				t, known = root, true
			}
			for i, seg := range c.segs {
				if !known || t == nil {
					break
				}
				f, m, _ := member(t, seg, s.types)
				if off >= c.starts[i] && off <= c.starts[i]+len(seg) {
					return f, m, c.starts[i], c.starts[i] + len(seg)
				}
				if f == nil {
					break
				}
				t = named(f.Type, s.types)
			}
		}
	}
	return nil, nil, 0, 0
}

// fieldCompletion completes .Field inside an action.
func (s *lsp) fieldCompletion(uri, text string, off int) ([]map[string]any, bool) {
	root := s.ownerOf(uri)
	if root == nil {
		return nil, false
	}
	for _, a := range actions(text, root, s.types) {
		if off < a.at || off > a.to {
			continue
		}
		i := off
		for i > a.at && (isIdentByte(text[i-1]) || text[i-1] == '.' || text[i-1] == '$') {
			i--
		}
		expr := text[i:off]
		isRoot := strings.HasPrefix(expr, "$.")
		if isRoot {
			expr = expr[1:]
		}
		if !strings.HasPrefix(expr, ".") {
			return nil, true
		}
		segs := strings.Split(expr[1:], ".")
		t, known := a.dot, a.known
		if isRoot {
			t, known = root, true
		}
		for _, seg := range segs[:len(segs)-1] {
			if !known || t == nil {
				return nil, true
			}
			f, _, _ := member(t, seg, s.types)
			if f == nil {
				return nil, true
			}
			t = named(f.Type, s.types)
		}
		if t == nil || !known {
			return nil, true
		}
		partial := segs[len(segs)-1]
		r := rng{offsetPos(text, off-len(partial)), offsetPos(text, off)}
		items := []map[string]any{}
		fs, ms := members(t, s.types)
		for _, f := range fs {
			items = append(items, map[string]any{
				"label": f.Name, "kind": 5, "detail": f.Type, "documentation": f.Doc,
				"textEdit": map[string]any{"range": r, "newText": f.Name},
			})
		}
		for _, m := range ms {
			items = append(items, map[string]any{
				"label": m.Name, "kind": 2, "detail": m.Signature, "documentation": m.Doc,
				"textEdit": map[string]any{"range": r, "newText": m.Name},
			})
		}
		return items, true
	}
	return nil, false
}
