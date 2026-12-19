//go:build unix

package git

import (
	"os/exec"
	"syscall"
)

// withoutTerminal starts cmd in a session of its own, so no program it starts can open the
// terminal aqt-rig runs in to ask for a passphrase.
func withoutTerminal(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}
