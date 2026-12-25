// Package sync keeps the owner's own skills in step between machines: it commits them, takes
// in what the remote has, pushes what is only own skills, and applies the result. Anything it
// cannot do safely it leaves for the owner and records why.
package sync

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/Aquitano/aqt-rig/internal/apply"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/git"
	"github.com/Aquitano/aqt-rig/internal/hook"
	"github.com/Aquitano/aqt-rig/internal/lock"
	"github.com/Aquitano/aqt-rig/internal/names"
	"github.com/Aquitano/aqt-rig/internal/state"
)

// Env is the machine sync works on. Apply's Env carries the home folder, the checkout and the
// printer; Machine names this machine in commit messages, and Version is what this aqt-rig's
// --version prints, which the pin in rig.yaml is checked against.
type Env struct {
	Apply   apply.Env
	Machine string
	Version string
}

type Options struct {
	// DryRun fetches, unless the repo is local only, and prints what a run would do. It changes
	// nothing else and saves nothing: it takes no lock, plans commits instead of making them,
	// tests the merge in a scratch object store, predicts git's refusal instead of updating,
	// neither pushes nor applies, and says what a settings-only apply would put back.
	DryRun bool
	// NoPush does everything except pushing.
	NoPush bool
	// Scheduled is a run the timer started, which signs a share commit only where git can sign
	// without a prompt, and otherwise leaves it to a run someone starts.
	Scheduled bool
	// Terminal is a run with a terminal on standard input. Unless it is Scheduled, the program
	// that signs a share commit may ask for a passphrase there.
	Terminal bool
}

// ErrBusy is another sync holding the lock.
var ErrBusy = lock.ErrHeld

// LockFile is where a home folder's sync lock lives.
func LockFile(store state.Store) string {
	return filepath.Join(store.Dir(), "sync.lock")
}

// Result keeps the current run's decisions out of the saved sync history.
type Result struct {
	state.SyncResult
	Report *apply.Report
	// Settings is the report of the settings-only apply sync ran in place of apply.
	Settings *apply.Report
	// AfterShare is the report of the settings-only apply after the share commit, which sets the
	// records to the shared values.
	AfterShare *apply.Report
	// NewerRelease is the aqt-rig release to install before a sync can go on: the one the commit
	// this run held for pins, when it is newer than this one. The commit passed the signature check,
	// or the checkout is on it. A pin only the working tree has gives none.
	NewerRelease string
}

// Run runs sync once and saves how it ended. The error is ErrBusy when another run holds the
// lock, or a failure to read or save the state; everything else that goes wrong is in the
// result.
func Run(ctx context.Context, env Env, opts Options) (Result, error) {
	r := &run{ctx: ctx, env: env, opts: opts, repo: git.Repo{Dir: env.Apply.Repo}, store: state.Open(env.Apply.Home)}
	r.result.At = env.Apply.Now()
	if opts.DryRun {
		if st, err := r.store.Load(); err == nil {
			r.keepHold(st.Sync)
		}
		// The merge test writes objects; a dry run sends them to a folder it removes.
		scratch, err := os.MkdirTemp("", "aqt-rig-dry-run-")
		if err != nil {
			return Result{}, err
		}
		defer func() { _ = os.RemoveAll(scratch) }()
		r.scratch = scratch
		return r.sync(), nil
	}
	held, err := lock.Take(LockFile(r.store))
	if err != nil {
		return Result{}, err
	}
	defer func() { _ = held.Release() }()
	if rollback, err := r.store.RollbackHoldExists(); err != nil {
		return Result{}, fmt.Errorf("check the rollback hold: %w", err)
	} else if rollback {
		return Result{}, state.ErrRollbackHold
	}
	if err := r.store.Update(func(st *state.State) {
		if st.Sync == nil {
			st.Sync = &state.SyncRecord{}
		}
		st.Sync.Start(r.result.At)
		r.keepHold(st.Sync)
	}); err != nil {
		return Result{}, fmt.Errorf("save the state: %w", err)
	}
	result := r.sync()
	if err := r.store.Update(func(st *state.State) {
		if st.Sync == nil {
			st.Sync = &state.SyncRecord{}
		}
		st.Sync.Record(result.SyncResult)
	}); err != nil {
		return result, fmt.Errorf("save the state: %w", err)
	}
	return result, nil
}

