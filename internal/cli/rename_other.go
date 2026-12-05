//go:build !windows

package cli

import "os"

func rename(from, to string) error {
	return os.Rename(from, to)
}
