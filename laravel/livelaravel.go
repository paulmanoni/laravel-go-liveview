// Package livelaravel installs live pages in a go.laravel.com app: added
// once in Options.Packages, it serves the live runtime under /_live,
// takes Debug from the app's config, runs every page and event through
// the web middleware (sessions, auth, services on the context) and binds
// each page's socket to the browser session that rendered it.
//
//	laravel.Run(laravel.Options{
//		Packages: []laravel.Package{livelaravel.New()}, // templates in resources/views
//		Routes: laravel.Routes{Web: func(route *routing.Router, cfg *config.Config) {
//			livelaravel.Live("/counter", &Counter{})
//		}},
//	})
package livelaravel

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"html/template"
	"net/http"
	"os"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"unicode"

	live "github.com/paulmanoni/laravel-go-liveview"
	"github.com/paulmanoni/laravel-go-liveview/internal/devtool"
	"go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/console"
	"go.laravel.com/routing"
	"go.laravel.com/session"
	"go.laravel.com/vite"
	"go.laravel.com/web"
)

// Config is the engine's configuration. Prefix defaults to "/_live";
// Dev follows the app's Debug setting unless set; Owner defaults to the
// framework session's id plus the signed-in user's id. ContextFuncs are
// the app's own template helpers, as laravel.Options.ViewFuncs: they are
// registered for the app's plain views too, so both kinds of view share
// one set. Read the request from ctx inside each helper, not before
// returning the map: it is also called without one.
type Config = live.Config

// Package is the live pages package of a go.laravel.com app.
type Package struct {
	cfg Config

	once   sync.Once
	engine *live.Engine
	err    error
	web    *routing.Router
	dev    bool // this process runs live:dev

	mw       *laravel.Middleware // the app's, for its global middleware
	appCfg   *config.Config
	disp     dispatcher
	services []func(ctx context.Context) any
	// viewFuncs are the app's Config.ContextFuncs, registered for its
	// plain views too.
	viewFuncs func(ctx context.Context) template.FuncMap
	plans     sync.Map // reflect.Type -> []injection
}

// New returns the package; Templates default to resources/views.
// Templates are parsed when the app registers it. The package New made
// last is the one Live and Page use.
func New(cfg ...Config) *Package {
	p := &Package{}
	if len(cfg) > 0 {
		p.cfg = cfg[0]
	}
	if p.cfg.Templates == nil {
		p.cfg.Templates = os.DirFS("resources/views")
	}
	pub := &publicDir{fsys: p.cfg.Public}
	p.cfg.Funcs = withVite(p.cfg.Funcs, pub)
	if p.cfg.IslandAssets == nil {
		a := &islandAssets{public: pub.dir}
		p.cfg.IslandAssets = a.files
	}
	p.cfg.PureFuncs = withFuncs(pureFuncs(), p.cfg.PureFuncs)
	appCtx := p.cfg.ContextFuncs
	p.viewFuncs = appCtx
	p.cfg.ContextFuncs = func(ctx context.Context) template.FuncMap {
		if appCtx == nil {
			return contextFuncs(ctx)
		}
		return withFuncs(contextFuncs(ctx), appCtx(ctx))
	}
	current.Store(p)
	return p
}

var current atomic.Pointer[Package]

// withFuncs is base with own over it.
func withFuncs(base, own template.FuncMap) template.FuncMap {
	for k, v := range own {
		base[k] = v
	}
	return base
}

// withVite adds the framework's {{vite "resources/js/app.js"}} to the
// live templates, for a layout that loads the app's scripts (and with
// them the islands the Vite plugin registers). Funcs of the app's own
// win.
func withVite(funcs template.FuncMap, pub *publicDir) template.FuncMap {
	if _, ok := funcs["vite"]; ok {
		return funcs
	}
	out := template.FuncMap{}
	for k, v := range funcs {
		out[k] = v
	}
	var mu sync.Mutex
	byDir := map[string]*vite.Vite{} // one per directory, which caches its manifest
	out["vite"] = func(entries ...string) (template.HTML, error) {
		dir := pub.dir()
		mu.Lock()
		assets := byDir[dir]
		if assets == nil {
			assets = vite.New(dir)
			byDir[dir] = assets
		}
		mu.Unlock()
		tags, err := assets.Tags(context.Background(), entries...)
		if errors.Is(err, vite.ErrNoManifest) {
			// As the framework's own views do: pages render without
			// assets, as in tests, until npm run build or npm run dev.
			return "<!-- Vite manifest not found -->", nil
		}
		return tags, err
	}
	return out
}

