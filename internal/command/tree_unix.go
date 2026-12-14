//go:build unix

package command

import (
	"context"
	"errors"
	"os/exec"
	"syscall"
)

// runTree runs cmd in a process group of its own, which its context's end kills whole, and
// with contain also cmd's own end.
func runTree(ctx context.Context, cmd *exec.Cmd, contain bool) error {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	if err := cmd.Start(); err != nil {
		return err
	}
	err := waitTree(ctx, cmd)
	if !contain {
		return err
	}
	if end := cmd.Cancel(); end != nil && !errors.Is(end, syscall.ESRCH) {
		err = errors.Join(err, end)
	}
	return err
}
