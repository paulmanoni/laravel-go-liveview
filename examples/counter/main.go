// Command counter is the smallest live page: go run ./examples/counter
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

type Counter struct {
	Count int
	Step  string
}

func (c *Counter) Title() string { return "Counter" }

func (c *Counter) Add(ctx context.Context, n int) error {
	c.Count += n
	return nil
}

// Set takes the input's value: an event without (…) sends the field.
func (c *Counter) Set(ctx context.Context, f struct{ Value int }) error {
	c.Count = f.Value
	return nil
}

func (c *Counter) SetStep(ctx context.Context, f struct{ Step string }) error {
	c.Step = f.Step
	return nil
}

// Card and Button are components: <x-card> and <x-button> in the views,
// with templates in views/components/.
type Card struct {
	live.Component
	Title    string `live:",required"`
	Children live.Node
	Footer   live.Node
}

type Button struct {
	live.Component
	Variant  string `default:"secondary"`
	Children live.Node
}

var (
	_ = live.Register[Card]()
	_ = live.Register[Button]()
)

func main() {
	sub, _ := fs.Sub(views, "views")
	lv, err := live.New(live.Config{Templates: sub})
	if err != nil {
		log.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle("/", lv.Page(func() any { return &Counter{} }))
	mux.Handle("/_live/", lv.Runtime())
	log.Println("listening on http://localhost:8080")
	log.Fatal(http.ListenAndServe(":8080", mux))
}
