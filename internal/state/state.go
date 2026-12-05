// Package state is what aqt-rig remembers per machine, in one folder under the home folder.
package state

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/Aquitano/aqt-rig/internal/lock"
	"github.com/Aquitano/aqt-rig/internal/report"
)

// State is the remembered result of earlier runs.
type State struct {
	// Links are the links apply made that still point where it made them point.
	Links []Link       `json:"links,omitempty"`
	Apply *ApplyResult `json:"apply,omitempty"`
	Sync  *SyncRecord  `json:"sync,omitempty"`
	// Upgrade is the last upgrade run that was not a dry run.
	Upgrade *UpgradeResult `json:"upgrade,omitempty"`
	// Skills is where the last apply linked skills from and into.
	Skills *SkillLayout `json:"skills,omitempty"`
	// Report is the last attempt to send the status to the URL machine.yaml names.
	Report *ReportResult `json:"report,omitempty"`
	// Extensions is the install of the repo's extensions, which is nil when none is installed.
	Extensions *Extensions `json:"extensions,omitempty"`
}

// Extensions is the commit whose extensions are installed, and the extensions that failed in
// their last run.
type Extensions struct {
	Commit string `json:"commit"`
	// Folder is the install's folder under the extensions folder. Each install gets a new one, so
	// the live install is never removed before the next one is in place.
	Folder string             `json:"folder"`
	Failed []ExtensionFailure `json:"failed,omitempty"`
}

// ExtensionFailure is an extension whose last run failed, after which command, and why.
type ExtensionFailure struct {
	Name  string       `json:"name"`
	Event report.Event `json:"event"`
	Error string       `json:"error"`
	At    time.Time    `json:"at"`
}

// ReportResult is when a report was sent, and why it failed; Error is empty when it arrived.
type ReportResult struct {
	At    time.Time `json:"at"`
	Error string    `json:"error,omitempty"`
}

// SkillLayout is the source and the agent folders the skill links of an apply used, as absolute
// paths, so the next apply can clean up folders and a source the config no longer names.
type SkillLayout struct {
	Source string   `json:"source"`
	Dirs   []string `json:"dirs"`
}

// Link is a link in the home folder that aqt-rig made. Both paths are absolute. Copy marks a copy
// aqt-rig made where Windows refused a file link, which it keeps in step with the source.
type Link struct {
	Path   string `json:"path"`
	Source string `json:"source"`
	Copy   bool   `json:"copy,omitempty"`
}

// LinkPaths are the home folder paths of the links apply made.
func (s State) LinkPaths() map[string]bool {
	paths := make(map[string]bool, len(s.Links))
	for _, link := range s.Links {
		paths[link.Path] = true
	}
	return paths
}

// ApplyResult is how the last apply ended.
type ApplyResult struct {
	At         time.Time `json:"at"`
	Unattended bool      `json:"unattended"`
	// Head is the commit the checkout was on, or empty when it is not a git checkout.
	Head string `json:"head,omitempty"`
	// Failed names what failed: steps, files, links, skills.
	Failed []string `json:"failed,omitempty"`
	// HeldBack lists the uncommitted files that made an unattended apply hold back.
	HeldBack []string `json:"held_back,omitempty"`
	// Waiting names the generated files that wait for values, which no commit may bring.
	Waiting []string `json:"waiting,omitempty"`
	// InTheWay lists the absolute paths of links and generated files the run left in the way.
	InTheWay []string `json:"in_the_way,omitempty"`
	// Error is why the run stopped before it finished.
	Error string `json:"error,omitempty"`
	// Stale is why an unattended apply held back on a lock file it could not build.
	Stale string `json:"stale,omitempty"`
}

// SyncState is how a sync ended. Never is a machine where sync has not run.
type SyncState string

const (
	SyncOK         SyncState = "ok"
	SyncOffline    SyncState = "offline"
	SyncConflict   SyncState = "conflict"
	SyncBlocked    SyncState = "blocked"
	SyncPushFailed SyncState = "push-failed"
	SyncError      SyncState = "error"
	SyncNever      SyncState = "never"
)

// ReasonCode says why a sync did not end ok.
type ReasonCode string

const (
	ReasonNotOnBranch ReasonCode = "not-on-branch"
	ReasonDetached    ReasonCode = "detached-head"
	ReasonNoUpstream  ReasonCode = "no-upstream"
	// ReasonInProgress is a merge, rebase, cherry-pick or revert left open in the checkout.
	ReasonInProgress  ReasonCode = "operation-in-progress"
	ReasonFetchFailed ReasonCode = "fetch-failed"
	ReasonConflict    ReasonCode = "conflict"
	// ReasonRefused is git refusing to update the checkout, such as a local file in the way.
	ReasonRefused    ReasonCode = "update-refused"
	ReasonPushFailed ReasonCode = "push-failed"
	// ReasonUnfinished is a run that did not finish: it was interrupted, or it was cut off and
	// never saved how it ended.
	ReasonUnfinished ReasonCode = "unfinished"
	// ReasonConfigInvalid is a config, machines.yaml included, that does not load, so apply could
	// not run.
	ReasonConfigInvalid ReasonCode = "config-invalid"
	// ReasonProfileUnknown is a profile the machine should use that the repo does not declare.
	ReasonProfileUnknown ReasonCode = "profile-unknown"
	ReasonUnexpected     ReasonCode = "unexpected"
)

