package devtool

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode"
)

// Component scripts in the editor: what a <script setup> sees (props,
// el, push and the lifecycle callbacks), from the component's Go struct,
// as completion, hover and diagnostics in the template, and as
// TypeScript types (live types) for a setup in a .ts or .js file.

// jsKey is a prop's key in props: its json name, else the field's name
// in lowerCamel, as the engine sends it. "" when it isn't sent.
func jsKey(p propInfo) string {
	if strings.HasPrefix(p.Type, "func(") || strings.HasPrefix(p.Type, "chan ") || strings.HasPrefix(p.Type, "<-chan") {
		return ""
	}
	if p.JSON == "-" {
		return ""
	}
	if p.JSON != "" {
		return p.JSON
	}
	return lowerCamel(p.Field)
}

func lowerCamel(s string) string {
	rs := []rune(s)
	n := 0
	for n < len(rs) && unicode.IsUpper(rs[n]) {
		n++
	}
	switch {
	case n == 0:
		return s
	case n == 1 || n == len(rs):
	default:
		n--
	}
	for i := 0; i < n; i++ {
		rs[i] = unicode.ToLower(rs[i])
	}
	return string(rs)
}

// tsType is a Go type, as written, in TypeScript: what encoding/json
// makes of it.
func tsType(goType string) string {
	t := strings.TrimSpace(goType)
	switch {
	case t == "string", t == "time.Time", t == "[]byte", t == "json.Number":
		return "string"
	case t == "bool":
		return "boolean"
	case t == "any", t == "interface{}", t == "json.RawMessage":
		return "unknown"
	case strings.HasPrefix(t, "*"):
		return tsType(t[1:]) + " | null"
	case strings.HasPrefix(t, "[]"):
		return arrayOf(tsType(t[2:]))
	case strings.HasPrefix(t, "["):
		if i := strings.IndexByte(t, ']'); i > 0 {
			return arrayOf(tsType(t[i+1:]))
		}
	case strings.HasPrefix(t, "map["):
		if i := strings.IndexByte(t, ']'); i > 0 {
			return "Record<string, " + strings.TrimSuffix(tsType(t[i+1:]), " | null") + ">"
		}
	}
	switch t {
	case "int", "int8", "int16", "int32", "int64", "uint", "uint8", "uint16", "uint32", "uint64",
		"float32", "float64", "byte", "rune", "uintptr", "time.Duration":
		return "number"
	}
	return "any /* " + t + " */"
}

func arrayOf(t string) string {
	if strings.ContainsAny(t, " |") {
		return "(" + t + ")[]"
	}
	return t + "[]"
}

// setupScope is what a <script setup> has in scope, with an example of
// each for hover and completion.
var setupScope = []struct{ name, detail, doc, example string }{
	{"el", "el: HTMLElement", "The component's root element, the one its attributes fall through to.",
		"el.addEventListener(\"click\", () => el.classList.toggle(\"open\"));"},
	{"props", "props", "The component's Go props as JSON, kept current: read them again inside onUpdate after a patch. Points is props.points, or the field's json name.",
		"const chart = draw(el, props.points);\nonUpdate(() => chart.redraw(props.points));"},
	{"onMount", "onMount(fn)", "fn runs once the instance is in the page and setup is done. A function it returns runs when the instance is removed.",
		"onMount(() => {\n  const id = setInterval(() => tick(el), 1000);\n  return () => clearInterval(id); // on destroy\n});"},
	{"onUpdate", "onUpdate(fn)", "fn runs after a patch changes this instance: its props or anything inside it.",
		"onUpdate(() => {\n  chart.redraw(props.points);\n});"},
	{"onDestroy", "onDestroy(fn)", "fn runs when a patch removes this instance.",
		"const chart = draw(el, props.points);\nonDestroy(() => chart.dispose());"},
	{"onDisconnect", "onDisconnect(fn)", "fn runs when the page's socket drops.",
		"onDisconnect(() => el.classList.add(\"offline\"));"},
	{"onReconnect", "onReconnect(fn)", "fn runs when the page's socket joins again.",
		"onReconnect(() => el.classList.remove(\"offline\"));"},
	{"push", "push(event, args)", "Sends an event to the server, like @click: the handler gets args as its struct argument.",
		"el.addEventListener(\"change\", (e) => push(\"Select\", { id: e.target.value }));"},
}

