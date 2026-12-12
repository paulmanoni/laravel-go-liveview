package devtool

import (
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

// dev runs the app for development. In a go.laravel.com app with the
// laravel CLI installed it runs laravel dev with the overlay in GOFLAGS,
// so every go command laravel dev starts sees the registrations, and keeps
// the overlay current while files change. Otherwise it builds the module's
// main package to one fixed binary in the overlay directory (overwritten,
// never accumulated), runs it, and rebuilds and restarts on save, with
// npm run dev beside it unless a Vite dev server already answers.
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
		c.Stdout, c.Stderr = os.Stdout, os.Stderr
		last := unwatched(o.root)
		return supervise(c, stop, func() {
			refreshTypes(o.root)
			changed, err := o.refresh()
			if err != nil {
				fmt.Fprintln(os.Stderr, "live:", err)
			}
			if s := unwatched(o.root); changed || s != last {
				last = s
				nudge(o.root)
			}
		})
	}

	// Without laravel dev, which runs the app's npm run dev itself, the
	// islands and component scripts need Vite: start it unless it runs.
	stopVite := startVite(o.root)
	defer stopVite()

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
				refreshTypes(o.root)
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

// unwatched summarizes the Go files under resources/, which laravel
// dev's watcher skips (it leaves resources/ to Vite) though components
// may keep their struct beside their template there.
func unwatched(root string) string {
	return stamp(filepath.Join(root, "resources"), ".go")
}

// nudge makes laravel dev rebuild, for a change its watcher can't see
// (a Go file under resources/, or the overlay): it rewrites go.mod, a
// watched file, with the same content.
func nudge(root string) {
	p := filepath.Join(root, "go.mod")
	if b, err := os.ReadFile(p); err == nil {
		os.WriteFile(p+".live", b, 0o644)
		os.Rename(p+".live", p)
	}
}

func usesLaravel(root string) bool {
	b, err := os.ReadFile(filepath.Join(root, "go.mod"))
	return err == nil && strings.Contains(string(b), "go.laravel.com")
}

// stamp summarizes the modification times of the files a rebuild
// depends on: Go sources, go.mod/go.sum, .env and templates (embedded).
func stamp(root string, exts ...string) string {
	if len(exts) == 0 {
		exts = []string{".go", ".html", ".mod", ".sum", ".env"}
	}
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
		if !slices.Contains(exts, filepath.Ext(name)) {
			return nil
		}
		n++
		if info, err := d.Info(); err == nil && info.ModTime().After(newest) {
			newest = info.ModTime()
		}
		return nil
	})
	return fmt.Sprint(n, newest.UnixNano())
}

// stopWait is how long a stopped child and what it started get to exit
// before they are killed.
var stopWait = 10 * time.Second

// supervise runs c in a process group of its own, calling tick every
// 300ms, until c exits or a signal arrives on stop. The signal goes to the
// group once: Ctrl+C in a terminal reaches only this process, so c never
// sees two at once (which go.laravel.com commands take as "exit now",
// leaving the server they started running). A second press, or c still
// running after stopWait, kills the group. Whatever c started in its group
// and left running is stopped too.
func supervise(c *exec.Cmd, stop <-chan os.Signal, tick func()) error {
	ownGroup(c)
	if err := c.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- c.Wait() }()
	t := time.NewTicker(300 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case err := <-done:
			signalGroup(c, syscall.SIGTERM)
			return err
		case s := <-stop:
			signalGroup(c, s)
			first := time.Now()
			deadline := time.After(stopWait)
		wait:
			for {
				select {
				case <-done:
					break wait
				case <-stop:
					// The same Ctrl+C can arrive twice: from the terminal
					// and passed on by the laravel command that started
					// this one. Only a later press means "now".
					if time.Since(first) < time.Second {
						continue
					}
					killGroup(c)
					<-done
					break wait
				case <-deadline:
					killGroup(c)
					<-done
					break wait
				}
			}
			signalGroup(c, syscall.SIGTERM) // what it left behind
			return nil
		case <-t.C:
			tick()
		}
	}
}