// Reason is why a sync did not end ok. Message is git's own text where git refused.
type Reason struct {
	Code    ReasonCode `json:"code"`
	Message string     `json:"message"`
	Files   []string   `json:"files,omitempty"`
}

// WaitReason is why sync leaves a changed file for the owner.
type WaitReason string

const (
	// WaitCopied is a file of a skill the manifest lists as copied from another repo.
	WaitCopied WaitReason = "copied-skill"
	// WaitQuiet is a file of an own skill that changed within the quiet period.
	WaitQuiet WaitReason = "quiet"
	// WaitStaged is a file of an own skill that has something staged.
	WaitStaged WaitReason = "staged"
	// WaitOutside is a file outside the folders sync may commit.
	WaitOutside WaitReason = "outside-skills"
	// WaitNestedRepo is a file of an own skill that holds a git repository of its own, which
	// git would commit as a submodule entry without the files.
	WaitNestedRepo WaitReason = "nested-repo"
)

// Waiting is a changed file sync did not commit.
type Waiting struct {
	Path string     `json:"path"`
	Why  WaitReason `json:"why"`
}

// Commit is a commit sync made of one own skill. Hash is empty in a dry run.
type Commit struct {
	Skill string `json:"skill"`
	Hash  string `json:"hash,omitempty"`
}

// Update is how sync moved the checkout to what the remote has. Empty is no move.
type Update string

const (
	FastForward Update = "fast-forward"
	MergeCommit Update = "merge"
)

// SyncResult is one sync run.
type SyncResult struct {
	State     SyncState `json:"state"`
	Reason    *Reason   `json:"reason,omitempty"`
	At        time.Time `json:"at"`
	Committed []Commit  `json:"committed,omitempty"`
	Waiting   []Waiting `json:"waiting,omitempty"`
	Update    Update    `json:"update,omitempty"`
	// Incoming counts the commits the update brought in.
	Incoming int `json:"incoming,omitempty"`
	Pushed   int `json:"pushed,omitempty"`
	// Held counts the commits that touch more than own skills, which wait for the owner's push.
	Held int `json:"held,omitempty"`
	// HeldBy lists the files outside own skills those commits change.
	HeldBy []string `json:"held_by,omitempty"`
	// LocalOnly is a run in a repo without a remote, which neither fetches nor pushes.
	LocalOnly bool `json:"local_only,omitempty"`
	// Apply is what apply reported, when it ran.
	Apply *ApplyResult `json:"apply,omitempty"`
}

// SyncRecord is the last sync and the times status needs to judge it.
type SyncRecord struct {
	Last           SyncResult `json:"last"`
	FirstAttemptAt time.Time  `json:"first_attempt_at"`
	LastOKAt       time.Time  `json:"last_ok_at,omitzero"`
	// PushFailingSince is the first run of the current series of failed pushes.
	PushFailingSince time.Time `json:"push_failing_since,omitzero"`
	// HeldSince is the first run of the current series of runs whose push was held.
	HeldSince time.Time `json:"held_since,omitzero"`
}

// Start records a run that has begun as an error, so a run that is cut off never leaves an
// earlier ok behind. Record replaces it when the run ends.
func (r *SyncRecord) Start(at time.Time) {
	if r.FirstAttemptAt.IsZero() {
		r.FirstAttemptAt = at
	}
	r.Last = SyncResult{State: SyncError, At: at, Reason: &Reason{
		Code:    ReasonUnfinished,
		Message: "a sync started at " + at.Format(time.RFC3339) + " and has not finished; if none is running, it was cut off",
	}}
}

// Record saves how a run ended.
func (r *SyncRecord) Record(result SyncResult) {
	if r.FirstAttemptAt.IsZero() {
		r.FirstAttemptAt = result.At
	}
	if result.State == SyncOK {
		r.LastOKAt = result.At
	}
	if result.State != SyncPushFailed {
		r.PushFailingSince = time.Time{}
	} else if r.PushFailingSince.IsZero() {
		r.PushFailingSince = result.At
	}
	r.recordHeld(result)
	r.Last = result
}

func (r *SyncRecord) recordHeld(result SyncResult) {
	if result.Held > 0 {
		if r.HeldSince.IsZero() {
			r.HeldSince = result.At
		}
		return
	}
	switch result.State {
	case SyncOK, SyncPushFailed:
		r.HeldSince = time.Time{}
	case SyncOffline, SyncConflict, SyncBlocked, SyncError, SyncNever:
		// The run may have stopped before the push step, so it says nothing about the push.
	}
}