// scopeDoc is the markdown of a setup name: what it is and an example.
func scopeDoc(i int) string {
	v := setupScope[i]
	return "```ts\n" + v.detail + "\n```\n" + v.doc + "\n\n```js\n" + v.example + "\n```"
}

// setupRange is the body of the file's <script setup>, if any.
func setupRange(text string) (int, int, bool) {
	m := reSetupOpen.FindStringIndex(text)
	if m == nil {
		return 0, 0, false
	}
	end := strings.Index(strings.ToLower(text[m[1]:]), "</script")
	if end < 0 {
		return m[1], len(text), true
	}
	return m[1], m[1] + end, true
}

var (
	reSetupOpen = regexp.MustCompile(`(?i)<script\b[^>]*\bsetup\b[^>]*>`)
	rePropsUse  = regexp.MustCompile(`\bprops\s*\.\s*([A-Za-z_$][\w$]*)`)
)

// fileComponent is the component a template belongs to, by file name.
func (s *lsp) fileComponent(uri string) *compInfo {
	base := strings.TrimSuffix(filepath.Base(uriPath(uri)), ".html")
	return s.components()[strings.ReplaceAll(base, "_", "-")]
}

// setupCompletion completes inside <script setup>: props keys after
// props., handler names in push("…"), and the names in scope.
func (s *lsp) setupCompletion(uri, text string, off int) ([]map[string]any, bool) {
	from, to, ok := setupRange(text)
	if !ok || off < from || off > to {
		return nil, false
	}
	if items, ok := s.importPathCompletion(uri, text, from, off); ok {
		return items, true
	}
	c := s.fileComponent(uri)
	items := []map[string]any{}
	i := off
	for i > from && isIdentByte(text[i-1]) {
		i--
	}
	before := strings.TrimRight(text[from:i], " \t")
	switch {
	case strings.HasSuffix(before, "props."):
		if c == nil {
			return items, true
		}
		for _, p := range c.Props {
			k := jsKey(p)
			if k == "" {
				continue
			}
			items = append(items, map[string]any{
				"label": k, "kind": 10, "detail": tsType(p.Type), "documentation": propDoc(c, p),
			})
		}
		return items, true
	case regexp.MustCompile(`\bpush\s*\(\s*["'\x60]$`).MatchString(before):
		if t := s.ownerOf(uri); t != nil {
			for _, m := range t.handlers() {
				items = append(items, map[string]any{"label": m.Name, "kind": 2, "detail": m.Signature, "documentation": m.Doc})
			}
		}
		return items, true
	case strings.HasSuffix(before, "."):
		return nil, false // a member of something else: the editor's own
	}
	for i, v := range setupScope {
		items = append(items, map[string]any{"label": v.name, "kind": 6, "detail": v.detail,
			"documentation": map[string]any{"kind": "markdown", "value": scopeDoc(i)}})
	}
	return items, true
}

func propDoc(c *compInfo, p propInfo) string {
	d := fmt.Sprintf("%s.%s %s", c.Name, p.Field, p.Type)
	if p.Doc != "" {
		d += "\n\n" + p.Doc
	}
	return d
}

