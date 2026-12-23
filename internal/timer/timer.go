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

// ScheduledFlag marks the timer's sync, the only sync that also upgrades.
const ScheduledFlag = "scheduled"

func (s Spec) args() []string {
	return []string{s.Binary, "--home", s.Home, "--repo", s.Repo, "sync", "--" + ScheduledFlag}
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
	files(job string, spec Spec) []file
	registered(ctx context.Context, job string) (bool, error)
	// register loads a job whose files are written. loaded says the scheduler has a version
	// of it loaded already.
	register(ctx context.Context, job string, files []file, loaded bool) error
	// unregister unloads a job that is loaded or still has files.
	unregister(ctx context.Context, job string, loaded bool) error
	// removed runs after the files of a job are gone.
	removed(ctx context.Context) error
	// binary reads the binary the job's files on disk run, or "" when they name none.
	binary(job string) string
}

// Scheduler turns the job on and off and reads whether it is on.
type Scheduler struct {
	// job is "" for another home's job that On has not named yet.
	job     string
	base    string
	backend backend
	linger  string
	// idFile is set for a home that is not the user's own.
	idFile string
}

var (
	validName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
	validID   = regexp.MustCompile(`^[0-9a-f]{16}$`)
)

// New returns the scheduler of host, which names its job name-sync. The job of a home that is not
// the user's own is name-sync-<id>, with a random id the first On stores in that home's state
// folder, so every spelling of the folder reads the same id. On Linux such a home has no job.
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
	s := &Scheduler{job: name + "-sync", base: name + "-sync", backend: b, linger: linger}
	switch {
	case !host.OtherHome:
		return s, nil
	case host.OS == config.Linux:
		// systemd loads user units only from the user's own home, so another home has no job,
		// whatever id a copy of it carries.
		s.job = ""
		return s, nil
	}
	s.idFile = filepath.Join(host.StateDir, "timer", "job-id")
	id, err := readJobID(s.idFile)
	if err != nil {
		return nil, err
	}
	s.job = ""
	if id != "" {
		s.job = s.base + "-" + id
	}
	return s, nil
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

// Job is the scheduler's name for the job, or "" for another home's job that was never on.
func (s *Scheduler) Job() string {
	return s.job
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
	s.job = s.base + "-" + id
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

// On writes the job's definition and registers it, replacing a loaded version, so the
// scheduler runs what the files say however an earlier On ended. When a loaded job could not be
// replaced, the files get their old text back, so State does not call the job this one.
func (s *Scheduler) On(ctx context.Context, spec Spec) error {
	if s.job == "" && s.idFile == "" {
		return errors.New("systemd runs no timer for a home that is not your own")
	}
	if s.job == "" {
		if err := s.nameJob(); err != nil {
			return err
		}
	}
	files := s.backend.files(s.job, spec)
	loaded, err := s.backend.registered(ctx, s.job)
	if err != nil {
		return err
	}
	var before []file
	for _, f := range files {
		if data, err := os.ReadFile(f.path); err == nil {
			before = append(before, file{f.path, data})
		}
		if err := write(f); err != nil {
			return errors.Join(err, restore(before))
		}
	}
	if err := s.backend.register(ctx, s.job, files, loaded); err != nil {
		err = fmt.Errorf("schedule %s: %w", s.job, err)
		if loaded {
			err = errors.Join(err, restore(before))
		}
		return err
	}
	return nil
}

func restore(files []file) error {
	var err error
	for _, f := range files {
		err = errors.Join(err, write(f))
	}
	return err
}

// Off removes the job and its files and says whether that changed anything. A job that does
// not exist is fine.
func (s *Scheduler) Off(ctx context.Context) (bool, error) {
	if s.job == "" {
		return false, nil
	}
	loaded, err := s.backend.registered(ctx, s.job)
	if err != nil {
		return false, err
	}
	files := s.backend.files(s.job, Spec{})
	if loaded || present(files) {
		if err := s.backend.unregister(ctx, s.job, loaded); err != nil {
			return false, fmt.Errorf("remove %s: %w", s.job, err)
		}
	}
	removed := false
	for _, f := range files {
		err := os.Remove(f.path)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return false, err
		}
		removed = removed || err == nil
	}
	if removed {
		return true, s.backend.removed(ctx)
	}
	return loaded, nil
}

// State is off when the job is not scheduled, outdated when it is but its files differ from
// what On(want) would write, and on otherwise. A nil want is not compared.
func (s *Scheduler) State(ctx context.Context, want *Spec) (status.TimerState, error) {
	if s.job == "" {
		return status.TimerOff, nil
	}
	loaded, err := s.backend.registered(ctx, s.job)
	switch {
	case err != nil:
		return status.TimerUnknown, err
	case !loaded:
		return status.TimerOff, nil
	case want != nil && !written(s.backend.files(s.job, *want)):
		return status.TimerOutdated, nil
	}
	return status.TimerOn, nil
}

// OtherBinary is the binary the job runs when the job is on and its files differ from what
// On(want) would write only in that binary, and "" otherwise, also for a job the owner edited.
func (s *Scheduler) OtherBinary(ctx context.Context, want Spec) (string, error) {
	if s.job == "" {
		return "", nil
	}
	loaded, err := s.backend.registered(ctx, s.job)
	if err != nil || !loaded {
		return "", err
	}
	found := want
	found.Binary = s.backend.binary(s.job)
	if found.Binary == "" || found.Binary == want.Binary || !written(s.backend.files(s.job, found)) {
		return "", nil
	}
	return found.Binary, nil
}

// Overridden says whether systemd runs the job with another command than its unit file names, as a
// drop-in that replaces ExecStart makes it. Such a job keeps its command when On writes the file.
func (s *Scheduler) Overridden(ctx context.Context, spec Spec) (bool, error) {
	b, ok := s.backend.(systemd)
	if !ok || s.job == "" {
		return false, nil
	}
	spec.Binary = b.binary(s.job)
	if !written(b.files(s.job, spec)) {
		return false, nil
	}
	return b.overridden(ctx, s.job, spec)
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