// keepHold carries the release the last sync of this checkout held for, until this run checks a pin.
func (r *run) keepHold(last *state.SyncRecord) {
	if wanted := last.WantedFor(r.repo.Dir, config.SameFolder); wanted != "" {
		r.result.WantedRelease, r.result.WantedRepo = wanted, r.repo.Dir
	}
}

type run struct {
	ctx      context.Context
	env      Env
	opts     Options
	repo     git.Repo
	store    state.Store
	rig      config.Rig
	upstream git.Upstream
	// checkout is what step 0 read.
	checkout git.Checkout
	result   Result
	// planned is what a dry run would commit, in order.
	planned []plannedCommit
	// target is the commit the checkout is on after the update, or would be in a dry run.
	target string
	// scratch receives the objects a dry run writes.
	scratch string
}

// plannedCommit is a commit of path, a skill's folder or a marked file, that a dry run leaves out.
type plannedCommit struct{ path, message string }

func (p plannedCommit) holds(path string) bool {
	return path == p.path || strings.HasPrefix(path, p.path+"/")
}

// stopError ends a run in a planned state, such as offline or conflict.
type stopError struct {
	state  state.SyncState
	reason state.Reason
}

func (e *stopError) Error() string { return string(e.state) + ": " + e.reason.Message }

func stop(s state.SyncState, code state.ReasonCode, message string, files ...string) error {
	return &stopError{s, state.Reason{Code: code, Message: message, Files: files}}
}

func (r *run) sync() Result {
	err := r.steps()
	var stopped *stopError
	switch {
	case r.ctx.Err() != nil:
		// A step that failed because the run was interrupted says nothing about the remote.
		r.result.State = state.SyncError
		r.result.Reason = &state.Reason{Code: state.ReasonUnfinished, Message: "interrupted: " + r.ctx.Err().Error()}
	case errors.As(err, &stopped):
		r.result.State, r.result.Reason = stopped.state, &stopped.reason
	case err != nil:
		r.result.State = state.SyncError
		r.result.Reason = &state.Reason{Code: reasonOf(err), Message: oneLine(err.Error())}
	case r.result.State == "":
		r.result.State = state.SyncOK
	}
	return r.result
}

// reasonOf tells a config that does not load, or names a profile it does not declare, from
// anything else that stopped a run.
func reasonOf(err error) state.ReasonCode {
	var problem *config.Error
	switch {
	case errors.Is(err, config.ErrUnknownProfile):
		return state.ReasonProfileUnknown
	case errors.As(err, &problem):
		return state.ReasonConfigInvalid
	}
	return state.ReasonUnexpected
}

func (r *run) steps() error {
	var err error
	if r.rig, err = config.LoadRig(r.env.Apply.Repo); err != nil {
		if config.CheckPin(r.rig.Pin, r.env.Version).Verdict.Holds() {
			return r.holdForCheckout()
		}
		return err
	}
	// Step 1 reads the folders of skills and the marks from what rig.ts builds.
	if r.env.Apply.Build != nil {
		r.env.Apply.Build(r.ctx)
	}
	if err := r.ready(); err != nil {
		return err
	}
	steps := []func() error{r.commit, r.fetch, r.update, r.ensureHook, r.push, r.apply, r.share}
	if r.result.LocalOnly {
		steps = []func() error{r.commit, r.stayLocal, r.ensureHook, r.apply, r.share}
	}
	for _, step := range steps {
		if err := step(); err != nil {
			return err
		}
	}
	return nil
}

// ready is step 0: sync touches nothing unless the repo is a checkout of its own, on its
// branch, with an upstream or without any remote, and no git command is half done.
func (r *run) ready() error {
	var err error
	if r.checkout, err = r.repo.Checkout(r.ctx); err != nil {
		return err
	}
	if !r.checkout.Own {
		return fmt.Errorf("%s has no .git of its own; sync works only on a checkout of the config repo", r.repo.Dir)
	}
	if op := r.checkout.Operation; op != git.NoOperation {
		return stop(state.SyncBlocked, state.ReasonInProgress, fmt.Sprintf("a %s is in progress; finish or abort it", op))
	}
	want, branch := r.rig.Sync.Branch, r.checkout.Branch
	switch {
	case branch == "":
		return stop(state.SyncBlocked, state.ReasonDetached, "HEAD is detached; sync works only on "+want)
	case branch != want:
		return stop(state.SyncBlocked, state.ReasonNotOnBranch, fmt.Sprintf("the checkout is on %s; sync works only on %s", branch, want))
	}
	upstream, ok, err := r.repo.Upstream(r.ctx, branch)
	if err != nil {
		return err
	}
	if ok {
		r.upstream = upstream
		return nil
	}
	hasRemote, err := r.repo.HasRemote(r.ctx)
	switch {
	case err != nil:
		return err
	case hasRemote:
		return stop(state.SyncBlocked, state.ReasonNoUpstream, branch+" has no upstream on a remote")
	}
	r.result.LocalOnly = true
	return nil
}