// setupHover describes props.key, or a name setup has in scope, under the
// cursor.
func (s *lsp) setupHover(uri, text string, off int) (string, int, int, bool) {
	from, to, ok := setupRange(text)
	if !ok || off < from || off > to {
		return "", 0, 0, false
	}
	at, end := off, off
	for at > from && isIdentByte(text[at-1]) {
		at--
	}
	for end < to && isIdentByte(text[end]) {
		end++
	}
	if at == from || text[at-1] != '.' {
		for i, v := range setupScope {
			if text[at:end] == v.name {
				return scopeDoc(i), at, end, true
			}
		}
	}
	c := s.fileComponent(uri)
	if c == nil {
		return "", 0, 0, false
	}
	for _, m := range rePropsUse.FindAllStringSubmatchIndex(text[from:to], -1) {
		at, end := from+m[2], from+m[3]
		if off < at || off > end {
			continue
		}
		key := text[at:end]
		for _, p := range c.Props {
			if jsKey(p) == key {
				v := "```ts\n(prop) " + key + ": " + tsType(p.Type) + "\n```\n```go\n" + c.Name + "." + p.Field + " " + p.Type + "\n```"
				if p.Doc != "" {
					v += "\n\n" + p.Doc
				}
				return v, at, end, true
			}
		}
	}
	return "", 0, 0, false
}

// diagnoseSetup reports props.key that the component doesn't have.
func (s *lsp) diagnoseSetup(uri, text string) []diag {
	from, to, ok := setupRange(text)
	if !ok {
		return nil
	}
	c := s.fileComponent(uri)
	if c == nil {
		return nil
	}
	var keys []string
	known := map[string]bool{}
	for _, p := range c.Props {
		if k := jsKey(p); k != "" {
			keys = append(keys, k)
			known[k] = true
		}
	}
	sort.Strings(keys)
	var out []diag
	for _, m := range rePropsUse.FindAllStringSubmatchIndex(text[from:to], -1) {
		key := text[from+m[2] : from+m[3]]
		if known[key] {
			continue
		}
		msg := fmt.Sprintf("props.%s: %s has no prop %s", key, c.Name, key)
		if dm := didYouMean(key, keys); dm != "" {
			msg += " (did you mean " + dm + "?)"
		}
		out = append(out, diag{from + m[2], from + m[3], msg})
	}
	return out
}

