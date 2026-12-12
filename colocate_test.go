package live

import (
	"io/fs"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"
)

func TestMountFS(t *testing.T) {
	m := &mountFS{
		root: fstest.MapFS{"app.html": {Data: []byte("app")}},
		mounts: map[string]fs.FS{
			"app/handlers/pages":       fstest.MapFS{"home.html": {Data: []byte("home")}},
			"app/handlers/pages/admin": fstest.MapFS{"dashboard.html": {Data: []byte("dash")}},
		},
	}
	var got []string
	if err := fs.WalkDir(m, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			got = append(got, p)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	want := []string{"app/handlers/pages/admin/dashboard.html", "app/handlers/pages/home.html", "app.html"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("walk = %v, want %v", got, want)
	}
	if b, err := fs.ReadFile(m, "app/handlers/pages/admin/dashboard.html"); err != nil || string(b) != "dash" {
		t.Fatalf("read = %q, %v", b, err)
	}
	if _, err := fs.Stat(m, "app/handlers"); err != nil {
		t.Fatal(err)
	}
	if _, err := fs.Stat(m, "app/nope.html"); err == nil {
		t.Fatal("stat of a missing file succeeded")
	}
}

type ColoCard struct{ Component }

func TestColocatedStrict(t *testing.T) {
	ct, err := describe(reflect.TypeFor[ColoCard]())
	if err != nil {
		t.Fatal(err)
	}
	pkg := reflect.TypeFor[ColoCard]().PkgPath()
	pkgs := []*pkgFiles{{pkg: pkg}, {pkg: "app/other"}}
	for _, c := range []struct {
		file string
		ct   *componentType
		want string // "" for no error
	}{
		{pkg + "/colo_card.html", ct, ""},
		{pkg + "/stray.html", nil, "has no struct beside it: declare type Stray struct"},
		{"app/other/colo_card.html", ct, "ColoCard is declared in"},
		{"components/colo_card.html", ct, "move it beside the struct"},
		{"app.html", nil, ""},
	} {
		tag := strings.ReplaceAll(strings.TrimSuffix(c.file[strings.LastIndex(c.file, "/")+1:], ".html"), "_", "-")
		err := checkColocated(c.file, tag, c.ct, pkgs)
		if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s: err = %v, want %q", c.file, err, c.want)
		}
	}
	comps := map[string]*componentType{"colo-card": ct}
	if err := checkPlaced(comps, map[string]string{}, pkgs); err == nil || !strings.Contains(err.Error(), "add colo_card.html to") {
		t.Errorf("checkPlaced = %v", err)
	}
	if err := checkPlaced(comps, map[string]string{"colo-card": "x"}, pkgs); err != nil {
		t.Error(err)
	}
}

func TestCallerPackage(t *testing.T) {
	for in, want := range map[string]string{
		"app/handlers/pages/admin.init": "app/handlers/pages/admin",
		"github.com/a/b.c/d.init.func1": "github.com/a/b.c/d",
		"main.init":                     "main",
	} {
		if got := callerPackage(in); got != want {
			t.Errorf("callerPackage(%q) = %q, want %q", in, got, want)
		}
	}
}
