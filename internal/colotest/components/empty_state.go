// Package components is a co-located component for the colotest suite.
package components

import (
	"embed"

	live "github.com/paulmanoni/laravel-go-liveview"
)

// EmptyState is a stateless component beside its template.
type EmptyState struct {
	live.Component
	Message string `default:"Nothing here"`
}

//go:embed *.html
var files embed.FS

var (
	_ = live.Register[EmptyState]()
	_ = live.Files(files)
)
