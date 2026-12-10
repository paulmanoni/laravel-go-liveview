//go:build !unix

package devtool

import (
	"os"
	"os/exec"
)

func ownGroup(c *exec.Cmd) {}

func signalGroup(c *exec.Cmd, s os.Signal) {
	if c.Process != nil && s != os.Interrupt {
		_ = c.Process.Signal(s)
	}
}

func killGroup(c *exec.Cmd) {
	if c.Process != nil {
		_ = c.Process.Kill()
	}
}
