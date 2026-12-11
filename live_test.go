package live

import (
	"context"
	"errors"
	"fmt"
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
	b := newBrowser()
	b.apply(t, s.Render().Trees)

	// The page's tree changes in its one dynamic.
	p := s.Event(ctx, "Add", map[string]any{"n": "2"})
	if got := jsonOf(p.Trees); got != `[{"id":"c0","tree":{"u":{"0":"2"}}}]` || p.Error != "" || len(p.JS) != 1 {
		t.Fatalf("Add: %s %+v", got, p)
	}
	b.apply(t, p.Trees)
	if b.html("c0") != "<p>2</p>" {
		t.Fatalf("browser: %s", b.html("c0"))
	}
	if p := s.Event(ctx, "Noop", nil); len(p.Trees) != 0 {
		t.Fatalf("unchanged page sent a change: %+v", p)
	}
	p = s.Event(ctx, "Set", map[string]any{"value": "7"})
	b.apply(t, p.Trees)
	if b.html("c0") != "<p>7</p>" {
		t.Fatalf("Set: %s", b.html("c0"))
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
	reply = serverMsg{}
	if err := wsjson.Read(ctx, c, &reply); err != nil || reply.T != "render" {
		t.Fatalf("join: %+v %v", reply, err)
	}
	b := newBrowser()
	b.apply(t, reply.Trees)
	_ = wsjson.Write(ctx, c, clientMsg{T: "event", Ref: 1, Name: "Add", Args: map[string]any{"n": "3"}})
	reply = serverMsg{}
	if err := wsjson.Read(ctx, c, &reply); err != nil || reply.Ref != 1 {
		t.Fatalf("event: %+v %v", reply, err)
	}
	if b.apply(t, reply.Trees); b.html("c0") != "<p>3</p>" {
		t.Fatalf("event: %s", b.html("c0"))
	}

	// A session joins once.
	c2, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/_live/ws", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c2.CloseNow()
	_ = wsjson.Write(ctx, c2, clientMsg{T: "join", S: string(m[1])})
	reply = serverMsg{}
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
		reply = serverMsg{}
		if err := wsjson.Read(ctx, c3, &reply); err != nil {
			t.Fatal(err)
		}
		if reply.T == "render" {
			break
		}
		c3.CloseNow()
		time.Sleep(10 * time.Millisecond) // the old socket is still closing
	}
	defer c3.CloseNow()
	if reply.T != "render" {
		t.Fatalf("rejoin: %+v", reply)
	}
	// The rejoin's render is the page as it now is.
	rb := newBrowser()
	if rb.apply(t, reply.Trees); rb.html("c0") != "<p>3</p>" {
		t.Fatalf("rejoin: %s", rb.html("c0"))
	}
	_ = wsjson.Write(ctx, c3, clientMsg{T: "resync", Ref: 2})
	reply = serverMsg{}
	if err := wsjson.Read(ctx, c3, &reply); err != nil || reply.T != "render" {
		t.Fatalf("resync after rejoin: %+v %v", reply, err)
	}
}

// slowCounter loads its count once the browser is there.
type slowCounter struct{ counter }

func (c *slowCounter) Connected(ctx context.Context) error {
	c.Count = 42
	return nil
}

func TestConnected(t *testing.T) {
	e := engine(t)
	mux := http.NewServeMux()
	mux.Handle("/", e.Page(func() any { return &slowCounter{} }))
	mux.Handle("/_live/", e.Runtime())
	srv := httptest.NewServer(mux)
	defer srv.Close()
	res, err := http.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if !strings.Contains(string(body), "<p>0</p>") {
		t.Fatalf("Connected runs after the first render: %s", body)
	}
	sid := regexp.MustCompile(`data-lv-session="([^"]+)"`).FindSubmatch(body)[1]
	ctx := context.Background()
	join := func() *websocket.Conn {
		c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/_live/ws", nil)
		if err != nil {
			t.Fatal(err)
		}
		_ = wsjson.Write(ctx, c, clientMsg{T: "join", S: string(sid)})
		var reply serverMsg
		if err := wsjson.Read(ctx, c, &reply); err != nil || reply.T != "render" {
			t.Fatalf("join: %+v %v", reply, err)
		}
		return c
	}
	c := join()
	var reply serverMsg
	if err := wsjson.Read(ctx, c, &reply); err != nil || reply.T != "ok" || !strings.Contains(fmt.Sprint(reply.Trees), "42") {
		t.Fatalf("Connected's patch: %+v %v", reply, err)
	}
	// A rejoin doesn't run it again: the next message answers the event.
	c.Close(websocket.StatusGoingAway, "")
	var c2 *websocket.Conn
	for i := 0; i < 50; i++ {
		c2, _, _ = websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/_live/ws", nil)
		_ = wsjson.Write(ctx, c2, clientMsg{T: "join", S: string(sid)})
		reply = serverMsg{}
		if err := wsjson.Read(ctx, c2, &reply); err == nil && reply.T == "render" {
			break
		}
		c2.CloseNow()
		time.Sleep(10 * time.Millisecond)
	}
	defer c2.CloseNow()
	_ = wsjson.Write(ctx, c2, clientMsg{T: "event", Ref: 1, Name: "Add", Args: map[string]any{"n": "1"}})
	reply = serverMsg{}
	if err := wsjson.Read(ctx, c2, &reply); err != nil || reply.Ref != 1 {
		t.Fatalf("after a rejoin: %+v %v", reply, err)
	}
}
