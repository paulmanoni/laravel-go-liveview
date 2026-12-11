package live

import (
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"sort"
	"strings"
)

// Component imports. A template uses another component by importing it in
// its <script setup>, the way a Vue single-file component does:
//
//	<script setup>
//	import CartItem from "./cart_item"
//	</script>
//
// The path is the component's template without .html, relative to the
// importing file, or to the templates' root with @/ ("@/components/card"). The tag <CartItem> exists only in that file. A page may
// hold a <script setup> of imports only.

// importedComponent is a component a template imports.
type importedComponent struct {
	name, spec string // CartItem, "./cart_item"
	tag        string // cart-item
	line       int
}

// importResolver tells component imports from other imports.
type importResolver struct {
	fsys  fs.FS
	comps map[string]*componentType
	paths map[string]string // tag → its template file
	files map[string]string // template file → tag
	vite  bool
}

var defaultImport = regexp.MustCompile(`(?m)(?:^|;)[ \t]*import\s+([A-Z][\w$]*)\s+from\s*["']([^"']+)["']`)

// resolve says whether spec, imported by file, is a component, and which.
func (r *importResolver) resolve(file, spec string, ln int) (string, bool, error) {
	var p string
	switch {
	case strings.HasPrefix(spec, "@/"):
		p = path.Clean(spec[2:]) // from the templates' root
	case strings.HasPrefix(spec, "./"), strings.HasPrefix(spec, "../"):
		p = path.Join(path.Dir(file), spec)
	default:
		return "", false, nil // a package
	}
	switch path.Ext(p) {
	case "":
		p += ".html"
	case ".html":
	default:
		return "", false, nil // a script or a stylesheet
	}
	if tag, ok := r.files[p]; ok {
		return tag, true, nil
	}
	if _, err := fs.Stat(r.fsys, p); err == nil {
		base := strings.TrimSuffix(path.Base(p), ".html")
		return "", false, fmt.Errorf("%s:%d: import from %q: %s has no component struct: define a struct %s embedding live.Component, and run the app with laravel live:dev or the live command, or add var _ = live.Register[%s]()",
			file, ln, spec, p, pascal(base), pascal(base))
	}
	if r.vite && strings.HasPrefix(spec, "@/") {
		return "", false, nil // Vite's alias, if not a template
	}
	if path.Ext(spec) == "" && r.vite {
		for _, ext := range []string{".js", ".mjs", ".ts", ".mts", ".jsx", ".tsx"} {
			if _, err := fs.Stat(r.fsys, strings.TrimSuffix(p, ".html")+ext); err == nil {
				return "", false, nil
			}
		}
	}
	var specs []string
	for f := range r.files {
		specs = append(specs, relPath(path.Dir(file), strings.TrimSuffix(f, ".html")))
	}
	sort.Strings(specs)
	return "", false, fmt.Errorf("%s:%d: import from %q: no component %s%s", file, ln, spec, p, didYouMean(spec, specs))
}

// takeImports moves setup's component and island imports out of its code.
// A setup left with no code is no setup.
func (cs *componentScript) takeImports(r *importResolver, page bool) error {
	body := cs.setup
	var cut [][2]int
	for _, m := range defaultImport.FindAllStringSubmatchIndex(body, -1) {
		name, spec := body[m[2]:m[3]], body[m[4]:m[5]]
		ln := cs.setupLine + strings.Count(body[:m[0]], "\n")
		if _, ok := islandKinds[path.Ext(spec)]; ok {
			if page {
				return fmt.Errorf("%s:%d: import %s from %q: a page's or layout's <script setup> imports components; import an island in a component", cs.file, ln, name, spec)
			}
			cs.islands = append(cs.islands, importedIsland{name: name, spec: spec, path: path.Join(path.Dir(cs.file), spec), line: ln})
			cut = append(cut, [2]int{m[0], m[1]})
			continue
		}
		tag, ok, err := r.resolve(cs.file, spec, ln)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		typ := r.comps[tag].typ
		if want := typ.Name(); name != want && name != pascal(path.Base(typ.PkgPath()))+want {
			return fmt.Errorf("%s:%d: import %s from %q: that is the %s component; import it as %s", cs.file, ln, name, spec, want, want)
		}
		for _, c := range cs.comps {
			if c.name == name {
				return fmt.Errorf("%s:%d: %s is imported twice", cs.file, ln, name)
			}
		}
		cs.comps = append(cs.comps, importedComponent{name: name, spec: spec, tag: tag, line: ln})
		cut = append(cut, [2]int{m[0], m[1]})
	}
	for i := len(cut) - 1; i >= 0; i-- {
		c := cut[i]
		body = body[:c[0]] + strings.Repeat("\n", strings.Count(body[c[0]:c[1]], "\n")) + body[c[1]:]
	}
	cs.setup = body
	if strings.Trim(stripJSComments(cs.setup), " \t\r\n;") == "" {
		cs.hasSetup, cs.setup = false, ""
	} else if page {
		return fmt.Errorf("%s:%d: a page's or layout's <script setup> holds only imports; move the code into a component's <script setup>", cs.file, cs.setupLine)
	}
	return nil
}

