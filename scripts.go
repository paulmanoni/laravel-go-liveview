package live

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html/template"
	"io/fs"
	"path"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

// Component scripts. A component's template may end with two scripts:
//
//	<script setup> … </script>   runs for each instance when it appears,
//	                              with el, props, onUpdate, onDestroy,
//	                              onDisconnect, onReconnect and push in scope
//	<script> … </script>         runs once per page, the first time the
//	                              page shows the component
//
// Both are taken out of the template when it loads and served as one
// module per component, which the page fetches the first time it shows
// that component. A script with src, a non-JavaScript type, or the
// inline attribute stays in the HTML as it is.

// componentScript is what a component's template held.
type componentScript struct {
	tag, file    string
	setup, plain string // the bodies; "" when absent
	setupLine    int
	plainLine    int
	hasSetup     bool
	setupSrc     string              // <script setup src="./x.js">: the file, in the templates
	islands      []importedIsland    // islands setup imports, by tag
	comps        []importedComponent // components setup imports
}

// importedIsland is an island a setup script imports: its tag exists
// only in that component's template.
type importedIsland struct {
	name, spec string // StarRating, "../islands/star-rating.vue"
	path       string // the file, resolved against the component's
	line       int
}

func (cs *componentScript) hasScript() bool { return cs != nil && (cs.hasSetup || cs.plainLine != 0) }

var jsTypes = map[string]bool{"": true, "module": true, "text/javascript": true, "application/javascript": true}

