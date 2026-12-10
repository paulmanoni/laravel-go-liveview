package live

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

type ctxMountPage struct{ Items []string }

func (p *ctxMountPage) Template() string { return "items" }
func (p *ctxMountPage) Mount(ctx context.Context) error {
	p.Items = append(p.Items, "first")
	return nil
}

// A page's Mount may leave out the request; its error is the page's.
func TestPageMountWithoutRequest(t *testing.T) {
	e, err := engineWith(t, map[string]string{"items.html": `{{define "items"}}<ul>{{range .Items}}<li>{{.}}</li>{{end}}</ul>{{end}}`})
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	e.Page(func() any { return &ctxMountPage{} }).ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if !strings.Contains(rec.Body.String(), "<li>first</li>") {
		t.Fatalf("Mount did not run:\n%s", rec.Body)
	}
}

type badMountPage struct{}

func (p *badMountPage) Mount(r *http.Request, ctx context.Context) error { return nil }

type bareMountPage struct{}

func (p *bareMountPage) Mount() {}

type reqMountPage struct{}

func (p *reqMountPage) Mount(r *http.Request) error { return nil }

type okCard struct {
	Component
}

func (c *okCard) Init(ctx context.Context) error { return nil }
func (c *okCard) Mount()                         {}
func (c *okCard) Update() error                  { return nil }

type badTitlePage struct{}

func (p *badTitlePage) Title(ctx context.Context) string { return "" }

type badMountCard struct {
	Component
	Name string
}

func (c *badMountCard) Mount(ctx context.Context, n int) error { return nil }

type badUpdateCard struct {
	Component
}

func (c *badUpdateCard) Update(ctx context.Context) bool { return false }

type badInitCard struct {
	Component
}

func (c *badInitCard) Init() (string, error) { return "", nil }

// A lifecycle method with the wrong signature is an error, not a method
// that silently never runs.
func TestLifecycleSignatures(t *testing.T) {
	for _, tc := range []struct {
		v    any
		page bool
		want string
	}{
		{&badMountPage{}, true, "*live.badMountPage.Mount is Mount(*http.Request, context.Context) error, so it would never run; a page's Mount is Mount(context.Context, *http.Request) error, each argument and the error optional"},
		{&badTitlePage{}, true, "a page's Title is Title() string"},
		{&badMountCard{}, false, "Mount(context.Context, int) error, so it would never run; a component's Mount is Mount(context.Context) error, each argument"},
		{&badUpdateCard{}, false, "Update is Update(context.Context) bool, so it would never run"},
		{&badInitCard{}, false, "Init is Init() (string, error)"},
		{&ctxMountPage{}, true, ""},
		{&bareMountPage{}, true, ""},
		{&reqMountPage{}, true, ""},
		{&okCard{}, false, ""},
	} {
		err := checkHooks(reflect.TypeOf(tc.v), tc.page)
		switch {
		case tc.want == "" && err != nil:
			t.Errorf("%T: %v", tc.v, err)
		case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
			t.Errorf("%T: got %v, want %q", tc.v, err, tc.want)
		}
	}
	// Register and Page panic with it.
	func() {
		defer func() {
			if r := recover(); r == nil || !strings.Contains(r.(error).Error(), "never run") {
				t.Errorf("Register: %v", r)
			}
		}()
		Register[badUpdateCard]()
	}()
}

type failMountPage struct{}

func (p *failMountPage) Template() string { return "items" }
func (p *failMountPage) Mount() error     { return Errorf("no items today") }

func TestPageMountError(t *testing.T) {
	e, err := engineWith(t, map[string]string{"items.html": `{{define "items"}}<ul></ul>{{end}}`})
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	e.Page(func() any { return &failMountPage{} }).ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if !strings.Contains(rec.Body.String(), "no items today") {
		t.Fatalf("got %d %s", rec.Code, rec.Body)
	}
}
