// Package live serves LiveView-style pages from any Go web program.
//
// A page is a Go struct rendered by an html/template: its exported
// fields are state and its exported methods are events. The first
// request renders plain HTML; the browser then joins over a websocket,
// and every event re-renders the page on the server and sends the
// browser only what changed.
//
//	type Counter struct{ Count int }
//
//	func (c *Counter) Add(ctx context.Context, n int) error { c.Count += n; return nil }
//
//	lv, _ := live.New(live.Config{Templates: os.DirFS("views")})
//	mux.Handle("/counter", lv.Page(func() any { return &Counter{} }))
//	mux.Handle("/_live/", lv.Runtime())
package live

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"time"
)

// Mounter is implemented by a page that loads its state from the
// request before the first render.
type Mounter interface {
	Mount(ctx context.Context, r *http.Request) error
}

// Templater names the template a page renders. Without it, a page of
// type *Counter renders the template named "counter".
type Templater interface {
	Template() string
}

// Config configures an Engine.
type Config struct {
	// Templates holds the pages' templates; every *.html file is parsed.
	Templates fs.FS

	// Funcs are added to the templates' function map.
	Funcs template.FuncMap

	// Layout is the template that wraps a page on its first render. It
	// receives a LayoutData. Empty uses a minimal built-in document.
	Layout string

	// Prefix is where Runtime is mounted; "/_live" when empty.
	Prefix string

	// SessionTTL is how long a rendered page waits for its browser to
	// join before its state is dropped; 1 minute when zero.
	SessionTTL time.Duration

	// ErrorText decides the text a visitor sees for a failed event.
	// Nil shows PublicError messages and a generic text for the rest.
	ErrorText func(error) string

	// Dev re-parses templates on every render.
	Dev bool
}

// LayoutData is what the layout template receives.
type LayoutData struct {
	Title   string
	Content template.HTML
	Script  template.HTML
}

// PublicError is an error whose message is safe to show a visitor.
type PublicError struct{ Msg string }

func (e *PublicError) Error() string { return e.Msg }

// Errorf returns a PublicError.
func Errorf(format string, a ...any) error { return &PublicError{Msg: fmt.Sprintf(format, a...)} }

// Engine renders live pages and runs their sessions.
type Engine struct {
	cfg Config

	mu   sync.RWMutex
	tmpl *template.Template

	pending sync.Map // session id -> *pendingSession
}

type pendingSession struct {
	s       *Session
	expires time.Time
}

// New parses the templates and returns an Engine.
func New(cfg Config) (*Engine, error) {
	if cfg.Templates == nil {
		return nil, errors.New("live: Config.Templates is nil")
	}
	if cfg.Prefix == "" {
		cfg.Prefix = "/_live"
	}
	cfg.Prefix = strings.TrimSuffix(cfg.Prefix, "/")
	if cfg.SessionTTL == 0 {
		cfg.SessionTTL = time.Minute
	}
	e := &Engine{cfg: cfg}
	t, err := e.parse()
	if err != nil {
		return nil, err
	}
	e.tmpl = t
	go e.sweep()
	return e, nil
}

func (e *Engine) parse() (*template.Template, error) {
	t := template.New("").Funcs(builtinFuncs).Funcs(e.cfg.Funcs)
	t, err := t.ParseFS(e.cfg.Templates, "*.html")
	if err != nil {
		return nil, fmt.Errorf("live: parse templates: %w", err)
	}
	return t, nil
}

var builtinFuncs = template.FuncMap{
	"json": func(v any) (template.JS, error) { return jsonJS(v) },
}

func (e *Engine) templates() (*template.Template, error) {
	if e.cfg.Dev {
		return e.parse()
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.tmpl, nil
}

// templateName is the template a page renders.
func templateName(page any) string {
	if t, ok := page.(Templater); ok {
		return t.Template()
	}
	rt := reflect.TypeOf(page)
	for rt.Kind() == reflect.Pointer {
		rt = rt.Elem()
	}
	return strings.ToLower(rt.Name())
}

func (e *Engine) render(page any) (string, error) {
	t, err := e.templates()
	if err != nil {
		return "", err
	}
	var buf bytes.Buffer
	if err := t.ExecuteTemplate(&buf, templateName(page), page); err != nil {
		return "", err
	}
	return buf.String(), nil
}

// Page returns the handler of a live page. newPage makes a fresh
// instance for each visitor.
func (e *Engine) Page(newPage func() any) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		page := newPage()
		if m, ok := page.(Mounter); ok {
			if err := m.Mount(r.Context(), r); err != nil {
				http.Error(w, e.errorText(err), statusOf(err))
				return
			}
		}
		s, err := newSession(e, page)
		if err != nil {
			http.Error(w, "live: "+err.Error(), http.StatusInternalServerError)
			return
		}
		html, err := s.renderRoot()
		if err != nil {
			http.Error(w, e.errorText(err), http.StatusInternalServerError)
			return
		}
		e.pending.Store(s.id, &pendingSession{s: s, expires: time.Now().Add(e.cfg.SessionTTL)})
		if err := e.writeDocument(w, page, html); err != nil {
			http.Error(w, e.errorText(err), http.StatusInternalServerError)
		}
	})
}

func (e *Engine) writeDocument(w http.ResponseWriter, page any, content string) error {
	data := LayoutData{
		Title:   titleOf(page),
		Content: template.HTML(content),
		Script:  template.HTML(`<script defer src="` + template.HTMLEscapeString(e.cfg.Prefix) + `/live.js"></script>`),
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if e.cfg.Layout == "" {
		return defaultLayout.Execute(w, data)
	}
	t, err := e.templates()
	if err != nil {
		return err
	}
	return t.ExecuteTemplate(w, e.cfg.Layout, data)
}

var defaultLayout = template.Must(template.New("layout").Parse(`<!doctype html>
<html><head><meta charset="utf-8"><title>{{.Title}}</title>{{.Script}}</head>
<body>{{.Content}}</body></html>`))

func titleOf(page any) string {
	if t, ok := page.(interface{ Title() string }); ok {
		return t.Title()
	}
	return ""
}

func (e *Engine) take(id string) *Session {
	v, ok := e.pending.LoadAndDelete(id)
	if !ok {
		return nil
	}
	p := v.(*pendingSession)
	if time.Now().After(p.expires) {
		return nil
	}
	return p.s
}

func (e *Engine) sweep() {
	for range time.Tick(e.cfg.SessionTTL) {
		now := time.Now()
		e.pending.Range(func(k, v any) bool {
			if now.After(v.(*pendingSession).expires) {
				e.pending.Delete(k)
			}
			return true
		})
	}
}

func (e *Engine) errorText(err error) string {
	if e.cfg.ErrorText != nil {
		return e.cfg.ErrorText(err)
	}
	var pe *PublicError
	if errors.As(err, &pe) {
		return pe.Msg
	}
	if e.cfg.Dev {
		return err.Error()
	}
	return "Something went wrong."
}

func statusOf(err error) int {
	var pe *PublicError
	if errors.As(err, &pe) {
		return http.StatusBadRequest
	}
	return http.StatusInternalServerError
}

func newID() string {
	var b [18]byte
	_, _ = rand.Read(b[:])
	return base64.RawURLEncoding.EncodeToString(b[:])
}
