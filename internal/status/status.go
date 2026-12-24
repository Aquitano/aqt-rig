// Package status collects what this machine knows about itself, without fetching and without
// changing anything, and renders it for people and as JSON.
package status

import (
	"cmp"
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Aquitano/aqt-rig/internal/command"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/generated"
	"github.com/Aquitano/aqt-rig/internal/git"
	"github.com/Aquitano/aqt-rig/internal/links"
	"github.com/Aquitano/aqt-rig/internal/report"
	"github.com/Aquitano/aqt-rig/internal/secrets"
	"github.com/Aquitano/aqt-rig/internal/skills"
	"github.com/Aquitano/aqt-rig/internal/state"
	"github.com/Aquitano/aqt-rig/internal/sync"
	"github.com/Aquitano/aqt-rig/internal/values"
)

// SchemaVersion changes whenever a key of the JSON output changes meaning or goes away.
const SchemaVersion = 8

// Status is the JSON output of `aqt-rig status --json`. Paths are absolute, commit hashes
// full, and a hint is for people only.
type Status struct {
	SchemaVersion int     `json:"schema_version"`
	Machine       Machine `json:"machine"`
	Repo          Repo    `json:"repo"`
	Sync          Sync    `json:"sync"`
	Waiting       Waiting `json:"waiting"`
	Apply         Apply   `json:"apply"`
	Files         Files   `json:"files"`
	Skills        Skills  `json:"skills"`
	Upgrade       Upgrade `json:"upgrade"`
	// SelfUpgrade is the release the pin asks for that the timer's sync could not install. It is
	// left out otherwise, so a hub that reads schema 8 takes reports with and without it.
	SelfUpgrade *SelfUpgradeFailure `json:"self_upgrade,omitempty"`
	Timer       Timer               `json:"timer"`
	Report      Report              `json:"report"`
	// Extensions is the installed commit's extensions, and those whose last run failed.
	Extensions Extensions `json:"extensions"`
	Logs       Logs       `json:"logs"`
	Health     Health     `json:"health"`
}

// Uncollected is the body of a report whose status could not be collected: who sends it and
// why. Error tells it apart from a Status, which has no such key.
type Uncollected struct {
	SchemaVersion int    `json:"schema_version"`
	Machine       Sender `json:"machine"`
	Error         string `json:"error"`
}

// Sender names the machine behind an Uncollected.
type Sender struct {
	ID            string `json:"id"`
	AqtRigVersion string `json:"aqt_rig_version"`
}

type Extensions struct {
	// Commit is the commit whose extensions are installed, empty when none are.
	Commit string             `json:"commit"`
	Failed []ExtensionFailure `json:"failed"`
	// Off is true when machine.yaml turns extensions off on this machine.
	Off bool `json:"off"`
}

type ExtensionFailure struct {
	Name  string       `json:"name"`
	Event report.Event `json:"event"`
	Error string       `json:"error"`
	At    time.Time    `json:"at"`
}

// Report is the last attempt to send the status to the URL machine.yaml names. Error is empty
// when it arrived.
type Report struct {
	At    *time.Time `json:"at"`
	Error string     `json:"error"`
}

type Machine struct {
	Name string `json:"name"`
	// ID names the machine in machines.yaml and in reports; it is empty when machine.yaml sets none.
	ID      string `json:"id"`
	Profile string `json:"profile"`
	// ProfileSource is where the profile came from, empty when none could be chosen.
	ProfileSource config.ProfileSource `json:"profile_source"`
	OS            config.OS            `json:"os"`
	// AqtRigVersion is what aqt-rig --version prints.
	AqtRigVersion string `json:"aqt_rig_version"`
	// AqtRigPin is the release this machine has to run: the one the last sync held for while it
	// holds, else the one the checkout's rig.yaml pins, and empty when it pins none.
	AqtRigPin        config.Pin        `json:"aqt_rig_pin"`
	AqtRigPinVerdict config.PinVerdict `json:"aqt_rig_pin_verdict"`
}

