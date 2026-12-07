// Package timer schedules the job that keeps a machine in step without anyone watching: sync at
// the interval in rig.yaml. Linux gets a systemd user timer, macOS a launchd agent, Windows a
// Task Scheduler task. The job runs the binary that turned the timer on, by its absolute path,
// with the home folder and the repo.
package timer

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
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
	"github.com/Aquitano/aqt-rig/internal/lock"
	"github.com/Aquitano/aqt-rig/internal/status"
)

// DefaultName names the job aqt-rig-sync.
const DefaultName = "aqt-rig"

// Spec is what the job runs and how often.
type Spec struct {
	// Binary is the absolute path of aqt-rig.
	Binary    string
	Home      string
	Repo      string
	SyncEvery time.Duration
}

// ScheduledFlag marks the timer's sync, the only sync that also upgrades, and the timer's jobs
// run, the only one that runs whatever is due.
const ScheduledFlag = "scheduled"

// Entry is one of the two jobs the scheduler runs: sync, and the profile's jobs.
type Entry string

const (
	SyncEntry Entry = "sync"
	JobsEntry Entry = "jobs"
)

var entries = []Entry{SyncEntry, JobsEntry}

func (s Spec) args(e Entry) []string {
	args := []string{s.Binary, "--home", s.Home, "--repo", s.Repo}
	switch e {
	case SyncEntry:
		return append(args, "sync", "--"+ScheduledFlag)
	case JobsEntry:
		return append(args, "jobs", "run", "--"+ScheduledFlag)
	}
	return args
}

// Host is the machine the job is scheduled on.
type Host struct {
	OS   config.OS
	Home string
	// UID is the user launchd runs the agents for.
	UID int
	// SystemRoot is the Windows folder, where conhost.exe is.
	SystemRoot string
	// StateDir keeps the Task Scheduler definitions, which schtasks reads from a file.
	StateDir string
	// LingerDir has a file for each user whose systemd starts at boot rather than at login.
	LingerDir string
	// User is the account the job runs as.
	User string
	// OtherHome says Home is not the user's own, so the job gets a name of its own and never
	// replaces the user's. The first On stores its id in StateDir.
	OtherHome bool
}

// file is one file of the job's definition.
type file struct {
	path string
	data []byte
}

// backend is one operating system's scheduler.
type backend interface {
	files(job string, e Entry, spec Spec) []file
	registered(ctx context.Context, job string) (bool, error)
	// register loads a job whose files are written. loaded says the scheduler has a version
	// of it loaded already.
	register(ctx context.Context, job string, files []file, loaded bool) error
	// unregister unloads a job that is loaded or still has files.
	unregister(ctx context.Context, job string, loaded bool) error
	// removed runs after the files of a job are gone.
	removed(ctx context.Context) error
}

// Scheduler turns the jobs on and off and reads whether they are on.
type Scheduler struct {
	// name starts every job's name, and id ends it for a home that is not the user's own.
	name string
	id   string
	// named is false for another home's jobs that On has not named yet, and for another home on
	// Linux, which has none.
	named   bool
	backend backend
	linger  string
	// idFile is set for a home that is not the user's own.
	idFile string
}

var (
	validName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
	validID   = regexp.MustCompile(`^[0-9a-f]{16}$`)
)

// New returns the scheduler of host, which names its jobs name-sync and name-jobs. The jobs of a
// home that is not the user's own are name-sync-<id> and name-jobs-<id>, with a random id the
// first On stores in that home's state folder, so every spelling of the folder reads the same id.
// On Linux such a home has no jobs.
func New(name string, host Host, run command.Runner) (*Scheduler, error) {
	if !validName.MatchString(name) {
		return nil, fmt.Errorf("%q cannot name a scheduled job: use letters, digits, dots, dashes and underscores", name)
	}
	var b backend
	linger := ""
	switch host.OS {
	case config.Linux:
		b = systemd{run: run, dir: filepath.Join(host.Home, ".config", "systemd", "user")}
		if host.LingerDir != "" && host.User != "" && !host.OtherHome {
			linger = filepath.Join(host.LingerDir, host.User)
		}
	case config.Mac:
		b = launchd{run: run, dir: filepath.Join(host.Home, "Library", "LaunchAgents"), domain: fmt.Sprintf("gui/%d", host.UID)}
	case config.Windows:
		conhost := strings.TrimRight(host.SystemRoot, `\/`) + `\System32\conhost.exe`
		b = taskScheduler{run: run, dir: filepath.Join(host.StateDir, "timer"), conhost: conhost}
	default:
		return nil, fmt.Errorf("no scheduler for %s", host.OS)
	}
	s := &Scheduler{name: name, named: true, backend: b, linger: linger}
	switch {
	case !host.OtherHome:
		return s, nil
	case host.OS == config.Linux:
		// systemd loads user units only from the user's own home, so another home has no job,
		// whatever id a copy of it carries.
		s.named = false
		return s, nil
	}
	s.idFile = filepath.Join(host.StateDir, "timer", "job-id")
	id, err := readJobID(s.idFile)
	if err != nil {
		return nil, err
	}
	s.id, s.named = id, id != ""
	return s, nil
}