// extractScripts takes a component template's scripts out of src, and
// compiles its imports (see useImports). The removed text is replaced
// with its newlines, so later errors keep their line numbers. A page (tag
// "") gives up only its <script setup>, which holds imports.
func extractScripts(file, tag, src string, r *importResolver) (string, *componentScript, map[string]string, error) {
	// A page, or a layout (a template that is a whole document), keeps
	// its scripts where they are; its <script setup> holds imports.
	vite, page := r.vite, tag == "" || isDocument(src)
	cs := &componentScript{tag: tag, file: file}
	var out strings.Builder
	last := 0
	for i := 0; i < len(src); i++ {
		switch {
		case strings.HasPrefix(src[i:], "{{"):
			if k := strings.Index(src[i:], "}}"); k >= 0 {
				i += k + 1
			}
			continue
		case strings.HasPrefix(src[i:], "<!--"):
			if k := strings.Index(src[i:], "-->"); k >= 0 {
				i += k + 2
			}
			continue
		case !hasTagAt(src, i, "script"):
			continue
		}
		t, err := readTag(src, i)
		if err != nil {
			return "", nil, nil, fmt.Errorf("%s:%d: %v", file, line(src, i), err)
		}
		end := indexFold(src[t.end:], "</script")
		if end < 0 {
			return "", nil, nil, fmt.Errorf("%s:%d: <script> has no </script>", file, line(src, i))
		}
		bodyAt := t.end
		body := src[bodyAt : bodyAt+end]
		closeEnd := bodyAt + end
		if k := strings.IndexByte(src[closeEnd:], '>'); k >= 0 {
			closeEnd += k + 1
		}
		var setup, inline, hasSrc bool
		typ, lang := "", ""
		for _, a := range t.attrs {
			switch strings.ToLower(a.name) {
			case "setup":
				setup = true
			case "inline":
				inline = true
			case "src":
				hasSrc = true
			case "type":
				typ = strings.ToLower(strings.TrimSpace(a.value))
			case "lang":
				lang = strings.ToLower(a.value)
			}
		}
		ln := line(src, i)
		if page && (!setup || inline) {
			i = closeEnd - 1
			continue
		}
		if page && hasSrc {
			return "", nil, nil, fmt.Errorf("%s:%d: a page's <script setup> holds only imports, without src", file, ln)
		}
		if inline {
			// Written where it stands, without the marker.
			var attrs []string
			for _, a := range t.attrs {
				if strings.ToLower(a.name) != "inline" {
					attrs = append(attrs, rawAttr(a))
				}
			}
			out.WriteString(src[last:i])
			out.WriteString("<" + t.name)
			for _, a := range attrs {
				out.WriteString(" " + a)
			}
			out.WriteString(">")
			last = t.end
			i = t.end - 1
			continue
		}
		if setup && hasSrc {
			spec := ""
			for _, a := range t.attrs {
				if strings.ToLower(a.name) == "src" {
					spec = a.value
				}
			}
			if !strings.HasPrefix(spec, "./") && !strings.HasPrefix(spec, "../") {
				return "", nil, nil, fmt.Errorf("%s:%d: <script setup src=%q>: name a file beside the template, like ./%s.ts", file, ln, spec, tag)
			}
			if ext := path.Ext(spec); ext != ".js" && ext != ".mjs" && !(vite && (ext == ".ts" || ext == ".mts")) {
				return "", nil, nil, fmt.Errorf("%s:%d: <script setup src=%q>: a .js file, or with the Vite plugin (Config.Vite) a .ts file", file, ln, spec)
			}
			if strings.TrimSpace(body) != "" {
				return "", nil, nil, fmt.Errorf("%s:%d: <script setup src> has code inside; keep the code in %s", file, ln, spec)
			}
			if cs.hasSetup {
				return "", nil, nil, fmt.Errorf("%s:%d: a component has one <script setup>; merge the two", file, ln)
			}
			cs.hasSetup, cs.setupSrc, cs.setupLine = true, path.Join(path.Dir(file), spec), 1
			out.WriteString(src[last:i])
			out.WriteString(strings.Repeat("\n", strings.Count(src[i:closeEnd], "\n")))
			last = closeEnd
			i = closeEnd - 1
			continue
		}
		if hasSrc || !jsTypes[typ] {
			i = closeEnd - 1
			continue
		}
		if lang != "" && lang != "js" && !(vite && lang == "ts") {
			return "", nil, nil, fmt.Errorf("%s:%d: <script lang=%q>: component scripts are JavaScript; TypeScript needs the Vite plugin (Config.Vite)", file, ln, lang)
		}
		if k := strings.Index(body, "{{"); k >= 0 {
			return "", nil, nil, fmt.Errorf("%s:%d: a component's script is shared by every instance, so it can't hold template actions%s", file, line(src, bodyAt+k), actionHint(body[k:], setup))
		}
		bodyLine := line(src, bodyAt)
		if setup {
			if cs.hasSetup {
				return "", nil, nil, fmt.Errorf("%s:%d: a component has one <script setup>; merge the two", file, ln)
			}
			cs.hasSetup, cs.setup, cs.setupLine = true, body, bodyLine
		} else {
			if cs.plainLine != 0 {
				return "", nil, nil, fmt.Errorf("%s:%d: a component has one plain <script>; merge the two", file, ln)
			}
			cs.plain, cs.plainLine = body, bodyLine
		}
		out.WriteString(src[last:i])
		out.WriteString(strings.Repeat("\n", strings.Count(src[i:closeEnd], "\n")))
		last = closeEnd
		i = closeEnd - 1
	}
	text := src
	if cs.hasSetup || cs.plainLine != 0 {
		out.WriteString(src[last:])
		text = out.String()
	}
	text, names, err := cs.useImports(text, tag, r, page)
	if err != nil {
		return "", nil, nil, err
	}
	if len(cs.islands) > 0 && !vite {
		is := cs.islands[0]
		return "", nil, nil, fmt.Errorf("%s:%d: import %s from %q: importing an island needs the Vite plugin (Config.Vite)", file, is.line, is.name, is.spec)
	}
	if page || !cs.hasScript() {
		return text, nil, names, nil
	}
	return text, cs, names, nil
}

// isDocument is whether a template is a whole HTML document.
func isDocument(src string) bool {
	s := strings.ToLower(strings.TrimSpace(src))
	return strings.HasPrefix(s, "<!doctype") || strings.HasPrefix(s, "<html")
}

var pascalTag = regexp.MustCompile(`<([A-Z][A-Za-z0-9]*)[\s/>]`)

// checkPascalTags reports a <CartItem> or <StarRating> tag no import names.
func checkPascalTags(file, src string, islands map[string]*islandFile, r *importResolver) error {
	for _, m := range pascalTag.FindAllStringSubmatchIndex(src, -1) {
		name := src[m[2]:m[3]]
		lower := strings.ToLower(name)
		if tagAttrs[lower] != nil || voidElements[lower] || strings.ToUpper(name) == name {
			continue // <DIV>: HTML in capitals
		}
		hint := "; components and islands are imported in <script setup>"
		if p, ok := r.paths[kebab(name)]; ok && r.comps[kebab(name)].typ.Name() == name {
			hint = fmt.Sprintf("; add import %s from %q to <script setup>", name, relPath(path.Dir(file), strings.TrimSuffix(p, ".html")))
		} else if f := islands[islandTag(name)]; f != nil {
			hint = fmt.Sprintf("; add import %s from %q to <script setup>", name, relPath(path.Dir(file), f.path))
		} else {
			var known []string
			for tag := range r.paths {
				known = append(known, r.comps[tag].typ.Name())
			}
			sort.Strings(known)
			if dm := didYouMean(name, known); dm != "" {
				hint = dm
			}
		}
		return fmt.Errorf("%s:%d: <%s> is not imported%s", file, line(src, m[0]), name, hint)
	}
	return nil
}