type Repo struct {
	Path string `json:"path"`
	// Branch is empty for a detached HEAD.
	Branch string `json:"branch"`
	// Upstream is the remote-tracking ref, empty when the branch has none.
	Upstream string `json:"upstream"`
	// LocalOnly says the repo has no remote, so sync neither fetches nor pushes.
	LocalOnly bool   `json:"local_only"`
	Head      string `json:"head"`
	// Unpushed and Behind compare with the remote as of the last fetch.
	Unpushed int `json:"unpushed"`
	Behind   int `json:"behind"`
	// UnpushedOwnSkillsOnly says the unpushed commits change only own skills, so sync pushes them.
	UnpushedOwnSkillsOnly bool   `json:"unpushed_own_skills_only"`
	Error                 string `json:"error,omitempty"`
}

type Sync struct {
	State            state.SyncState `json:"state"`
	LastAttemptAt    *time.Time      `json:"last_attempt_at"`
	LastOKAt         *time.Time      `json:"last_ok_at"`
	FirstAttemptAt   *time.Time      `json:"first_attempt_at"`
	PushFailingSince *time.Time      `json:"push_failing_since"`
	HeldSince        *time.Time      `json:"held_since"`
	IntervalSeconds  int64           `json:"interval_seconds"`
	Reason           *state.Reason   `json:"reason"`
	Committed        []Commit        `json:"committed"`
	Pushed           int             `json:"pushed"`
	Held             int             `json:"held"`
	// Shared are the keys sync() wraps that an app changed here, and what the last sync did with
	// each. It is optional, so a hub that reads schema 8 takes reports with and without it.
	Shared []state.SharedSetting `json:"shared_settings,omitempty"`
	Hint   string                `json:"hint,omitempty"`
}

// Commit is a commit the last sync made, of an own skill or of a file a call marks with sync: true.
type Commit struct {
	Skill string `json:"skill,omitempty"`
	File  string `json:"file,omitempty"`
	Hash  string `json:"hash"`
}

// Waiting counts the changed files sync leaves alone, by reason.
type Waiting struct {
	CopiedSkills    int `json:"copied_skills"`
	OwnSkillsQuiet  int `json:"own_skills_quiet"`
	OwnSkillsStaged int `json:"own_skills_staged"`
	// OwnSkillsNestedRepo counts files of own skills that hold a git repository of their own.
	OwnSkillsNestedRepo int `json:"own_skills_nested_repo"`
	OutsideSkills       int `json:"outside_skills"`
	// MarkedFilesQuiet, MarkedFilesStaged and MarkedFilesNestedRepo count the files calls mark
	// with sync: true that wait for those reasons, apart from own skills.
	MarkedFilesQuiet      int `json:"marked_files_quiet"`
	MarkedFilesStaged     int `json:"marked_files_staged"`
	MarkedFilesNestedRepo int `json:"marked_files_nested_repo"`
	// OwnSkillsReady are own skills, and files calls mark with sync: true, the next sync commits.
	OwnSkillsReady []string      `json:"own_skills_ready"`
	Files          []WaitingFile `json:"files"`
	Hint           string        `json:"hint,omitempty"`
	Error          string        `json:"error,omitempty"`
}

type WaitingFile struct {
	Path string           `json:"path"`
	Why  state.WaitReason `json:"why"`
}

// ApplyState is how the last apply ended.
type ApplyState string

const (
	ApplyOK       ApplyState = "ok"
	ApplyFailed   ApplyState = "failed"
	ApplyHeldBack ApplyState = "held-back"
	ApplyError    ApplyState = "error"
	ApplyNever    ApplyState = "never"
)

type Apply struct {
	State      ApplyState `json:"state"`
	StartedAt  *time.Time `json:"started_at"`
	At         *time.Time `json:"at"`
	Unattended bool       `json:"unattended"`
	Head       string     `json:"head"`
	Failed     []string   `json:"failed"`
	HeldBack   []string   `json:"held_back"`
	// HeldBackSince is the first run of the current series of applies that held back.
	HeldBackSince *time.Time `json:"held_back_since"`
	// InTheWay lists the absolute paths of links and generated files the apply left in the way,
	// which only a person at a terminal replaces.
	InTheWay []string `json:"in_the_way"`
	// UndoWaiting names the released steps whose undo an unattended apply left for apply run by
	// hand.
	UndoWaiting []string `json:"undo_waiting"`
	Error       string   `json:"error,omitempty"`
	// Changes is what the apply changed on the machine. A run that changed nothing, and an apply
	// of another checkout, have none.
	Changes state.Changes `json:"changes"`
}

