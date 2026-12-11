package devtool

import (
	"fmt"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

// A template imports the components it uses in its <script setup>:
// import CartItem from "./cart_item".

type tplImport struct {
	name, spec string
	at, to     int // the import statement
}

var reImport = regexp.MustCompile(`(?m)(?:^|;)[ \t]*(import\s+([A-Z][\w$]*)\s+from\s*["']([^"']+)["'])`)

// importsOf is the default imports of the file's <script setup>.
func importsOf(text string) []tplImport {
	from, to, ok := setupRange(text)
	if !ok {
		return nil
	}
	var out []tplImport
	for _, m := range reImport.FindAllStringSubmatchIndex(text[from:to], -1) {
		out = append(out, tplImport{name: text[from+m[4] : from+m[5]], spec: text[from+m[6] : from+m[7]], at: from + m[2], to: from + m[3]})
	}
	return out
}

func isIslandSpec(spec string) bool {
	switch path.Ext(spec) {
	case ".vue", ".jsx", ".tsx":
		return true
	}
	return false
}

// isComponentName is a tag spelled like a component: <CartItem>, not
// <DIV>.
func isComponentName(name string) bool {
	return name != "" && name[0] >= 'A' && name[0] <= 'Z' && strings.ToUpper(name) != name
}

// importSpec is how the template at file imports the component template
// at tpl: "./components/card".
func importSpec(file, tpl string) string {
	r, err := filepath.Rel(filepath.Dir(file), strings.TrimSuffix(tpl, ".html"))
	if err != nil {
		return ""
	}
	r = filepath.ToSlash(r)
	if !strings.HasPrefix(r, "../") {
		r = "./" + r
	}
	return r
}

// importLine is the import of the component with tag, from the file at
// uri, or "" when its template is not found.
func (s *lsp) importLine(uri, tag string) string {
	tpl, ok := templateFiles(s.root)[tag]
	if !ok {
		return ""
	}
	return fmt.Sprintf("import %s from %q", pascal(tag), importSpec(uriPath(uri), tpl))
}

// importEdit adds line to the file's <script setup>, or adds one.
func importEdit(text, line string) map[string]any {
	if from, _, ok := setupRange(text); ok {
		p := offsetPos(text, from)
		return map[string]any{"range": rng{p, p}, "newText": "\n  " + line}
	}
	p := offsetPos(text, 0)
	return map[string]any{"range": rng{p, p}, "newText": "<script setup>\n  " + line + "\n</script>\n\n"}
}

// diagnoseImports reports <x-…> tags, component tags no import names,
// and imports no tag uses.
func (s *lsp) diagnoseImports(uri, text string) []diag {
	var out []diag
	imps := importsOf(text)
	byName := map[string]tplImport{}
	for _, im := range imps {
		byName[im.name] = im
	}
	own := s.fileComponent(uri)
	used := map[string]bool{}
	for _, t := range scanTags(text) {
		if strings.HasPrefix(t.name, "x-") {
			tag := t.component()
			if tag == "" {
				continue
			}
			msg := fmt.Sprintf("<%s>: components are imported; write <%s>", t.name, pascal(tag))
			if l := s.importLine(uri, tag); l != "" {
				msg += " and add " + l + " to <script setup>"
			}
			out = append(out, diag{t.nameAt, t.nameTo, msg})
			continue
		}
		used[t.name] = true
		if _, ok := byName[t.name]; ok || own != nil && own.Name == t.name || !isComponentName(t.name) {
			continue
		}
		msg := fmt.Sprintf("<%s> is not imported", t.name)
		if l := s.importLine(uri, kebab(t.name)); l != "" {
			msg += "; add " + l + " to <script setup>"
		}
		out = append(out, diag{t.nameAt, t.nameTo, msg})
	}
	for _, im := range imps {
		if !used[im.name] && (isIslandSpec(im.spec) || strings.HasPrefix(im.spec, ".") && (path.Ext(im.spec) == "" || path.Ext(im.spec) == ".html")) {
			out = append(out, diag{im.at, im.to, fmt.Sprintf("import %s from %q is unused; write <%s>, or remove the import", im.name, im.spec, im.name)})
		}
	}
	return out
}
