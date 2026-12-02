//go:build unix

package command

import (
	"context"
	"os/exec"
	"syscall"
)

// runTree runs cmd in a process group of its own, which its context's end kills whole.
func runTree(ctx context.Context, cmd *exec.Cmd) error {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	if err := cmd.Start(); err != nil {
		return err
	}
	return waitTree(ctx, cmd)
}
