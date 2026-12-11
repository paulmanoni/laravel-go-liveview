package devtool

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// usesLaravel reports whether the module uses livelaravel, whose
// templates have the framework's view helpers.
func (s *lsp) usesLaravel() bool {
	b, err := os.ReadFile(filepath.Join(s.root, "go.mod"))
	return err == nil && strings.Contains(string(b), "laravel-go-liveview/laravel")
}

var defineName = regexp.MustCompile(`\{\{-?\s*(?:define|block)\s+"([^"]+)"`)

// templateNames are the names a {{template}} can call: every
// {{define}} and {{block}}, and each page by its name and dotted path.
func (s *lsp) templateNames(file string) map[string]string {
	root := templatesRoot(s.root, file)
	names := map[string]string{}
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if n := d.Name(); n == "node_modules" || strings.HasPrefix(n, ".") && p != root {
				return filepath.SkipDir
			}
			return nil
		}
		if filepath.Ext(p) != ".html" {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		src, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		for _, m := range defineName.FindAllStringSubmatch(string(src), -1) {
			names[m[1]] = rel
		}
		if strings.Contains(rel, "components/") {
			return nil
		}
		base := strings.TrimSuffix(rel, ".html")
		names[filepath.Base(base)] = rel
		if strings.Contains(base, "/") {
			names[strings.ReplaceAll(base, "/", ".")] = rel
		}
		return nil
	})
	return names
}

// templateNameCompletion completes the name of {{template "…"}}.
func (s *lsp) templateNameCompletion(uri, text string, off int) ([]map[string]any, bool) {
	open := strings.LastIndex(text[:off], "{{")
	if open < 0 || strings.Contains(text[open:off], "}}") {
		return nil, false
	}
	before := strings.TrimLeft(text[open+2:off], "- \t")
	word, rest, ok := strings.Cut(before, " ")
	if !ok || word != "template" {
		return nil, false
	}
	rest = strings.TrimLeft(rest, " \t")
	if !strings.HasPrefix(rest, `"`) || strings.Count(rest, `"`) != 1 {
		return nil, false
	}
	partial := rest[1:]
	r := rng{offsetPos(text, off-len(partial)), offsetPos(text, off)}
	names := s.templateNames(uriPath(uri))
	keys := make([]string, 0, len(names))
	for n := range names {
		keys = append(keys, n)
	}
	sort.Strings(keys)
	items := []map[string]any{}
	for _, n := range keys {
		items = append(items, map[string]any{"label": n, "kind": 17, "detail": names[n],
			"textEdit": map[string]any{"range": r, "newText": n}})
	}
	return items, true
}