// stayLocal stands in for steps 2 to 4 in a repo without a remote: there is nothing to fetch,
// take in or push.
func (r *run) stayLocal() error {
	r.target = git.Head(r.ctx, r.repo.Dir)
	r.print(apply.Info, "remote", "none, the repo is local only; sync commits and applies, and fetches and pushes nothing")
	if r.target == "" {
		return r.holdForPin(r.rig.Pin)
	}
	return r.holdForPinAt(r.target)
}

// commit is step 1: commit each own skill that has been quiet, one commit per skill, limited
// to its folder, then each repo file a link marks with sync: true. A rig.ts that did not build
// stops the run, as a hold when the working tree pins a release this one does not meet, since it
// may need that release to build.
func (r *run) commit() error {
	head := r.checkout.Head
	changes, err := r.repo.Status(r.ctx)
	if err != nil {
		return err
	}
	scope, err := ScopeOf(r.ctx, r.repo, changes, head)
	if err != nil {
		if config.CheckPin(r.rig.Pin, r.env.Version).Verdict.Holds() {
			return r.holdForCheckout()
		}
		return err
	}
	pending, err := Sort(r.env.Apply.Repo, changes, scope, r.env.Apply.Now())
	if err != nil {
		return err
	}
	r.result.Waiting = pending.Waiting
	if n := len(pending.Waiting); n > 0 {
		r.print(apply.Info, "waiting", countWaiting(pending.Waiting, scope))
	}
	if head == "" && len(pending.Ready)+len(pending.Files) > 0 {
		skills := make([]string, 0, len(pending.Ready)+len(pending.Files))
		for _, skill := range pending.Ready {
			skills = append(skills, skill.Name)
		}
		for _, mark := range pending.Files {
			skills = append(skills, mark.Path)
		}
		r.print(apply.Info, "commit", names.List(skills)+": not committed before the first commit, which is yours")
		return nil
	}
	for _, skill := range pending.Ready {
		if err := r.commitPath("skills", skill.Name, skill.Folder, state.Commit{Skill: skill.Name}); err != nil {
			return err
		}
	}
	for _, mark := range pending.Files {
		if err := r.commitPath("files", mark.Path, mark.Path, state.Commit{File: mark.Path}); err != nil {
			return err
		}
	}
	return nil
}

// commitPath commits path, which holds the skill or file name, in a commit of its own of type
// chore(kind). A dry run only plans it. done is the commit without its hash.
func (r *run) commitPath(kind, name, path string, done state.Commit) error {
	message := fmt.Sprintf("chore(%s): sync %s from %s", kind, name, r.env.Machine)
	if r.opts.DryRun {
		r.planned = append(r.planned, plannedCommit{path, message})
		r.result.Committed = append(r.result.Committed, done)
		r.print(apply.OK, "commit", name+": would be committed")
		return nil
	}
	// Commit runs on after an interrupt, so the interrupt is checked before each commit.
	if err := r.ctx.Err(); err != nil {
		return err
	}
	hash, err := r.repo.Commit(r.ctx, message, path)
	if err != nil {
		return err
	}
	done.Hash = hash
	r.result.Committed = append(r.result.Committed, done)
	r.print(apply.OK, "commit", name+": committed")
	return nil
}

// countWaiting counts the waiting files by why they wait, a file a link marks with sync: true
// apart from the files of skills, as status does.
func countWaiting(waiting []state.Waiting, scope config.Scope) string {
	type kind struct {
		why    state.WaitReason
		marked bool
	}
	counts := map[kind]int{}
	for _, w := range waiting {
		_, skill := scope.SkillOf(w.Path)
		_, mark := scope.MarkOf(w.Path)
		counts[kind{w.Why, mark && !skill}]++
	}
	var parts []string
	for _, why := range []state.WaitReason{state.WaitQuiet, state.WaitStaged, state.WaitNestedRepo, state.WaitCopied, state.WaitOutside} {
		for _, marked := range []bool{false, true} {
			if n := counts[kind{why, marked}]; n > 0 {
				parts = append(parts, fmt.Sprintf("%d %s", n, describeWait(why, marked, n)))
			}
		}
	}
	return strings.Join(parts, ", ")
}

