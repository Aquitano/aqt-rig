package worker

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log"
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
	return gitInput(ctx, repo, "", args...)
}

func gitInput(ctx context.Context, repo, input string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = repo
	cmd.Env = command.WithEnv(os.Environ(), map[string]string{"GIT_TERMINAL_PROMPT": "0"})
	cmd.Stdin = strings.NewReader(input)
	var out bytes.Buffer
	cmd.Stdout = &out
	var stderr gitDiagnostic
	cmd.Stderr = &stderr
	if err := command.Exec(ctx, cmd); err != nil {
		return "", command.NewError("git", args, stderr.text.String(), err)
	}
	return strings.TrimSpace(out.String()), nil
}

// Both workers check this marker on startup. A job can outlive a worker that was killed.
const activeMarker = ".aqt-rig-active"

func createJobFolder(jobs string) (string, error) {
	if err := os.MkdirAll(jobs, 0o700); err != nil {
		return "", fmt.Errorf("create the folder of job folders: %w", err)
	}
	temp, err := os.MkdirTemp(jobs, "job-")
	if err != nil {
		return "", fmt.Errorf("create the job folder: %w", err)
	}
	if err := os.WriteFile(filepath.Join(temp, activeMarker), nil, 0o600); err != nil {
		return "", errors.Join(fmt.Errorf("mark the job folder active: %w", err), removeJobFolder(temp))
	}
	return temp, nil
}

// inCheckout runs run in a clone that borrows the project's objects, so the config, refs, index and
// hooks the job writes stay in the job folder.
func inCheckout(ctx context.Context, jobs string, p project, job *assignment, run func(string) error) (err error) {
	if _, err := git(ctx, p.Repo, "cat-file", "-e", job.Commit+"^{commit}"); err != nil {
		if !p.Fetch {
			return fmt.Errorf("commit %s unavailable and fetch disabled: %w", job.Commit, err)
		}
		if _, err := git(ctx, p.Repo, "fetch", "--no-tags", "origin", job.Commit); err != nil {
			return fmt.Errorf("fetch commit: %w", err)
		}
	}
	temp, err := createJobFolder(jobs)
	if err != nil {
		return err
	}
	defer func() {
		if cleanup := removeJobFolder(temp); cleanup != nil {
			log.Print(cleanup)
			err = errors.Join(err, cleanup)
		}
	}()
	root, err := filepath.EvalSymlinks(temp)
	if err != nil {
		return err
	}
	work, empty := filepath.Join(root, "work"), filepath.Join(root, "empty")
	if err := os.Mkdir(empty, 0o700); err != nil {
		return err
	}
	noHooks := "core.hooksPath=" + filepath.ToSlash(empty)
	if _, err := git(ctx, root, "-c", noHooks, "clone", "--quiet", "--shared", "--no-checkout", "--template="+filepath.ToSlash(empty), p.Repo, work); err != nil {
		return fmt.Errorf("clone the repository: %w", err)
	}
	if err := pointOriginUpstream(ctx, p.Repo, work, noHooks); err != nil {
		return err
	}
	if _, err := git(ctx, work, "-c", noHooks, "checkout", "--quiet", "--force", "--detach", "--no-recurse-submodules", job.Commit); err != nil {
		return fmt.Errorf("check out commit: %w", err)
	}
	if len(job.Patch) > 0 {
		patch := filepath.Join(root, "changes.patch")
		if err := os.WriteFile(patch, job.Patch, 0o600); err != nil {
			return fmt.Errorf("save patch: %w", err)
		}
		job.Patch = nil
		if _, err := git(ctx, work, "-c", noHooks, "apply", "--binary", "--whitespace=nowarn", patch); err != nil {
			return fmt.Errorf("apply patch: %w", err)
		}
	}
	return run(work)
}

// pointOriginUpstream gives the clone the origin of the repository instead of the repository
// itself, so a fetch or a relative submodule URL reaches the project, and a push cannot reach the
// worker's checkout. The clone's origin/* refs are the repository's own, as its last fetch left
// them, rather than the repository's local branches, which clone records there. A repository
// without origin leaves the clone without one.
func pointOriginUpstream(ctx context.Context, repo, work, noHooks string) error {
	upstream, err := git(ctx, repo, "remote", "get-url", "origin")
	var failed *command.Error
	switch {
	case errors.As(err, &failed) && failed.Code == 2:
		_, err = git(ctx, work, "-c", noHooks, "remote", "remove", "origin")
	case err == nil:
		err = trackUpstream(ctx, repo, work, noHooks, fromRepo(repo, upstream))
	}
	if err != nil {
		return fmt.Errorf("set the origin of the clone: %w", err)
	}
	return nil
}

func trackUpstream(ctx context.Context, repo, work, noHooks, upstream string) error {
	// A refname may hold Unicode spaces, and git trims the output, so each field ends in a NUL.
	refs, err := git(ctx, repo, "for-each-ref", "--format=%(objectname)%00%(refname)%00%(symref)%00", "refs/remotes/origin/")
	if err != nil {
		return err
	}
	var create strings.Builder
	var links [][]string
	for line := range strings.Lines(refs) {
		fields := strings.Split(line, "\x00")
		if len(fields) < 3 {
			continue
		}
		if fields[2] == "" {
			fmt.Fprintf(&create, "create %s %s\n", fields[1], fields[0])
		} else {
			links = append(links, fields[1:3])
		}
	}
	if _, err := git(ctx, work, "-c", noHooks, "remote", "remove", "origin"); err != nil {
		return err
	}
	if _, err := git(ctx, work, "remote", "add", "origin", upstream); err != nil {
		return err
	}
	if _, err := gitInput(ctx, work, create.String(), "-c", noHooks, "update-ref", "--stdin"); err != nil {
		return err
	}
	for _, link := range links {
		if _, err := git(ctx, work, "-c", noHooks, "symbolic-ref", link[0], link[1]); err != nil {
			return err
		}
	}
	return nil
}

// fromRepo makes a relative local path, which Git reads against repo, absolute. Git takes a URL
// whose first colon comes before its first slash for a URL or scp-style host:path.
func fromRepo(repo, url string) string {
	colon, slash := strings.IndexByte(url, ':'), strings.IndexByte(url, '/')
	if (colon >= 0 && (slash < 0 || colon < slash)) || filepath.IsAbs(url) {
		return url
	}
	return filepath.Join(repo, url)
}

// removeJobFolder removes dir, also when the job left read-only files or folders in it, as a Go
// module cache is.
func removeJobFolder(dir string) error {
	if os.RemoveAll(dir) == nil {
		return nil
	}
	if root, err := os.OpenRoot(dir); err == nil {
		_ = fs.WalkDir(root.FS(), ".", func(path string, entry fs.DirEntry, _ error) error {
			switch {
			case entry == nil:
			case entry.IsDir():
				_ = root.Chmod(path, 0o700)
			case entry.Type().IsRegular():
				_ = root.Chmod(path, 0o600)
			}
			return nil
		})
		_ = root.Close()
	}
	if err := os.RemoveAll(dir); err != nil {
		return fmt.Errorf("remove the job folder: %w", err)
	}
	return nil
}