// relPath is to, relative to the folder from, as an import spells it.
func relPath(from, to string) string {
	fp := strings.Split(path.Clean(from), "/")
	tp := strings.Split(path.Clean(to), "/")
	if from == "." {
		fp = nil
	}
	i := 0
	for i < len(fp) && i < len(tp)-1 && fp[i] == tp[i] {
		i++
	}
	up := strings.Repeat("../", len(fp)-i)
	if up == "" {
		up = "./"
	}
	return up + strings.Join(tp[i:], "/")
}

var simpleField = regexp.MustCompile(`^\{\{-?\s*\.([A-Za-z_]\w*)\s*-?\}\}`)

func actionHint(action string, setup bool) string {
	m := simpleField.FindStringSubmatch(action)
	switch {
	case m != nil && setup:
		return "; read ." + m[1] + " as props." + lowerCamel(m[1])
	case m != nil:
		return "; read ." + m[1] + " as props." + lowerCamel(m[1]) + " in <script setup>"
	case setup:
		return "; read server values from props"
	}
	return "; read server values from props in <script setup>"
}

func hasTagAt(src string, i int, name string) bool {
	if src[i] != '<' || len(src) < i+1+len(name)+1 || !strings.EqualFold(src[i+1:i+1+len(name)], name) {
		return false
	}
	c := src[i+1+len(name)]
	return isSpace(c) || c == '>' || c == '/'
}

func indexFold(s, sub string) int {
	return strings.Index(strings.ToLower(s), sub)
}

// lowerCamel is a field's name as a props key: Points → points,
// ID → id, URLPath → urlPath.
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
		n-- // URLPath: the P starts the next word
	}
	for i := 0; i < n; i++ {
		rs[i] = unicode.ToLower(rs[i])
	}
	return string(rs)
}

// propKey is a prop field's key in props: its json name, else lowerCamel.
func propKey(f reflect.StructField) (string, bool) {
	switch f.Type.Kind() {
	case reflect.Func, reflect.Chan, reflect.UnsafePointer:
		return "", false
	}
	if tag, ok := f.Tag.Lookup("json"); ok {
		name, _, _ := strings.Cut(tag, ",")
		if name == "-" {
			return "", false
		}
		if name != "" {
			return name, true
		}
	}
	return lowerCamel(f.Name), true
}