// writeTypes writes .live/types: one .d.ts per component, with its
// props, root element and events, for a setup written in TypeScript or
// checked with JSDoc.
func writeTypes(root string) (int, error) {
	comps := index(root)
	ts := typesIndex(root)
	tpls := templateFiles(root)
	dir := filepath.Join(root, ".live", "types")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return 0, err
	}
	_ = os.WriteFile(filepath.Join(root, ".live", ".gitignore"), []byte("*\n"), 0o644)
	if err := os.WriteFile(filepath.Join(dir, "env.d.ts"), []byte(envTypes), 0o644); err != nil {
		return 0, err
	}
	n := 0
	for _, tag := range sortedTags(comps) {
		c := comps[tag]
		var b strings.Builder
		fmt.Fprintf(&b, "// Generated by live types from %s: do not edit.\nimport type { SetupContext } from \"./env\";\n\n", rel(root, c.File))
		fmt.Fprintf(&b, "/** The props of <%s>. */\nexport interface Props {\n", c.Name)
		for _, p := range c.Props {
			k := jsKey(p)
			if k == "" {
				continue
			}
			doc := c.Name + "." + p.Field + " " + p.Type
			if p.Doc != "" {
				doc += ": " + strings.ReplaceAll(p.Doc, "*/", "* /")
			}
			fmt.Fprintf(&b, "  /** %s */\n  %s: %s;\n", strings.ReplaceAll(doc, "\n", " "), tsKey(k), tsType(p.Type))
		}
		b.WriteString("}\n\n")
		rootTag := ""
		if f, ok := tpls[tag]; ok {
			rootTag = rootElement(f)
		}
		if rootTag != "" {
			fmt.Fprintf(&b, "/** The root element: <%s>. */\nexport type Root = HTMLElementTagNameMap[%q];\n\n", rootTag, rootTag)
		} else {
			b.WriteString("export type Root = HTMLElement;\n\n")
		}
		var events []string
		if t := ts[c.Name]; t != nil && c.Live {
			for _, m := range t.handlers() {
				events = append(events, fmt.Sprintf("%q", m.Name))
			}
		}
		if len(events) > 0 {
			fmt.Fprintf(&b, "/** The events push can send: %s's handlers. */\nexport type Events = %s;\n\n", c.Name, strings.Join(events, " | "))
		} else {
			b.WriteString("/** The events push can send: the handlers of the page or live component around it. */\nexport type Events = string;\n\n")
		}
		fmt.Fprintf(&b, "/** A <script setup> for <%s>: export default (({ el, props }) => { … }) satisfies Setup; */\nexport type Setup = (ctx: SetupContext<Props, Root, Events>) => void;\n", c.Name)
		if err := os.WriteFile(filepath.Join(dir, tag+".d.ts"), []byte(b.String()), 0o644); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// refreshTypes rewrites .live/types when a project has them (live types
// made them once), so live dev keeps them current.
func refreshTypes(root string) {
	if _, err := os.Stat(filepath.Join(root, ".live", "types")); err != nil {
		return
	}
	st := stamp(root, ".go", ".html")
	if st == typesStamp {
		return
	}
	typesStamp = st
	if _, err := writeTypes(root); err != nil {
		fmt.Fprintln(os.Stderr, "live: types:", err)
	}
}

var typesStamp string

const envTypes = `// Generated by live types: do not edit.
/** What a component's <script setup> has in scope. */
export interface SetupContext<P, E extends Element = HTMLElement, Ev extends string = string> {
  /** The component's root element. */
  el: E;
  /** The component's props, kept current: read them inside onUpdate after a patch. */
  props: P;
  /** fn runs once the instance is in the page; a function it returns runs on destroy. */
  onMount(fn: () => void | (() => void)): void;
  /** fn runs after a patch changes this instance: its props or anything inside it. */
  onUpdate(fn: () => void): void;
  /** fn runs when a patch removes this instance. */
  onDestroy(fn: () => void): void;
  /** fn runs when the page's socket drops. */
  onDisconnect(fn: () => void): void;
  /** fn runs when the page's socket joins again. */
  onReconnect(fn: () => void): void;
  /** Sends an event, like @click: push("Select", { id }). */
  push(event: Ev, args?: Record<string, unknown>): void;
}
`

func tsKey(k string) string {
	for i, r := range k {
		if !(r == '_' || r == '$' || unicode.IsLetter(r) || i > 0 && unicode.IsDigit(r)) {
			return fmt.Sprintf("%q", k)
		}
	}
	return k
}

func rel(root, p string) string {
	if r, err := filepath.Rel(root, p); err == nil {
		return filepath.ToSlash(r)
	}
	return p
}

// templateFiles finds each .html template by the tag it belongs to.
func templateFiles(root string) map[string]string {
	out := map[string]string{}
	filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			n := d.Name()
			if p != root && (strings.HasPrefix(n, ".") || n == "node_modules" || n == "vendor") {
				return filepath.SkipDir
			}
			return nil
		}
		if filepath.Ext(p) == ".html" {
			tag := strings.ReplaceAll(strings.TrimSuffix(filepath.Base(p), ".html"), "_", "-")
			if _, dup := out[tag]; !dup {
				out[tag] = p
			}
		}
		return nil
	})
	return out
}

var reFirstTag = regexp.MustCompile(`<([a-zA-Z][a-zA-Z0-9-]*)[\s/>]`)

// rootElement is the first element's tag in a template, or the one
// marked attrs.
func rootElement(file string) string {
	src, err := os.ReadFile(file)
	if err != nil {
		return ""
	}
	text := regexp.MustCompile(`(?s)<!--.*?-->|\{\{.*?\}\}`).ReplaceAllString(string(src), "")
	if m := regexp.MustCompile(`<([a-zA-Z][a-zA-Z0-9-]*)\b[^>]*\sattrs[\s/>=]`).FindStringSubmatch(text); m != nil {
		return strings.ToLower(m[1])
	}
	if m := reFirstTag.FindStringSubmatch(text); m != nil {
		t := strings.ToLower(m[1])
		if t != "script" && !strings.HasPrefix(t, "x-") && !isComponentName(m[1]) {
			return t
		}
	}
	return ""
}
