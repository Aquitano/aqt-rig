//go:build !unix

package git

import "os/exec"

// signerWithoutTerminal says withoutTerminal keeps a signing program from any terminal.
const signerWithoutTerminal = false

// withoutTerminal leaves cmd as it is: Windows has no session to start it in, so a signing
// program there may still ask in the console until git's time is up.
func withoutTerminal(*exec.Cmd) {}
