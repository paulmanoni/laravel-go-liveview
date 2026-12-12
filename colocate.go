package live

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"runtime"
	"runtime/debug"
	"sort"
	"strings"
	"sync"
	"time"
)

// Co-located templates. A component's template sits beside the Go file
// that declares it, in any folder of the app:
//
//	handlers/pages/admin/dashboard.go     type Dashboard struct{ live.LiveComponent … }
//	handlers/pages/admin/dashboard.html
//	handlers/components/empty_state.go    type EmptyState struct{ live.Component … }
//	handlers/components/empty_state.html
//
// The package hands its templates over with Files, which laravel live:dev
// and live:build write into its zz_live_register.go:
//
//	//go:embed *.html
//	var files embed.FS
//	var _ = live.Files(files)
//
// Once any package does, the app is co-located, and strictly: every
// component, layout and page is a struct embedding live.Component,
// live.LiveComponent or live.Layout with its <name>.html beside it, and
// every .html beside Go files is one of them.

// pkgFiles is one package's templates.
type pkgFiles struct {
	pkg  string // its import path: app/handlers/pages/admin
	dir  string // its folder, where it was built
	fsys fs.FS
}

var colocated = struct {
	sync.Mutex
	byPkg map[string]*pkgFiles
}{byPkg: map[string]*pkgFiles{}}

// Files registers the templates of the calling package: the .html files
// beside its Go files. Call it once per package, as the generated
// registration file does.
func Files(fsys fs.FS) struct{} {
	pc, file, _, ok := runtime.Caller(1)
	if !ok {
		panic("live: Files: can't tell the calling package")
	}
	pkg := callerPackage(runtime.FuncForPC(pc).Name())
	colocated.Lock()
	defer colocated.Unlock()
	colocated.byPkg[pkg] = &pkgFiles{pkg: pkg, dir: filepath.Dir(file), fsys: fsys}
	return struct{}{}
}

// callerPackage is the import path in a function's full name:
// app/handlers/pages/admin.init → app/handlers/pages/admin.
func callerPackage(fn string) string {
	slash := strings.LastIndex(fn, "/")
	if dot := strings.Index(fn[slash+1:], "."); dot >= 0 {
		return fn[:slash+1+dot]
	}
	return fn
}

func colocatedPackages() []*pkgFiles {
	colocated.Lock()
	defer colocated.Unlock()
	out := make([]*pkgFiles, 0, len(colocated.byPkg))
	for _, p := range colocated.byPkg {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].pkg < out[j].pkg })
	return out
}

// sourceDir is where a package's templates are named in messages: its
// folder in the module (handlers/pages/admin), else its import path.
func sourceDir(pkg string) string {
	if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Path != "" {
		if pkg == bi.Main.Path {
			return "."
		}
		if rest, ok := strings.CutPrefix(pkg, bi.Main.Path+"/"); ok {
			return rest
		}
	}
	return pkg
}

// templateFS is Config.Templates with each co-located package's files
// under its import path: app/handlers/pages/admin/dashboard.html. In
// Dev a package built from this machine reads its folder, so an edit
// shows without a rebuild.
func templateFS(root fs.FS, dev bool) (fs.FS, []*pkgFiles) {
	pkgs := colocatedPackages()
	if len(pkgs) == 0 {
		return root, nil
	}
	m := &mountFS{root: root, mounts: map[string]fs.FS{}}
	for _, p := range pkgs {
		f := p.fsys
		if dev {
			if st, err := os.Stat(p.dir); err == nil && st.IsDir() {
				f = htmlOnly{os.DirFS(p.dir)}
			}
		}
		m.mounts[p.pkg] = f
	}
	return m, pkgs
}

// htmlOnly is a folder's .html files, as //go:embed *.html sees it.
type htmlOnly struct{ fs.FS }

func (h htmlOnly) Open(name string) (fs.File, error) {
	if name != "." && (strings.Contains(name, "/") || path.Ext(name) != ".html") {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
	return h.FS.Open(name)
}

func (h htmlOnly) ReadDir(name string) ([]fs.DirEntry, error) {
	if name != "." {
		return nil, &fs.PathError{Op: "readdir", Path: name, Err: fs.ErrNotExist}
	}
	all, err := fs.ReadDir(h.FS, ".")
	var out []fs.DirEntry
	for _, e := range all {
		if !e.IsDir() && path.Ext(e.Name()) == ".html" {
			out = append(out, e)
		}
	}
	return out, err
}

// mountFS is root with other file systems mounted at paths.
type mountFS struct {
	root   fs.FS
	mounts map[string]fs.FS // import path → its files
}

// find is the file system holding name, and its name there.
func (m *mountFS) find(name string) (fs.FS, string) {
	best := ""
	for mp := range m.mounts { // the deepest mount holding name
		if (name == mp || strings.HasPrefix(name, mp+"/")) && len(mp) > len(best) {
			best = mp
		}
	}
	if best != "" {
		if name == best {
			return m.mounts[best], "."
		}
		return m.mounts[best], name[len(best)+1:]
	}
	if m.root == nil {
		return nil, name
	}
	return m.root, name
}

func (m *mountFS) Open(name string) (fs.File, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
	}
	if f, rest := m.find(name); f != nil {
		file, err := f.Open(rest)
		if err == nil || !m.isDir(name) {
			return file, err
		}
	}
	if m.isDir(name) {
		return &mountDir{m: m, name: name}, nil // only on the way to a mount
	}
	return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
}

