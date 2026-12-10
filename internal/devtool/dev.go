package devtool

import (
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// dev runs the app for development. In a go.laravel.com app with the
// laravel CLI installed it runs laravel dev with the overlay in GOFLAGS,
// so every go command laravel dev starts sees the registrations, and keeps
// the overlay current while files change. Otherwise it builds the module's
// main package to one fixed binary in the overlay directory (overwritten,
// never accumulated), runs it, and rebuilds and restarts on save.
func dev(o *overlay, args []string) error {
	if _, err := o.refresh(); err != nil {
		return err
	}
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)

	if laravel, err := exec.LookPath("laravel"); err == nil && usesLaravel(o.root) {
		c := exec.Command(laravel, append([]string{"dev"}, args...)...)
		c.Dir = o.root
		c.Env = withOverlay(os.Environ(), o.file())
		c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
		if err := c.Start(); err != nil {
			return err
		}
		done := make(chan error, 1)
		go func() { done <- c.Wait() }()
		tick := time.NewTicker(300 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case err := <-done:
				return err
			case s := <-stop:
				c.Process.Signal(s)
				return <-done
			case <-tick.C:
				if _, err := o.refresh(); err != nil {
					fmt.Fprintln(os.Stderr, "live:", err)
				}
			}
		}
	}

	bin := filepath.Join(o.dir, "bin", "app")
	if err := os.MkdirAll(filepath.Dir(bin), 0o755); err != nil {
		return err
	}
	var app *exec.Cmd
	start := func() {
		b := exec.Command("go", "build", "-overlay="+o.file(), "-o", bin, ".")
		b.Dir, b.Stdout, b.Stderr = o.root, os.Stdout, os.Stderr
		if err := b.Run(); err != nil {
			fmt.Fprintln(os.Stderr, "live: build failed; waiting for a change")
			return
		}
		app = exec.Command(bin, args...)
		app.Dir, app.Stdin, app.Stdout, app.Stderr = o.root, os.Stdin, os.Stdout, os.Stderr
		if err := app.Start(); err != nil {
			fmt.Fprintln(os.Stderr, "live:", err)
			app = nil
		}
	}
	kill := func() {
		if app != nil && app.Process != nil {
			app.Process.Signal(os.Interrupt)
			exited := make(chan struct{})
			go func() { app.Wait(); close(exited) }()
			select {
			case <-exited:
			case <-time.After(3 * time.Second):
				app.Process.Kill()
				<-exited
			}
		}
		app = nil
	}
	start()
	last := stamp(o.root)
	tick := time.NewTicker(300 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-stop:
			kill()
			return nil
		case <-tick.C:
			if s := stamp(o.root); s != last {
				last = s
				if _, err := o.refresh(); err != nil {
					fmt.Fprintln(os.Stderr, "live:", err)
				}
				kill()
				start()
			}
		}
	}
}

// withOverlay adds -overlay to GOFLAGS, replacing one already there.
func withOverlay(env []string, file string) []string {
	flags := ""
	out := env[:0:0]
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "GOFLAGS="); ok {
			flags = v
			continue
		}
		out = append(out, kv)
	}
	var keep []string
	for _, f := range strings.Fields(flags) {
		if !strings.HasPrefix(f, "-overlay") {
			keep = append(keep, f)
		}
	}
	keep = append(keep, "-overlay="+file)
	return append(out, "GOFLAGS="+strings.Join(keep, " "))
}

func usesLaravel(root string) bool {
	b, err := os.ReadFile(filepath.Join(root, "go.mod"))
	return err == nil && strings.Contains(string(b), "go.laravel.com")
}

// stamp summarizes the modification times of the files a rebuild
// depends on: Go sources, go.mod/go.sum, .env and templates (embedded).
func stamp(root string) string {
	var newest time.Time
	n := 0
	filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if p != root && (strings.HasPrefix(name, ".") || name == "node_modules" || name == "vendor") {
				return filepath.SkipDir
			}
			return nil
		}
		switch filepath.Ext(name) {
		case ".go", ".html", ".mod", ".sum", ".env":
		default:
			if name != ".env" {
				return nil
			}
		}
		n++
		if info, err := d.Info(); err == nil && info.ModTime().After(newest) {
			newest = info.ModTime()
		}
		return nil
	})
	return fmt.Sprint(n, newest.UnixNano())
}
