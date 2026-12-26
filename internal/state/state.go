// Package state is what aqt-rig remembers per machine, in one folder under the home folder.
package state

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Aquitano/aqt-rig/internal/lock"
	"github.com/Aquitano/aqt-rig/internal/report"
)

// ErrRollbackHold stops a run that would undo a rollback of a later release, which leaves a marker until
// its resume command ends it. This release has neither command.
var ErrRollbackHold = errors.New("a rollback hold stops this run; end it with aqt-rig resume in the release that rolled back, since this one has no resume")

// State is the remembered result of earlier runs.
type State struct {
	// Links are the links apply made that still point where it made them point.
	Links []Link       `json:"links,omitempty"`
	Apply *ApplyResult `json:"apply,omitempty"`
	Sync  *SyncRecord  `json:"sync,omitempty"`
	// Upgrade is the last upgrade run that was not a dry run.
	Upgrade *UpgradeResult `json:"upgrade,omitempty"`
	// SelfUpgrade is the last install of an aqt-rig release the timer's sync tried, while it failed.
	SelfUpgrade *SelfUpgradeFailure `json:"self_upgrade,omitempty"`
	// Skills is where a release before 0.8 linked skills from and into. apply adopts the skill links
	// it shows once, and then drops it.
	Skills *SkillLayout `json:"skills,omitempty"`
	// SkillLinks are the links apply made in agents' skills folders.
	SkillLinks []Link `json:"skill_links,omitempty"`
	// Report is the last attempt to send the status to the URL machine.yaml names.
	Report *ReportResult `json:"report,omitempty"`
	// Extensions is the install of the repo's extensions, which is nil when none is installed.
	Extensions *Extensions `json:"extensions,omitempty"`
	// Unchanged is, by step name, the hash an unchanged() check found when the step last
	// succeeded.
	Unchanged map[string]string `json:"unchanged,omitempty"`
	// Installed are the steps with an undo whose run aqt-rig ran here, in the order it first ran
	// them.
	Installed []InstalledStep `json:"installed,omitempty"`
}

// InstalledStep is a step whose run aqt-rig ran here and succeeded, with the undo it declares as
// built for this machine and the profile that declared it. The undo runs once the step is no
// longer declared for the machine. Run, Undo and Env tell whether a step of another name in the
// same profile, or of the same name in another profile, is the same step.
type InstalledStep struct {
	Name    string  `json:"name"`
	Profile string  `json:"profile"`
	Run     Command `json:"run"`
	Undo    Command `json:"undo"`
	// Check is the step's check when its text is all it reads, which tells after a failed undo
	// whether what the step installed is already gone; nil for an unchanged() or script() check.
	Check *Command          `json:"check,omitempty"`
	Env   map[string]string `json:"env,omitempty"`
	// Released says the machine left the record's profile and the step did not move to the new
	// one, so its undo is owed. Such a record never moves, however a step changes later.
	Released bool `json:"released,omitempty"`
}

// Command is a command as rig.ts built it: its kind, such as shell or script, and its text.
type Command struct {
	Kind string `json:"kind"`
	Arg  string `json:"arg"`
}