// propKeys are the keys a component's setup sees in props.
func (ct *componentType) propKeys() []string {
	var keys []string
	for _, p := range ct.props {
		if k, ok := propKey(ct.typ.Field(p.index)); ok {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	return keys
}

// setupProps is the JSON of a component's props, for data-lv-props.
func setupProps(v any) (string, error) {
	rv := reflect.ValueOf(v)
	for rv.Kind() == reflect.Pointer {
		if rv.IsNil() {
			return "{}", nil
		}
		rv = rv.Elem()
	}
	ct := componentOf(rv.Type())
	m := map[string]any{}
	if ct != nil {
		for _, p := range ct.props {
			f := ct.typ.Field(p.index)
			if k, ok := propKey(f); ok {
				m[k] = rv.Field(p.index).Interface()
			}
		}
	}
	b, err := json.Marshal(m)
	if err != nil {
		return "", fmt.Errorf("live: %s's props for its script: %w", rv.Type().Name(), err)
	}
	return string(b), nil
}

func componentOf(t reflect.Type) *componentType {
	registry.Lock()
	defer registry.Unlock()
	for _, ct := range registry.byTag {
		if ct.typ == t {
			return ct
		}
	}
	return nil
}

var (
	propsUse = regexp.MustCompile(`\bprops\s*\.\s*([A-Za-z_$][\w$]*)`)
	pushUse  = regexp.MustCompile(`\bpush\s*\(\s*["'\x60]([A-Za-z_]\w*)["'\x60]`)
	vueHook  = regexp.MustCompile(`\b(onMounted|onBeforeMount|onUpdated|onBeforeUpdate|onUnmounted|onBeforeUnmount|onDestroyed)\s*\(`)
)

var vueHooks = map[string]string{
	"onMounted":       "setup itself runs when the instance appears; write the code at the top level of <script setup>",
	"onBeforeMount":   "setup itself runs when the instance appears; write the code at the top level of <script setup>",
	"onUpdated":       "did you mean onUpdate?",
	"onBeforeUpdate":  "did you mean onUpdate? It runs after the patch",
	"onUnmounted":     "did you mean onDestroy?",
	"onBeforeUnmount": "did you mean onDestroy?",
	"onDestroyed":     "did you mean onDestroy?",
}

// check checks a setup script against its component: the props it
// reads, the lifecycle names it calls, and the events it pushes (added
// to uses, checked like @click's).
func (cs *componentScript) check(ct *componentType, uses *[]handlerUse) error {
	if !cs.hasSetup {
		return nil
	}
	body := stripJSComments(cs.setup)
	file := cs.file
	if cs.setupSrc != "" {
		file = cs.setupSrc
	}
	keys := ct.propKeys()
	known := map[string]bool{}
	for _, k := range keys {
		known[k] = true
	}
	for _, m := range propsUse.FindAllStringSubmatchIndex(body, -1) {
		name := body[m[2]:m[3]]
		if !known[name] {
			hint := didYouMean(name, keys)
			if hint == "" && len(keys) > 0 {
				hint = "; its props are " + strings.Join(keys, ", ")
			}
			return fmt.Errorf("%s:%d: props.%s: %s has no prop %s%s", file, cs.setupLine+strings.Count(body[:m[0]], "\n"), name, ct.typ.Name(), name, hint)
		}
	}
	for _, m := range vueHook.FindAllStringSubmatchIndex(body, -1) {
		name := body[m[2]:m[3]]
		if regexp.MustCompile(`\b(function|const|let|var)\s+` + name + `\b`).MatchString(body) {
			continue
		}
		return fmt.Errorf("%s:%d: %s: %s", file, cs.setupLine+strings.Count(body[:m[0]], "\n"), name, vueHooks[name])
	}
	for _, m := range pushUse.FindAllStringSubmatchIndex(body, -1) {
		*uses = append(*uses, handlerUse{name: body[m[2]:m[3]], nargs: -1, file: file, line: cs.setupLine + strings.Count(body[:m[0]], "\n")})
	}
	return nil
}

// stripJSComments blanks // and /* */ comments, keeping newlines and
// string contents.
func stripJSComments(s string) string {
	b := []byte(s)
	for i := 0; i < len(b); i++ {
		switch {
		case b[i] == '"' || b[i] == '\'' || b[i] == '`':
			q := b[i]
			for i++; i < len(b) && b[i] != q; i++ {
				if b[i] == '\\' {
					i++
				}
			}
		case b[i] == '/' && i+1 < len(b) && b[i+1] == '/':
			for ; i < len(b) && b[i] != '\n'; i++ {
				b[i] = ' '
			}
		case b[i] == '/' && i+1 < len(b) && b[i+1] == '*':
			for ; i < len(b) && !(b[i] == '*' && i+1 < len(b) && b[i+1] == '/'); i++ {
				if b[i] != '\n' {
					b[i] = ' '
				}
			}
			if i+1 < len(b) {
				b[i], b[i+1] = ' ', ' '
				i++
			}
		}
	}
	return string(b)
}

// Building the modules.

var (
	leadingImport = regexp.MustCompile(`^\s*import\s*(?:[\w$*{][^;'"]*?\bfrom\s*)?["']([^"']+)["']\s*;?`)
	importSpec    = regexp.MustCompile(`(\bfrom\s*|\bimport\s*\(?\s*)["'](\.{1,2}/[^"']+)["']`)
)

// hoistImports splits a setup body into its leading import statements
// and the rest.
func hoistImports(body string) (imports, rest string) {
	var b strings.Builder
	for {
		lead := len(body) - len(strings.TrimLeft(stripJSComments(body), " \t\r\n"))
		m := leadingImport.FindStringIndex(body[lead:])
		if m == nil {
			return b.String(), body
		}
		stmt := body[:lead+m[1]]
		b.WriteString(strings.TrimSpace(stmt) + "\n")
		// Keep the lines, so a stack trace's line still points home.
		body = strings.Repeat("\n", strings.Count(stmt, "\n")) + body[lead+m[1]:]
	}
}

// scriptBundle is the served form of every component script.
type scriptBundle struct {
	modules map[string]string // tag -> module source
	hashes  map[string]string // tag -> its hash
	files   map[string]string // templates path -> a .js file a module imports
	index   string            // components.js
	hash    string
}

// bundleScripts builds the modules. Relative imports resolve against
// the component's file in fsys and are served from prefix/f/.
func bundleScripts(prefix string, fsys fs.FS, scripts []*componentScript) (*scriptBundle, error) {
	b := &scriptBundle{modules: map[string]string{}, hashes: map[string]string{}, files: map[string]string{}}
	if len(scripts) == 0 {
		return b, nil
	}
	sort.Slice(scripts, func(i, j int) bool { return scripts[i].tag < scripts[j].tag })
	var idx strings.Builder
	idx.WriteString("const c = {\n")
	for _, cs := range scripts {
		imports, setup := hoistImports(cs.setup)
		var m strings.Builder
		m.WriteString("// " + cs.file + "\n")
		m.WriteString(imports)
		if cs.plainLine != 0 {
			m.WriteString(cs.plain + "\n")
		}
		switch {
		case cs.setupSrc != "":
			m.WriteString("export { default } from " + strconv.Quote(relPath(path.Dir(cs.file), cs.setupSrc)) + ";\n")
		case cs.hasSetup:
			m.WriteString("export default ({ el, props, onUpdate, onDestroy, onDisconnect, onReconnect, push }) => {" + setup + "};\n")
		default:
			m.WriteString("export default null;\n")
		}
		src, err := b.rewriteImports(prefix, fsys, cs.file, m.String())
		if err != nil {
			return nil, err
		}
		sum := sha256.Sum256([]byte(src))
		h := hex.EncodeToString(sum[:6])
		b.modules[cs.tag], b.hashes[cs.tag] = src, h
		fmt.Fprintf(&idx, "  %s: () => import(%s),\n", strconv.Quote(cs.tag), strconv.Quote(prefix+"/c/"+cs.tag+".js?v="+h))
	}
	idx.WriteString("};\n")
	idx.WriteString("if (window.Live && window.Live.components) window.Live.components(c);\nelse window.__lvComponents = Object.assign(window.__lvComponents || {}, c);\n")
	b.index = idx.String()
	sum := sha256.Sum256([]byte(b.index))
	b.hash = hex.EncodeToString(sum[:6])
	return b, nil
}

// rewriteImports points a module's relative imports at prefix/f/, and
// adds each imported file (and the files it imports) to b.files.
func (b *scriptBundle) rewriteImports(prefix string, fsys fs.FS, from, src string) (string, error) {
	var err error
	out := importSpec.ReplaceAllStringFunc(src, func(s string) string {
		m := importSpec.FindStringSubmatch(s)
		p := path.Join(path.Dir(from), m[2])
		if e := b.addFile(fsys, from, m[2], p); e != nil && err == nil {
			err = e
		}
		return m[1] + strconv.Quote(prefix+"/f/"+p)
	})
	return out, err
}

func (b *scriptBundle) addFile(fsys fs.FS, from, spec, p string) error {
	if _, ok := b.files[p]; ok {
		return nil
	}
	switch path.Ext(p) {
	case ".js", ".mjs":
	default:
		return fmt.Errorf("%s: import %q: without the Vite plugin a script imports .js files", from, spec)
	}
	src, err := fs.ReadFile(fsys, p)
	if err != nil {
		return fmt.Errorf("%s: import %q: %s is not in the templates", from, spec, p)
	}
	b.files[p] = string(src)
	// Its own relative imports resolve beside it under prefix/f/.
	for _, m := range importSpec.FindAllStringSubmatch(stripJSComments(string(src)), -1) {
		if err := b.addFile(fsys, p, m[2], path.Join(path.Dir(p), m[2])); err != nil {
			return err
		}
	}
	return nil
}

// scriptTag is the tag {{.Script}} adds for the component scripts.
func (b *scriptBundle) scriptTag(prefix string) template.HTML {
	if b == nil || b.index == "" {
		return ""
	}
	return template.HTML(`<script type="module" src="` + template.HTMLEscapeString(prefix) + `/components.js?v=` + b.hash + `"></script>`)
}
