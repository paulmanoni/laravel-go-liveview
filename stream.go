package live

import (
	"encoding/json"
	"html/template"
	"sync/atomic"
	"text/template/parse"
)

// Stream is a list the browser keeps and the server doesn't: items added
// to it are rendered once, sent, and dropped from the session. Render it
// with {{range stream .Messages}}; give each item an id on its first
// element, which Delete takes and which an item added again replaces.
//
//	type Chat struct{ Messages live.Stream[Message] }
//
//	func (c *Chat) Send(ctx context.Context, text string) error {
//		c.Messages.Append(Message{ID: next(), Text: text})
//		return nil
//	}
type Stream[T any] struct{ c *streamCore }

// streamCore is a stream's state, shared by the copies a template gets.
type streamCore struct {
	id     int64
	items  []any
	at     []int // per item: -1 appended, 0 prepended
	del    []string
	reset  bool
	maxLen int // the browser keeps at most this many items; 0 for all
}

var streamIDs atomic.Int64

func (s *Stream[T]) core() *streamCore {
	if s.c == nil {
		s.c = &streamCore{id: streamIDs.Add(1)}
	}
	return s.c
}

// Append adds items at the end. An item whose id the browser holds
// replaces it where it stands.
func (s *Stream[T]) Append(items ...T) {
	c := s.core()
	for _, it := range items {
		c.items = append(c.items, it)
		c.at = append(c.at, -1)
	}
}

// Prepend adds items at the start, the first item first.
func (s *Stream[T]) Prepend(items ...T) {
	c := s.core()
	for i := len(items) - 1; i >= 0; i-- {
		c.items = append(c.items, items[i])
		c.at = append(c.at, 0)
	}
}

// Delete removes the item whose first element has this id.
func (s *Stream[T]) Delete(id string) {
	c := s.core()
	c.del = append(c.del, id)
}

// Reset empties the stream in the browser, then adds items.
func (s *Stream[T]) Reset(items ...T) {
	c := s.core()
	c.items, c.at, c.del, c.reset = nil, nil, nil, true
	s.Append(items...)
}

// Limit makes the browser keep at most n items, dropping from the end
// opposite to where items are added; 0 keeps all.
func (s *Stream[T]) Limit(n int) { s.core().maxLen = n }

func (s Stream[T]) stream() *streamCore { return s.c }

type streamer interface{ stream() *streamCore }

// streamItems is what {{range stream .S}} ranges over: the items not
// yet sent.
func streamItems(s streamer) []any {
	if c := s.stream(); c != nil {
		return c.items
	}
	return nil
}

// streamOps is a stream's change, written before its block.
type streamOps struct {
	ID    int64    `json:"id"`
	At    []int    `json:"a,omitempty"`
	Del   []string `json:"x,omitempty"`
	Reset bool     `json:"r,omitempty"`
	Limit int      `json:"l,omitempty"`
}

const mStream = "\x00t" // a stream's ops as JSON, then \x00; its block follows

// lvStream writes a stream's ops marker and notes the stream, to be
// cleared once the reply is sent.
func lvStream(root any, s streamer) (template.HTML, error) {
	c := s.stream()
	if c == nil {
		return mStream + `{"id":0}` + "\x00", nil
	}
	if f, err := frameOf(root); err == nil && f.r.s != nil {
		f.r.s.streams[c] = true
	}
	b, err := json.Marshal(streamOps{ID: c.id, At: c.at, Del: c.del, Reset: c.reset, Limit: c.maxLen})
	if err != nil {
		return "", err
	}
	return template.HTML(mStream + string(b) + "\x00"), nil
}

// sent clears what the browser now holds.
func (c *streamCore) sent() {
	c.items, c.at, c.del, c.reset = nil, nil, nil, false
}

// streamRange is {{range stream X}}'s X, or nil for another range.
func streamRange(r *parse.RangeNode) parse.Node {
	if len(r.Pipe.Cmds) != 1 || len(r.Pipe.Cmds[0].Args) != 2 {
		return nil
	}
	if id, ok := r.Pipe.Cmds[0].Args[0].(*parse.IdentifierNode); !ok || id.Ident != "stream" {
		return nil
	}
	return r.Pipe.Cmds[0].Args[1]
}

// streamMarker is {{lvStream $ X}}.
func streamMarker(x parse.Node) parse.Node {
	trees, err := parse.Parse("lv", `{{lvStream $ .}}`, "{{", "}}", map[string]any{"lvStream": lvStream})
	if err != nil {
		panic(err)
	}
	n := trees["lv"].Root.Nodes[0].(*parse.ActionNode)
	n.Pipe.Cmds[0].Args[2] = x
	return n
}
