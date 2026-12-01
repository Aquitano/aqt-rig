// Package timer schedules the two jobs that keep a machine in step without anyone watching:
// sync at the interval in rig.yaml, and upgrade daily or weekly. Linux gets systemd user
// timers, macOS launchd agents, Windows Task Scheduler tasks. Each job runs the binary that
// turned the timer on, by its absolute path, with the home folder and the repo.
package timer

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Aquitano/aqt-rig/internal/command"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/status"
)

// DefaultName names the jobs aqt-rig-sync and aqt-rig-upgrade.
const DefaultName = "aqt-rig"

// Job is what a scheduled job runs.
type Job string

const (
	Sync    Job = "sync"
	Upgrade Job = "upgrade"
)

var jobs = []Job{Sync, Upgrade}

// Spec is what the jobs run and how often.
type Spec struct {
	// Binary is the absolute path of aqt-rig.
	Binary       string
	Home         string
	Repo         string
	SyncEvery    time.Duration
	UpgradeEvery config.Period
}

func (s Spec) args(job Job) []string {
	return []string{s.Binary, "--home", s.Home, "--repo", s.Repo, string(job)}
}

// Host is the machine the jobs are scheduled on.
type Host struct {
	OS   config.OS
	Home string
	// UID is the user launchd runs the agents for.
	UID int
	// SystemRoot is the Windows folder, where conhost.exe is.
	SystemRoot string
	// StateDir keeps the Task Scheduler definitions, so a second `timer on` can tell they
	// did not change.
	StateDir string
}

// file is one file of a job's definition.
type file struct {
	path string
	data []byte
}

// backend is one operating system's scheduler.
type backend interface {
	files(job string, spec Spec, kind Job) []file
	registered(ctx context.Context, job string) (bool, error)
	// register loads a job whose files are written. loaded says the scheduler has an older
	// version of it.
	register(ctx context.Context, job string, files []file, loaded bool) error
	// unregister unloads a job that is loaded or still has files.
	unregister(ctx context.Context, job string, loaded bool) error
	// removed runs after the files of a job are gone.
	removed(ctx context.Context) error
}

// Scheduler turns the two jobs on and off and reads whether they are on.
type Scheduler struct {
	name    string
	backend backend
}

var validName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// New returns the scheduler of host, which names its jobs name-sync and name-upgrade.
func New(name string, host Host, run command.Runner) (*Scheduler, error) {
	if !validName.MatchString(name) {
		return nil, fmt.Errorf("%q cannot name a scheduled job: use letters, digits, dots, dashes and underscores", name)
	}
	var b backend
	switch host.OS {
	case config.Linux:
		b = systemd{run: run, dir: filepath.Join(host.Home, ".config", "systemd", "user")}
	case config.Mac:
		b = launchd{run: run, dir: filepath.Join(host.Home, "Library", "LaunchAgents"), domain: fmt.Sprintf("gui/%d", host.UID)}
	case config.Windows:
		conhost := strings.TrimRight(host.SystemRoot, `\/`) + `\System32\conhost.exe`
		b = taskScheduler{run: run, dir: filepath.Join(host.StateDir, "timer"), conhost: conhost}
	default:
		return nil, fmt.Errorf("no scheduler for %s", host.OS)
	}
	return &Scheduler{name: name, backend: b}, nil
}

// Names are the names of the jobs.
func (s *Scheduler) Names() []string {
	names := make([]string, 0, len(jobs))
	for _, kind := range jobs {
		names = append(names, s.job(kind))
	}
	return names
}

func (s *Scheduler) job(kind Job) string {
	return s.name + "-" + string(kind)
}

// Change says whether turning a job on or off changed anything.
type Change struct {
	Job     string
	Changed bool
}

