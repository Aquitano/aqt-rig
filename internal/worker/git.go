package worker

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/Aquitano/aqt-rig/internal/command"
)

var (
	commitID = regexp.MustCompile(`^([[:xdigit:]]{40}|[[:xdigit:]]{64})$`)
	jobID    = regexp.MustCompile(`^[[:xdigit:]]{8}-[[:xdigit:]]{4}-[[:xdigit:]]{4}-[[:xdigit:]]{4}-[[:xdigit:]]{12}$`)
)

type gitDiagnostic struct{ text strings.Builder }

func (d *gitDiagnostic) Write(p []byte) (int, error) {
	_, _ = d.text.Write(p[:min(len(p), 4096-d.text.Len())])
	return len(p), nil
}

func git(ctx context.Context, repo string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = repo
	cmd.Env = command.WithEnv(os.Environ(), map[string]string{"GIT_TERMINAL_PROMPT": "0"})
	var out bytes.Buffer
	if len(args) >= 2 && (args[0] == "rev-parse" || args[0] == "worktree" && args[1] == "list") {
		cmd.Stdout = &out
	}
	var stderr gitDiagnostic
	cmd.Stderr = &stderr
	if err := command.Exec(ctx, cmd); err != nil {
		return "", command.NewError("git", args, stderr.text.String(), err)
	}
	return strings.TrimSpace(out.String()), nil
}

func inWorktree(ctx context.Context, p project, job *assignment, run func(string) error) (err error) {
	if _, err := git(ctx, p.Repo, "cat-file", "-e", job.Commit+"^{commit}"); err != nil {
		if !p.Fetch {
			return fmt.Errorf("commit %s unavailable and fetch disabled: %w", job.Commit, err)
		}
		if _, err := git(ctx, p.Repo, "fetch", "--no-tags", "origin", job.Commit); err != nil {
			return fmt.Errorf("fetch commit: %w", err)
		}
	}
	temp, err := os.MkdirTemp("", "argus-job-")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(temp)) }()
	root, err := filepath.EvalSymlinks(temp)
	if err != nil {
		return err
	}
	work, hooks := filepath.Join(root, "work"), filepath.Join(root, "hooks")
	if err := os.Mkdir(hooks, 0o700); err != nil {
		return err
	}
	added := false
	defer func() {
		err = errors.Join(err, removeWorktree(context.WithoutCancel(ctx), p.Repo, work, added))
	}()
	noHooks := "core.hooksPath=" + filepath.ToSlash(hooks)
	// Git killed while it registers a worktree can leave an entry that fails every later
	// worktree command in the repo, so a cancel interrupts only the checkout.
	if _, err := git(context.WithoutCancel(ctx), p.Repo, "-c", noHooks, "worktree", "add", "--detach", "--no-checkout", work, job.Commit); err != nil {
		return fmt.Errorf("add worktree: %w", err)
	}
	added = true
	if _, err := git(ctx, work, "-c", noHooks, "reset", "--hard", "--quiet", "--no-recurse-submodules"); err != nil {
		return fmt.Errorf("check out commit: %w", err)
	}
	if len(job.Patch) > 0 {
		patch := filepath.Join(root, "changes.patch")
		if err := os.WriteFile(patch, job.Patch, 0o600); err != nil {
			return fmt.Errorf("save patch: %w", err)
		}
		job.Patch = nil
		if _, err := git(ctx, work, "apply", "--binary", "--whitespace=nowarn", patch); err != nil {
			return fmt.Errorf("apply patch: %w", err)
		}
	}
	return run(work)
}

func removeWorktree(ctx context.Context, repo, path string, added bool) error {
	if err := os.RemoveAll(path); err != nil || !added {
		return err
	}
	_, err := git(ctx, repo, "worktree", "remove", "--force", "--force", path)
	return err
}