// useImports checks a template's tags against its imports and spells the
// imported tags as the compiler reads them: <CartItem> is <x-cart-item>,
// <StarRating> is <island:star-rating>. self is the component's own tag,
// usable without an import; "" for a page. It returns each internal tag's
// name in this file, for error messages.
func (cs *componentScript) useImports(text, self string, r *importResolver, page bool) (string, map[string]string, error) {
	if err := checkXTags(cs.file, text, r); err != nil {
		return "", nil, err
	}
	if cs.hasSetup && cs.setupSrc == "" {
		if err := cs.takeImports(r, page); err != nil {
			return "", nil, err
		}
	}
	type use struct{ name, tag string }
	var uses []use
	for _, c := range cs.comps {
		if !usesTag(text, c.name) {
			return "", nil, fmt.Errorf("%s:%d: import %s from %q is unused; write <%s>, or remove the import", cs.file, c.line, c.name, c.spec, c.name)
		}
		uses = append(uses, use{c.name, "x-" + c.tag})
	}
	for _, is := range cs.islands {
		if !usesTag(text, is.name) {
			return "", nil, fmt.Errorf("%s:%d: import %s from %q is unused; write <%s>, or remove the import", cs.file, is.line, is.name, is.spec, is.name)
		}
		uses = append(uses, use{is.name, "island:" + islandTag(is.path)})
	}
	if self != "" {
		own := r.comps[self].typ.Name()
		taken := false
		for _, u := range uses {
			taken = taken || u.name == own
		}
		if !taken && usesTag(text, own) {
			uses = append(uses, use{own, "x-" + self}) // recursion
		}
	}
	names := map[string]string{}
	for _, u := range uses {
		re := regexp.MustCompile(`(</?)` + regexp.QuoteMeta(u.name) + `([\s/>])`)
		text = re.ReplaceAllString(text, "${1}"+u.tag+"${2}")
		names[u.tag] = u.name
	}
	return text, names, nil
}

func usesTag(text, name string) bool {
	return regexp.MustCompile(`<` + regexp.QuoteMeta(name) + `[\s/>]`).MatchString(text)
}

// checkXTags reports an <x-card> tag: components are imported.
func checkXTags(file, src string, r *importResolver) error {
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
		case !strings.HasPrefix(src[i:], "<x-") && !strings.HasPrefix(src[i:], "</x-"):
			continue
		}
		at := i + 3
		if src[i+1] == '/' {
			at++
		}
		j := at
		for j < len(src) && (isLetter(src[j]) || src[j] >= '0' && src[j] <= '9' || src[j] == '-' || src[j] == '_') {
			j++
		}
		if j < len(src) && src[j] == ':' {
			continue // <x-slot:footer>
		}
		tag := strings.ReplaceAll(src[at:j], "_", "-")
		if ct, ok := r.comps[tag]; ok {
			name := ct.typ.Name()
			hint := ""
			if p, ok := r.paths[tag]; ok {
				hint = fmt.Sprintf(" and add import %s from %q to <script setup>", name, relPath(path.Dir(file), strings.TrimSuffix(p, ".html")))
			}
			return fmt.Errorf("%s:%d: <x-%s>: components are imported; write <%s>%s", file, line(src, i), src[at:j], name, hint)
		}
		return fmt.Errorf("%s:%d: <x-%s>: components are imported; write <Name> and add import Name from \"./name\" to <script setup>", file, line(src, i), src[at:j])
	}
	return nil
}

var internalTag = regexp.MustCompile(`(</?)x-([a-z0-9][a-z0-9-]*)`)

// spellTags writes the internal <x-cart-item> of a message as the file
// spells it, <CartItem>.
func spellTags(msg string, names map[string]string) string {
	var b strings.Builder
	last := 0
	for _, m := range internalTag.FindAllStringSubmatchIndex(msg, -1) {
		if m[1] < len(msg) && msg[m[1]] == ':' {
			continue // x-slot:footer
		}
		tag := msg[m[4]:m[5]]
		name, ok := names["x-"+tag]
		if !ok {
			name = pascal(tag)
		}
		b.WriteString(msg[last:m[0]])
		b.WriteString(msg[m[2]:m[3]] + name)
		last = m[1]
	}
	b.WriteString(msg[last:])
	return b.String()
}