// Files lists the generated files that differ from what the profile wants.
type Files struct {
	Differ []FileDifference `json:"differ"`
	Error  string           `json:"error,omitempty"`
}

// Difference is how a generated file differs from its rendering.
type Difference string

const (
	Differs        Difference = "differs"
	NotGenerated   Difference = "not-generated"
	WaitsForValues Difference = "waits-for-values"
	CannotRender   Difference = "cannot-render"
	Unreadable     Difference = "unreadable"
	// Obstructed is a link to somewhere else, or a folder, at the file's target.
	Obstructed Difference = "in-the-way"
)

type FileDifference struct {
	Name       string     `json:"name"`
	Path       string     `json:"path"`
	Difference Difference `json:"difference"`
}

type Skills struct {
	Agents []Agent `json:"agents"`
	Error  string  `json:"error,omitempty"`
}

type Agent struct {
	Name      string      `json:"name"`
	Dir       string      `json:"dir"`
	Linked    int         `json:"linked"`
	NotLinked []NotLinked `json:"not_linked"`
	// Blocked is a skills folder that links somewhere else, so nothing is linked.
	Blocked bool `json:"blocked"`
}

// NotLinkedReason is why a skill an agent should get is not linked.
type NotLinkedReason string

const (
	CommandMissing NotLinkedReason = "command-missing"
	InTheWay       NotLinkedReason = "in-the-way"
	NotYet         NotLinkedReason = "not-linked-yet"
)

type NotLinked struct {
	Skill   string          `json:"skill"`
	Why     NotLinkedReason `json:"why"`
	Command string          `json:"command,omitempty"`
}

type Upgrade struct {
	State UpgradeState `json:"state"`
	At    *time.Time   `json:"at"`
	// Failed names the managers that failed.
	Failed   []string               `json:"failed"`
	Managers []state.ManagerUpgrade `json:"managers"`
	Error    string                 `json:"error,omitempty"`
	// Scheduled says the timer's sync upgrades, so a failed upgrade is a finding: rig.yaml names a
	// package manager, or does not load, as the timer then says the upgrade failed. Health reads it;
	// the JSON leaves it out.
	Scheduled bool `json:"-"`
}

// SelfUpgradeFailure is an aqt-rig release the timer's sync could not install, when and why.
type SelfUpgradeFailure struct {
	Release string    `json:"release"`
	At      time.Time `json:"at"`
	Error   string    `json:"error"`
}

type Timer struct {
	State TimerState `json:"state"`
	// Linger, on Linux only, says whether systemd starts the job at boot rather than at login.
	Linger *bool  `json:"linger,omitempty"`
	Error  string `json:"error,omitempty"`
}

type Logs struct {
	Sync string `json:"sync"`
}

// UpgradeState is how the last upgrade ended.
type UpgradeState string

const (
	UpgradeOK     UpgradeState = "ok"
	UpgradeFailed UpgradeState = "failed"
	UpgradeNever  UpgradeState = "never"
)

// Scheduler is what status needs from `aqt-rig timer`: the scheduler's live state, and on
// Linux whether it runs the job without a login.
type Scheduler interface {
	State(ctx context.Context) (TimerState, error)
	Linger() *bool
}

// TimerState is whether the scheduler runs sync, and whether it runs what `aqt-rig timer on`
// would schedule now.
type TimerState string

const (
	TimerOn       TimerState = "on"
	TimerOutdated TimerState = "outdated"
	TimerOff      TimerState = "off"
	TimerUnknown  TimerState = "unknown"
)

// Env is the machine status describes. Scheduler is nil until something provides it.
type Env struct {
	Home    string
	Repo    string
	OS      config.OS
	Profile string
	// ProfileError is why no profile could be chosen; Profile is then the one machine.yaml
	// remembers, and the files part says why.
	ProfileError  string
	ProfileSource config.ProfileSource
	ID            string
	ExtensionsOff bool
	Version       string
	Machine       string
	Getenv        func(string) string
	Environ       []string
	Now           func() time.Time
	Scheduler     Scheduler
	// NotChosen is set for a repo the user did not choose, where neither Varlock nor git runs.
	NotChosen bool
}

