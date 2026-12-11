package live

import (
	"context"
	"fmt"
	"runtime"
	"testing"
	"testing/fstest"
)

// tableSession is a joined session of a page with an n-row table.
func tableSession(tb testing.TB, e *Engine, n int) *Session {
	if e == nil {
		var err error
		e, err = New(Config{Templates: fstest.MapFS{"big.html": {Data: []byte(`{{define "big"}}<table>{{range .Rows}}<tr id="r{{.ID}}"><td>{{.Name}}</td><td>{{.Hot}}</td></tr>{{end}}</table>{{end}}`)}}})
		if err != nil {
			tb.Fatal(err)
		}
	}
	page := &bigTable{}
	for i := 0; i < n; i++ {
		page.Rows = append(page.Rows, trow{ID: i, Name: fmt.Sprint("row ", i)})
	}
	s, _ := newSession(e, page)
	if _, err := s.renderRoot(context.Background()); err != nil {
		tb.Fatal(err)
	}
	s.Render()
	return s
}

func benchEvent(b *testing.B, rows int) {
	s := tableSession(b, nil, rows)
	args := map[string]any{"$args": []any{float64(rows / 2)}}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		s.Event(context.Background(), "Edit", args)
	}
}

func BenchmarkEvent10Rows(b *testing.B)   { benchEvent(b, 10) }
func BenchmarkEvent1000Rows(b *testing.B) { benchEvent(b, 1000) }

// What a joined session of a 1,000-row table holds, data included.
func TestSessionMemory(t *testing.T) {
	if testing.Short() {
		t.Skip("measures the heap")
	}
	e := tableSession(t, nil, 1).e
	const k = 50
	keep := make([]*Session, 0, k)
	var m0, m1 runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&m0)
	for i := 0; i < k; i++ {
		keep = append(keep, tableSession(t, e, 1000))
	}
	runtime.GC()
	runtime.ReadMemStats(&m1)
	per := (m1.HeapAlloc - m0.HeapAlloc) / k
	t.Logf("1,000 rows: %d KB per session", per/1024)
	if per > 200<<10 {
		t.Errorf("a 1,000-row session holds %d KB", per/1024)
	}
	runtime.KeepAlive(keep)
}
