// Command live runs the go command with components registered for you:
// every struct that embeds live.Component or live.LiveComponent gets its
// live.Register call through a build overlay, so no file is written to
// your project.
//
//	live dev               # laravel dev (or build, run and restart on save)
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
	"fmt"
	"os"
	"os/exec"
	"strings"
)

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	cmd, args := os.Args[1], os.Args[2:]
	root, err := moduleRoot()
	if err != nil {
		fatal(err)
	}
	ov := newOverlay(root)
	switch cmd {
	case "overlay":
		if _, err := ov.refresh(); err != nil {
			fatal(err)
		}
		fmt.Println(ov.file())
	case "clean":
		if err := os.RemoveAll(ov.dir); err != nil {
			fatal(err)
		}
	case "dev":
		if err := dev(ov, args); err != nil {
			fatal(err)
		}
	case "build", "run", "test", "vet", "install", "list":
		if _, err := ov.refresh(); err != nil {
			fatal(err)
		}
		c := exec.Command("go", append([]string{cmd, "-overlay=" + ov.file()}, args...)...)
		c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
		if err := c.Run(); err != nil {
			if e, ok := err.(*exec.ExitError); ok {
				os.Exit(e.ExitCode())
			}
			fatal(err)
		}
	default:
		usage()
	}
}

func moduleRoot() (string, error) {
	out, err := exec.Command("go", "env", "GOMOD").Output()
	if err != nil {
		return "", fmt.Errorf("go env GOMOD: %w", err)
	}
	mod := strings.TrimSpace(string(out))
	if mod == "" || mod == os.DevNull {
		return "", fmt.Errorf("not inside a Go module")
	}
	return strings.TrimSuffix(mod, string(os.PathSeparator)+"go.mod"), nil
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: live dev | build | run | test | vet | install | list | overlay | clean [go args]")
	os.Exit(2)
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "live:", err)
	os.Exit(1)
}