// PinCheck is how this aqt-rig, whose --version prints version, stands to the release it has to
// run for the checkout repo: the one the last sync of it held for while it holds, else the one its
// rig.yaml pins.
func PinCheck(sync *state.SyncRecord, repo string, rig config.Rig, version string) config.PinCheck {
	pin := cmp.Or(config.Pin(sync.WantedFor(repo, config.SameFolder)), rig.Pin)
	return config.CheckPin(pin, version)
}

// HeldBack says whether the pin holds this machine back: the release the last sync held for, or
// the one the checkout pins, is not this aqt-rig.
func HeldBack(sync *state.SyncRecord, repo string, rig config.Rig, version string) bool {
	return PinCheck(sync, repo, rig, version).Verdict.Holds() || config.CheckPin(rig.Pin, version).Verdict.Holds()
}

// SyncLog is where sync writes its log.
func SyncLog(store state.Store) string {
	return filepath.Join(store.Dir(), "sync.log")
}

// Collect reads the status. Its error is a state that cannot be read; every other failure is
// in the part it concerns.
func Collect(ctx context.Context, env Env) (Status, error) {
	store := state.Open(env.Home)
	st, err := store.Load()
	if err != nil {
		return Status{}, err
	}
	rig, rigErr := config.LoadRig(env.Repo)
	pin := PinCheck(st.Sync, env.Repo, rig, env.Version)
	scheduled := rigErr != nil || len(rig.Upgrade.Managers) > 0
	if rigErr != nil {
		rig = config.DefaultRig()
	}
	s := Status{
		SchemaVersion: SchemaVersion,
		Machine: Machine{
			Name: env.Machine, ID: env.ID, Profile: env.Profile, ProfileSource: env.ProfileSource, OS: env.OS,
			AqtRigVersion: env.Version, AqtRigPin: pin.Want, AqtRigPinVerdict: pin.Verdict,
		},
		Sync:       SyncOf(st.Sync, rig, env.Repo),
		Apply:      ApplyOf(st.Apply, env.Repo, env.Home),
		Upgrade:    collectUpgrade(st.Upgrade),
		Timer:      TimerOf(ctx, env.Scheduler),
		Report:     collectReport(st.Report),
		Extensions: collectExtensions(st.Extensions, env.ExtensionsOff),
		Logs:       Logs{Sync: SyncLog(store)},
	}
	s.Upgrade.Scheduled = scheduled
	if failed := st.SelfUpgrade; failed != nil && pin.Newer() == failed.Release {
		s.SelfUpgrade = &SelfUpgradeFailure{failed.Release, failed.At, failed.Error}
	}
	if heldForPin(s.Sync) && pin.Verdict.Met() {
		s.Sync.Hint = "this is the release sync held for, so the next sync takes in what it held back; run sync to do it now"
	}
	if env.NotChosen {
		s.Repo, s.Waiting = Repo{Path: env.Repo, Error: gitUnchecked}, Waiting{Error: gitUnchecked}
	} else {
		repo := git.Repo{Dir: env.Repo}
		s.Repo = collectRepo(ctx, repo)
		s.Waiting = collectWaiting(ctx, repo, s.Repo.Head, env.Now())
	}
	if rigErr != nil {
		s.Repo.Error = rigErr.Error()
	}
	if env.ProfileError != "" {
		s.Files.Error = env.ProfileError
	} else {
		if plan, err := config.Load(env.Repo, env.Profile, env.OS); err != nil {
			s.Files.Error = err.Error()
		} else {
			s.Files = collectFiles(ctx, env, store, st, plan)
		}
		s.Skills = collectSkills(env, st)
	}
	s.Health = HealthOf(s, env.Now())
	return s, nil
}

// gitUnchecked is why status runs no git in a repo the user did not choose: the repo's git config
// can start programs, such as core.fsmonitor.
const gitUnchecked = "unchecked, since aqt-rig runs no git in a repo you did not choose, whose git config can start programs"