// isDir reports whether name is a folder on the way to a mount.
func (m *mountFS) isDir(name string) bool {
	if name == "." {
		return true
	}
	for mp := range m.mounts {
		if strings.HasPrefix(mp+"/", name+"/") {
			return true
		}
	}
	return false
}

func (m *mountFS) ReadDir(name string) ([]fs.DirEntry, error) {
	seen := map[string]fs.DirEntry{}
	var firstErr error
	if f, rest := m.find(name); f != nil {
		es, err := fs.ReadDir(f, rest)
		firstErr = err
		for _, e := range es {
			seen[e.Name()] = e
		}
	}
	// Folders leading to mounts below name.
	prefix := name + "/"
	if name == "." {
		prefix = ""
	}
	for mp := range m.mounts {
		if rest, ok := strings.CutPrefix(mp, prefix); ok && rest != "" {
			first, _, _ := strings.Cut(rest, "/")
			if _, dup := seen[first]; !dup {
				seen[first] = fs.FileInfoToDirEntry(dirInfo(first))
			}
		}
	}
	if len(seen) == 0 && firstErr != nil {
		return nil, firstErr
	}
	out := make([]fs.DirEntry, 0, len(seen))
	for _, e := range seen {
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name() < out[j].Name() })
	return out, nil
}

type dirInfo string

func (d dirInfo) Name() string       { return string(d) }
func (d dirInfo) Size() int64        { return 0 }
func (d dirInfo) Mode() fs.FileMode  { return fs.ModeDir | 0o555 }
func (d dirInfo) ModTime() time.Time { return time.Time{} }
func (d dirInfo) IsDir() bool        { return true }
func (d dirInfo) Sys() any           { return nil }

// mountDir is a folder that exists only on the way to a mount.
type mountDir struct {
	m    *mountFS
	name string
}

func (d *mountDir) Stat() (fs.FileInfo, error) { return dirInfo(path.Base(d.name)), nil }
func (d *mountDir) Read([]byte) (int, error) {
	return 0, &fs.PathError{Op: "read", Path: d.name, Err: errors.New("is a directory")}
}
func (d *mountDir) Close() error { return nil }
func (d *mountDir) ReadDir(n int) ([]fs.DirEntry, error) {
	es, err := d.m.ReadDir(d.name)
	if n > 0 && len(es) == 0 {
		return nil, io.EOF
	}
	return es, err
}

// mountOf is the co-located package a template file belongs to, or "".
func mountOf(p string, pkgs []*pkgFiles) string {
	for _, pk := range pkgs {
		if path.Dir(p) == pk.pkg {
			return pk.pkg
		}
	}
	return ""
}

// checkColocated checks one template of a co-located app: beside Go
// files it is the template of a struct declared there; elsewhere it is
// no component's.
func checkColocated(p, tag string, ct *componentType, pkgs []*pkgFiles) error {
	base := strings.TrimSuffix(path.Base(p), ".html")
	pkg := mountOf(p, pkgs)
	shown := path.Join(sourceDir(path.Dir(p)), path.Base(p))
	switch {
	case pkg != "" && ct == nil:
		return fmt.Errorf("%s has no struct beside it: declare type %s struct{ live.Component } (or live.LiveComponent) in %s, and run laravel live:dev, or rename the file after the struct it belongs to",
			shown, pascal(base), sourceDir(pkg))
	case pkg != "" && ct.typ.PkgPath() != pkg:
		return fmt.Errorf("%s: %s is declared in %s, and its template goes beside it there; %s has no struct %s",
			shown, ct.typ.Name(), sourceDir(ct.typ.PkgPath()), sourceDir(pkg), pascal(base))
	case pkg == "" && ct != nil:
		return fmt.Errorf("%s (in Config.Templates) is the template of %s: move it beside the struct, to %s/%s",
			p, ct.typ.Name(), sourceDir(ct.typ.PkgPath()), path.Base(p))
	}
	return nil
}

// checkPlaced checks that every component of a co-located app found its
// template beside it.
func checkPlaced(comps map[string]*componentType, paths map[string]string, pkgs []*pkgFiles) error {
	if len(pkgs) == 0 {
		return nil
	}
	tags := make([]string, 0, len(comps))
	for tag := range comps {
		tags = append(tags, tag)
	}
	sort.Strings(tags)
	for _, tag := range tags {
		if _, ok := paths[tag]; !ok {
			ct := comps[tag]
			return fmt.Errorf("%s has no template beside it: add %s.html to %s",
				ct.typ.Name(), strings.ReplaceAll(tag, "-", "_"), sourceDir(ct.typ.PkgPath()))
		}
	}
	return nil
}

// colocatedPage checks a page of a co-located app: a component like any
// other, rendering the template beside it.
func colocatedPage(page any) error {
	rt := reflect.TypeOf(page)
	for rt.Kind() == reflect.Pointer {
		rt = rt.Elem()
	}
	registry.Lock()
	ct := registry.byTag[kebab(rt.Name())]
	registry.Unlock()
	if ct == nil || ct.typ != rt {
		return fmt.Errorf("live: the page %s is a component: embed live.Component (or live.LiveComponent) in it, put %s.html beside it in %s, and run laravel live:dev",
			rt.Name(), strings.ReplaceAll(kebab(rt.Name()), "-", "_"), sourceDir(rt.PkgPath()))
	}
	if tp, ok := page.(Templater); ok && tp.Template() != strings.ReplaceAll(ct.tag, "-", "_") {
		return fmt.Errorf("live: the page %s renders %s.html beside it; drop its Template method (%q)", rt.Name(), strings.ReplaceAll(ct.tag, "-", "_"), tp.Template())
	}
	return nil
}