func describeWait(why state.WaitReason, marked bool, n int) string {
	files := "files"
	if n == 1 {
		files = "file"
	}
	switch why {
	case state.WaitQuiet:
		if marked {
			return files + " marked sync: true and changed within the quiet period"
		}
		return files + " of own skills changed within the quiet period"
	case state.WaitStaged:
		if marked {
			return files + " marked sync: true with staged changes"
		}
		return files + " of own skills with staged changes"
	case state.WaitNestedRepo:
		if marked {
			return files + " marked sync: true in a folder that holds a git repository of its own; remove its .git"
		}
		return files + " of own skills that hold a git repository of their own; remove its .git"
	case state.WaitCopied:
		return files + " in skills copied from other repos"
	case state.WaitOutside:
		return files + " outside skills"
	}
	return files
}

// fetch is step 2. No network is not a failure: the run stops as offline.
func (r *run) fetch() error {
	if err := r.repo.Fetch(r.ctx, r.upstream.Remote); err != nil {
		if r.ctx.Err() != nil {
			return err
		}
		r.print(apply.Warn, "fetch", "failed, offline: "+oneLine(git.Message(err)))
		return stop(state.SyncOffline, state.ReasonFetchFailed, oneLine(git.Message(err)))
	}
	r.print(apply.OK, "fetch", "fetched "+r.upstream.Remote)
	return nil
}

// headToUpdate is the commit the update starts from: HEAD, or in a dry run HEAD with the planned
// commits on top. A dry run writes those, and every later object, into the scratch folder. That
// starts after the fetch, whose objects the refs of the clone need.
func (r *run) headToUpdate() (string, error) {
	head, err := r.repo.Resolve(r.ctx, "HEAD")
	if err != nil || !r.opts.DryRun {
		return head, err
	}
	if r.repo, err = r.repo.Scratch(r.ctx, r.scratch); err != nil {
		return "", err
	}
	for _, p := range r.planned {
		if head, err = r.repo.CommitPath(r.ctx, head, p.message, p.path); err != nil {
			return "", err
		}
	}
	return head, nil
}

// update is step 3: take in what the remote has without opening a merge in the working tree.
// A merge is tested in memory and, when clean, committed and fast-forwarded to.
func (r *run) update() error {
	head, err := r.headToUpdate()
	if err != nil {
		return err
	}
	upstream, err := r.repo.Resolve(r.ctx, r.upstream.Tracking)
	if err != nil {
		return err
	}
	r.target = head
	ahead, behind, err := r.repo.AheadBehind(r.ctx, head, upstream)
	switch {
	case err != nil:
		return err
	case behind == 0:
		return r.holdForPinAt(head)
	}
	update, target, tree := state.FastForward, upstream, upstream
	if ahead > 0 {
		update = state.MergeCommit
		var conflicts []string
		tree, conflicts, err = r.repo.TestMerge(r.ctx, head, upstream)
		switch {
		case refused(err):
			return r.stopRefused("git refused to test the merge: ", err)
		case err != nil:
			return err
		case len(conflicts) > 0:
			r.print(apply.Fail, "conflict", strings.Join(conflicts, ", "))
			return stop(state.SyncConflict, state.ReasonConflict, "this machine and the remote changed the same files", conflicts...)
		}
	}
	if err := r.verify(head, upstream, tree); err != nil {
		return err
	}
	if err := r.holdForPinAt(tree); err != nil {
		return err
	}
	if ahead > 0 {
		message := fmt.Sprintf("chore(sync): merge %s on %s", strings.TrimPrefix(r.upstream.Tracking, "refs/remotes/"), r.env.Machine)
		if target, err = r.repo.CommitTree(r.ctx, tree, message, head, upstream); err != nil {
			return err
		}
	}
	if err := r.moveTo(head, target); err != nil {
		return err
	}
	r.target, r.result.Update, r.result.Incoming = target, update, behind
	r.print(apply.OK, "update", fmt.Sprintf("%s %s, %s incoming", would(r.opts.DryRun, "would", "did a"), update, commits(behind)))
	return nil
}

