// Command islands mounts a Vue component in a live page and shares
// state with it both ways: go run ./examples/islands
package main

import (
	"context"
	"embed"
	"io/fs"
	"log"
	"net/http"

	live "github.com/paulmanoni/laravel-go-liveview"
)

//go:embed views
var views embed.FS

type Planner struct {
	Days   []string
	Picked string `live:"client"` // the island may write this field
	Booked []string
}

func (p *Planner) Title() string { return "Planner" }

// Book is the island's onBook prop.
func (p *Planner) Book(ctx context.Context, day string) error {
	p.Booked = append(p.Booked, day)
	return nil
}

func (p *Planner) Clear(ctx context.Context) error {
	p.Picked, p.Booked = "", nil
	return nil
}

// Layout is the document every page renders in: layout.html, with the
// page as its Children.
type Layout struct {
	live.Component
	Title    string
	Children live.Node
}

var _ = live.Register[Layout]()

func main() {
	sub, _ := fs.Sub(views, "views")
	lv, err := live.New(live.Config{Templates: sub})
	if err != nil {
		log.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle("/", lv.Page(live.Proto(&Planner{Days: []string{"Mon", "Tue", "Wed", "Thu", "Fri"}})))
	mux.Handle("/_live/", lv.Runtime())
	log.Println("listening on http://localhost:8082")
	log.Fatal(http.ListenAndServe(":8082", mux))
}