// SyncOf is the sync part of the status: the last sync of record, with its paths in repo.
func SyncOf(record *state.SyncRecord, rig config.Rig, repo string) Sync {
	s := Sync{State: state.SyncNever, IntervalSeconds: int64(rig.Sync.Every / time.Second)}
	if record == nil {
		return s
	}
	last := record.Last
	s.State, s.Pushed, s.Held = last.State, last.Pushed, last.Held
	if r := last.Reason; r != nil {
		s.Reason = &state.Reason{Code: r.Code, Message: r.Message, Files: absolute(repo, r.Files)}
	}
	s.LastAttemptAt, s.LastOKAt = timeOrNil(last.At), timeOrNil(record.LastOKAt)
	s.FirstAttemptAt, s.PushFailingSince = timeOrNil(record.FirstAttemptAt), timeOrNil(record.PushFailingSince)
	s.HeldSince = timeOrNil(record.HeldSince)
	for _, c := range last.Committed {
		s.Committed = append(s.Committed, Commit(c))
	}
	s.Shared = last.Shared
	s.Hint = syncHint(last)
	return s
}

func syncHint(last state.SyncResult) string {
	switch last.State {
	case state.SyncConflict:
		return "this machine and the remote changed the same files; merge them with git, then the next sync continues"
	case state.SyncBlocked:
		if last.Reason != nil && last.Reason.Code == state.ReasonRigVersion {
			return "sync took in nothing and applied nothing, and its commits stay local; install the release the repo pins and start a sync by hand, which continues and can move the timer to it; if status still says the timer is outdated, turn it on again"
		}
		return "sync changed nothing; fix what the reason names, then the next sync continues"
	case state.SyncOffline:
		return "the remote could not be reached; the next sync tries again"
	case state.SyncPushFailed:
		return "the commits stay local; the next sync tries the push again"
	case state.SyncError:
		return errorHint(last.Reason)
	case state.SyncOK, state.SyncNever:
	}
	if last.Held > 0 {
		return "some commits change files outside own skills; sync never pushes those, push them yourself"
	}
	return ""
}

func errorHint(reason *state.Reason) string {
	if reason == nil {
		return "sync stopped on something it did not expect; the next sync tries again"
	}
	switch reason.Code {
	case state.ReasonConfigInvalid:
		return "the config does not load, so nothing was applied; aqt-rig validate lists the problems"
	case state.ReasonProfileUnknown:
		return "the profile this machine should use does not exist; fix machines.yaml or machine.yaml, or add the profile"
	case state.ReasonUnfinished, state.ReasonNotOnBranch, state.ReasonDetached, state.ReasonNoUpstream, state.ReasonInProgress, state.ReasonFetchFailed,
		state.ReasonConflict, state.ReasonRefused, state.ReasonRigVersion, state.ReasonPushFailed, state.ReasonUnexpected:
	}
	return "sync stopped on something it did not expect; the next sync tries again"
}

// ApplyOf is the apply part of the status: the apply last saved, with its paths in repo and its
// skill changes named by their folder under home.
func ApplyOf(last *state.ApplyResult, repo, home string) Apply {
	if last == nil {
		return Apply{State: ApplyNever}
	}
	a := Apply{
		State: ApplyOK, StartedAt: timeOrNil(last.StartedAt), At: timeOrNil(last.At), Unattended: last.Unattended, Head: last.Head,
		Failed: last.Failed, HeldBack: absolute(repo, last.HeldBack), HeldBackSince: timeOrNil(last.HeldBackSince), InTheWay: last.InTheWay,
		UndoWaiting: last.UndoWaiting, Error: last.Error,
	}
	if resolved, err := links.Real(repo); err == nil && last.Repo != "" && links.SamePath(last.Repo, resolved) {
		a.Changes = last.Changes
		a.Changes.Skills = slices.Clone(last.Changes.Skills)
		for i, change := range a.Changes.Skills {
			// An apply saved before schema_version 7 named the agent, such as claude, where the folder now stands.
			if change.Agent != "" && !strings.HasPrefix(change.Agent, "~/") && change.Path != "" {
				a.Changes.Skills[i].Agent = links.Display(filepath.Dir(change.Path), home)
			}
		}
	}
	switch {
	case last.Error != "":
		a.State = ApplyError
	case len(last.Failed) > 0:
		a.State = ApplyFailed
	case len(last.HeldBack) > 0:
		a.State = ApplyHeldBack
	}
	return a
}

func collectRepo(ctx context.Context, repo git.Repo) Repo {
	r := Repo{Path: repo.Dir, Head: git.Head(ctx, repo.Dir)}
	hasRemote, err := repo.HasRemote(ctx)
	if err != nil {
		r.Error = err.Error()
		return r
	}
	r.LocalOnly = !hasRemote
	if err := r.compare(ctx, repo); err != nil {
		r.Error = err.Error()
	}
	return r
}

