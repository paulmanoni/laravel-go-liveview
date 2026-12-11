package live

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

type whoKey struct{}

type depClock struct{ name string }

// whoPage reads what the host's request put on the context, and the
// dependency Inject gave it.
type whoPage struct {
	Count int
	Who   string
	URL   string
	clock *depClock
}

func (p *whoPage) Template() string { return "counter" }
func (p *whoPage) Add(ctx context.Context) error {
	p.Who, _ = ctx.Value(whoKey{}).(string)
	p.Count++
	return nil
}
func (p *whoPage) HandleParams(ctx context.Context, u *url.URL) error {
	p.URL = u.RequestURI()
	p.Who, _ = ctx.Value(whoKey{}).(string)
	return nil
}

// host is a fake Within: it runs callbacks with a user on the context,
// unless the user signed out.
type host struct {
	mu       sync.Mutex
	user     string
	urls     []string
	injected int
}

func (h *host) config(cfg Config) Config {
	cfg.Within = func(w http.ResponseWriter, base *http.Request, u string, run func(ctx context.Context)) string {
		h.mu.Lock()
		user := h.user
		h.urls = append(h.urls, u)
		h.mu.Unlock()
		if user == "" {
			return "/login"
		}
		run(context.WithValue(base.Context(), whoKey{}, user))
		return ""
	}
	cfg.Inject = func(ctx context.Context, v any) {
		if p, ok := v.(*whoPage); ok {
			h.mu.Lock()
			h.injected++
			h.mu.Unlock()
			p.clock = &depClock{name: "clock"}
		}
	}
	return cfg
}

func TestWithinOnEveryTransport(t *testing.T) {
	for _, tr := range []string{transportHTTP, transportWebsocket} {
		t.Run(tr, func(t *testing.T) {
			h := &host{user: "ada"}
			e, err := New(h.config(Config{Templates: engine(t).cfg.Templates, Transport: tr}))
			if err != nil {
				t.Fatal(err)
			}
			var page *whoPage
			srv, sid, _ := liveServer(t, e, func() any { page = &whoPage{}; return page })
			if page.clock == nil {
				t.Fatal("Inject didn't run before Mount")
			}
			send := func(m clientMsg) serverMsg {
				if tr == transportHTTP {
					msgs := postMsg(t, srv, sid, m)
					return msgs[len(msgs)-1]
				}
				panic("unused")
			}
			if tr == transportWebsocket {
				ctx := context.Background()
				c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/_live/ws", nil)
				if err != nil {
					t.Fatal(err)
				}
				defer c.CloseNow()
				_ = wsjson.Write(ctx, c, clientMsg{T: "join", S: sid})
				var m serverMsg
				_ = wsjson.Read(ctx, c, &m)
				send = func(msg clientMsg) serverMsg {
					_ = wsjson.Write(ctx, c, msg)
					var m serverMsg
					rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
					defer cancel()
					if err := wsjson.Read(rctx, c, &m); err != nil {
						t.Fatal(err)
					}
					return m
				}
			} else {
				send(clientMsg{T: "join", S: sid})
			}
			var s *Session
			if v, ok := e.sockets.Load(sid); ok {
				s = v.(*pendingSession).s
			} else {
				s = e.borrow(sid, httptest.NewRequest("GET", "/", nil))
			}
			look := func() whoPage {
				s.mu.Lock()
				defer s.mu.Unlock()
				return *page
			}
			s.mu.Lock()
			page.clock = nil
			s.mu.Unlock()
			if m := send(clientMsg{T: "event", Ref: 1, Name: "Add"}); m.Error != "" || look().Who != "ada" || look().clock == nil {
				t.Fatalf("event: %+v %+v", m, look())
			}
			if m := send(clientMsg{T: "patch", Ref: 2, URL: "/?page=2"}); m.Error != "" || look().URL != "/?page=2" || look().Who != "ada" {
				t.Fatalf("patch: %+v %+v", m, look())
			}
			h.mu.Lock()
			h.user = "" // signed out elsewhere
			h.mu.Unlock()
			m := send(clientMsg{T: "event", Ref: 3, Name: "Add"})
			if len(m.JS) != 1 || m.JS[0].Op != "navigate" || m.JS[0].Arg != "/login" || look().Count != 1 {
				t.Fatalf("signed out: %+v %+v", m, look())
			}
			h.mu.Lock()
			defer h.mu.Unlock()
			if h.urls[0] != "/" || h.urls[1] != "/?page=2" || h.urls[2] != "/?page=2" {
				t.Fatalf("addresses: %v", h.urls)
			}
		})
	}
}
