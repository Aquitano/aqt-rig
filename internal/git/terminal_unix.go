//go:build unix

package git

import (
	"os/exec"
	"syscall"
)

// signerWithoutTerminal says withoutTerminal keeps a signing program from any terminal.
const signerWithoutTerminal = true

// withoutTerminal starts cmd in a session of its own, so no program it starts can open the
// terminal aqt-rig runs in to ask for a passphrase, and the end of its context ends that program
// too.
func withoutTerminal(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
}
