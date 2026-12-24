//go:build darwin || linux

package worker

import (
	"path/filepath"
	"testing"
)

// TestOracleService answers with the file that registers the worker of each home folder, and what it says.
func TestOracleService(t *testing.T) {
	oracle(t, func(homes []string) [][2]string {
		answers := make([][2]string, len(homes))
		for i, home := range homes {
			path, definition := Service{Home: home, File: filepath.Join(home, "worker.json")}.definition()
			answers[i] = [2]string{path, definition}
		}
		return answers
	})
}