// holdForPinAt holds for the pin of commit, which verify let through when it is incoming.
func (r *run) holdForPinAt(commit string) error {
	pin, err := r.pinAt(commit)
	if err != nil {
		return err
	}
	r.result.NewerRelease = config.CheckPin(pin, r.env.Version).Newer()
	return r.holdForPin(pin)
}

func (r *run) pinAt(commit string) (config.Pin, error) {
	data, _, err := r.repo.Show(r.ctx, commit, "rig.yaml")
	if err != nil {
		return "", err
	}
	// Apply reports the other problems, since the pinned release may know keys this one does not.
	rig, _ := config.ParseRig(data)
	return rig.Pin, nil
}

// holdForCheckout holds for the pin of a working tree this release cannot read further. The pin
// asks for a newer release only when HEAD, on the branch sync works on, has it too.
func (r *run) holdForCheckout() error {
	if r.ready() == nil && r.checkout.Head != "" {
		if pin, err := r.pinAt(r.checkout.Head); err == nil && pin == r.rig.Pin {
			r.result.NewerRelease = config.CheckPin(pin, r.env.Version).Newer()
		}
	}
	return r.holdForPin(r.rig.Pin)
}

func (r *run) holdForPin(pin config.Pin) error {
	check := config.CheckPin(pin, r.env.Version)
	if !apply.HeldByPin(r.print, check) {
		r.result.WantedRelease, r.result.WantedRepo = "", ""
		return nil
	}
	r.result.WantedRelease, r.result.WantedRepo = string(check.Want), r.repo.Dir
	return stop(state.SyncBlocked, state.ReasonRigVersion, check.Held())
}

// refused says whether git ran and refused, rather than being stopped or not starting.
func refused(err error) bool {
	return git.ExitCode(err) > 0
}

// stopRefused stops the run as blocked with git's message, unless git refused only because
// another git command holds the index; that is an error, which the next run gets past.
func (r *run) stopRefused(prefix string, err error) error {
	if r.repo.Busy(r.ctx) {
		return err
	}
	message := oneLine(git.Message(err))
	r.print(apply.Fail, "blocked", prefix+message)
	return stop(state.SyncBlocked, state.ReasonRefused, prefix+message)
}

// predictRefusal is a dry run's stand-in for git's refusal: an incoming file with a local
// change, or an ignored file in its place.
func (r *run) predictRefusal(head, target string) error {
	overlap, err := r.inTheWay(head, target)
	if err != nil {
		return err
	}
	if len(overlap) == 0 {
		return nil
	}
	paths := make([]string, len(overlap))
	for i, c := range overlap {
		paths[i] = c.Path
	}
	return r.blockedBy(paths)
}

func (r *run) blockedBy(overlap []string) error {
	r.print(apply.Fail, "blocked", "an incoming update would meet local changes in "+strings.Join(overlap, ", "))
	return stop(state.SyncBlocked, state.ReasonRefused, "local changes are in the way of the update", overlap...)
}

// push is step 4: push only when everything the remote lacks is own skills and marked files,
// judged by every outgoing commit and the tree difference, by the folders of skills and the marks of what rig.ts built at
// the start, and by the manifest as the checkout has it after the update.
func (r *run) push() error {
	upstream, err := r.repo.Resolve(r.ctx, r.upstream.Tracking)
	if err != nil {
		return err
	}
	ahead, _, err := r.repo.AheadBehind(r.ctx, r.target, upstream)
	if err != nil {
		return err
	}
	if ahead == 0 {
		return nil
	}
	touched, err := r.repo.OutgoingPaths(r.ctx, upstream, r.target)
	if err != nil {
		return err
	}
	scope, err := PushScope(r.ctx, r.repo, upstream, r.target)
	if err != nil {
		return err
	}
	if outside := scope.Outside(touched); len(outside) > 0 {
		r.result.Held, r.result.HeldBy = ahead, outside
		r.print(apply.Warn, "held", fmt.Sprintf("%s not pushed: they change files outside own skills (%s); push them yourself",
			commits(ahead), names.List(outside)))
		return nil
	}
	what := ownWhat(scope, touched)
	switch {
	case r.opts.NoPush:
		r.print(apply.Info, "push", commits(ahead)+" of "+what+" not pushed (--no-push)")
	case r.opts.DryRun:
		r.result.Pushed = ahead
		r.print(apply.OK, "push", "would push "+commits(ahead)+" of "+what)
	default:
		if err := r.repo.Push(r.ctx, r.upstream.Remote, r.target, r.upstream.Merge); err != nil {
			message := oneLine(git.Message(err))
			r.result.State = state.SyncPushFailed
			r.result.Reason = &state.Reason{Code: state.ReasonPushFailed, Message: message}
			r.print(apply.Fail, "push", "failed, retried next run: "+message)
			return nil
		}
		r.result.Pushed = ahead
		r.print(apply.OK, "push", "pushed "+commits(ahead)+" of "+what)
	}
	return nil
}