// Live routes a live page on the app's web routes, as route.Get would:
//
//	livelaravel.Live("/orders/{order}", &OrderShow{}).Name("orders.show")
//
// page is a pointer to the page's struct, copied for each visitor. The
// route is named after the struct (OrderShow is "order-show"). Live
// routes at the top of the web routes; inside a route.Prefix or
// route.Group, use route.Get(path, livelaravel.Page(&OrderShow{})).
func Live(path string, page any) *routing.Route {
	p := current.Load()
	if p == nil || p.web == nil {
		panic(fmt.Sprintf("livelaravel: Live(%q): add livelaravel.New() to Options.Packages, and call Live in Routes.Web", path))
	}
	return p.Routes(p.web).Get(path, page)
}

// devRun reports whether this process runs live:dev, which needs no
// engine: components register only once live:dev restarts the app with
// the overlay, so loading templates now could only fail.
func devRun() bool {
	for _, a := range os.Args[1:] {
		if !strings.HasPrefix(a, "-") {
			return a == devCommand{}.Name() || a == (&buildCommand{}).Name()
		}
	}
	return false
}

// idle answers pages in a live:dev process, which serves none.
func idle(*web.Request) *web.Response {
	return web.Text("live:dev serves no pages").WithStatus(http.StatusServiceUnavailable)
}

// Page is the handler of a live page, for route.Get and friends.
func Page(page any) web.Handler {
	p := current.Load()
	if p == nil {
		panic("livelaravel: Page: add livelaravel.New() to Options.Packages")
	}
	engine, err := p.Engine()
	if p.dev || err != nil && p.web != nil { // Register reported err
		return idle
	}
	if err != nil {
		panic(fmt.Sprintf("livelaravel: Page(%T): %v", page, err))
	}
	return p.pageHandler(engine.Page(live.Proto(page)))
}

type requestKey struct{}

// Request is the framework's request of a page's Mount or event context:
// its session, its user, its route parameters.
func Request(ctx context.Context) *web.Request {
	r, _ := ctx.Value(requestKey{}).(*web.Request)
	return r
}

// Register implements laravel.Package.
func (p *Package) Register(r *laravel.Registrar) error {
	if c := r.Config(); c != nil && c.App.Debug {
		p.cfg.Dev = true
	}
	if p.cfg.Owner == nil {
		p.cfg.Owner = owner
	}
	p.appCfg = r.Config()
	r.Middleware(func(m *laravel.Middleware) {
		p.mw = m
		// The app's plain views read their request as live ones do.
		m.Web.Append(web.MiddlewareFunc(viewRequest))
	})
	// One set of helpers for live templates and the app's other views:
	// request and string abilities, then the app's own.
	r.ViewFuncs(plainFuncs)
	r.ViewFuncs(p.viewFuncs)
	if p.cfg.Within == nil {
		p.cfg.Within = p.within
	}
	if p.cfg.Go == nil {
		p.cfg.Go = goBackground
	}
	if p.cfg.Inject == nil {
		p.cfg.Inject = p.inject
	}
	r.Commands(devCommand{}, &buildCommand{})
	// live:dev needs no engine: components register once it restarts
	// the app with the overlay, so loading templates now could only fail.
	p.dev = devRun()
	var err error
	if !p.dev {
		_, err = p.Engine()
	}
	prefix := cmpOr(p.cfg.Prefix, "/_live")
	r.Web(func(route *routing.Router, _ *config.Config) {
		p.web = route // the web routes, for Live
		if p.dev || err != nil {
			return
		}
		// No timeout: the socket is a long-lived stream, and the
		// timeout's cleanup would flush the hijacked connection.
		route.Any(strings.TrimSuffix(prefix, "/")+"/{path...}", p.handler(p.engine.Runtime())).
			Name("live.runtime").Timeout(0)
	})
	if err != nil && strings.Contains(err.Error(), "no component") {
		err = fmt.Errorf("%w (start the app with laravel live:dev, or build it with laravel live:build: both register components)", err)
	}
	return err
}

// Engine is the package's live engine, for mounting pages outside the
// framework's router or in tests.
func (p *Package) Engine() (*live.Engine, error) {
	p.once.Do(func() { p.engine, p.err = live.New(p.cfg) })
	return p.engine, p.err
}

