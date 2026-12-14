//go:build !windows

package cli

import "os"

func hasConsoleWindow() bool { return true }

func rename(from, to string) error {
	return os.Rename(from, to)
}
