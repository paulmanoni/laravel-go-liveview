package live

import (
	"bytes"
	"context"
	"fmt"
	"html/template"
	"io/fs"
	"path"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"text/template/parse"
)

// Components are Go structs with a template each, used as tags by the
// templates that import them (see imports.go):
//
//	<script setup>import Card from "./card"</script>
//	<Card title="Orders" class="wide">…</Card>
//
// card.html is the template of the Card struct: beside it, in any folder,
// or under components/.
//
// The struct's fields are props, its Node fields slots (Children for the tag's children); the caller's
// other attributes merge onto the template's root element (or the
// element marked attrs).

// templateSet is the engine's parsed templates and the funcs that need them.
type templateSet struct {
	t     *template.Template
	comps map[string]*componentType
	// ctxFuncs is Config.ContextFuncs; bg its funcs for a render
	// without a context.
	ctxFuncs func(context.Context) template.FuncMap
	bgOnce   sync.Once
	bg       template.FuncMap
}

// componentFile is what the compiler knows of a component's template.
type componentFile struct {
	ct      *componentType
	rootTag string // the element extra attributes land on; "" if none
}

// loadTemplates reads the templates of registered components
// (<name>.html anywhere) and pages (the other *.html, in any folder but a
// components one, named by their base name), compiles component tags
// and @event attributes, and parses the result.
func loadTemplates(fsys fs.FS, tracking, vite bool, fo funcOptions) (*template.Template, map[string][]handlerUse, []*componentScript, map[string]error, error) {
	handlers := map[string][]handlerUse{}
	// A page that doesn't load and imports nothing is kept out, with its
	// error: the folder may hold another package's views. Using it as a
	// page (Engine.Page) reports it.
	broken := map[string]error{}
	comps := registered()
	set := &templateSet{comps: comps, ctxFuncs: fo.context}
	t := template.New("").Funcs(builtinFuncs).Funcs(skipFuncs).Funcs(partialFuncs).Funcs(set.funcs())
	t = t.Funcs(template.FuncMap{"dump": func(v any) template.HTML {
		// A value as Go writes it, in Config.Dev only.
		if !fo.dev {
			return ""
		}
		return template.HTML(`<pre class="dump">` + template.HTMLEscapeString(fmt.Sprintf("%#v", v)) + `</pre>`)
	}})
	if fo.islandAssets != nil {
		t = t.Funcs(islandFuncs(fo.islandAssets))
	}
	pure, ctxNames := fo.names()
	t = t.Funcs(fo.pure)
	if fo.context != nil {
		t = t.Funcs(fo.context(context.Background()))
	}
	t = t.Funcs(fo.funcs)

	type file struct {
		name, src, tag string
		defs           string // a component's {{define}}s, kept out of its own template
		script         *componentScript
		names          map[string]string // internal tag → the file's name for it
		copy           bool              // a co-located component's page
	}
	var files []file
	var scripts []*componentScript
	files2 := map[string]*componentFile{}
	r := &importResolver{fsys: fsys, comps: comps, paths: map[string]string{}, files: map[string]string{}, vite: vite}
	// A template named after a component struct (data.html for Data)
	// is that component's, wherever it sits. Other templates are pages,
	// except in a components folder, where they wait for a struct.
	var pages []string
	pageAt := map[string]string{} // base name → path
	islands := map[string]*islandFile{}
	copies := map[string]bool{} // co-located components, parsed as pages too
	if err := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if _, ok := islandKinds[path.Ext(p)]; ok && !d.IsDir() {
			tag := islandTag(p)
			if prev := islands[tag]; prev != nil {
				return fmt.Errorf("%s and %s are both <island:%s>; rename one", prev.path, p, tag)
			}
			src, err := fs.ReadFile(fsys, p)
			if err != nil {
				return err
			}
			islands[tag] = readIslandFile(p, string(src))
			return nil
		}
		if d.IsDir() || path.Ext(p) != ".html" {
			return nil
		}
		// Folders only organize: the tag is the file's base name.
		tag := strings.ReplaceAll(strings.TrimSuffix(path.Base(p), ".html"), "_", "-")
		ct, ok := comps[tag]
		if len(fo.pkgs) > 0 {
			if err := checkColocated(p, tag, ct, fo.pkgs); err != nil {
				return err
			}
			if mountOf(p, fo.pkgs) != "" && ok && !ct.layout {
				// A page is a component too: Engine.Page renders it.
				if prev, dup := pageAt[path.Base(p)]; dup {
					return fmt.Errorf("%s and %s are both the page %s; rename one", prev, p, strings.TrimSuffix(path.Base(p), ".html"))
				}
				pageAt[path.Base(p)] = p
				pages = append(pages, p)
				copies[p] = true
			}
		}
		inComponents := strings.HasPrefix(p, "components/") || strings.Contains(p, "/components/")
		switch {
		case !ok && !inComponents:
			base := path.Base(p)
			if prev, dup := pageAt[base]; dup {
				return fmt.Errorf("%s and %s are both the page %s; rename one", prev, p, strings.TrimSuffix(base, ".html"))
			}
			pageAt[base] = p
			pages = append(pages, p)
			return nil
		case !ok:
			return nil // imported, it says to define the struct
		}
		if prev, dup := r.paths[tag]; dup {
			return fmt.Errorf("%s and %s are both the template of %s; rename one", prev, p, comps[tag].typ.Name())
		}
		r.paths[tag], r.files[p] = p, tag
		return nil
	}); err != nil {
		return nil, nil, nil, nil, fmt.Errorf("live: %w", err)
	}
	if err := checkPlaced(comps, r.paths, fo.pkgs); err != nil {
		return nil, nil, nil, nil, fmt.Errorf("live: %w", err)
	}
	if ct, ok := comps["suspense"]; ok {
		return nil, nil, nil, nil, fmt.Errorf("live: <Suspense> is built in; rename %s", typeName(ct.typ))
	}
	comps["suspense"] = suspenseCT // the set's own map: xnew finds it
	files2["suspense"] = &componentFile{ct: suspenseCT}
	if _, err := t.New("x-suspense").Parse(`{{define "x-suspense"}}{{.Children}}{{end}}`); err != nil {
		return nil, nil, nil, nil, err
	}
	tags := make([]string, 0, len(r.paths))
	for tag := range r.paths {
		tags = append(tags, tag)
	}
	sort.Strings(tags)
	for _, tag := range tags {
		p := r.paths[tag]
		src, err := fs.ReadFile(fsys, p)
		if err != nil {
			return nil, nil, nil, nil, fmt.Errorf("live: %w", err)
		}
		text, script, names, err := extractScripts(p, tag, string(src), r)
		if err != nil {
			return nil, nil, nil, nil, fmt.Errorf("live: %w", err)
		}
		text = expandSuspense(text)
		if script != nil && script.setupSrc != "" {
			// Read for the load-time checks; the module imports it.
			b, err := fs.ReadFile(fsys, script.setupSrc)
			if err != nil {
				return nil, nil, nil, nil, fmt.Errorf("live: %s: <script setup src>: %s is not in the templates", p, script.setupSrc)
			}
			script.setup = string(b)
		}
		text, defs := splitDefines(text)
		files = append(files, file{p, text, tag, defs, script, names, false})
		files2[tag] = &componentFile{ct: comps[tag]}
	}
	// Find each component's root element first: call sites check extra
	// attributes against it.
	for i, f := range files {
		cf := files2[f.tag]
		if b := cf.ct.base; b != nil {
			if files2[b.tag] == nil {
				return nil, nil, nil, nil, fmt.Errorf("live: %s: %s embeds %s, whose template isn't among the templates", f.name, cf.ct.typ.Name(), b.typ.Name())
			}
			if f.script.hasScript() {
				return nil, nil, nil, nil, fmt.Errorf("live: %s: %s embeds %s, which wraps it: put its scripts in a component it uses", f.name, cf.ct.typ.Name(), b.typ.Name())
			}
			continue // the embedded component's root takes the attributes
		}
		setup := ""
		if f.script.hasScript() {
			setup = f.tag
		}
		src, root, err := injectRoot(f.name, f.src, cf.ct.live, setup, setup != "" && f.script.hasSetup)
		if err != nil {
			return nil, nil, nil, nil, fmt.Errorf("live: %w", err)
		}
		if setup != "" && root == "" {
			which, ln := "<script setup>", f.script.setupLine
			if !f.script.hasSetup {
				which, ln = "<script>", f.script.plainLine
			}
			return nil, nil, nil, nil, fmt.Errorf("live: %s:%d: a component's %s loads with its root element, and the template has several; wrap them in one element, or mark one with attrs", f.name, ln, which)
		}
		if f.script != nil {
			scripts = append(scripts, f.script)
		}
		if cf.ct.live && root == "" {
			return nil, nil, nil, nil, fmt.Errorf("live: %s: %s is a live component, so its template is one element (the one its updates replace); wrap it in one", f.name, cf.ct.typ.Name())
		}
		files[i].src, cf.rootTag = src, root
	}

	structs := map[string]map[string]bool{} // folder → its Go structs, lowercased
	for _, p := range pages {
		src, err := fs.ReadFile(fsys, p)
		if err != nil {
			return nil, nil, nil, nil, err
		}
		// Beside Go files, a page is the template of one of their
		// structs (counter.html of Counter); another .html there is not
		// live's, unless it defines templates, as a layout does.
		dir := path.Dir(p)
		if structs[dir] == nil {
			structs[dir] = goStructs(fsys, dir)
		}
		if st := structs[dir]; len(st) > 0 && !st[strings.ReplaceAll(pageName(p), "_", "")] && !hasDefine(string(src)) {
			continue
		}
		text, _, names, err := extractScripts(p, "", string(src), r)
		text = expandSuspense(text)
		if err != nil && copies[p] {
			broken[pageName(p)] = fmt.Errorf("live: %w", err) // said when used as a page
			continue
		}
		if err != nil {
			return nil, nil, nil, nil, fmt.Errorf("live: %w", err)
		}
		files = append(files, file{name: p, src: text, names: names, copy: copies[p]})
	}
	sort.Slice(files, func(i, j int) bool { return files[i].name < files[j].name })

	var pagesParsed []string // page files parsed as their page's template
	for _, f := range files {
		// A page that imports components is live's; another's errors
		// wait until it is used as a page.
		fail := func(err error) error {
			if f.tag != "" || len(f.names) > 0 && !f.copy {
				return err
			}
			broken[pageName(f.name)] = err
			return nil
		}
		if err := checkPascalTags(f.name, maskRawText(maskActions(f.src)), islands, r); err != nil {
			return nil, nil, nil, nil, fmt.Errorf("live: %w", err)
		}
		c := &compiler{file: f.name, comps: files2, pages: pages, islands: islands}
		out, err := c.compile(f.src)
		out2 := ""
		if err != nil {
			if err := fail(fmt.Errorf("live: %s", spellTags(err.Error(), f.names))); err != nil {
				return nil, nil, nil, nil, err
			}
			continue
		}
		if f.defs != "" {
			defs, err := c.compile(f.defs)
			if err != nil {
				return nil, nil, nil, nil, fmt.Errorf("live: %s", spellTags(err.Error(), f.names))
			}
			out2 = defs
		}
		key := f.name
		if f.tag == "" {
			key = path.Base(f.name) // a page's, by its template name
		}
		handlers[key] = c.handlers
		if f.script != nil {
			uses := handlers[key]
			if err := f.script.check(files2[f.tag].ct, &uses); err != nil {
				return nil, nil, nil, nil, fmt.Errorf("live: %w", err)
			}
			handlers[key] = uses
		}
		for _, b := range c.binds {
			b.nargs = bindUse
			handlers[key] = append(handlers[key], b)
		}
		if f.tag != "" && files2[f.tag].ct.live {
			// A live component's events are its own: check them now.
			if err := checkUses(reflect.PointerTo(files2[f.tag].ct.typ), handlers[key]); err != nil {
				return nil, nil, nil, nil, err
			}
		}
		var body string
		switch {
		case f.tag != "" && files2[f.tag].ct.live:
			body = `{{define "x-` + f.tag + `"}}{{lvC $}}` + strings.TrimSpace(out) + `{{lvE}}{{end}}`
		case f.tag != "" && files2[f.tag].ct.base != nil:
			// Rendered first, then as the Children of the component it
			// embeds.
			body = `{{define "x-` + f.tag + `"}}{{template "x-` + files2[f.tag].ct.base.tag + `" (lvBase $ "` + f.tag + `")}}{{end}}` +
				`{{define "x-` + f.tag + `:own"}}` + strings.TrimSpace(out) + `{{end}}`
		case f.tag != "":
			body = `{{define "x-` + f.tag + `"}}` + strings.TrimSpace(out) + `{{end}}`
		case hasDefine(f.src):
			body = out
		default:
			body = `{{define "` + pageName(f.name) + `"}}` + out + `{{end}}`
		}
		body += out2 + c.slots.String()
		name := f.name
		if f.tag == "" && hasDefine(f.src) && !definesOnly(out) {
			// As html/template parses a file: the text outside its
			// {{define}}s is the page, named after the file (as a page
			// that renders a layout and defines its blocks).
			name = pageName(f.name)
		}
		if _, err := t.New(name).Parse(body); err != nil {
			if err := fail(fmt.Errorf("live: %s: %s", f.name, spellTags(err.Error(), f.names))); err != nil {
				return nil, nil, nil, nil, err
			}
			continue
		}
		if f.tag == "" && !f.copy && (!hasDefine(f.src) || name != f.name) {
			pagesParsed = append(pagesParsed, f.name)
		}
	}
	// A page in a folder also answers to its dotted path, as the
	// framework's views do: admin/orders/show.html is admin.orders.show.
	for _, p := range pagesParsed {
		dotted := strings.ReplaceAll(strings.TrimSuffix(p, ".html"), "/", ".")
		if dotted == pageName(p) || t.Lookup(dotted) != nil {
			continue
		}
		if _, err := t.New(dotted).Parse(`{{define "` + dotted + `"}}{{template "` + pageName(p) + `" .}}{{end}}`); err != nil {
			return nil, nil, nil, nil, err
		}
	}
	for name, err := range broken {
		delete(handlers, name+".html")
		// Rendering it anyway says why it isn't there.
		stub := `{{define "` + name + `"}}{{lvBroken ` + strconv.Quote(err.Error()) + `}}{{end}}`
		if _, err := t.New(name + ".broken").Parse(stub); err != nil {
			return nil, nil, nil, nil, err
		}
	}
	dnames := deferredNames(comps)
	for n := range fo.deferNames {
		dnames[n] = true
	}
	passDefer(t, dnames)
	for _, f := range files {
		if f.tag == "" || files2[f.tag] == nil || files2[f.tag].ct.base != nil {
			continue
		}
		if tt := t.Lookup("x-" + f.tag); tt != nil && tt.Tree != nil {
			if err := fieldProblem(checkFields(tt.Tree, reflect.PointerTo(files2[f.tag].ct.typ)), fo.dev); err != nil {
				return nil, nil, nil, nil, err
			}
		}
	}
	passContext(t, ctxNames)
	passRender(t)
	if err := prepare(t, tracking, pure); err != nil {
		return nil, nil, nil, nil, fmt.Errorf("live: %w", err)
	}
	set.t = t
	return t, handlers, scripts, broken, nil
}

