package devtool

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// typeInfo is a struct type of the module and its methods, for the
// handlers a template's events name.
type typeInfo struct {
	Name      string
	File      string
	Line, Col int
	Methods   map[string]*methodInfo
	Template  string // what its Template() method returns, if a literal
	Fields    map[string]*fieldInfo
	Embeds    []string // embedded types, as written
}

type fieldInfo struct {
	Name, Type string
	File       string
	Line, Col  int
	Doc        string
}

type methodInfo struct {
	Name      string
	File      string
	Line, Col int
	Doc       string
	Params    []string // after the context
	Signature string
	Handler   bool // takes a context.Context first, returns nothing or an error
	HasCtx    bool // takes a context.Context first
	Deferred  bool // takes only a context.Context, returns a value and an error: read as a field
}

// reserved methods are lifecycle hooks, not events.
var reserved = map[string]bool{"Mount": true, "Update": true, "Init": true, "Template": true, "Title": true}

// typesIndex reads the module's struct types and their methods.
func typesIndex(root string) map[string]*typeInfo {
	out := map[string]*typeInfo{}
	get := func(name string) *typeInfo {
		t := out[name]
		if t == nil {
			t = &typeInfo{Name: name, Methods: map[string]*methodInfo{}, Fields: map[string]*fieldInfo{}}
			out[name] = t
		}
		return t
	}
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
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, p, nil, parser.ParseComments|parser.SkipObjectResolution)
		if f == nil {
			return nil
		}
		ctxAlias := ""
		for _, im := range f.Imports {
			if v, _ := strconv.Unquote(im.Path.Value); v == "context" {
				ctxAlias = "context"
				if im.Name != nil {
					ctxAlias = im.Name.Name
				}
			}
		}
		for _, decl := range f.Decls {
			switch d := decl.(type) {
			case *ast.GenDecl:
				if d.Tok != token.TYPE {
					continue
				}
				for _, spec := range d.Specs {
					ts := spec.(*ast.TypeSpec)
					st, ok := ts.Type.(*ast.StructType)
					if !ok {
						continue
					}
					t := get(ts.Name.Name)
					pos := fset.Position(ts.Name.Pos())
					t.File, t.Line, t.Col = p, pos.Line, pos.Column
					for _, fl := range st.Fields.List {
						typ := types.ExprString(fl.Type)
						if len(fl.Names) == 0 {
							t.Embeds = append(t.Embeds, typ)
							continue
						}
						doc := strings.TrimSpace(fl.Doc.Text())
						if doc == "" {
							doc = strings.TrimSpace(fl.Comment.Text())
						}
						for _, n := range fl.Names {
							if !n.IsExported() {
								continue
							}
							fp := fset.Position(n.Pos())
							t.Fields[n.Name] = &fieldInfo{Name: n.Name, Type: typ, File: p, Line: fp.Line, Col: fp.Column, Doc: doc}
						}
					}
				}
			case *ast.FuncDecl:
				if d.Recv == nil || len(d.Recv.List) != 1 || !d.Name.IsExported() {
					continue
				}
				recv := d.Recv.List[0].Type
				if st, ok := recv.(*ast.StarExpr); ok {
					recv = st.X
				}
				id, ok := recv.(*ast.Ident)
				if !ok {
					continue
				}
				t := get(id.Name)
				pos := fset.Position(d.Name.Pos())
				m := &methodInfo{Name: d.Name.Name, File: p, Line: pos.Line, Col: pos.Column, Doc: strings.TrimSpace(d.Doc.Text())}
				var params []string
				for _, fl := range d.Type.Params.List {
					n := len(fl.Names)
					if n == 0 {
						n = 1
					}
					for i := 0; i < n; i++ {
						s := types.ExprString(fl.Type)
						if i < len(fl.Names) {
							s = fl.Names[i].Name + " " + s
						}
						params = append(params, s)
					}
				}
				results := ""
				if d.Type.Results != nil {
					var rs []string
					for _, r := range d.Type.Results.List {
						rs = append(rs, types.ExprString(r.Type))
					}
					results = strings.Join(rs, ", ")
				}
				m.Signature = "func (" + types.ExprString(d.Recv.List[0].Type) + ") " + d.Name.Name + "(" + strings.Join(params, ", ") + ")"
				if results != "" {
					m.Signature += " " + results
				}
				first := ""
				if len(d.Type.Params.List) > 0 {
					first = types.ExprString(d.Type.Params.List[0].Type)
				}
				m.HasCtx = ctxAlias != "" && first == ctxAlias+".Context"
				m.Handler = m.HasCtx && (results == "" || results == "error")
				m.Params = params
				m.Deferred = m.HasCtx && len(params) == 1 && d.Type.Results != nil && len(d.Type.Results.List) == 2 && strings.HasSuffix(results, ", error")
				if m.HasCtx {
					m.Params = params[1:]
				}
				t.Methods[m.Name] = m
				if m.Name == "Template" {
					t.Template = returnedLiteral(d)
				}
			}
		}
		return nil
	})
	for k, t := range out {
		if t.File == "" {
			delete(out, k) // methods on a non-struct type
		}
	}
	return out
}

// returnedLiteral is the string a one-line `return "name"` method returns.
func returnedLiteral(d *ast.FuncDecl) string {
	if d.Body == nil || len(d.Body.List) != 1 {
		return ""
	}
	r, ok := d.Body.List[0].(*ast.ReturnStmt)
	if !ok || len(r.Results) != 1 {
		return ""
	}
	if bl, ok := r.Results[0].(*ast.BasicLit); ok && bl.Kind == token.STRING {
		s, _ := strconv.Unquote(bl.Value)
		return s
	}
	return ""
}

// owner is the struct whose methods a template's events call: the
// component the template is named after (data.html is Data), else the
// page that renders it (its Template() name, else its lower-cased name).
func owner(file string, comps map[string]*compInfo, ts map[string]*typeInfo) *typeInfo {
	base := strings.TrimSuffix(filepath.Base(file), ".html")
	if c := comps[strings.ReplaceAll(base, "_", "-")]; c != nil {
		if t := ts[c.Name]; t != nil {
			return t
		}
	}
	names := make([]string, 0, len(ts))
	for n := range ts {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		if ts[n].Template == base {
			return ts[n]
		}
	}
	for _, n := range names {
		if strings.ToLower(n) == base {
			return ts[n]
		}
	}
	return nil
}

// handlers are the methods an event can name, sorted; with all, also
// the exported methods that are not handlers yet.
func (t *typeInfo) handlers(all ...bool) []*methodInfo {
	var out []*methodInfo
	for _, m := range t.Methods {
		if (m.Handler || len(all) > 0 && all[0]) && !reserved[m.Name] {
			out = append(out, m)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
