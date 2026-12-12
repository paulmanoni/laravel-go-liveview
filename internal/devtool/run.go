// Package devtool is the live command: it runs the go command, or
// laravel dev, with components registered through a build overlay. Both
// cmd/live and the laravel package's live:dev command run it.
package devtool

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// Usage is the command line Run accepts.
const Usage = "live dev | lsp | types | build | run | test | vet | install | list | overlay | clean [go args]"

// ErrUsage is returned for an unknown command.
var ErrUsage = errors.New("usage: " + Usage)

// Run runs one live command (dev, build, overlay, ...) in the Go module
// of the working directory.
func Run(cmd string, args []string) error {
	if cmd == "lsp" {
		return ServeLSP(os.Stdin, os.Stdout)
	}
	root, err := moduleRoot()
	if err != nil {
		return err
	}
	ov := newOverlay(root)
	switch cmd {
	case "types":
		n, err := writeTypes(root)
		if err != nil {
			return err
		}
		fmt.Printf("live: wrote .live/types for %d components\n", n)
		return nil
	case "overlay":
		if _, err := ov.refresh(); err != nil {
			return err
		}
		fmt.Println(ov.file())
		return nil
	case "clean":
		return os.RemoveAll(ov.dir)
	case "dev":
		return dev(ov, args)
	case "build", "run", "test", "vet", "install", "list":
		if _, err := ov.refresh(); err != nil {
			return err
		}
		if cmd == "build" && !SkipAssets {
			if err := buildAssets(root); err != nil {
				return err
			}
		}
		c := exec.Command("go", append([]string{cmd, "-overlay=" + ov.file()}, args...)...)
		c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
		return c.Run()
	}
	return ErrUsage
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