// Extensions is the commit whose extensions are installed, and the extensions that failed in
// their last run.
type Extensions struct {
	Commit string `json:"commit"`
	// Folder is the install's folder under the extensions folder. Each install gets a new one, so
	// the live install is never removed before the next one is in place.
	Folder string `json:"folder"`
	// Files names the content of the installed files, so a commit that changes none keeps the install.
	Files  string             `json:"files,omitempty"`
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

// SkillLayout is the source and the agent folders the skill links of an apply before 0.8 used, as
// absolute paths.
type SkillLayout struct {
	Source string   `json:"source"`
	Dirs   []string `json:"dirs"`
}

// Link is a link in the home folder that aqt-rig made. Every path is absolute. MovedTo is where
// the real file or folder that was there went, which removing the link moves back.
type Link struct {
	Path    string `json:"path"`
	Source  string `json:"source"`
	MovedTo string `json:"moved_to,omitempty"`
}

// ApplyResult is how the last apply ended.
type ApplyResult struct {
	StartedAt  time.Time `json:"started_at,omitzero"`
	At         time.Time `json:"at"`
	Unattended bool      `json:"unattended"`
	// Head is the commit the checkout was on, or empty when it is not a git checkout.
	Head string `json:"head,omitempty"`
	// Repo is the real path of the checkout when the run started, empty when it could not be
	// resolved, so a status of another checkout, or of one an alias leads to later, leaves
	// Changes out.
	Repo string `json:"repo,omitempty"`
	// Changes is what the run changed on the machine.
	Changes Changes `json:"changes,omitzero"`
	// Failed names what failed: steps, files, links, skills.
	Failed []string `json:"failed,omitempty"`
	// HeldBack lists the inputs, not what HEAD holds, that made an unattended apply hold back.
	HeldBack []string `json:"held_back,omitempty"`
	// HeldBackSince is the first run of the current series of runs that held back.
	HeldBackSince time.Time `json:"held_back_since,omitzero"`
	// Waiting names the generated files that wait for values, which no commit may bring.
	Waiting []string `json:"waiting,omitempty"`
	// InTheWay lists the absolute paths of links and generated files the run left in the way.
	InTheWay []string `json:"in_the_way,omitempty"`
	// UndoWaiting names the released steps whose undo an unattended run left for apply run by
	// hand. It is not a reason for sync to apply again.
	UndoWaiting []string `json:"undo_waiting,omitempty"`
	// Error is why the run stopped before it finished.
	Error string `json:"error,omitempty"`
}

// SaveApply saves how an apply ended. A run that holds back after one that held back continues
// its series, so the series counts from its first run.
func (s *State) SaveApply(result *ApplyResult) {
	if len(result.HeldBack) > 0 {
		result.HeldBackSince = result.At
		if last := s.Apply; last != nil && len(last.HeldBack) > 0 {
			result.HeldBackSince = cmp.Or(last.HeldBackSince, last.At)
		}
	}
	s.Apply = result
}

// Changes is what an apply changed on the machine, by kind, in the order it ran. Each names
// paths and never content, since generated files hold secrets. A run that changed nothing has
// none.
type Changes struct {
	Steps  []StepChange  `json:"steps,omitempty"`
	Links  []LinkChange  `json:"links,omitempty"`
	Skills []SkillChange `json:"skills,omitempty"`
	Files  []FileChange  `json:"files,omitempty"`
}

// StepOutcome is how a step whose check failed ended.
type StepOutcome string

const (
	StepInstalled StepOutcome = "installed"
	StepFailed    StepOutcome = "failed"
	// StepUndone is a step no longer declared whose undo ran and succeeded.
	StepUndone StepOutcome = "undone"
)

// StepChange is a step that ran because its check failed, or whose undo ran.
type StepChange struct {
	Name       string      `json:"name"`
	Outcome    StepOutcome `json:"outcome"`
	DurationMS int64       `json:"duration_ms"`
}

// LinkAction is what an apply did to a link from the home folder into the repo.
type LinkAction string

const (
	// LinkMade is a link created where nothing was, or put in place of another link or of what
	// someone agreed to replace.
	LinkMade LinkAction = "made"
	// LinkRemoved is a dead link, or one the profile no longer asks for, removed.
	LinkRemoved LinkAction = "removed"
)

// LinkChange is a link made or removed. Paths are absolute.
type LinkChange struct {
	Action LinkAction `json:"action"`
	Path   string     `json:"path"`
	// Source is where a made link points, empty for a removed one.
	Source string `json:"source,omitempty"`
	// MovedTo is where a real file or folder that was in the way went.
	MovedTo string `json:"moved_to,omitempty"`
}

// SkillAction is what an apply did to a skill link in an agent's folder.
type SkillAction string

const (
	SkillLinked   SkillAction = "linked"
	SkillUnlinked SkillAction = "unlinked"
)

// SkillChange is a skill link made or removed. Agent is empty for a folder that is no agent's any
// more.
type SkillChange struct {
	Action  SkillAction `json:"action"`
	Agent   string      `json:"agent,omitempty"`
	Skill   string      `json:"skill"`
	Path    string      `json:"path"`
	MovedTo string      `json:"moved_to,omitempty"`
}

// FileAction is how an apply wrote a generated file.
type FileAction string

const (
	FileCreated     FileAction = "created"
	FileUpdated     FileAction = "updated"
	FileMerged      FileAction = "merged"
	FileOverwritten FileAction = "overwritten"
	// FileLinkReplaced is a link at the target that became a real file with the content it
	// pointed to.
	FileLinkReplaced FileAction = "link-replaced"
	// FileGaveBack is a file where aqt-rig gave back what was there before it, and wrote nothing
	// else.
	FileGaveBack FileAction = "gave-back"
	// FileRemoved is a file aqt-rig created that it removed again, since no line declares it here
	// any more: a text file or one written key by key.
	FileRemoved FileAction = "removed"
	// FileSetAside is a folder in the way moved aside for a write that then failed.
	FileSetAside FileAction = "set-aside"
)

// FileChange is a generated file written to its target, or a folder moved aside for one.
type FileChange struct {
	Action FileAction `json:"action"`
	Name   string     `json:"name"`
	Path   string     `json:"path"`
	// MovedTo is where a folder that was in the way went.
	MovedTo string `json:"moved_to,omitempty"`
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
	// ReasonRefused is git refusing to update the checkout, such as a local file in the way, or
	// incoming config that no key in the signers file machine.yaml names signed.
	ReasonRefused ReasonCode = "update-refused"
	// ReasonRigVersion is a rig.yaml that pins an aqt-rig release other than the one that ran.
	ReasonRigVersion ReasonCode = "rig-version"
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

// Commit is a commit sync made of one own skill, or of one repo file a call marks with sync:
// true, by its slash path. Hash is empty in a dry run.
type Commit struct {
	Skill string `json:"skill,omitempty"`
	File  string `json:"file,omitempty"`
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
	// WantedRelease is the aqt-rig release a run held for: the one the commit it would move to
	// pins. It stays through runs that stop before they check a pin, and that release has to run
	// the next sync until one gets past it.
	WantedRelease string `json:"wanted_release,omitempty"`
	// WantedRepo is the checkout WantedRelease is for, empty in a record of a release before it.
	WantedRepo string `json:"wanted_repo,omitempty"`
	// Apply is what apply reported, when it ran.
	Apply *ApplyResult `json:"apply,omitempty"`
	// Shared are the keys sync() wraps that an app changed here, and what the run did with each.
	Shared []SharedSetting `json:"shared_settings,omitempty"`
}

// SharedState is what a sync did with a key sync() wraps whose value an app changed.
type SharedState string

const (
	// Shared is a value sync committed and pushed for every machine.
	Shared SharedState = "shared"
	// SharedConflict is a value the repo changed too, so the app's value stays on this machine.
	SharedConflict SharedState = "conflict"
	// SharedHeld is a value sync did not share in this run, for the reason HeldReason gives.
	SharedHeld SharedState = "held"
)

// HeldReason says why sync did not share a value an app changed.
type HeldReason string

const (
	// HeldByUnpushed is a config commit of this machine that sync does not push, which a shared
	// value would have to go out after.
	HeldByUnpushed HeldReason = "config-unpushed"
	HeldByNoPush   HeldReason = "no-push"
	HeldByPush     HeldReason = "push-failed"
	// HeldNotAllowed is a value that sync() does not allow at that key.
	HeldNotAllowed HeldReason = "not-allowed"
	// HeldNoCommit is a repo without a commit yet, which a shared value would follow.
	HeldNoCommit HeldReason = "no-commit"
	// HeldBySigning is a share commit that commit.gpgSign asks git to sign and that git could
	// not sign. It is never made unsigned instead.
	HeldBySigning HeldReason = "sign-failed"
	// HeldForSigningByHand is a share commit that a scheduled sync would have to sign through a
	// program that could ask for a passphrase. A sync someone starts signs it.
	HeldForSigningByHand HeldReason = "sign-by-hand"
)

// SharedSetting is a key sync() wraps whose value an app changed here: its file, its key and
// what sync did with it. It never holds the value.
type SharedSetting struct {
	File   string      `json:"file"`
	Key    string      `json:"key"`
	State  SharedState `json:"state"`
	Reason HeldReason  `json:"reason,omitempty"`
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
	r.Last = SyncResult{State: SyncError, At: at, WantedRelease: r.Last.WantedRelease, WantedRepo: r.Last.WantedRepo, Reason: &Reason{
		Code:    ReasonUnfinished,
		Message: "a sync started at " + at.Format(time.RFC3339) + " and has not finished; if none is running, it was cut off",
	}}
}

// WantedFor is the release the last sync of the checkout repo held for, "" when it held for none.
// Same says whether two paths are one folder.
func (r *SyncRecord) WantedFor(repo string, same func(a, b string) bool) string {
	if r == nil || r.Last.WantedRepo != "" && r.Last.WantedRepo != repo && !same(r.Last.WantedRepo, repo) {
		return ""
	}
	return r.Last.WantedRelease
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

// SelfUpgradeFailure is an aqt-rig release the timer's sync could not install, and why.
type SelfUpgradeFailure struct {
	Release string    `json:"release"`
	At      time.Time `json:"at"`
	Error   string    `json:"error"`
}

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

// EnsureNoRollbackHold fails with ErrRollbackHold while the marker of a rollback is there. A damaged one,
// one of a later version, a link that leads nowhere and one nobody can look at count too.
func (s Store) EnsureNoRollbackHold() error {
	switch _, err := os.Lstat(filepath.Join(s.dir, "rollback.json")); {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return fmt.Errorf("%w: %w", ErrRollbackHold, err)
	}
	return ErrRollbackHold
}

// LockToWrite takes a lock for a run that changes this machine, while no rollback holds it. A rollback
// has every such lock when it writes its marker, so a run sees the marker or is done before it.
func (s Store) LockToWrite(path string) (*lock.Lock, error) {
	held, err := lock.Take(path)
	if err != nil {
		return nil, err
	}
	if err := s.EnsureNoRollbackHold(); err != nil {
		return nil, errors.Join(err, held.Release())
	}
	return held, nil
}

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
	if err := json.Unmarshal(data, &st); err != nil {
		return State{}, fmt.Errorf("%s does not parse (%w); put a copy of it back, or remove it, after which aqt-rig no longer knows which links and steps are its own", s.file(), err)
	}
	return st, nil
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

// StoreRecords is what aqt-rig remembers of one store of the undo store: a record per address it
// manages, with the target and format they were made for. The values are real, secrets included,
// since giving back needs them, so they stay in the state folder with mode 600 and are never
// printed.
type StoreRecords struct {
	Target string `json:"target"`
	Format string `json:"format"`
	// Secret marks the store: a run wrote a value that comes from a secret into it, or was about
	// to. An app may have moved the value anywhere in the store since, so the mark stays until the
	// store is gone.
	Secret bool `json:"secret,omitempty"`
	// Created is the record of the store itself: it did not exist before aqt-rig first wrote it,
	// so it goes when everything aqt-rig wrote is given back and nothing else is in it.
	Created bool `json:"created,omitempty"`
	// MovedTo is where a folder in the way went when a yes replaced it with the file. It moves
	// back once the file is given back, and the records stay until it has.
	MovedTo string   `json:"moved_to,omitempty"`
	Records []Record `json:"records"`
}

// Record is what an address held before aqt-rig first changed it and what aqt-rig last wrote or
// found there, each in the typed form of internal/doc, or empty for nothing, and the profile that
// last declared it.
type Record struct {
	Enforced bool     `json:"enforced,omitempty"`
	Address  []string `json:"address"`
	// Named is how many keys of Address rig.ts wrote itself. The keys below come from an object of
	// this machine, so they may be secret. Records of a release before 0.12 have none.
	Named   int             `json:"named,omitempty"`
	Before  json.RawMessage `json:"before,omitempty"`
	Base    json.RawMessage `json:"base,omitempty"`
	Pending json.RawMessage `json:"pending,omitempty"`
	Profile string          `json:"profile"`
}

// Records reads the records of the store at a target, and whether there are any. A file that
// does not read as records of that target counts as none, which is safe: without a record nothing
// a store holds is replaced without a yes.
func (s Store) Records(target string) (StoreRecords, bool, error) {
	records, ok, err := s.readRecords(s.recordsPath(target))
	if err != nil || !ok || records.Target != target {
		return StoreRecords{}, false, err
	}
	return records, true, nil
}

// SaveRecords replaces the records of the store at their target, through a temporary file
// renamed into place with mode 600. A store without records and without a mark has no file.
func (s Store) SaveRecords(records StoreRecords) error {
	path := s.recordsPath(records.Target)
	if len(records.Records) == 0 && !records.Secret && records.MovedTo == "" {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	data, err := json.Marshal(records)
	if err != nil {
		return err
	}
	return WriteFile(path, data)
}

// AllRecords lists the records of every store that has any. A record file that cannot be read is
// left out and named in the error, beside the records of every other store.
func (s Store) AllRecords() ([]StoreRecords, error) {
	dir := filepath.Join(s.dir, "records")
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var all []StoreRecords
	var failed []error
	for _, e := range entries {
		if !e.Type().IsRegular() || isTemp(e.Name()) {
			continue
		}
		records, ok, err := s.readRecords(filepath.Join(dir, e.Name()))
		if err != nil {
			failed = append(failed, err)
			continue
		}
		if ok && e.Name() == recordsName(records.Target) {
			all = append(all, records)
		}
	}
	return all, errors.Join(failed...)
}

func (s Store) readRecords(path string) (StoreRecords, bool, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return StoreRecords{}, false, nil
	}
	if err != nil {
		return StoreRecords{}, false, err
	}
	var records StoreRecords
	if err := json.Unmarshal(data, &records); err != nil || records.Target == "" {
		return StoreRecords{}, false, nil //nolint:nilerr // Records that do not read count as none.
	}
	return records, true, nil
}

func (s Store) recordsPath(target string) string {
	return filepath.Join(s.dir, "records", recordsName(target))
}

// recordsName names the records file of a target from the target alone, so adding or removing
// another target never moves a store's records.
func recordsName(target string) string {
	sum := sha256.Sum256([]byte(target))
	return hex.EncodeToString(sum[:16])
}

// WriteFile replaces a file atomically: it writes a temporary file beside it and renames that
// into place, so the file is never cut short. Missing folders are created with mode 0700, and
// the file has mode 0600. On Windows a file that is replaced keeps its access list: see CreateLike.
func WriteFile(path string, data []byte) error {
	return write(path, data, func(string) os.FileMode { return 0o600 }, nil)
}

// ReplaceFile is WriteFile for a file that is the owner's: one that is replaced keeps its mode,
// so a script stays executable, and a new one gets 0600, or 0700 when it replaces a link to a
// script. ready runs once the new content is on the disk, right before it takes the file's place,
// and an error of it leaves path as it is.
func ReplaceFile(path string, data []byte, ready func() error) error {
	return write(path, data, replacedMode, ready)
}

// EditFile is ReplaceFile for a file the owner may keep behind a link: the file it leads to is
// replaced, and the link stays.
func EditFile(path string, data []byte, ready func() error) error {
	return ReplaceFile(followed(path), data, ready)
}

// WritePrivate is WriteFile that keeps a link as EditFile does.
func WritePrivate(path string, data []byte) error {
	return WriteFile(followed(path), data)
}

// WriteScript is ReplaceFile for a program: the file gets mode 0755, also over one that could not run.
func WriteScript(path string, data []byte, ready func() error) error {
	return write(path, data, func(string) os.FileMode { return 0o755 }, ready)
}

func followed(path string) string {
	if target, err := filepath.EvalSymlinks(path); err == nil {
		return target
	}
	return path
}

// replacedMode is the mode a new file at path takes from the file it replaces, and 0600 when
// nothing is there to take it from. A link it replaces gives 0600 and the owner's execute bit of
// the file it reached: a value the new file holds must not take a readable repo file's mode, and
// a script must still run.
func replacedMode(path string) os.FileMode {
	info, err := os.Lstat(path)
	switch {
	case err != nil:
	case info.Mode().IsRegular():
		return info.Mode().Perm()
	case info.Mode()&os.ModeSymlink != 0:
		reached, err := os.Stat(path)
		if err == nil && reached.Mode().IsRegular() {
			return 0o600 | reached.Mode().Perm()&0o100
		}
	}
	return 0o600
}

// tempPrefix starts the names of the temporary files, in the owner's folders too, so it names
// aqt-rig. Releases before 0.12 wrote oldTempPrefix, which other programs may use as well.
const (
	tempPrefix    = ".aqt-rig-tmp-"
	oldTempPrefix = ".tmp-"
)

func isTemp(name string) bool {
	return strings.HasPrefix(name, tempPrefix) || strings.HasPrefix(name, oldTempPrefix)
}

// leftAfter is the age at which no run can still be writing a temporary file.
const leftAfter = 10 * time.Minute

// Sweep removes the temporary files that runs cut off left in the state folder and in the folder of
// each file that has records. They may hold a secret. Every write of such a file saves its record
// first, so there is none it does not find. mayAct says whether aqt-rig may act on a target.
func (s Store) Sweep(now time.Time, mayAct func(target string) (path string, ok bool)) error {
	sweep := func(dir string, left func(name string) bool) error {
		entries, err := os.ReadDir(dir)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		failed := []error{err}
		for _, e := range entries {
			// A Rust run can leave the owner's only copy under a displaced name.
			if !left(e.Name()) || strings.Contains(e.Name(), ".old.") || !e.Type().IsRegular() {
				continue
			}
			if info, err := e.Info(); err == nil && now.Sub(info.ModTime()) > leftAfter {
				failed = append(failed, os.Remove(filepath.Join(dir, e.Name())))
			}
		}
		return errors.Join(failed...)
	}
	failed := []error{sweep(s.dir, isTemp), sweep(filepath.Join(s.dir, "records"), isTemp)}
	all, _ := s.AllRecords()
	swept := map[string]bool{}
	for _, records := range all {
		path, ok := mayAct(records.Target)
		if dir := filepath.Dir(path); ok && !swept[dir] {
			swept[dir] = true
			failed = append(failed, sweep(dir, func(name string) bool { return strings.HasPrefix(name, tempPrefix) }))
		}
	}
	return errors.Join(failed...)
}

func write(path string, data []byte, mode func(path string) os.FileMode, ready func() error) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	temp, keep, err := createTemp(path)
	if err != nil {
		return err
	}
	_, writeErr := temp.Write(data)
	if writeErr == nil {
		writeErr = temp.Chmod(mode(path))
	}
	if writeErr == nil {
		writeErr = keep()
	}
	if writeErr == nil {
		writeErr = temp.Sync()
	}
	closeErr := temp.Close()
	err = errors.Join(writeErr, closeErr)
	if err == nil && ready != nil {
		err = ready()
	}
	if err != nil {
		_ = os.Remove(temp.Name())
		return err
	}
	if err := os.Rename(temp.Name(), path); err != nil {
		_ = os.Remove(temp.Name())
		return err
	}
	return nil
}
