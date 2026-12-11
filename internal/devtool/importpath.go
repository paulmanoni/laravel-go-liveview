package devtool

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// reImportFrom is an import's path being typed: from "./comp
var reImportFrom = regexp.MustCompile(`(?:\bfrom|\bimport)\s*["']([^"'\n]*)$`)

// importPathCompletion completes the path of an import in <script setup>:
// folders, templates (without .html) and scripts, from the importing file
// with ./ and ../, or from the templates' root with @/.
func (s *lsp) importPathCompletion(uri, text string, from, off int) ([]map[string]any, bool) {
	m := reImportFrom.FindStringSubmatchIndex(text[from:off])
	if m == nil {
		return nil, false
	}
	typed := text[from+m[2] : off]
	file := uriPath(uri)
	items := []map[string]any{}
	if !strings.Contains(typed, "/") {
		for _, p := range []struct{ label, doc string }{
			{"./", "from this template's folder"},
			{"../", "from the parent folder"},
			{"@/", "from the templates' root: " + rel(s.root, templatesRoot(s.root, file))},
		} {
			if strings.HasPrefix(p.label, typed) {
				items = append(items, map[string]any{"label": p.label, "kind": 19, "detail": p.doc,
					"textEdit": map[string]any{"range": rng{offsetPos(text, off-len(typed)), offsetPos(text, off)}, "newText": p.label},
					"command":  map[string]any{"title": "Suggest", "command": "editor.action.triggerSuggest"}})
			}
		}
		return items, true
	}
	cut := strings.LastIndex(typed, "/") + 1
	var dir string
	switch {
	case strings.HasPrefix(typed, "@/"):
		dir = filepath.Join(templatesRoot(s.root, file), filepath.FromSlash(typed[2:cut]))
	case strings.HasPrefix(typed, "./"), strings.HasPrefix(typed, "../"):
		dir = filepath.Join(filepath.Dir(file), filepath.FromSlash(typed[:cut]))
	default:
		return items, true // a package
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return items, true
	}
	r := rng{offsetPos(text, off-len(typed)+cut), offsetPos(text, off)}
	self := filepath.Base(file)
	for _, e := range ents {
		n := e.Name()
		if strings.HasPrefix(n, ".") || n == "node_modules" || n == "vendor" {
			continue
		}
		if e.IsDir() {
			items = append(items, map[string]any{"label": n + "/", "kind": 19, "sortText": "1" + n,
				"textEdit": map[string]any{"range": r, "newText": n + "/"},
				"command":  map[string]any{"title": "Suggest", "command": "editor.action.triggerSuggest"}})
			continue
		}
		switch ext := filepath.Ext(n); ext {
		case ".html":
			if n == self {
				continue
			}
			label := strings.TrimSuffix(n, ext)
			it := map[string]any{"label": label, "kind": 17, "detail": "component", "sortText": "0" + label,
				"textEdit": map[string]any{"range": r, "newText": label}}
			if c := s.components()[strings.ReplaceAll(label, "_", "-")]; c != nil {
				it["detail"] = c.Name
			}
			items = append(items, it)
		case ".vue", ".jsx", ".tsx", ".js", ".mjs", ".ts", ".mts", ".css":
			items = append(items, map[string]any{"label": n, "kind": 17, "sortText": "2" + n,
				"textEdit": map[string]any{"range": r, "newText": n}})
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i]["sortText"].(string) < items[j]["sortText"].(string) })
	return items, true
}

// templatesRoot is where @/ points for the template at file: the app's
// resources/views, else the nearest folder above file holding components/,
// else the module root.
func templatesRoot(root, file string) string {
	if v := filepath.Join(root, "resources", "views"); isDir(v) {
		return v
	}
	for d := filepath.Dir(file); strings.HasPrefix(d, root); d = filepath.Dir(d) {
		if isDir(filepath.Join(d, "components")) {
			return d
		}
		if d == root || d == filepath.Dir(d) {
			break
		}
	}
	return root
}

func isDir(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

// importTarget is the file an import under off names: the template (or
// script) its path resolves to, from the import's name or path.
func (s *lsp) importTarget(uri, text string, off int) string {
	for _, im := range importsOf(text) {
		if off < im.at || off > im.to {
			continue
		}
		file := uriPath(uri)
		var p string
		switch {
		case strings.HasPrefix(im.spec, "@/"):
			p = filepath.Join(templatesRoot(s.root, file), filepath.FromSlash(im.spec[2:]))
		case strings.HasPrefix(im.spec, "./"), strings.HasPrefix(im.spec, "../"):
			p = filepath.Join(filepath.Dir(file), filepath.FromSlash(im.spec))
		default:
			return ""
		}
		if filepath.Ext(p) != "" {
			if _, err := os.Stat(p); err == nil {
				return p
			}
		}
		for _, ext := range []string{".html", ".vue", ".tsx", ".jsx", ".ts", ".js"} {
			if _, err := os.Stat(p + ext); err == nil {
				return p + ext
			}
		}
		return ""
	}
	return ""
}
