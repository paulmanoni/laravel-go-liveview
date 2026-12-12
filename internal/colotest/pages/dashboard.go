// Package pages holds co-located pages for the colotest suite.
package pages

import (
	"context"
	"embed"

	live "github.com/paulmanoni/laravel-go-liveview"
)

// Dashboard is a live page: a live component like any other.
type Dashboard struct {
	live.LiveComponent
	Count int
}

func (d *Dashboard) Add(ctx context.Context) error { d.Count++; return nil }

// About is a stateless page.
type About struct {
	live.Component
	Title string
}

//go:embed *.html
var files embed.FS

var (
	_ = live.Register[Dashboard]()
	_ = live.Register[About]()
	_ = live.Files(files)
)
