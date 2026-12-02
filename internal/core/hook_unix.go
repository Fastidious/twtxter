//go:build unix

package core

import (
	"os/exec"
	"syscall"
)

// isolate runs the hook in its own session: it gets no controlling
// terminal (so ssh, git and friends fail fast instead of waiting on a
// password prompt nobody can see), and a timeout kills the whole process
// group, not just the shell — nothing it started outlives it.
func isolate(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}
