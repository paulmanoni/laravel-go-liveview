//go:build unix

package devtool

import (
	"os"
	"os/exec"
	"syscall"
)

// ownGroup starts c in a new process group, out of the terminal's
// foreground group, so a terminal Ctrl+C reaches only this process.
func ownGroup(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func signalGroup(c *exec.Cmd, s os.Signal) {
	if n, ok := s.(syscall.Signal); ok && c.Process != nil {
		_ = syscall.Kill(-c.Process.Pid, n)
	}
}

func killGroup(c *exec.Cmd) { signalGroup(c, syscall.SIGKILL) }