// compare fills in the branch and how it compares with its upstream.
func (r *Repo) compare(ctx context.Context, repo git.Repo) error {
	branch, err := repo.Branch(ctx)
	if err != nil || branch == "" || r.Head == "" {
		return err
	}
	r.Branch = branch
	if r.LocalOnly {
		return nil
	}
	upstream, ok, err := repo.Upstream(ctx, branch)
	if err != nil || !ok {
		return err
	}
	r.Upstream = upstream.Tracking
	tracking, err := repo.Resolve(ctx, upstream.Tracking)
	if err != nil {
		return err
	}
	if r.Unpushed, r.Behind, err = repo.AheadBehind(ctx, r.Head, tracking); err != nil || r.Unpushed == 0 {
		return err
	}
	touched, err := repo.OutgoingPaths(ctx, tracking, r.Head)
	if err != nil {
		return err
	}
	scope, err := sync.PushScope(ctx, repo, tracking, r.Head)
	if err != nil {
		return err
	}
	r.UnpushedOwnSkillsOnly = len(scope.Outside(touched)) == 0
	return nil
}

func collectWaiting(ctx context.Context, repo git.Repo, head string, now time.Time) Waiting {
	var w Waiting
	changes, err := repo.Status(ctx)
	if err != nil {
		w.Error = err.Error()
		return w
	}
	scope, err := sync.ScopeOf(ctx, repo, changes, head)
	if err != nil {
		w.Error = err.Error()
		return w
	}
	pending, err := sync.Sort(repo.Dir, changes, scope, now)
	if err != nil {
		w.Error = err.Error()
		return w
	}
	for _, skill := range pending.Ready {
		w.OwnSkillsReady = append(w.OwnSkillsReady, skill.Name)
	}
	for _, mark := range pending.Files {
		w.OwnSkillsReady = append(w.OwnSkillsReady, mark.Path)
	}
	for _, file := range pending.Waiting {
		w.Files = append(w.Files, WaitingFile{Path: filepath.Join(repo.Dir, filepath.FromSlash(file.Path)), Why: file.Why})
		_, skill := scope.SkillOf(file.Path)
		_, mark := scope.MarkOf(file.Path)
		w.count(file.Why, mark && !skill)
	}
	if w.CopiedSkills+w.OutsideSkills+w.OwnSkillsStaged+w.MarkedFilesStaged > 0 {
		w.Hint = "sync never commits files in copied skills, outside skills, or own skills and marked files with staged changes; commit them yourself"
	}
	return w
}

// count counts a waiting file by why it waits, a file a call marks with sync: true apart from the
// files of own skills.
func (w *Waiting) count(why state.WaitReason, marked bool) {
	switch why {
	case state.WaitCopied:
		w.CopiedSkills++
	case state.WaitOutside:
		w.OutsideSkills++
	case state.WaitQuiet:
		*pick(marked, &w.MarkedFilesQuiet, &w.OwnSkillsQuiet)++
	case state.WaitStaged:
		*pick(marked, &w.MarkedFilesStaged, &w.OwnSkillsStaged)++
	case state.WaitNestedRepo:
		*pick(marked, &w.MarkedFilesNestedRepo, &w.OwnSkillsNestedRepo)++
	}
}

func collectFiles(ctx context.Context, env Env, store state.Store, st state.State, plan config.Plan) Files {
	tools := secrets.Tools{Home: env.Home, Repo: env.Repo, Getenv: env.Getenv, Environ: env.Environ, NotChosen: env.NotChosen}
	machine, err := values.Load(ctx, tools, plan, values.Facts(env.Home, values.User(env.Getenv), plan.OS))
	if err != nil {
		return Files{Error: err.Error()}
	}
	genEnv := generated.Env{
		Repo: env.Repo, Home: env.Home, Store: store, Profile: plan.Profile, Recorded: links.OwnPaths(st.Links), Known: machine.Known,
	}
	declared := generated.Files(plan)
	released, err := generated.Released(genEnv, declared)
	if err != nil {
		return Files{Error: err.Error()}
	}
	var files Files
	for _, c := range generated.Compare(genEnv, append(declared, released...), machine.Hidden()) {
		if c.Difference != generated.Same {
			files.Differ = append(files.Differ, FileDifference{Name: c.Target, Path: config.ExpandHome(c.Target, env.Home), Difference: DifferenceOf(c.Difference)})
		}
	}
	return files
}