// ownWhat names what the pushed paths are: own skills, files marked sync: true, or both.
func ownWhat(scope config.Scope, touched []string) string {
	skills := slices.ContainsFunc(touched, func(p string) bool { _, ok := scope.SkillOf(p); return ok })
	marked := slices.ContainsFunc(touched, func(p string) bool { _, ok := scope.SkillOf(p); return !ok })
	switch {
	case skills && marked:
		return "own skills and files marked sync: true"
	case marked:
		return "files marked sync: true"
	}
	return "own skills"
}

// ScopeOf is the scope Sort sorts changes by: ScopeAt head, or the working tree's alone when there
// are no changes, since only a change can wait or be committed.
func ScopeOf(ctx context.Context, repo git.Repo, changes []git.Change, head string) (config.Scope, error) {
	if len(changes) == 0 {
		return config.NewScope(repo.Dir)
	}
	return ScopeAt(ctx, repo, head)
}

// ScopeAt is the scope of the working tree, with the skill folders at revs added, so that a
// skill deleted since one of them still counts.
func ScopeAt(ctx context.Context, repo git.Repo, revs ...string) (config.Scope, error) {
	scope, err := config.NewScope(repo.Dir)
	if err != nil {
		return config.Scope{}, err
	}
	for _, rev := range revs {
		folders, err := repo.FoldersWith(ctx, rev, config.SkillFile, scope.Dirs)
		if err != nil {
			return config.Scope{}, err
		}
		scope.AddSkills(folders)
	}
	return scope, nil
}

// PushScope is the scope push judges the commits from..to by: a skill folder holds SKILL.md in
// the working tree or at either end, and a skill is copied when the manifest lists it in the
// working tree or at to.
func PushScope(ctx context.Context, repo git.Repo, from, to string) (config.Scope, error) {
	scope, err := ScopeAt(ctx, repo, from, to)
	if err != nil {
		return config.Scope{}, err
	}
	data, ok, err := repo.Show(ctx, to, config.ManifestFile)
	if err != nil || !ok {
		return scope, err
	}
	committed, err := config.ParseCopiedSkills(config.ManifestFile, data)
	if err != nil {
		return config.Scope{}, err
	}
	for name := range committed {
		scope.Copied[name] = true
	}
	return scope, nil
}

// apply is step 5: apply when the checkout moved, the last apply failed or stopped, the last
// unattended apply held back, or files waited for values. Otherwise profiles that do not load
// still stop the run, and a settings-only apply puts back the JSON and TOML keys apps changed.
func (r *run) apply() error {
	st, err := r.store.Load()
	if err != nil {
		return err
	}
	last := st.Apply
	var why string
	switch {
	case last == nil:
		why = "it never ran here"
	case last.Head != r.target || len(r.planned) > 0:
		why = "the checkout moved"
	case last.Error != "" || len(last.Failed) > 0:
		why = "it failed last time"
	case len(last.HeldBack) > 0:
		why = "it held back last time"
	case len(last.Waiting) > 0:
		why = "files waited for values last time"
	default:
		if _, err := config.LoadProfiles(r.env.Apply.Repo); err != nil {
			return err
		}
		if err := r.settings(); !errors.Is(err, apply.ErrKindChanged) {
			return err
		}
		r.result.Settings = nil
		why = "a JSON or TOML file's target held another kind"
	}
	if r.opts.DryRun {
		r.print(apply.Info, "apply", "would run, "+why)
		return nil
	}
	r.print(apply.Info, "apply", "runs, "+why)
	report, err := apply.Run(r.ctx, r.env.Apply, apply.Options{Unattended: true})
	r.result.Report = &report
	if saved := report.Saved; saved != nil {
		withoutChanges := *saved
		withoutChanges.Changes = state.Changes{}
		r.result.Apply = &withoutChanges
	}
	return err
}

