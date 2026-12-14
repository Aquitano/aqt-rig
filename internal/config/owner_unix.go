//go:build !windows

package config

import (
	"os"
	"syscall"
)

// ownedByUser says whether the current user owns dir, as git's safe.directory check asks it.
func ownedByUser(dir string) bool {
	info, err := os.Stat(dir)
	if err != nil {
		return false
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(stat.Uid) == os.Geteuid()
}
