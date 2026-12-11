package live

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

// liveServer serves page at / with the runtime, and returns the first
// render's body.
func liveServer(t *testing.T, e *Engine, page func() any) (*httptest.Server, string, string) {
	t.Helper()
	mux := http.NewServeMux()
	mux.Handle("/", e.Page(page))
	mux.Handle("/_live/", e.Runtime())
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	res, err := http.Get(srv.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	m := regexp.MustCompile(`data-lv-session="([^"]+)"`).FindStringSubmatch(string(body))
	if m == nil {
		t.Fatalf("page: %s", body)
	}
	return srv, m[1], string(body)
}

func postMsg(t *testing.T, srv *httptest.Server, sid string, m clientMsg) []serverMsg {
	t.Helper()
	b, _ := json.Marshal(m)
	req, _ := http.NewRequest("POST", srv.URL+"/_live/s/"+sid, strings.NewReader(string(b)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", srv.URL)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		body, _ := io.ReadAll(res.Body)
		t.Fatalf("post %+v: %d %s", m, res.StatusCode, body)
	}
	var msgs []serverMsg
	if err := json.NewDecoder(res.Body).Decode(&msgs); err != nil {
		t.Fatal(err)
	}
	return msgs
}

func TestHTTPTransport(t *testing.T) {
	srv, sid, body := liveServer(t, engine(t), func() any { return &counter{} })
	if !strings.Contains(body, `data-lv-transport="http"`) {
		t.Fatalf("a page without live components or Connected uses HTTP: %s", body)
	}
	join := postMsg(t, srv, sid, clientMsg{T: "join", S: sid})
	if len(join) != 1 || join[0].T != "render" || join[0].V == 0 {
		t.Fatalf("join: %+v", join)
	}
	b := newBrowser()
	b.apply(t, join[0].Trees)
	ev := postMsg(t, srv, sid, clientMsg{T: "event", Ref: 1, Name: "Add", Args: map[string]any{"n": "3"}})
	if len(ev) != 1 || ev[0].Ref != 1 || ev[0].Base != join[0].V || ev[0].V != join[0].V+1 {
		t.Fatalf("event: %+v (join v%d)", ev, join[0].V)
	}
	if b.apply(t, ev[0].Trees); b.html("c0") != "<p>3</p>" {
		t.Fatalf("event: %s", b.html("c0"))
	}
	// A retry of the same ref gets the same reply; the handler ran once.
	again := postMsg(t, srv, sid, clientMsg{T: "event", Ref: 1, Name: "Add", Args: map[string]any{"n": "3"}})
	if a, _ := json.Marshal(again); string(a) != mustJSON(ev) {
		t.Fatalf("retry: %s, want %s", a, mustJSON(ev))
	}
	ev2 := postMsg(t, srv, sid, clientMsg{T: "event", Ref: 2, Name: "Add", Args: map[string]any{"n": "1"}})
	if b.apply(t, ev2[0].Trees); b.html("c0") != "<p>4</p>" || ev2[0].Base != ev[0].V {
		t.Fatalf("after a retry: %s %+v", b.html("c0"), ev2)
	}

	// Another site's page, or a form post, is refused.
	for _, h := range []map[string]string{
		{"Content-Type": "application/json", "Origin": "https://evil.example"},
		{"Content-Type": "application/x-www-form-urlencoded", "Origin": srv.URL},
	} {
		req, _ := http.NewRequest("POST", srv.URL+"/_live/s/"+sid, strings.NewReader(`{"t":"event","ref":9,"name":"Add","args":{"n":"1"}}`))
		for k, v := range h {
			req.Header.Set(k, v)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusForbidden {
			t.Fatalf("%v: %d", h, res.StatusCode)
		}
	}
	// An unknown session reloads.
	if r := postMsg(t, srv, "nope", clientMsg{T: "join", S: "nope"}); r[0].T != "reload" {
		t.Fatalf("unknown session: %+v", r)
	}
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestHTTPOwner(t *testing.T) {
	e, _ := New(Config{Templates: os.DirFS("testdata"), Owner: func(r *http.Request) string { return r.Header.Get("X-Owner") }})
	srv, sid, _ := liveServer(t, e, func() any { return &counter{} })
	// The page was rendered for owner "": another owner's message reloads.
	req, _ := http.NewRequest("POST", srv.URL+"/_live/s/"+sid, strings.NewReader(`{"t":"join"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Owner", "mallory")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var msgs []serverMsg
	_ = json.NewDecoder(res.Body).Decode(&msgs)
	res.Body.Close()
	if len(msgs) != 1 || msgs[0].T != "reload" {
		t.Fatalf("another owner: %+v", msgs)
	}
}

func TestSSEConnected(t *testing.T) {
	srv, sid, body := liveServer(t, engine(t), func() any { return &slowCounter{} })
	if !strings.Contains(body, `data-lv-transport="sse"`) {
		t.Fatalf("a page with Connected uses SSE: %s", body)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", srv.URL+"/_live/s/"+sid+"/events", nil)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("events: %v", res.Header)
	}
	join := postMsg(t, srv, sid, clientMsg{T: "join", S: sid})
	if join[0].T != "render" {
		t.Fatalf("join: %+v", join)
	}
	sc := bufio.NewScanner(res.Body)
	for sc.Scan() {
		line := sc.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		var m serverMsg
		if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &m); err != nil {
			t.Fatal(err)
		}
		if m.T != "ok" || m.Base != join[0].V || !strings.Contains(mustJSON(m.Trees), "42") {
			t.Fatalf("Connected's patch: %+v", m)
		}
		return
	}
	t.Fatalf("no event: %v", sc.Err())
}

func TestPoll(t *testing.T) {
	srv, sid, _ := liveServer(t, engine(t), func() any { return &slowCounter{} })
	postMsg(t, srv, sid, clientMsg{T: "join", S: sid})
	res, err := http.Get(srv.URL + "/_live/s/" + sid + "/poll")
	if err != nil {
		t.Fatal(err)
	}
	var msgs []serverMsg
	_ = json.NewDecoder(res.Body).Decode(&msgs)
	res.Body.Close()
	if len(msgs) != 1 || !strings.Contains(mustJSON(msgs[0].Trees), "42") {
		t.Fatalf("poll: %+v", msgs)
	}
}

// pager reads its page from the address.
type pager struct {
	Count  int // the page number, as long as the page param
	Mounts int
}

func (p *pager) Template() string { return "counter" }

func (p *pager) Mount() { p.Mounts++ }

func (p *pager) HandleParams(u *url.URL) {
	p.Count = len(u.Query().Get("page"))
}

func (p *pager) Next(ctx context.Context) error {
	PushPatch(ctx, "/?page=xxx")
	return nil
}

// mountPager reads its page in Mount, and has no HandleParams.
type mountPager struct{ Count int }

func (p *mountPager) Template() string { return "counter" }

func (p *mountPager) Mount(r *http.Request) { p.Count = len(r.URL.Query().Get("page")) }

func TestPatch(t *testing.T) {
	e := engine(t)
	srv, sid, _ := liveServer(t, e, func() any { return &pager{} })
	join := postMsg(t, srv, sid, clientMsg{T: "join", S: sid})
	b := newBrowser()
	b.apply(t, join[0].Trees)
	p := postMsg(t, srv, sid, clientMsg{T: "patch", Ref: 1, URL: "/?page=xx"})[0]
	if p.URL != "/?page=xx" || p.Base != join[0].V || p.V != join[0].V+1 {
		t.Fatalf("patch: %+v", p)
	}
	// The page kept its state: Mount ran once, HandleParams twice.
	v, _ := e.pending.Load(sid)
	pg := v.(*pendingSession).s.page.(*pager)
	if pg.Mounts != 1 || pg.Count != 2 {
		t.Fatalf("patch: %+v", pg)
	}
	// Another path is a navigate.
	p = postMsg(t, srv, sid, clientMsg{T: "patch", Ref: 2, URL: "/users"})[0]
	if len(p.Trees) != 0 || len(p.JS) != 1 || p.JS[0].Op != "visit" || p.JS[0].Arg != "/users" {
		t.Fatalf("patch to another path: %+v", p)
	}
	p = postMsg(t, srv, sid, clientMsg{T: "patch", Ref: 3, URL: "https://other.example/?page=x"})[0]
	if len(p.JS) != 1 || p.JS[0].Op != "visit" {
		t.Fatalf("patch to another host: %+v", p)
	}
	// PushPatch asks the browser to patch.
	p = postMsg(t, srv, sid, clientMsg{T: "event", Ref: 4, Name: "Next"})[0]
	if len(p.JS) != 1 || p.JS[0].Op != "patch" || p.JS[0].Arg != "/?page=xxx" {
		t.Fatalf("PushPatch: %+v", p)
	}

	// Without HandleParams, Mount runs again with the new address.
	srv2, sid2, _ := liveServer(t, e, func() any { return &mountPager{} })
	j := postMsg(t, srv2, sid2, clientMsg{T: "join", S: sid2})
	b2 := newBrowser()
	b2.apply(t, j[0].Trees)
	p = postMsg(t, srv2, sid2, clientMsg{T: "patch", Ref: 1, URL: "?page=xxxx"})[0]
	if b2.apply(t, p.Trees); b2.html("c0") != "<p>4</p>" {
		t.Fatalf("Mount on patch: %s %+v", b2.html("c0"), p)
	}
}

func TestHandleParamsOnFirstRender(t *testing.T) {
	e := engine(t)
	rec := httptest.NewRecorder()
	e.Page(func() any { return &pager{} }).ServeHTTP(rec, httptest.NewRequest("GET", "/?page=xyz", nil))
	id := regexp.MustCompile(`data-lv-session="([^"]+)"`).FindStringSubmatch(rec.Body.String())[1]
	v, _ := e.pending.Load(id)
	if pg := v.(*pendingSession).s.page.(*pager); pg.Count != 3 {
		t.Fatalf("HandleParams after Mount: %+v", pg)
	}
}

func TestSocketPatch(t *testing.T) {
	e, _ := New(Config{Templates: os.DirFS("testdata"), Transport: "websocket"})
	srv, sid, body := liveServer(t, e, func() any { return &mountPager{} })
	if !strings.Contains(body, `data-lv-transport="websocket"`) {
		t.Fatalf("Config.Transport: %s", body)
	}
	ctx := context.Background()
	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/_live/ws", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	_ = wsjson.Write(ctx, c, clientMsg{T: "join", S: sid})
	var reply serverMsg
	if err := wsjson.Read(ctx, c, &reply); err != nil || reply.T != "render" {
		t.Fatalf("join: %+v %v", reply, err)
	}
	b := newBrowser()
	b.apply(t, reply.Trees)
	_ = wsjson.Write(ctx, c, clientMsg{T: "patch", Ref: 1, URL: "/?page=xx"})
	reply = serverMsg{}
	if err := wsjson.Read(ctx, c, &reply); err != nil || reply.URL != "/?page=xx" {
		t.Fatalf("patch: %+v %v", reply, err)
	}
	if b.apply(t, reply.Trees); b.html("c0") != "<p>2</p>" {
		t.Fatalf("patch: %s", b.html("c0"))
	}
	// While the socket holds the session, HTTP can't use it.
	if r := postMsg(t, srv, sid, clientMsg{T: "event", Ref: 2, Name: "Noop"}); r[0].T != "reload" {
		t.Fatalf("HTTP while the socket holds it: %+v", r)
	}
}

func TestNavigateAttr(t *testing.T) {
	_, err := engineWith(t, map[string]string{"p.html": `{{define "p"}}<nav lv-navigate="replce"><a href="/">x</a></nav>{{end}}`})
	if err == nil || !strings.Contains(err.Error(), `p.html:1: lv-navigate="replce"`) || !strings.Contains(err.Error(), "did you mean replace?") {
		t.Fatalf("bad value: %v", err)
	}
	e, err := engineWith(t, map[string]string{"p.html": `{{define "p"}}<nav lv-navigate><a href="/" lv-navigate="replace">x</a><a lv-navigate="off" @click="Noop">y</a></nav>{{end}}`})
	if err != nil {
		t.Fatal(err)
	}
	out, err := e.render(&navPage{})
	if err != nil || !strings.Contains(out, `<nav lv-navigate><a href="/" lv-navigate="replace">`) {
		t.Fatalf("render: %s %v", out, err)
	}
}

type navPage struct{}

func (*navPage) Template() string               { return "p" }
func (*navPage) Noop(ctx context.Context) error { return nil }