func (r *run) settings() error {
	r.print(apply.Info, "settings", would(r.opts.DryRun, "would check", "checks")+" the JSON and TOML settings")
	report, err := apply.Run(r.ctx, r.env.Apply, apply.Options{Unattended: true, SettingsOnly: true, DryRun: r.opts.DryRun})
	r.result.Settings = &report
	return err
}

func (r *run) print(level apply.Level, label, text string) {
	r.env.Apply.Print(level, label, text)
}

func would(dryRun bool, planned, done string) string {
	if dryRun {
		return planned
	}
	return done
}

func commits(n int) string {
	if n == 1 {
		return "1 commit"
	}
	return fmt.Sprintf("%d commits", n)
}

// oneLine keeps a message on one line and short enough to show in a status line.
func oneLine(text string) string {
	const most = 300
	text = strings.Join(strings.Fields(text), " ")
	if len(text) > most {
		cut := most
		for cut > 0 && !utf8.RuneStart(text[cut]) {
			cut--
		}
		text = text[:cut] + "..."
	}
	return text
}

// inTheWay lists the local changes, ignored files included, that meet a path the update from
// head to target changes. Git writes an incoming file over one that is only deleted.
func (r *run) inTheWay(head, target string) ([]git.Change, error) {
	incoming, err := r.repo.ChangedPaths(r.ctx, head, target)
	if err != nil {
		return nil, err
	}
	changes, err := r.repo.Status(r.ctx)
	if err != nil {
		return nil, err
	}
	changes = slices.DeleteFunc(changes, func(c git.Change) bool {
		_, err := os.Lstat(filepath.Join(r.repo.Dir, filepath.FromSlash(c.Path)))
		return !c.Staged && errors.Is(err, fs.ErrNotExist) || slices.ContainsFunc(r.planned, func(p plannedCommit) bool { return p.holds(c.Path) })
	})
	ignored, err := r.repo.Ignored(r.ctx)
	if err != nil {
		return nil, err
	}
	for _, path := range ignored {
		changes = append(changes, git.Change{Path: path})
	}
	var overlap []git.Change
	for _, c := range changes {
		for _, in := range incoming {
			if c.Path == in || strings.HasPrefix(in, c.Path+"/") || strings.HasPrefix(c.Path, in+"/") {
				overlap = append(overlap, c)
				break
			}
		}
	}
	return overlap, nil
}

// underIncoming lists the staged files inside a folder that the update turns into a file or a
// link. Git refuses the fast-forward for every other local change in the way, but it drops a new
// file that is staged there, from the index and the working tree, and reports success. A staged
// deletion holds nothing in the index to lose and is left to git.
func (r *run) underIncoming(head, target string) ([]string, error) {
	incoming, err := r.repo.ChangedPaths(r.ctx, head, target)
	if err != nil {
		return nil, err
	}
	changes, err := r.repo.Status(r.ctx)
	if err != nil {
		return nil, err
	}
	var under []string
	for _, c := range changes {
		if !c.Staged || !slices.ContainsFunc(incoming, func(in string) bool { return strings.HasPrefix(c.Path, in+"/") }) {
			continue
		}
		in, err := r.repo.InIndex(r.ctx, c.Path)
		if err != nil {
			return nil, err
		}
		if in {
			under = append(under, c.Path)
		}
	}
	return under, nil
}

// ensureHook installs the clone's pre-push hook before the push, so a push the owner makes from a
// clone only sync ever set up is checked too. A dry run changes nothing.
func (r *run) ensureHook() error {
	if r.opts.DryRun {
		return nil
	}
	result, err := hook.Ensure(r.ctx, r.env.Apply.Repo)
	switch {
	case err != nil:
		r.print(apply.Warn, "hook", err.Error())
	case result.NeedsOwner():
		r.print(apply.Warn, "hook", result.Message())
	case result.Message() != "":
		r.print(apply.Info, "hook", result.Message())
	}
	return nil
}

// moveTo fast-forwards the checkout from head to target. A dry run predicts git's refusal.
func (r *run) moveTo(head, target string) error {
	if r.opts.DryRun {
		return r.predictRefusal(head, target)
	}
	if under, err := r.underIncoming(head, target); err != nil || len(under) > 0 {
		if err != nil {
			return err
		}
		return r.blockedBy(under)
	}
	err := r.repo.FastForward(r.ctx, target)
	if refused(err) {
		return r.stopRefused("git refused the update: ", err)
	}
	return err
}
