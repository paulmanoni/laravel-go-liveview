// Command example is a live page in a go.laravel.com app, with a
// stateless and a live component. Run it with an APP_KEY set and open
// http://localhost:8000: go run ./example serve
package main

import (
	"context"
	"embed"
	"io/fs"

	live "github.com/paulmanoni/laravel-go-liveview"
	livelaravel "github.com/paulmanoni/laravel-go-liveview/laravel"
	"go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/routing"
)

//go:embed views
var views embed.FS

// Card is a stateless component: <x-card title="…">…</x-card>.
type Card struct {
	live.Component
	Title    string `live:",required"`
	Children live.Node
}

// Tally is a live component: each <x-tally> keeps its own count and
// tells the page when it changes.
type Tally struct {
	live.LiveComponent
	Label string `live:",required"`
	Count int
}

func (t *Tally) Add(ctx context.Context, n int) error {
	t.Count += n
	return live.Emit(ctx, "changed", n)
}

var (
	_ = live.Register[Card]()
	_ = live.Register[Tally]()
)

// Counter is the page.
type Counter struct {
	Total int
}

func (c *Counter) Changed(ctx context.Context, n int) error { c.Total += n; return nil }

func (c *Counter) Reset(ctx context.Context) error { c.Total = 0; return nil }

func main() {
	sub, _ := fs.Sub(views, "views")
	laravel.Run(laravel.Options{
		// An app's templates default to resources/views/live: New() is enough.
		Packages: []laravel.Package{livelaravel.New(livelaravel.Config{Templates: sub})},
		Routes: laravel.Routes{Web: func(route *routing.Router, _ *config.Config) {
			livelaravel.Live("/", &Counter{})
		}},
	})
}
