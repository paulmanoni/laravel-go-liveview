// Command table is a live 1,000-row table: go run ./examples/table
package main

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"slices"

	live "github.com/paulmanoni/laravel-go-liveview"
)

//go:embed views
var views embed.FS

type Row struct {
	ID   int
	Name string
	n    int
}

type Table struct{ Rows []Row }

func (t *Table) Title() string { return "Table" }

func (t *Table) Bump(ctx context.Context, id int) error {
	for i := range t.Rows {
		if t.Rows[i].ID == id {
			t.Rows[i].n++
			t.Rows[i].Name = fmt.Sprintf("user %d (bumped %d)", id, t.Rows[i].n)
		}
	}
	return nil
}

func (t *Table) Reverse(ctx context.Context) error { slices.Reverse(t.Rows); return nil }

func (t *Table) Add(ctx context.Context) error {
	id := len(t.Rows) + 1
	t.Rows = append(t.Rows, Row{ID: id, Name: fmt.Sprintf("user %d", id)})
	return nil
}

func main() {
	sub, _ := fs.Sub(views, "views")
	lv, err := live.New(live.Config{Templates: sub})
	if err != nil {
		log.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle("/", lv.Page(func() any {
		t := &Table{}
		for i := 1; i <= 1000; i++ {
			t.Rows = append(t.Rows, Row{ID: i, Name: fmt.Sprintf("user %d", i)})
		}
		return t
	}))
	mux.Handle("/_live/", lv.Runtime())
	log.Println("listening on http://localhost:8081")
	log.Fatal(http.ListenAndServe(":8081", mux))
}
