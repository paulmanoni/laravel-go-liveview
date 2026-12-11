package live

import (
	"context"
	"net/http"
)

// A callback after the first render runs inside a request to the page's
// address when the host gives Config.Within: the route's middleware run
// first, so the callback sees what a page load would (the signed-in
// user, the services, the session), fresh for each message.

type baseKey struct{}

type base struct {
	w http.ResponseWriter
	r *http.Request
}

// withBase marks ctx as a message's from the transport request r.
func withBase(ctx context.Context, w http.ResponseWriter, r *http.Request) context.Context {
	return context.WithValue(ctx, baseKey{}, base{w, r})
}

type injectKey struct{}

// injecting carries Config.Inject on ctx, for components built in a
// render.
func (e *Engine) injecting(ctx context.Context) context.Context {
	if e.cfg.Inject == nil {
		return ctx
	}
	return context.WithValue(ctx, injectKey{}, e.cfg.Inject)
}

func (e *Engine) inject(ctx context.Context, v any) {
	if e.cfg.Inject != nil {
		e.cfg.Inject(ctx, v)
	}
}

// within runs fn for a message about the page at u: inside the host's
// request when it gives one, else on ctx. A request that answered
// before the page sends the browser where it says.
func (s *Session) within(ctx context.Context, u string, fn func(ctx context.Context) Patch) Patch {
	b, ok := ctx.Value(baseKey{}).(base)
	if s.e.cfg.Within == nil || !ok || u == "" {
		return fn(s.e.injecting(ctx))
	}
	var p Patch
	ran := false
	visit := s.e.cfg.Within(b.w, b.r, u, func(rctx context.Context) {
		ran = true
		// The message's deadline and cancel stay the transport's.
		p = fn(s.e.injecting(mergeContext(rctx, ctx)))
	})
	if !ran {
		if visit == "" {
			visit = u
		}
		return Patch{JS: []Command{{Op: "navigate", Arg: visit}}}
	}
	return p
}

// address is the page's current address; s.mu is held or not needed.
func (s *Session) address() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.req == nil {
		return ""
	}
	return s.req.URL.RequestURI()
}

// injectAll fills the dependencies of the page and its live components;
// s.mu is held.
func (s *Session) injectAll(ctx context.Context) {
	if s.e.cfg.Inject == nil {
		return
	}
	s.e.cfg.Inject(ctx, s.page)
	for _, en := range s.comps {
		s.e.cfg.Inject(ctx, en.inst.Interface())
	}
}

// background runs work as Config.Go says.
func (e *Engine) background(ctx context.Context, work func(ctx context.Context)) {
	if e.cfg.Go != nil {
		e.cfg.Go(ctx, work)
		return
	}
	go work(ctx)
}

// mergeContext has the values of vals and the deadline and cancel of
// life.
type merged struct {
	context.Context // life
	vals            context.Context
}

func mergeContext(vals, life context.Context) context.Context {
	return merged{Context: life, vals: vals}
}

func (m merged) Value(key any) any {
	if v := m.vals.Value(key); v != nil {
		return v
	}
	return m.Context.Value(key)
}
