// Command live runs the go command with components registered for you:
// every struct that embeds live.Component, live.LiveComponent or
// live.Layout gets its
// live.Register call through a build overlay, so no file is written to
// your project.
//
//	live dev               # laravel dev (or build, run and restart on save)
//	live lsp               # language server for templates (VS Code: editors/vscode)
//	live types             # TypeScript types for component scripts, in .live/types
//	live build ./...       # go build, with the overlay
//	live test ./...        # also run, vet, install
//	live overlay           # refresh it; prints the overlay file's path
//	live clean             # remove this project's overlay
//
// The overlay is one small directory per project under the user cache
// directory, rewritten in place only when a registration changes, so the
// go build cache sees the same inputs and doesn't grow. Directories of
// projects that no longer exist are removed.
package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"

	"github.com/paulmanoni/laravel-go-liveview/internal/devtool"
)

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	err := devtool.Run(os.Args[1], os.Args[2:])
	switch {
	case err == nil:
	case errors.Is(err, devtool.ErrUsage):
		usage()
	default:
		if e, ok := errors.AsType[*exec.ExitError](err); ok {
			os.Exit(e.ExitCode())
		}
		fmt.Fprintln(os.Stderr, "live:", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: "+devtool.Usage)
	os.Exit(2)
}