// jobName is the scheduler's name for an entry.
func (s *Scheduler) jobName(e Entry) string {
	name := s.name + "-" + string(e)
	if s.id != "" {
		name += "-" + s.id
	}
	return name
}

// readJobID is the id stored at path, or "" when there is none yet.
func readJobID(path string) (string, error) {
	data, err := os.ReadFile(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "", nil
	case err != nil:
		return "", err
	}
	id := string(bytes.TrimSpace(data))
	if !validID.MatchString(id) {
		return "", fmt.Errorf("%s holds no job id; remove it and run aqt-rig timer on again", path)
	}
	return id, nil
}

// Job is the scheduler's name for the sync job, or "" for another home's job that was never on.
func (s *Scheduler) Job() string {
	if !s.named {
		return ""
	}
	return s.jobName(SyncEntry)
}

// Jobs are the scheduler's names for the sync job and the jobs job, or none for another home's
// jobs that were never on.
func (s *Scheduler) Jobs() []string {
	if !s.named {
		return nil
	}
	names := make([]string, len(entries))
	for i, e := range entries {
		names[i] = s.jobName(e)
	}
	return names
}

// nameJob gives another home's job a random id and stores it before anything is scheduled under
// it. It holds a lock while it reads and writes, so two first runs at once agree on one id.
func (s *Scheduler) nameJob() (err error) {
	held, err := lock.Wait(s.idFile + ".lock")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, held.Release()) }()
	id, err := readJobID(s.idFile)
	if err == nil && id == "" {
		id, err = storeNewJobID(s.idFile)
	}
	if err != nil {
		return err
	}
	s.id, s.named = id, true
	return nil
}

// storeNewJobID writes 16 random hex digits to path through a temporary file, so a reader never
// sees half of them.
func storeNewJobID(path string) (string, error) {
	random := make([]byte, 8)
	if _, err := rand.Read(random); err != nil {
		return "", err
	}
	id := hex.EncodeToString(random)
	draft, err := os.CreateTemp(filepath.Dir(path), "job-id-*")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.Remove(draft.Name()) }()
	_, err = draft.WriteString(id + "\n")
	if err := errors.Join(err, draft.Close()); err != nil {
		return "", err
	}
	return id, os.Rename(draft.Name(), path)
}

// On writes each job's definition and registers it, replacing a loaded version, so the
// scheduler runs what the files say however an earlier On ended.
func (s *Scheduler) On(ctx context.Context, spec Spec) error {
	if !s.named && s.idFile == "" {
		return errors.New("systemd runs no timer for a home that is not your own")
	}
	if !s.named {
		if err := s.nameJob(); err != nil {
			return err
		}
	}
	for _, e := range entries {
		job := s.jobName(e)
		files := s.backend.files(job, e, spec)
		loaded, err := s.backend.registered(ctx, job)
		if err != nil {
			return err
		}
		for _, f := range files {
			if err := write(f); err != nil {
				return err
			}
		}
		if err := s.backend.register(ctx, job, files, loaded); err != nil {
			return fmt.Errorf("schedule %s: %w", job, err)
		}
	}
	return nil
}

// Off removes the jobs and their files and says whether that changed anything. A job that does
// not exist is fine.
func (s *Scheduler) Off(ctx context.Context) (bool, error) {
	if !s.named {
		return false, nil
	}
	changed, removed := false, false
	for _, e := range entries {
		job := s.jobName(e)
		loaded, err := s.backend.registered(ctx, job)
		if err != nil {
			return false, err
		}
		files := s.backend.files(job, e, Spec{})
		if loaded || present(files) {
			if err := s.backend.unregister(ctx, job, loaded); err != nil {
				return false, fmt.Errorf("remove %s: %w", job, err)
			}
		}
		for _, f := range files {
			err := os.Remove(f.path)
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				return false, err
			}
			removed = removed || err == nil
		}
		changed = changed || loaded
	}
	if removed {
		return true, s.backend.removed(ctx)
	}
	return changed, nil
}

// State is off when the sync job is not scheduled, outdated when the jobs job is not, or either's
// files differ from what On(want) would write, and on otherwise. A nil want is not compared.
func (s *Scheduler) State(ctx context.Context, want *Spec) (status.TimerState, error) {
	if !s.named {
		return status.TimerOff, nil
	}
	for _, e := range entries {
		job := s.jobName(e)
		loaded, err := s.backend.registered(ctx, job)
		switch {
		case err != nil:
			return status.TimerUnknown, err
		case !loaded && e == SyncEntry:
			return status.TimerOff, nil
		case !loaded, want != nil && !written(s.backend.files(job, e, *want)):
			return status.TimerOutdated, nil
		}
	}
	return status.TimerOn, nil
}

// Linger says whether systemd starts the user's timers at boot, so the job runs without a
// login. It is nil off Linux and when that cannot be told.
func (s *Scheduler) Linger() *bool {
	if s.linger == "" {
		return nil
	}
	_, err := os.Stat(s.linger)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	on := err == nil
	return &on
}

// written says whether each file holds exactly its data.
func written(files []file) bool {
	for _, f := range files {
		data, err := os.ReadFile(f.path)
		if err != nil || !bytes.Equal(data, f.data) {
			return false
		}
	}
	return true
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
