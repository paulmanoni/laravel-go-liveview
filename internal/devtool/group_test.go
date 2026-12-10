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

// alive reports whether the process whose pid is in file still runs.
func alive(t *testing.T, file string) bool {
	t.Helper()
	var b []byte
	for i := 0; i < 100 && len(b) == 0; i++ {
		b, _ = os.ReadFile(file)
		time.Sleep(20 * time.Millisecond)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		t.Fatalf("pid file: %q", b)
	}
	if st, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat"); err == nil {
		// A zombie has exited; it waits only for its parent to reap it.
		if f := strings.Fields(string(st)); len(f) > 2 && f[2] == "Z" {
			return false
		}
	}
	return syscall.Kill(pid, 0) == nil
}

// Ctrl+C stops the child and the server it started.
func TestSuperviseStopsTheGroup(t *testing.T) {
	pidf := filepath.Join(t.TempDir(), "pid")
	c := exec.Command("sh", "-c", `sleep 60 & echo $! > `+pidf+`; wait`)
	stop := make(chan os.Signal, 1)
	errc := make(chan error, 1)
	go func() { errc <- supervise(c, stop, func() {}) }()
	if !alive(t, pidf) {
		t.Fatal("server not started")
	}
	stop <- os.Interrupt
	select {
	case err := <-errc:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("still running after Ctrl+C")
	}
	time.Sleep(50 * time.Millisecond)
	if alive(t, pidf) {
		t.Fatal("the server outlived Ctrl+C")
	}
}

// A child that ignores Ctrl+C is killed by a second one.
func TestSuperviseSecondSignalKills(t *testing.T) {
	pidf := filepath.Join(t.TempDir(), "pid")
	c := exec.Command("sh", "-c", `trap "" INT; echo $$ > `+pidf+`; while :; do sleep 0.1; done`)
	stop := make(chan os.Signal, 2)
	errc := make(chan error, 1)
	go func() { errc <- supervise(c, stop, func() {}) }()
	if !alive(t, pidf) {
		t.Fatal("not started")
	}
	stop <- os.Interrupt
	stop <- os.Interrupt // the same press, passed on by a parent
	time.Sleep(1100 * time.Millisecond)
	select {
	case <-errc:
		t.Fatal("stopped on a signal it ignores")
	default:
	}
	stop <- os.Interrupt
	select {
	case <-errc:
	case <-time.After(5 * time.Second):
		t.Fatal("still running after a second Ctrl+C")
	}
}
