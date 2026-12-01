// Package git runs git without prompts, without optional locks and with a timeout.
package git

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

const timeout = time.Minute

func run(ctx context.Context, repo string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", repo, "--no-optional-locks"}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

// Uncommitted lists the files with uncommitted changes, untracked ones included, as slash
// paths relative to the repo. It does not touch the index.
func Uncommitted(ctx context.Context, repo string) (map[string]bool, error) {
	out, err := run(ctx, repo, "status", "--porcelain=v1", "-z", "-uall")
	if err != nil {
		return nil, err
	}
	paths := map[string]bool{}
	entries := strings.Split(string(out), "\x00")
	for i := 0; i < len(entries); i++ {
		entry := entries[i]
		if len(entry) < 4 {
			continue
		}
		paths[entry[3:]] = true
		// A rename or copy is followed by the path it came from.
		if entry[0] == 'R' || entry[0] == 'C' {
			i++
			if i < len(entries) && entries[i] != "" {
				paths[entries[i]] = true
			}
		}
	}
	return paths, nil
}
