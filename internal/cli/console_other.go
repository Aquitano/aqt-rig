//go:build !windows

package cli

func hasConsoleWindow() bool { return true }
