// Command example is a live counter in a go.laravel.com app:
// go run ./example serve
package main

import (
	"context"
	"embed"
	"io/fs"

	livelaravel "github.com/paulmanoni/laravel-go-liveview/laravel"
	"go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/routing"
)

//go:embed views
var views embed.FS

type Counter struct {
	Count int
	Err   string
}

func (c *Counter) Add(ctx context.Context, n int) error { c.Count += n; return nil }

func (c *Counter) Set(ctx context.Context, f struct{ Value int }) error {
	c.Count = f.Value
	return nil
}

func main() {
	sub, _ := fs.Sub(views, "views")
	lv := livelaravel.New(livelaravel.Config{Templates: sub})
	laravel.Run(laravel.Options{
		Packages: []laravel.Package{lv},
		Routes: laravel.Routes{Web: func(route *routing.Router, _ *config.Config) {
			lv.Routes(route).Get("/", &Counter{})
		}},
	})
}
