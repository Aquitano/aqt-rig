package upgrade

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/Aquitano/aqt-rig/internal/command"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/lock"
	"github.com/Aquitano/aqt-rig/internal/state"
)

// selfTool is aqt-rig as mise names it.
const selfTool = "github:Aquitano/aqt-rig"

const (
	// SelfLimit is how long an unattended install of aqt-rig may take per command.
	SelfLimit = 10 * time.Minute
	// SelfRetry is how long the timer's sync leaves a release alone after its install failed.
	SelfRetry = 24 * time.Hour
	// confirmWait is longer than --version needs, since a virus scanner may read a new binary first.
	confirmWait = time.Minute
)

// ErrNotMise is a running aqt-rig that is in none of the folders mise installed one into.
var ErrNotMise = errors.New("mise did not install this aqt-rig")

// Self installs releases of aqt-rig through mise, which checks each download.
type Self struct {
	Run command.Runner
	// Executable is the running binary, with links resolved.
	Executable string
	Store      state.Store
	// Limit is how long each mise call may take; zero is no limit.
	Limit time.Duration
}

type miseInstall struct {
	Version     string `json:"version"`
	InstallPath string `json:"install_path"`
	Installed   bool   `json:"installed"`
}

// Binary is where mise keeps the binary of release, and whether it is installed. The error is
// ErrNotMise when mise did not install the running one.
func (s Self) Binary(ctx context.Context, release string) (path string, installed bool, err error) {
	out, err := s.mise(ctx, "ls", "--json", selfTool)
	if errors.Is(err, command.ErrNotFound) {
		return "", false, ErrNotMise
	}
	if err != nil {
		return "", false, err
	}
	var installs []miseInstall
	if err := json.Unmarshal(out, &installs); err != nil {
		return "", false, fmt.Errorf("read mise ls: %w", err)
	}
	for _, i := range installs {
		root, err := filepath.EvalSymlinks(i.InstallPath)
		if err != nil {
			continue
		}
		inside, err := filepath.Rel(root, s.Executable)
		if err != nil || !filepath.IsLocal(inside) {
			continue
		}
		for _, wanted := range installs {
			if wanted.Installed && wanted.Version == release {
				path, err := filepath.EvalSymlinks(filepath.Join(wanted.InstallPath, inside))
				return path, err == nil, err
			}
		}
		return filepath.Join(filepath.Dir(root), release, inside), false, nil
	}
	return "", false, ErrNotMise
}

// Install installs release and returns its binary. mise makes it the global version only once the
// binary says it is that release, so a failure leaves the running one in use.
func (s Self) Install(ctx context.Context, release string) (path string, err error) {
	if release == "" || config.ReleaseVersion(release) != release {
		return "", fmt.Errorf("%q is not a release such as 0.6.1", release)
	}
	held, err := lock.Take(lockFile(s.Store))
	if err != nil {
		return "", err
	}
	defer func() { err = errors.Join(err, held.Release()) }()
	path, installed, err := s.Binary(ctx, release)
	if err != nil {
		return "", err
	}
	if !installed {
		if _, err := s.mise(ctx, "install", selfTool+"@"+release); err != nil {
			return "", err
		}
		if path, installed, err = s.Binary(ctx, release); err != nil {
			return "", err
		}
		if !installed {
			return "", fmt.Errorf("mise ls does not list aqt-rig %s after its install", release)
		}
	}
	asking, cancel := context.WithTimeout(ctx, confirmWait)
	defer cancel()
	found, err := ReleaseOf(asking, s.Run, path)
	if err != nil {
		return "", fmt.Errorf("the installed aqt-rig %s does not run: %w", release, err)
	}
	if found != release {
		return "", fmt.Errorf("%s is release %q, not %s", path, found, release)
	}
	_, err = s.mise(ctx, "use", "-g", "--pin", selfTool+"@"+release)
	return path, err
}

// mise runs mise, and shortens what it says when it fails to the cause.
func (s Self) mise(ctx context.Context, args ...string) ([]byte, error) {
	run := s.Run
	if s.Limit > 0 {
		run = bounded(run, s.Limit)
	}
	out, err := run(ctx, "mise", args...)
	if err != nil && !errors.Is(err, command.ErrNotFound) && ctx.Err() == nil {
		return nil, errors.New(failureMessage(err))
	}
	return out, err
}

// ReleaseOf asks the aqt-rig at path which release it is, and gives "" for a build that is none.
func ReleaseOf(ctx context.Context, run command.Runner, path string) (string, error) {
	out, err := run(ctx, path, "--version")
	return config.ReleaseVersion(strings.TrimPrefix(strings.TrimSpace(string(out)), "aqt-rig version ")), err
}

// Latest is the release GitHub calls the latest. mise is not asked, since it leaves out releases
// younger than its minimum_release_age, a day by default.
func Latest(ctx context.Context, client *http.Client) (string, error) {
	if client == nil {
		return "", errors.New("this build cannot ask GitHub for the latest release")
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, config.Releases+"/latest", nil)
	if err != nil {
		return "", err
	}
	asked := *client
	asked.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := asked.Do(req)
	if err != nil {
		return "", fmt.Errorf("ask GitHub for the latest release: %w", err)
	}
	_ = resp.Body.Close()
	release, ok := strings.CutPrefix(resp.Header.Get("Location"), config.Releases+"/tag/v")
	if !ok || release == "" || config.ReleaseVersion(release) != release {
		return "", fmt.Errorf("GitHub names no latest release at %s/latest: %s", config.Releases, resp.Status)
	}
	return release, nil
}
