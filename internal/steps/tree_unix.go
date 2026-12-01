//go:build unix

package steps

import (
	"os/exec"
	"syscall"
)

// runTree runs cmd in a process group of its own, which its context's end kills whole.
func runTree(cmd *exec.Cmd) error {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	return cmd.Run()
}
