package devtool

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// viteWait is how long dev lets the command it started bring up Vite
// itself before starting it.
var viteWait = 3 * time.Second

// startVite runs npm run dev beside the app when the module has a
// package.json with a dev script and no Vite dev server answers at the
// URL in public/hot: the islands and component scripts need it. It
// returns a func that stops it (a no-op when it didn't start one).
func startVite(root string) func() {
	if !hasDevScript(root) {
		return func() {}
	}
	if _, err := os.Stat(filepath.Join(root, "node_modules")); err != nil {
		fmt.Fprintln(os.Stderr, "live: node_modules is missing: run npm install, then npm run dev for the islands")
		return func() {}
	}
	npm, err := exec.LookPath("npm")
	if err != nil {
		return func() {}
	}
	stopped := make(chan struct{})
	started := make(chan *exec.Cmd, 1)
	go func() {
		select {
		case <-time.After(viteWait):
		case <-stopped:
			started <- nil
			return
		}
		if viteRunning(root) {
			started <- nil
			return
		}
		c := exec.Command(npm, "run", "dev")
		c.Dir, c.Stdout, c.Stderr = root, os.Stdout, os.Stderr
		ownGroup(c)
		if err := c.Start(); err != nil {
			fmt.Fprintln(os.Stderr, "live: npm run dev:", err)
			started <- nil
			return
		}
		started <- c
	}()
	return func() {
		close(stopped)
		c := <-started
		if c == nil {
			return
		}
		signalGroup(c, syscall.SIGTERM)
		done := make(chan struct{})
		go func() { c.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			killGroup(c)
			<-done
		}
	}
}

func hasDevScript(root string) bool {
	b, err := os.ReadFile(filepath.Join(root, "package.json"))
	if err != nil {
		return false
	}
	var pkg struct {
		Scripts map[string]string `json:"scripts"`
	}
	return json.Unmarshal(b, &pkg) == nil && pkg.Scripts["dev"] != ""
}

// viteRunning reports whether the dev server public/hot names answers.
func viteRunning(root string) bool {
	b, err := os.ReadFile(filepath.Join(root, "public", "hot"))
	if err != nil {
		return false
	}
	url := strings.TrimRight(strings.TrimSpace(string(b)), "/")
	cl := http.Client{Timeout: time.Second}
	res, err := cl.Get(url + "/@vite/client")
	if err != nil {
		return false
	}
	res.Body.Close()
	return true
}
