package devtool

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

// compInfo is what the editor knows of one component struct, read from
// source: no build, so it is current while you type.
type compInfo struct {
	Name, Tag string
	File      string
	Line, Col int // 1-based, of the type name
	Doc       string
	Live      bool
	Props     []propInfo
	Slots     []string // "" is the default slot (Children)
	base      string   // an embedded struct's name, if that makes it a component
}

type propInfo struct {
	Name, Field, Type string
	JSON              string // its json tag's name, if any
	Required          bool
	Default           string
	HasDefault        bool
	Doc               string
	Line, Col         int
}

// index reads every component struct in the module at root.
func index(root string) map[string]*compInfo {
	out := map[string]*compInfo{}
	filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			n := d.Name()
			if p != root && (strings.HasPrefix(n, ".") || strings.HasPrefix(n, "_") || n == "vendor" || n == "testdata" || n == "node_modules") {
				return filepath.SkipDir
			}
			if p != root {
				if _, err := os.Stat(filepath.Join(p, "go.mod")); err == nil {
					return filepath.SkipDir
				}
			}
			return nil
		}
		if !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return nil
		}
		for _, c := range fileComponents(p) {
			if _, dup := out[c.Tag]; !dup {
				out[c.Tag] = c
			}
		}
		return nil
	})
	// A struct embedding a component is one too (matched by name).
	known := map[string]bool{}
	for _, c := range out {
		if c.base == "" {
			known[c.Name] = true
		}
	}
	for changed := true; changed; {
		changed = false
		for _, c := range out {
			if c.base != "" && known[c.base] {
				c.base, known[c.Name], changed = "", true, true
			}
		}
	}
	for tag, c := range out {
		if c.base != "" {
			delete(out, tag)
		}
	}
	return out
}

func fileComponents(path string) []*compInfo {
	src, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(src), livePath) {
		return nil
	}
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, src, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil && f == nil {
		return nil
	}
	alias := ""
	for _, im := range f.Imports {
		if p, _ := strconv.Unquote(im.Path.Value); p == livePath {
			alias = "live"
			if im.Name != nil {
				alias = im.Name.Name
			}
		}
	}
	if alias == "" || alias == "_" {
		return nil
	}
	var out []*compInfo
	for _, d := range f.Decls {
		g, ok := d.(*ast.GenDecl)
		if !ok || g.Tok != token.TYPE {
			continue
		}
		for _, spec := range g.Specs {
			n := spec.(*ast.TypeSpec)
			st, ok := n.Type.(*ast.StructType)
			if !ok || n.TypeParams != nil {
				continue
			}
			c := &compInfo{Name: n.Name.Name, Tag: kebab(n.Name.Name), File: path}
			pos := fset.Position(n.Name.Pos())
			c.Line, c.Col = pos.Line, pos.Column
			c.Doc = strings.TrimSpace(n.Doc.Text())
			if c.Doc == "" && len(g.Specs) == 1 {
				c.Doc = strings.TrimSpace(g.Doc.Text())
			}
			embeds := false
			for _, fld := range st.Fields.List {
				if len(fld.Names) == 0 {
					switch e := fld.Type.(type) {
					case *ast.SelectorExpr:
						if x, ok := e.X.(*ast.Ident); ok && x.Name == alias && (e.Sel.Name == "Component" || e.Sel.Name == "LiveComponent" || e.Sel.Name == "Layout") {
							embeds, c.Live = true, e.Sel.Name == "LiveComponent"
						} else if c.base == "" {
							c.base = e.Sel.Name
						}
					case *ast.Ident:
						if c.base == "" {
							c.base = e.Name
						}
					}
					continue
				}
				var tag reflect.StructTag
				if fld.Tag != nil {
					s, _ := strconv.Unquote(fld.Tag.Value)
					tag = reflect.StructTag(s)
				}
				typ := types.ExprString(fld.Type)
				for _, name := range fld.Names {
					if !name.IsExported() {
						continue
					}
					lt := tag.Get("live")
					if lt == "-" {
						continue
					}
					prop, opts, _ := strings.Cut(lt, ",")
					if prop == "" || prop == "required" || prop == "default" || prop == "client" {
						if prop != "" {
							opts = prop + "," + opts
						}
						prop = kebab(name.Name)
					}
					if typ == alias+".Node" {
						if name.Name == "Children" || hasOption(opts, "default") {
							c.Slots = append(c.Slots, "")
						} else {
							c.Slots = append(c.Slots, prop)
						}
						continue
					}
					if typ == alias+".Attrs" {
						continue
					}
					p := propInfo{Name: prop, Field: name.Name, Type: typ, Required: hasOption(opts, "required")}
					if j, ok := tag.Lookup("json"); ok {
						p.JSON, _, _ = strings.Cut(j, ",")
					}
					p.Default, p.HasDefault = tag.Lookup("default")
					p.Doc = strings.TrimSpace(fld.Doc.Text())
					if p.Doc == "" {
						p.Doc = strings.TrimSpace(fld.Comment.Text())
					}
					pp := fset.Position(name.Pos())
					p.Line, p.Col = pp.Line, pp.Column
					c.Props = append(c.Props, p)
				}
			}
			if embeds {
				c.base = ""
			}
			if embeds || c.base != "" {
				out = append(out, c)
			}
		}
	}
	return out
}

func hasOption(opts, want string) bool {
	for _, o := range strings.Split(opts, ",") {
		if strings.TrimSpace(o) == want {
			return true
		}
	}
	return false
}

// kebab is the tag of a struct name, as live.Register derives it.
func kebab(s string) string {
	var b strings.Builder
	rs := []rune(s)
	for i, r := range rs {
		if unicode.IsUpper(r) {
			if i > 0 && (unicode.IsLower(rs[i-1]) || i+1 < len(rs) && unicode.IsLower(rs[i+1])) {
				b.WriteByte('-')
			}
			r = unicode.ToLower(r)
		}
		b.WriteRune(r)
	}
	return b.String()
}

func sortedTags(m map[string]*compInfo) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