// handler serves h as a framework handler: the framework's request goes
// on the context, and h writes straight to the connection, so the
// socket can upgrade.
func (p *Package) handler(h http.Handler) web.Handler {
	wrapped := web.WrapHandler(h)
	return func(r *web.Request) *web.Response {
		return wrapped(r.WithContext(context.WithValue(r.Context(), requestKey{}, r)))
	}
}

// pageHandler serves a live page. An Inertia visit to it (a <Link>, or
// a redirect after an Inertia form, such as a sign-in) gets a 409 with
// X-Inertia-Location, so the browser loads the page in full instead of
// Inertia showing its HTML in a dialog.
func (p *Package) pageHandler(h http.Handler) web.Handler {
	serve := p.handler(h)
	return func(r *web.Request) *web.Response {
		if runMessage(r) {
			return web.NoContent()
		}
		if r.Header.Get("X-Inertia") != "" {
			return web.NoContent().Then(func(_ *web.Request, res *web.Response) error {
				res.Status = http.StatusConflict
				res.Header.Set("X-Inertia-Location", r.URL.RequestURI())
				return nil
			})
		}
		return serve(r)
	}
}

// owner is the default Config.Owner: the browser session, and the user
// when one is signed in, so a sign-in or sign-out strands no page.
func owner(r *http.Request) string {
	wr := Request(r.Context())
	if wr == nil {
		return ""
	}
	s := wr.Session()
	if s == nil {
		return ""
	}
	uid := s.Get(session.UserIDKey)
	return fmt.Sprintf("%s|%v", s.ID(), uid)
}

// Routes registers live pages on a framework router.
type Routes struct {
	pkg    *Package
	router *routing.Router
}

// Routes returns the live page routes of router; Prefix, Name and
// Middleware set on router apply to the pages.
func (p *Package) Routes(router *routing.Router) *Routes {
	return &Routes{pkg: p, router: router}
}

// Get routes a live page. page is a pointer to the page's struct, copied
// for each visitor. The route is named after the struct (Counter is
// "counter", OrderEdit "order-edit"); Name on the returned route
// replaces it.
func (r *Routes) Get(path string, page any) *routing.Route {
	if r.pkg.dev {
		return r.router.Get(path, idle).Name(routeName(page))
	}
	engine, err := r.pkg.Engine()
	if err != nil && r.pkg.web != nil { // Register reported err
		return r.router.Get(path, idle).Name(routeName(page))
	}
	if err != nil {
		panic(fmt.Sprintf("livelaravel: GET %s: %v", path, err))
	}
	return r.router.Get(path, r.pkg.pageHandler(engine.Page(live.Proto(page)))).Name(routeName(page))
}

func routeName(page any) string {
	t := reflect.TypeOf(page)
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	var b strings.Builder
	rs := []rune(t.Name())
	for i, c := range rs {
		if unicode.IsUpper(c) && i > 0 && (unicode.IsLower(rs[i-1]) || i+1 < len(rs) && unicode.IsLower(rs[i+1])) {
			b.WriteByte('-')
		}
		b.WriteRune(unicode.ToLower(c))
	}
	return b.String()
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// devCommand is laravel live:dev: laravel dev with every component
// registered through the live build overlay, kept current on save.
type devCommand struct{}

func (devCommand) Name() string { return "live:dev" }

func (devCommand) Description() string {
	return "Run laravel dev with live components registered"
}

func (devCommand) Run(ctx context.Context, c *console.Console) error {
	return devtool.Run("dev", nil)
}

// buildCommand is laravel live:build: go build with every component
// registered through the live build overlay, so a production binary
// needs no live.Register lines either.
type buildCommand struct {
	out      string
	noAssets bool
}

func (*buildCommand) Name() string { return "live:build" }

func (*buildCommand) Description() string {
	return "Build the app with live components registered"
}

func (b *buildCommand) Flags(flags *flag.FlagSet) {
	flags.StringVar(&b.out, "o", "", "write the binary to `file` (go build -o)")
	flags.BoolVar(&b.noAssets, "no-assets", false, "don't run npm run build first")
}

func (b *buildCommand) Run(ctx context.Context, c *console.Console) error {
	devtool.SkipAssets = b.noAssets
	return devtool.Run("build", buildArgs(b.out, c.Args))
}

// buildArgs are go build's arguments: -o when given, then the packages
// (the module's root when none).
func buildArgs(out string, rest []string) []string {
	var args []string
	if out != "" {
		args = append(args, "-o", out)
	}
	if len(rest) == 0 {
		rest = []string{"."}
	}
	return append(args, rest...)
}