// DifferenceOf names how a generated file differs; a file that does not differs.
func DifferenceOf(d generated.Difference) Difference {
	switch d {
	case generated.NotGenerated:
		return NotGenerated
	case generated.WaitsForValues:
		return WaitsForValues
	case generated.CannotRender:
		return CannotRender
	case generated.CannotRead:
		return Unreadable
	case generated.Obstructed:
		return Obstructed
	case generated.Same, generated.Differs:
	}
	return Differs
}

func collectSkills(env Env, st state.State) Skills {
	plan, err := skills.Load(env.Home, env.Repo, env.Profile, env.Getenv)
	if err != nil {
		return Skills{Error: err.Error()}
	}
	actions := map[string]links.Action{}
	for _, e := range links.Plan(links.Input{Home: env.Home, Repo: env.Repo, Want: plan.Wants(env.Home), Recorded: skills.Records(st, env.Home), Skills: true}) {
		actions[e.Path] = e.Action
	}
	var s Skills
	for _, agent := range plan.Agents {
		a := Agent{Name: agent.Name, Dir: agent.Dir, Blocked: agent.Blocked}
		for _, skill := range agent.Skills {
			switch skill.Status {
			case skills.Link:
				switch actions[filepath.Clean(skill.Path)] {
				case links.InPlace:
					a.Linked++
				case links.InTheWay:
					a.NotLinked = append(a.NotLinked, NotLinked{Skill: skill.Name, Why: InTheWay})
				case links.Create, links.Relink, links.SourceMissing, links.RemoveDead, links.RemoveStale, links.Forget, links.MoveBack:
					a.NotLinked = append(a.NotLinked, NotLinked{Skill: skill.Name, Why: NotYet})
				}
			case skills.CommandMissing:
				a.NotLinked = append(a.NotLinked, NotLinked{Skill: skill.Name, Why: CommandMissing, Command: skill.Command})
			case skills.Excluded:
			}
		}
		s.Agents = append(s.Agents, a)
	}
	return s
}

func collectUpgrade(last *state.UpgradeResult) Upgrade {
	if last == nil {
		return Upgrade{State: UpgradeNever}
	}
	return UpgradeOf(*last)
}

// UpgradeOf is the upgrade part of the status for run.
func UpgradeOf(run state.UpgradeResult) Upgrade {
	u := Upgrade{State: UpgradeOK, At: timeOrNil(run.At), Managers: run.Managers}
	for _, m := range run.Managers {
		if m.Outcome == state.UpgradeFailed {
			u.State = UpgradeFailed
			u.Failed = append(u.Failed, m.Manager)
		}
	}
	return u
}

func collectReport(last *state.ReportResult) Report {
	if last == nil {
		return Report{}
	}
	return Report{At: timeOrNil(last.At), Error: last.Error}
}

func collectExtensions(installed *state.Extensions, off bool) Extensions {
	if installed == nil {
		return Extensions{Off: off}
	}
	e := Extensions{Commit: installed.Commit, Off: off}
	for _, f := range installed.Failed {
		e.Failed = append(e.Failed, ExtensionFailure(f))
	}
	return e
}

// TimerOf is the timer part of the status, as scheduler says it. A scheduler whose program is not
// on the tool path, such as systemctl in a container, is no scheduler to ask.
func TimerOf(ctx context.Context, scheduler Scheduler) Timer {
	if scheduler == nil {
		return Timer{State: TimerUnknown}
	}
	s, err := scheduler.State(ctx)
	if errors.Is(err, command.ErrNotFound) {
		return Timer{State: TimerUnknown}
	}
	timer := Timer{State: s, Linger: scheduler.Linger()}
	if err != nil {
		timer.State, timer.Error = TimerUnknown, err.Error()
	}
	return timer
}

// absolute turns slash paths relative to the repo into absolute ones.
func absolute(repo string, paths []string) []string {
	var found []string
	for _, p := range paths {
		found = append(found, filepath.Join(repo, filepath.FromSlash(p)))
	}
	return found
}

func timeOrNil(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}