// On schedules both jobs. A job whose definition is unchanged and loaded is left alone, so a
// second run changes nothing.
func (s *Scheduler) On(ctx context.Context, spec Spec) ([]Change, error) {
	var changes []Change
	for _, kind := range jobs {
		job := s.job(kind)
		files := s.backend.files(job, spec, kind)
		loaded, err := s.backend.registered(ctx, job)
		if err != nil {
			return changes, err
		}
		previous, err := onDisk(files)
		if err != nil {
			return changes, err
		}
		if loaded && unchanged(previous, files) {
			changes = append(changes, Change{Job: job})
			continue
		}
		for _, f := range files {
			if err := write(f); err != nil {
				return changes, err
			}
		}
		if err := s.backend.register(ctx, job, files, loaded); err != nil {
			// The old definition goes back, so the next On sees a change and registers again.
			return changes, errors.Join(fmt.Errorf("schedule %s: %w", job, err), restore(previous))
		}
		changes = append(changes, Change{Job: job, Changed: true})
	}
	return changes, nil
}

// Off removes both jobs and their files. Jobs that do not exist are fine.
func (s *Scheduler) Off(ctx context.Context) ([]Change, error) {
	var changes []Change
	removed := false
	for _, kind := range jobs {
		job := s.job(kind)
		loaded, err := s.backend.registered(ctx, job)
		if err != nil {
			return changes, err
		}
		files := s.backend.files(job, Spec{}, kind)
		if loaded || present(files) {
			if err := s.backend.unregister(ctx, job, loaded); err != nil {
				return changes, fmt.Errorf("remove %s: %w", job, err)
			}
		}
		gone := false
		for _, f := range files {
			err := os.Remove(f.path)
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				return changes, err
			}
			gone = gone || err == nil
		}
		removed = removed || gone
		changes = append(changes, Change{Job: job, Changed: loaded || gone})
	}
	if removed {
		return changes, s.backend.removed(ctx)
	}
	return changes, nil
}

// State is on when both jobs are scheduled and off when neither is.
func (s *Scheduler) State(ctx context.Context) (status.TimerState, error) {
	var on []string
	for _, kind := range jobs {
		loaded, err := s.backend.registered(ctx, s.job(kind))
		if err != nil {
			return status.TimerUnknown, err
		}
		if loaded {
			on = append(on, s.job(kind))
		}
	}
	switch len(on) {
	case 0:
		return status.TimerOff, nil
	case len(jobs):
		return status.TimerOn, nil
	}
	return status.TimerUnknown, fmt.Errorf("only %s is scheduled; aqt-rig timer on schedules both jobs", on[0])
}

var _ status.Scheduler = (*Scheduler)(nil)

// onDisk reads the files as they are now. A missing file has no data.
func onDisk(files []file) ([]file, error) {
	found := make([]file, 0, len(files))
	for _, f := range files {
		data, err := os.ReadFile(f.path)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		found = append(found, file{f.path, data})
	}
	return found, nil
}

func unchanged(previous, files []file) bool {
	for i, f := range files {
		if previous[i].data == nil || !bytes.Equal(previous[i].data, f.data) {
			return false
		}
	}
	return true
}

func restore(previous []file) error {
	var errs []error
	for _, f := range previous {
		if f.data != nil {
			errs = append(errs, write(f))
		} else if err := os.Remove(f.path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func present(files []file) bool {
	for _, f := range files {
		if _, err := os.Stat(f.path); err == nil {
			return true
		}
	}
	return false
}

func write(f file) error {
	if err := os.MkdirAll(filepath.Dir(f.path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(f.path, f.data, 0o600)
}

// exists reads the answer of a command that exits 0 when a job exists and with one of the
// missing codes when the scheduler knows no such job. Anything else means the scheduler could
// not be asked.
func exists(err error, missing ...int) (bool, error) {
	var failed *command.Error
	switch {
	case err == nil:
		return true, nil
	case errors.As(err, &failed) && slices.Contains(missing, failed.Code):
		return false, nil
	}
	return false, err
}
