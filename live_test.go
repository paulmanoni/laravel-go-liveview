package live

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

type counter struct{ Count int }

func (c *counter) Template() string { return "counter" }

func (c *counter) Add(ctx context.Context, n int) error {
	if n > 100 {
		return Errorf("too many")
	}
	c.Count += n
	Push(ctx, Command{Op: "focus", Target: "p"})
	return nil
}

func (c *counter) Noop(ctx context.Context) error { return nil }

func (c *counter) Fail(ctx context.Context) error { return errors.New("db: secret detail") }

func (c *counter) Set(ctx context.Context, f struct {
	Value int `live:"value"`
}) error {
	c.Count = f.Value
	return nil
}

func engine(t *testing.T) *Engine {
	t.Helper()
	e, err := New(Config{Templates: os.DirFS("testdata")})
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func TestEvent(t *testing.T) {
	e := engine(t)
	s, _ := newSession(e, &counter{})
	if _, err := s.renderRoot(context.Background()); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	p := s.Event(ctx, "Add", map[string]any{"n": "2"})
	if p.HTML != "<p>2</p>" || p.Error != "" || len(p.JS) != 1 {
		t.Fatalf("Add: %+v", p)
	}
	if p := s.Event(ctx, "Noop", nil); p.HTML != "" {
		t.Fatalf("unchanged page sent HTML: %+v", p)
	}
	if p := s.Event(ctx, "Set", map[string]any{"value": "7"}); p.HTML != "<p>7</p>" {
		t.Fatalf("Set: %+v", p)
	}
	if p := s.Event(ctx, "Add", map[string]any{"n": "500"}); p.Error != "too many" {
		t.Fatalf("public error: %+v", p)
	}
	if p := s.Event(ctx, "Fail", nil); p.Error != "Something went wrong." {
		t.Fatalf("private error leaked: %+v", p)
	}
	for _, name := range []string{"Missing", "Template", "add"} {
		if p := s.Event(ctx, name, nil); p.Error == "" {
			t.Fatalf("%s: want error", name)
		}
	}
	if p := s.Event(ctx, "Add", map[string]any{"n": "x"}); !strings.Contains(p.Error, "not a whole number") {
		t.Fatalf("bad arg: %+v", p)
	}
}

func TestOwner(t *testing.T) {
	e, _ := New(Config{Templates: os.DirFS("testdata"), Owner: func(r *http.Request) string { return r.Header.Get("X-Owner") }})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/", nil)
	req.Header.Set("X-Owner", "alice")
	e.Page(Proto(&counter{Count: 5})).ServeHTTP(rec, req)
	id := regexp.MustCompile(`data-lv-session="([^"]+)"`).FindStringSubmatch(rec.Body.String())[1]
	if !strings.Contains(rec.Body.String(), "<p>5</p>") {
		t.Fatalf("proto state lost: %s", rec.Body)
	}
	other := httptest.NewRequest("GET", "/_live/ws", nil)
	other.Header.Set("X-Owner", "mallory")
	if e.take(id, other) != nil {
		t.Fatal("another owner joined")
	}
	if e.take(id, req) == nil {
		t.Fatal("owner couldn't join after a refused attempt")
	}
}

func TestSocket(t *testing.T) {
	e := engine(t)
	mux := http.NewServeMux()
	mux.Handle("/", e.Page(func() any { return &counter{} }))
	mux.Handle("/_live/", e.Runtime())
	srv := httptest.NewServer(mux)
	defer srv.Close()

	res, err := http.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	m := regexp.MustCompile(`data-lv-session="([^"]+)"`).FindSubmatch(body)
	if m == nil || !strings.Contains(string(body), "/_live/live.js") {
		t.Fatalf("page: %s", body)
	}

	ctx := context.Background()
	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/_live/ws", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	var reply serverMsg
	_ = wsjson.Write(ctx, c, clientMsg{T: "join", S: string(m[1])})
	if err := wsjson.Read(ctx, c, &reply); err != nil || reply.T != "ok" {
		t.Fatalf("join: %+v %v", reply, err)
	}
	_ = wsjson.Write(ctx, c, clientMsg{T: "event", Ref: 1, Name: "Add", Args: map[string]any{"n": "3"}})
	if err := wsjson.Read(ctx, c, &reply); err != nil || reply.HTML != "<p>3</p>" || reply.Ref != 1 {
		t.Fatalf("event: %+v %v", reply, err)
	}

	// A session joins once.
	c2, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/_live/ws", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c2.CloseNow()
	_ = wsjson.Write(ctx, c2, clientMsg{T: "join", S: string(m[1])})
	if err := wsjson.Read(ctx, c2, &reply); err != nil || reply.T != "reload" {
		t.Fatalf("second join: %+v %v", reply, err)
	}

	// After the first socket drops, the session can be joined again,
	// with its state.
	c.Close(websocket.StatusGoingAway, "")
	var c3 *websocket.Conn
	for i := 0; i < 50; i++ {
		c3, _, err = websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/_live/ws", nil)
		if err != nil {
			t.Fatal(err)
		}
		_ = wsjson.Write(ctx, c3, clientMsg{T: "join", S: string(m[1])})
		if err := wsjson.Read(ctx, c3, &reply); err != nil {
			t.Fatal(err)
		}
		if reply.T == "ok" {
			break
		}
		c3.CloseNow()
		time.Sleep(10 * time.Millisecond) // the old socket is still closing
	}
	defer c3.CloseNow()
	if reply.T != "ok" {
		t.Fatalf("rejoin: %+v", reply)
	}
	_ = wsjson.Write(ctx, c3, clientMsg{T: "resync", Ref: 2})
	if err := wsjson.Read(ctx, c3, &reply); err != nil || reply.HTML != "<p>3</p>" {
		t.Fatalf("resync after rejoin: %+v %v", reply, err)
	}
}