var goStruct = regexp.MustCompile(`(?m)^type\s+([A-Za-z_]\w*)\s+struct\b|^\s+([A-Za-z_]\w*)\s+struct\s*\{`)

// goStructs is the lowercased names of the structs the Go files in dir
// declare; empty when it has none (as in an embedded tree of templates).
func goStructs(fsys fs.FS, dir string) map[string]bool {
	out := map[string]bool{}
	entries, _ := fs.ReadDir(fsys, dir)
	for _, e := range entries {
		if e.IsDir() || path.Ext(e.Name()) != ".go" || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		b, err := fs.ReadFile(fsys, path.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		for _, m := range goStruct.FindAllStringSubmatch(string(b), -1) {
			out[strings.ToLower(m[1]+m[2])] = true
		}
	}
	return out
}

// defineAction is a {{define}}, spelled as html/template allows it.
var defineAction = regexp.MustCompile(`\{\{-?\s*define\s`)

func hasDefine(src string) bool { return defineAction.MatchString(src) }

// definesOnly reports whether src has nothing outside its {{define}}s,
// as a file of layouts or partials: such a file is no page of its own.
func definesOnly(src string) bool {
	tr := parse.New("")
	tr.Mode = parse.SkipFuncCheck
	if _, err := tr.Parse(src, "{{", "}}", map[string]*parse.Tree{}); err != nil {
		return false // parsing it again reports the error
	}
	return isBlank(tr.Root)
}

// pageName is a page's template name: live/counter.html is counter.
func pageName(p string) string { return strings.TrimSuffix(path.Base(p), ".html") }

// injectRoot rewrites a component template's root element (the element
// marked attrs, else the first element) so the caller's extra attributes
// merge into it, and returns the element's tag name. With several root
// elements and no attrs marker, it returns "": the component takes no
// extra attributes.
func injectRoot(file, src string, sole bool, setup string, props bool) (string, string, error) {
	at, tag := -1, (*tagToken)(nil)
	// An element marked attrs wins, unless the root must be the sole one.
	for i := 0; i < len(src) && !sole; i++ {
		if strings.HasPrefix(src[i:], "{{") {
			if k := actionClose(src[i:]); k >= 0 {
				i += k + 1
			}
			continue
		}
		if src[i] == '<' && i+1 < len(src) && isLetter(src[i+1]) {
			t, err := readTag(src, i)
			if err != nil {
				continue
			}
			if hasAttrNamed(t, "attrs") {
				at, tag = i, t
				break
			}
		}
	}
	if tag == nil {
		// The first element, if it is the only one at the top level.
		i := 0
		for i < len(src) {
			switch {
			case isSpace(src[i]):
				i++
			case strings.HasPrefix(src[i:], "<!--"):
				k := strings.Index(src[i:], "-->")
				if k < 0 {
					return src, "", nil
				}
				i += k + 3
			case strings.HasPrefix(src[i:], "{{/*"):
				k := strings.Index(src[i:], "*/}}")
				if k < 0 {
					return src, "", nil
				}
				i += k + 4
			default:
				goto found
			}
		}
	found:
		if i >= len(src) || src[i] != '<' || i+1 >= len(src) || !isLetter(src[i+1]) {
			return src, "", nil
		}
		t, err := readTag(src, i)
		if err != nil {
			return "", "", fmt.Errorf("%s:%d: %v", file, line(src, i), err)
		}
		end := t.end
		if !t.selfClosing && !voidElements[strings.ToLower(t.name)] {
			_, after, err := findClose(src, t.end, t.name)
			if err != nil {
				return "", "", fmt.Errorf("%s:%d: <%s>: %v", file, line(src, i), t.name, err)
			}
			end = after
		}
		if strings.Contains(stripActions(src[end:]), "<") {
			return src, "", nil // several roots: no fallthrough without attrs
		}
		at, tag = i, t
	}
	if strings.HasPrefix(tag.name, "x-") || strings.HasPrefix(tag.name, "island:") {
		return "", "", fmt.Errorf("%s:%d: the root element is <%s>; wrap it in an element, or mark one with attrs", file, line(src, at), tag.name)
	}
	var args []string
	if setup != "" {
		args = append(args, `"data-lv-setup"`, strconv.Quote(setup))
	}
	if props {
		args = append(args, `"data-lv-props"`, "(lvProps $)")
	}
	var verbatim []string
	for _, a := range tag.attrs {
		switch {
		case a.name == "attrs" && !sole:
		case strings.Contains(a.name, "{{"):
			verbatim = append(verbatim, rawAttr(a))
		case isEventAttr(a.name) || strings.HasPrefix(a.name, "bind:"):
			// Compiled later with the tag; keep them on it.
			verbatim = append(verbatim, rawAttr(a))
		case !a.hasValue:
			args = append(args, strconv.Quote(a.name), "true")
		case strings.Contains(a.value, "{{") && !simpleActions(a.value):
			if a.name == "class" {
				a.value += "{{$.LiveClass}}" // the caller's classes still append
			}
			verbatim = append(verbatim, rawAttr(a))
			args = append(args, strconv.Quote("$own:"+a.name), "true")
		default:
			args = append(args, strconv.Quote(a.name), interpolate(a.value))
		}
	}
	open := "<" + tag.name + "{{$.LiveAttrs " + strings.Join(args, " ") + "}}"
	if len(verbatim) > 0 {
		open += " " + strings.Join(verbatim, " ")
	}
	if tag.selfClosing {
		open += " />"
	} else {
		open += ">"
	}
	return src[:at] + open + src[tag.end:], strings.ToLower(tag.name), nil
}

func rawAttr(a tagAttr) string {
	if !a.hasValue {
		return a.name
	}
	q := `"`
	if strings.Contains(a.value, `"`) && !strings.Contains(a.value, "{{") {
		q = "'"
	}
	return a.name + "=" + q + a.value + q
}

// simpleActions reports whether every action in v is a plain value, as
// interpolate needs ({{.ID}}, not {{if}}).
func simpleActions(v string) bool {
	for {
		i := strings.Index(v, "{{")
		if i < 0 {
			return true
		}
		j := actionClose(v[i:])
		if j < 0 {
			return false
		}
		word := strings.Fields(strings.Trim(v[i+2:i+j], "- "))
		if len(word) > 0 {
			switch word[0] {
			case "if", "else", "end", "range", "with", "define", "block", "template", "break", "continue":
				return false
			}
		}
		v = v[i+j+2:]
	}
}

func stripActions(s string) string {
	var b strings.Builder
	for {
		i := strings.Index(s, "{{")
		if i < 0 {
			b.WriteString(s)
			return b.String()
		}
		b.WriteString(s[:i])
		j := actionClose(s[i:])
		if j < 0 {
			return b.String()
		}
		s = s[i+j+2:]
	}
}

var voidElements = map[string]bool{"area": true, "base": true, "br": true, "col": true, "embed": true, "hr": true, "img": true, "input": true, "link": true, "meta": true, "source": true, "track": true, "wbr": true}

// compiler rewrites one file's component tags into template calls.
type compiler struct {
	file     string
	comps    map[string]*componentFile
	pages    []string // page templates, for the hint on an unknown tag
	handlers []handlerUse
	binds    []handlerUse // bound fields, checked like handlers
	slots    bytes.Buffer // {{define}}s of the file's slot contents
	n        int
	blocks   []string // open {{range}}/{{if}}/… at this point of the file
	inSlot   int      // >0 while compiling slot contents
	islands  map[string]*islandFile
}

// inRange reports whether the compiler is inside a {{range}}.
func (c *compiler) inRange() bool {
	for _, b := range c.blocks {
		if b == "range" {
			return true
		}
	}
	return false
}

// track follows block actions, to know when a tag sits in a {{range}}.
func (c *compiler) track(action string) {
	words := strings.Fields(strings.Trim(strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(action, "{{"), "}}")), "- "))
	if len(words) == 0 {
		return
	}
	switch words[0] {
	case "range", "if", "with", "block", "define":
		c.blocks = append(c.blocks, words[0])
	case "end":
		if len(c.blocks) > 0 {
			c.blocks = c.blocks[:len(c.blocks)-1]
		}
	}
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
			k := actionClose(src[i:])
			if k < 0 {
				return "", fmt.Errorf("%s:%d: unclosed action", c.file, line(file, offset+i))
			}
			c.track(src[i : i+k+2])
			out.WriteString(src[i : i+k+2])
			i += k + 2
		case strings.HasPrefix(src[i:], "<island:"):
			tag, err := readTag(src, i)
			if err != nil {
				return "", fmt.Errorf("%s:%d: %v", c.file, line(file, offset+i), err)
			}
			if !tag.selfClosing {
				// The children are the fallback shown until it mounts.
				if _, _, err := findClose(src, tag.end, tag.name); err != nil {
					return "", fmt.Errorf("%s:%d: <%s>: %v", c.file, line(file, offset+i), tag.name, err)
				}
			}
			call, err := c.islandCall(tag, line(file, offset+i))
			if err != nil {
				return "", err
			}
			if !tag.selfClosing {
				call = strings.Replace(call, "{{island ", "{{lvIsland ", 1)
			}
			out.WriteString(call)
			i = tag.end
		case strings.HasPrefix(src[i:], "</island:"):
			k := strings.IndexByte(src[i:], '>')
			if k < 0 {
				return "", fmt.Errorf("%s:%d: unclosed </island:…>", c.file, line(file, offset+i))
			}
			out.WriteString("</div>")
			i += k + 1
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
			if err := c.checkNavigate(tag, line(file, offset+i)); err != nil {
				return "", err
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
			if c.inSlot > 0 {
				// Slot contents sit in the component's DOM but belong to
				// the caller: their events go to the caller's scope.
				attrs = append(attrs, tagAttr{raw: "{{liveScopeAttr $}}"})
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

// checkNavigate refuses an lv-navigate value the client doesn't know.
func (c *compiler) checkNavigate(t *tagToken, ln int) error {
	for _, a := range t.attrs {
		if a.name != "lv-navigate" {
			continue
		}
		if v := a.value; v != "" && v != "replace" && v != "off" && !strings.Contains(v, "{{") {
			return fmt.Errorf("%s:%d: lv-navigate=%q: its value is empty, \"replace\" or \"off\"%s", c.file, ln, v, didYouMean(v, []string{"replace", "off"}))
		}
	}
	return nil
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
	cf, ok := c.comps[name]
	if !ok {
		names := make([]string, 0, len(c.comps))
		for n := range c.comps {
			names = append(names, "x-"+n)
		}
		hint := didYouMean(tag.name, names)
		if slices.Contains(c.pages, name+".html") || slices.Contains(c.pages, strings.ReplaceAll(name, "-", "_")+".html") {
			hint = fmt.Sprintf(" (%s.html has no component struct: define a struct %s embedding live.Component in Go, and run the app with laravel live:dev or the live command, or add var _ = live.Register[%s]())", name, pascal(name), pascal(name))
		}
		return "", fmt.Errorf("%s:%d: <%s>: no component %q%s", c.file, ln, tag.name, name, hint)
	}
	ct := cf.ct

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
		if _, ok := ct.slots[slot]; !ok {
			var names []string
			for n := range ct.slots {
				if n != "" {
					names = append(names, n)
				}
			}
			return "", fmt.Errorf("%s:%d: <%s>: %s has no slot %q (add a live.Node field %s)%s", c.file, line(file, childOffset+i), st.name, ct.typ.Name(), slot, pascal(slot), didYouMean(slot, names))
		}
		close, after, err := findClose(children, st.end, st.name)
		if err != nil {
			return "", fmt.Errorf("%s:%d: <%s>: %v", c.file, line(file, childOffset+i), st.name, err)
		}
		c.inSlot++
		body, err := c.compileAt(file, children[st.end:close], childOffset+st.end)
		c.inSlot--
		if err != nil {
			return "", err
		}
		slots[slot] = c.define(body)
		i = after
	}
	if body := def.String(); strings.TrimSpace(body) != "" {
		if _, ok := ct.slots[""]; !ok {
			return "", fmt.Errorf("%s:%d: <%s> has children, but %s has no Children live.Node field to put them in", c.file, ln, tag.name, ct.typ.Name())
		}
		c.inSlot++
		compiled, err := c.compileAt(file, body, childOffset)
		c.inSlot--
		if err != nil {
			return "", err
		}
		slots[""] = c.define(compiled)
	}

	var on []string // "$on:event" "Handler" pairs: events the component emits
	if ct.live {
		kept := tag.attrs[:0:0]
		for _, a := range tag.attrs {
			if !isEventAttr(a.name) {
				kept = append(kept, a)
				continue
			}
			event := strings.TrimPrefix(strings.TrimPrefix(a.name, "@"), "lv:")
			if domEvents[strings.Split(event, ".")[0]] {
				return "", fmt.Errorf("%s:%d: <%s %s>: %s is a live component, so its DOM events are its own: handle them in its template (or live.Emit a named event)", c.file, ln, tag.name, a.name, ct.typ.Name())
			}
			h := strings.TrimSpace(a.value)
			if !isExportedIdent(h) {
				return "", fmt.Errorf("%s:%d: <%s %s=%q>: name a handler, as @%s=\"Drop\"; it gets the emitted values", c.file, ln, tag.name, a.name, a.value, event)
			}
			c.handlers = append(c.handlers, handlerUse{name: h, nargs: -1, file: c.file, line: ln})
			on = append(on, strconv.Quote("$on:"+event), strconv.Quote(h))
		}
		tag = &tagToken{name: tag.name, attrs: kept, end: tag.end, selfClosing: tag.selfClosing}
	}
	if err := c.checkNavigate(tag, ln); err != nil {
		return "", err
	}
	attrs, err := c.compileAttrs(tag, ln)
	if err != nil {
		return "", err
	}
	seen := map[string]bool{}
	var args []string
	hasKey := false
	if c.inSlot > 0 && hasEventAttr(tag) {
		args = append(args, strconv.Quote("$extra:lv-scope"), "(liveScope $)")
	}
	for _, a := range attrs {
		key := a.name
		dynamic := strings.HasPrefix(key, ":")
		key = strings.TrimPrefix(key, ":")
		var expr string
		switch {
		case dynamic:
			if strings.TrimSpace(a.value) == "" {
				return "", fmt.Errorf("%s:%d: <%s> %s: an expression is empty", c.file, ln, tag.name, a.name)
			}
			expr = "(" + a.value + ")"
		case !a.hasValue:
			expr = "true"
		default:
			expr = interpolate(a.value)
		}
		if p, isProp := ct.props[key]; isProp {
			seen[key] = true
			if !dynamic && a.hasValue && !strings.Contains(a.value, "{{") {
				if _, err := convert(p.typ, a.value); err != nil {
					return "", fmt.Errorf("%s:%d: <%s %s=%q>: %v", c.file, ln, tag.name, key, a.value, err)
				}
			}
			if !a.hasValue && p.typ.Kind() != reflect.Bool {
				return "", fmt.Errorf("%s:%d: <%s %s>: give %s a value; it is a %s", c.file, ln, tag.name, key, key, p.typ)
			}
			args = append(args, strconv.Quote(key), expr)
			continue
		}
		if key == "key" {
			hasKey = true
			args = append(args, strconv.Quote("$key"), expr)
			continue
		}
		if !validAttrName(key) {
			return "", fmt.Errorf("%s:%d: <%s %s>: not an attribute a component passes on (inline script); use @%s", c.file, ln, tag.name, a.name, strings.TrimPrefix(strings.ToLower(key), "on"))
		}
		if cf.rootTag == "" && strings.HasPrefix(key, "lv-") && !strings.HasPrefix(key, "lv-scope") {
			event, _, _ := strings.Cut(strings.TrimPrefix(key, "lv-"), "-")
			return "", fmt.Errorf("%s:%d: <%s @%s>: %s's template has no single root element for the event to land on; wrap it in one element, or mark one with attrs", c.file, ln, tag.name, event, ct.typ.Name())
		}
		if ct.attrs < 0 && !extraAllowed(key, cf.rootTag) {
			hint := ""
			if cf.rootTag == "" {
				hint = "; to let attributes through, mark an element in its template with attrs"
			}
			return "", fmt.Errorf("%s:%d: <%s %s>: %s has no prop %q and <%s> takes no such attribute%s%s", c.file, ln, tag.name, a.name, ct.typ.Name(), key, cmpOr(cf.rootTag, "?"), didYouMean(key, ct.order), hint)
		}
		args = append(args, strconv.Quote("$extra:"+key), expr)
	}
	for _, name := range ct.order {
		if ct.props[name].required && !seen[name] {
			return "", fmt.Errorf("%s:%d: <%s>: %s is required", c.file, ln, tag.name, name)
		}
	}
	if ct.live && !hasKey && c.inRange() {
		return "", fmt.Errorf("%s:%d: <%s> is a live component inside {{range}}: give it key=\"{{.ID}}\" (any value unique in the list) so each item keeps its state", c.file, ln, tag.name)
	}
	for _, s := range sortedKeys(slots) {
		args = append(args, strconv.Quote("$slot:"+s), strconv.Quote(slots[s]))
	}
	args = append(args, on...)
	c.n++
	site := fmt.Sprintf("%s:%d", c.file, c.n)
	return `{{template "x-` + name + `" (xnew $ . "` + name + `" ` + strconv.Quote(site) + ` ` + strings.Join(args, " ") + `)}}`, nil
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func (c *compiler) define(body string) string {
	c.n++
	name := fmt.Sprintf("slot:%s:%d", c.file, c.n)
	fmt.Fprintf(&c.slots, "{{define %q}}{{range slotDot $}}%s{{end}}{{end}}", name, body)
	return name
}

// interpolate turns an attribute value with {{actions}} into one
// template expression: "row-{{.ID}}" is (print "row-" .ID).
func interpolate(v string) string {
	if !strings.Contains(v, "{{") {
		return strconv.Quote(v)
	}
	// A lone action keeps its value's type: disabled="{{.Disabled}}" is a
	// boolean attribute.
	if strings.HasPrefix(v, "{{") && strings.HasSuffix(v, "}}") && strings.Count(v, "{{") == 1 {
		return "(" + strings.TrimSpace(strings.Trim(v[2:len(v)-2], "-")) + ")"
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
		j := actionClose(v[i:])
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
	for j < len(src) && !isSpace(src[j]) && src[j] != '>' && !strings.HasPrefix(src[j:], "/>") && !strings.HasPrefix(src[j:], "{{") {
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
		// A name may hold actions: {{if .Disabled}}disabled{{end}} reads
		// as two verbatim tokens.
		k := j
		for k < len(src) && !isSpace(src[k]) && src[k] != '=' && src[k] != '>' && !strings.HasPrefix(src[k:], "/>") {
			if strings.HasPrefix(src[k:], "{{") {
				e := actionClose(src[k:])
				if e < 0 {
					return nil, fmt.Errorf("<%s>: unclosed action", t.name)
				}
				k += e + 2
				continue
			}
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
					if e := actionClose(src[k:]); e >= 0 {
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
			if k := actionClose(src[i:]); k >= 0 {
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

// funcs are the component runtime: xnew builds a component for one use.
// renderAttrs renders the caller's fallthrough attributes over the
// component's defaults: class is appended to, the rest replace. A true
// value is a bare attribute; false and nil leave it out.
func renderAttrs(data map[string]any, defaults []any) (template.HTMLAttr, error) {
	if len(defaults)%2 != 0 {
		return "", fmt.Errorf("live: attrs takes name, value pairs")
	}
	vals := map[string]any{}
	own := map[string]bool{}
	var order []string
	for i := 0; i < len(defaults); i += 2 {
		k, ok := defaults[i].(string)
		if !ok {
			return "", fmt.Errorf("live: attrs: name %v is not a string", defaults[i])
		}
		if name, ok := strings.CutPrefix(k, "$own:"); ok {
			own[name] = true
			continue
		}
		if _, seen := vals[k]; !seen {
			order = append(order, k)
		}
		vals[k] = defaults[i+1]
	}
	caller, _ := data["$attrs"].(map[string]any)
	callerOrder, _ := data["$order"].([]string)
	for _, k := range callerOrder {
		if own[k] {
			continue // the element's own value is dynamic: it wins
		}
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

func isExportedIdent(s string) bool {
	if s == "" || !('A' <= s[0] && s[0] <= 'Z') {
		return false
	}
	for i := 0; i < len(s); i++ {
		b := s[i]
		if !(b == '_' || '0' <= b && b <= '9' || isLetter(b)) {
			return false
		}
	}
	return true
}

// actionClose is the index of the "}}" that closes the action s starts
// with ("{{"), or -1: a "}}" inside a quoted string, a raw `string`, a
// 'c' rune or a /* comment */ doesn't close it.
func actionClose(s string) int {
	for i := 2; i < len(s); i++ {
		switch c := s[i]; {
		case c == '}' && strings.HasPrefix(s[i:], "}}"):
			return i
		case c == '"' || c == '\'':
			for i++; i < len(s) && s[i] != c && s[i] != '\n'; i++ {
				if s[i] == '\\' {
					i++
				}
			}
		case c == '`':
			if k := strings.IndexByte(s[i+1:], '`'); k >= 0 {
				i += k + 1
			} else {
				return -1
			}
		case c == '/' && strings.HasPrefix(s[i:], "/*"):
			if k := strings.Index(s[i+2:], "*/"); k >= 0 {
				i += k + 3
			} else {
				return -1
			}
		}
	}
	return -1
}

// maskActions blanks the actions of src, keeping its newlines, so a
// <Tag> in a {{/* comment */}} or a {{"string"}} is no tag.
func maskActions(src string) string {
	b := []byte(src)
	for i := 0; i < len(b); i++ {
		if b[i] == '{' && i+1 < len(b) && b[i+1] == '{' {
			k := actionClose(src[i:])
			if k < 0 {
				return string(b)
			}
			for j := i; j < i+k+2; j++ {
				if b[j] != '\n' {
					b[j] = ' '
				}
			}
			i += k + 1
		}
	}
	return string(b)
}

var rawTextElement = regexp.MustCompile(`(?is)<(script|style|textarea)\b[^>]*>.*?</(script|style|textarea)\s*>`)

// maskRawText blanks the insides of <script>, <style> and <textarea>,
// keeping newlines: "<Thing>" in a script's string is no tag.
func maskRawText(src string) string {
	return rawTextElement.ReplaceAllStringFunc(src, func(m string) string {
		open := strings.IndexByte(m, '>') + 1
		close := strings.LastIndex(m, "</")
		b := []byte(m)
		for j := open; j < close; j++ {
			if b[j] != '\n' {
				b[j] = ' '
			}
		}
		return string(b)
	})
}

// splitDefines takes a component template's top-level {{define}}s out
// of it: they are templates of their own. Both keep the file's lines.
func splitDefines(src string) (body, defs string) {
	if !hasDefine(src) {
		return src, ""
	}
	var b, d strings.Builder
	keepLines := func(w *strings.Builder, s string) {
		w.WriteString(strings.Repeat("\n", strings.Count(s, "\n")))
	}
	depth, start := 0, -1
	last := 0
	for i := 0; i < len(src); i++ {
		if !strings.HasPrefix(src[i:], "{{") {
			continue
		}
		k := actionClose(src[i:])
		if k < 0 {
			break
		}
		words := strings.Fields(strings.Trim(src[i+2:i+k], "- "))
		end := i + k + 2
		if len(words) > 0 {
			switch words[0] {
			case "define":
				if depth == 0 {
					start = i
					b.WriteString(src[last:i])
					keepLines(&d, src[last:i])
				}
				depth++
			case "if", "range", "with", "block":
				depth++
			case "end":
				depth--
				if depth == 0 && start >= 0 {
					d.WriteString(src[start:end])
					keepLines(&b, src[start:end])
					start, last = -1, end
				}
			}
		}
		i = end - 1
	}
	b.WriteString(src[last:])
	return b.String(), d.String()
}
