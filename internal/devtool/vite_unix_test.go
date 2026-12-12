//go:build unix

package devtool

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// startVite runs npm run dev, and its stop ends it and what it started.
func TestStartVite(t *testing.T) {
	if _, err := exec.LookPath("npm"); err != nil {
		t.Skip("no npm")
	}
	root := t.TempDir()
	os.Mkdir(filepath.Join(root, "node_modules"), 0o755)
	pidFile := filepath.Join(root, "pid")
	os.WriteFile(filepath.Join(root, "package.json"), []byte(`{"scripts": {"dev": "node -e \"require('fs').writeFileSync('pid', String(process.pid)); setInterval(() => {}, 1000)\""}}`), 0o644)
	defer func(w time.Duration) { viteWait = w }(viteWait)
	viteWait = 10 * time.Millisecond
	stop := startVite(root)
	var pid int
	for i := 0; i < 100 && pid == 0; i++ {
		time.Sleep(50 * time.Millisecond)
		if b, err := os.ReadFile(pidFile); err == nil {
			pid, _ = strconv.Atoi(string(b))
		}
	}
	if pid == 0 {
		stop()
		t.Fatal("npm run dev didn't start")
	}
	stop()
	time.Sleep(100 * time.Millisecond)
	// Gone, or a zombie its new parent hasn't reaped yet.
	alive := syscall.Kill(pid, 0) == nil
	if st, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat"); err == nil {
		alive = !strings.Contains(string(st), ") Z ")
	}
	if alive {
		syscall.Kill(pid, syscall.SIGKILL)
		t.Fatal("the dev server outlived the stop")
	}
}