// UpgradeOutcome is what happened to one package manager in an upgrade run.
type UpgradeOutcome string

const (
	UpgradeRan     UpgradeOutcome = "ran"
	UpgradeSkipped UpgradeOutcome = "skipped"
	UpgradeFailed  UpgradeOutcome = "failed"
)

// UpgradeResult is one upgrade run.
type UpgradeResult struct {
	At       time.Time        `json:"at"`
	Managers []ManagerUpgrade `json:"managers"`
}

// ManagerUpgrade is what one package manager did. Message says why it was skipped or failed.
type ManagerUpgrade struct {
	Manager string         `json:"manager"`
	Outcome UpgradeOutcome `json:"outcome"`
	Message string         `json:"message,omitempty"`
	Changed []ToolChange   `json:"changed,omitempty"`
}

// ToolChange is a tool whose installed version changed. From is empty for a new tool and To
// for one that is gone.
type ToolChange struct {
	Tool string `json:"tool"`
	From string `json:"from"`
	To   string `json:"to"`
}

// Store is the state folder of one home folder.
type Store struct {
	dir string
}

// Open returns the store under home. Nothing is created until something is saved.
func Open(home string) Store {
	return Store{filepath.Join(home, ".local", "state", "aqt-rig")}
}

func (s Store) Dir() string { return s.dir }

func (s Store) file() string { return filepath.Join(s.dir, "state.json") }

// Load reads the state. A machine where aqt-rig never ran has an empty one.
func (s Store) Load() (State, error) {
	var st State
	data, err := os.ReadFile(s.file())
	if errors.Is(err, fs.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	return st, json.Unmarshal(data, &st)
}

// Update loads the state, changes it and saves it, while no other Update, in this process or
// another, can do the same.
func (s Store) Update(change func(*State)) (err error) {
	held, err := lock.Wait(filepath.Join(s.dir, "state.lock"))
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, held.Release()) }()
	st, err := s.Load()
	if err != nil {
		return err
	}
	change(&st)
	return s.Save(st)
}

// Save replaces the state.
func (s Store) Save(st State) error {
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return WriteFile(s.file(), append(data, '\n'))
}

// Base is the text a generated file rendered to last time, and whether there is one.
func (s Store) Base(name string) (string, bool, error) {
	data, err := os.ReadFile(s.basePath(name))
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return string(data), true, nil
}

// SetBase remembers what a generated file rendered to, which may hold secrets, and whether that
// rendering used a secret value.
func (s Store) SetBase(name, text string, secret bool) error {
	marker := s.secretPath(name)
	if secret {
		if err := WriteFile(marker, nil); err != nil {
			return err
		}
	}
	if err := WriteFile(s.basePath(name), []byte(text)); err != nil || secret {
		return err
	}
	if err := os.Remove(marker); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// BaseHeldSecret says whether the stored base of a generated file used a secret value.
func (s Store) BaseHeldSecret(name string) bool {
	_, err := os.Stat(s.secretPath(name))
	return err == nil
}

// CopyBase is the source as it was when the copy at path was last in step with it.
func (s Store) CopyBase(path string) ([]byte, bool, error) {
	data, err := os.ReadFile(s.copyPath(path))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	return data, err == nil, err
}

func (s Store) SetCopyBase(path string, data []byte) error {
	return WriteFile(s.copyPath(path), data)
}

func (s Store) RemoveCopyBase(path string) error {
	if err := os.Remove(s.copyPath(path)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func (s Store) copyPath(path string) string {
	sum := sha256.Sum256([]byte(filepath.Clean(path)))
	return filepath.Join(s.dir, "copies", hex.EncodeToString(sum[:]))
}

func (s Store) basePath(name string) string {
	return filepath.Join(s.dir, "bases", name)
}

func (s Store) secretPath(name string) string {
	return filepath.Join(s.dir, "secret-bases", name)
}

// WriteFile replaces a file atomically: it writes a temporary file beside it and renames that
// into place, so the file is never cut short. Missing folders are created with mode 0700, and
// the file has mode 0600.
func WriteFile(path string, data []byte) error {
	return write(path, data, false)
}

// ReplaceFile is WriteFile for a file that is the owner's: one that is replaced keeps its mode,
// so a script stays executable, and a new one gets 0600.
func ReplaceFile(path string, data []byte) error {
	return write(path, data, true)
}

func write(path string, data []byte, keepMode bool) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	temp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	_, writeErr := temp.Write(data)
	if info, err := os.Lstat(path); keepMode && writeErr == nil && err == nil && info.Mode().IsRegular() {
		writeErr = temp.Chmod(info.Mode().Perm())
	}
	closeErr := temp.Close()
	if err := errors.Join(writeErr, closeErr); err != nil {
		_ = os.Remove(temp.Name())
		return err
	}
	if err := os.Rename(temp.Name(), path); err != nil {
		_ = os.Remove(temp.Name())
		return err
	}
	return nil
}
