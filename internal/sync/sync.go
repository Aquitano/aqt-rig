// Package sync keeps the owner's own skills in step between machines: it commits them, takes
// in what the remote has, pushes what is only own skills, and applies the result. Anything it
// cannot do safely it leaves for the owner and records why.
package sync

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Aquitano/aqt-rig/internal/apply"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/git"
	"github.com/Aquitano/aqt-rig/internal/hook"
	"github.com/Aquitano/aqt-rig/internal/lock"
	"github.com/Aquitano/aqt-rig/internal/names"
	"github.com/Aquitano/aqt-rig/internal/state"
)

// Env is the machine sync works on. Apply's Env carries the home folder, the checkout and the
// printer; Machine names this machine in commit messages.
type Env struct {
	Apply   apply.Env
	Machine string
}

type Options struct {
	// DryRun fetches, unless the repo is local only, and prints what a run would do. It changes
	// nothing else and saves nothing: it takes no lock, plans commits instead of making them,
	// tests the merge in a scratch object store, predicts git's refusal instead of updating, and
	// neither pushes nor applies.
	DryRun bool
	// NoPush does everything except pushing.
	NoPush bool
}

// ErrBusy is another sync holding the lock.
var ErrBusy = lock.ErrHeld

// LockFile is where a home folder's sync lock lives.
func LockFile(store state.Store) string {
	return filepath.Join(store.Dir(), "sync.lock")
}

// Run runs sync once and saves how it ended. The error is ErrBusy when another run holds the
// lock, or a failure to read or save the state; everything else that goes wrong is in the
// result.
func Run(ctx context.Context, env Env, opts Options) (state.SyncResult, error) {
	r := &run{ctx: ctx, env: env, opts: opts, repo: git.Repo{Dir: env.Apply.Repo}, store: state.Open(env.Apply.Home)}
	r.result.At = env.Apply.Now()
	if opts.DryRun {
		// The merge test writes objects; a dry run sends them to a folder it removes.
		scratch, err := os.MkdirTemp("", "aqt-rig-dry-run-")
		if err != nil {
			return state.SyncResult{}, err
		}
		defer func() { _ = os.RemoveAll(scratch) }()
		r.scratch = scratch
		return r.sync(), nil
	}
	held, err := lock.Take(LockFile(r.store))
	if err != nil {
		return state.SyncResult{}, err
	}
	defer func() { _ = held.Release() }()
	if err := r.store.Update(func(st *state.State) {
		if st.Sync == nil {
			st.Sync = &state.SyncRecord{}
		}
		st.Sync.Start(r.result.At)
	}); err != nil {
		return state.SyncResult{}, fmt.Errorf("save the state: %w", err)
	}
	result := r.sync()
	if err := r.store.Update(func(st *state.State) {
		if st.Sync == nil {
			st.Sync = &state.SyncRecord{}
		}
		st.Sync.Record(result)
	}); err != nil {
		return result, fmt.Errorf("save the state: %w", err)
	}
	return result, nil
}

type run struct {
	ctx      context.Context
	env      Env
	opts     Options
	repo     git.Repo
	store    state.Store
	rig      config.Rig
	upstream git.Upstream
	result   state.SyncResult
	// planned is what a dry run would commit, as folder paths. Push and apply count them as
	// commits.
	planned []string
	// target is the commit the checkout is on after the update, or would be in a dry run.
	target string
	// scratch receives the objects a dry run writes.
	scratch string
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

func (r *run) sync() state.SyncResult {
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
		r.result.Reason = &state.Reason{Code: state.ReasonUnexpected, Message: oneLine(err.Error())}
	case r.result.State == "":
		r.result.State = state.SyncOK
	}
	return r.result
}

func (r *run) steps() error {
	var err error
	if r.rig, err = config.LoadRig(r.env.Apply.Repo); err != nil {
		return err
	}
	if err := r.ready(); err != nil {
		return err
	}
	if r.committedLock() {
		r.repo = r.repo.WithLockDriver()
	}
	steps := []func() error{r.commit, r.fetch, r.useScratch, r.update, r.ensureHook, r.push, r.apply}
	if r.result.LocalOnly {
		steps = []func() error{r.commit, r.stayLocal, r.ensureHook, r.apply}
	}
	for _, step := range steps {
		if err := step(); err != nil {
			return err
		}
	}
	return nil
}

// ready is step 0: sync touches nothing unless the checkout is on its branch, with an
// upstream or without any remote, and no git command is half done.
func (r *run) ready() error {
	op, err := r.repo.InProgress(r.ctx)
	if err != nil {
		return err
	}
	if op != git.NoOperation {
		return stop(state.SyncBlocked, state.ReasonInProgress, fmt.Sprintf("a %s is in progress; finish or abort it", op))
	}
	want := r.rig.Sync.Branch
	branch, err := r.repo.Branch(r.ctx)
	switch {
	case err != nil:
		return err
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
	return nil
}

// commit is step 1: commit each own skill that has been quiet, one commit per skill, limited
// to its folder.
func (r *run) commit() error {
	changes, err := r.repo.Status(r.ctx)
	if err != nil {
		return err
	}
	head := git.Head(r.ctx, r.repo.Dir)
	scope, err := ScopeAt(r.ctx, r.repo, r.rig, head)
	if err != nil {
		return err
	}
	pending, err := Sort(r.env.Apply.Repo, changes, scope, r.rig.Sync.Quiet, r.env.Apply.Now())
	if err != nil {
		return err
	}
	r.result.Waiting = pending.Waiting
	if n := len(pending.Waiting); n > 0 {
		r.print(apply.Info, "waiting", countWaiting(pending.Waiting))
	}
	if head == "" && len(pending.Ready) > 0 {
		skills := make([]string, 0, len(pending.Ready))
		for _, skill := range pending.Ready {
			skills = append(skills, skill.Name)
		}
		r.print(apply.Info, "commit", names.List(skills)+": not committed before the first commit, which is yours")
		return nil
	}
	for _, skill := range pending.Ready {
		if r.opts.DryRun {
			r.planned = append(r.planned, skill.Folder)
			r.result.Committed = append(r.result.Committed, state.Commit{Skill: skill.Name})
			r.print(apply.OK, "commit", skill.Name+": would be committed")
			continue
		}
		// Commit runs on after an interrupt, so the interrupt is checked before each skill.
		if err := r.ctx.Err(); err != nil {
			return err
		}
		hash, err := r.repo.Commit(r.ctx, fmt.Sprintf("chore(skills): sync %s from %s", skill.Name, r.env.Machine), skill.Folder)
		if err != nil {
			return err
		}
		r.result.Committed = append(r.result.Committed, state.Commit{Skill: skill.Name, Hash: hash})
		r.print(apply.OK, "commit", skill.Name+": committed")
	}
	return nil
}

func countWaiting(waiting []state.Waiting) string {
	counts := map[state.WaitReason]int{}
	for _, w := range waiting {
		counts[w.Why]++
	}
	var parts []string
	for _, why := range []state.WaitReason{state.WaitQuiet, state.WaitStaged, state.WaitNestedRepo, state.WaitCopied, state.WaitOutside} {
		if n := counts[why]; n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n, describeWait(why, n)))
		}
	}
	return strings.Join(parts, ", ")
}

func describeWait(why state.WaitReason, n int) string {
	files := "files"
	if n == 1 {
		files = "file"
	}
	switch why {
	case state.WaitQuiet:
		return files + " of own skills changed within the quiet period"
	case state.WaitStaged:
		return files + " of own skills with staged changes"
	case state.WaitNestedRepo:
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

// useScratch makes a dry run's later git commands write their objects into the scratch folder.
func (r *run) useScratch() error {
	if !r.opts.DryRun {
		return nil
	}
	var err error
	r.repo, err = r.repo.Scratch(r.ctx, r.scratch)
	return err
}

// update is step 3: take in what the remote has without opening a merge in the working tree.
// A merge is tested in memory and, when clean, committed and fast-forwarded to.
func (r *run) update() error {
	head, err := r.repo.Resolve(r.ctx, "HEAD")
	if err != nil {
		return err
	}
	upstream, err := r.repo.Resolve(r.ctx, r.upstream.Tracking)
	if err != nil {
		return err
	}
	r.target = head
	ahead, behind, err := r.repo.AheadBehind(r.ctx, head, upstream)
	if err != nil || behind == 0 {
		return err
	}
	update, target := state.FastForward, upstream
	if ahead > 0 {
		update = state.MergeCommit
		tree, conflicts, err := r.repo.TestMerge(r.ctx, head, upstream)
		switch {
		case refused(err):
			return r.stopRefused("git refused to test the merge: ", err)
		case err != nil:
			return err
		case len(conflicts) > 0:
			r.print(apply.Fail, "conflict", strings.Join(conflicts, ", "))
			if slices.Equal(conflicts, []string{config.LockFile}) {
				r.print(apply.Info, "next", state.LockConflictHint)
				return stop(state.SyncConflict, state.ReasonConflict, "only rig.lock.yaml conflicts: both sides built it from their own rig.ts changes", conflicts...)
			}
			return stop(state.SyncConflict, state.ReasonConflict, "this machine and the remote changed the same files", conflicts...)
		}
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
func (r *run) predictRefusal(head, target string, putBack bool) error {
	overlap, err := r.inTheWay(head, target)
	if err != nil {
		return err
	}
	if putBack {
		overlap = slices.DeleteFunc(overlap, func(c git.Change) bool { return c.Path == config.LockFile })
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

// push is step 4: push only when everything the remote lacks is own skills, judged by the tree
// difference and by the manifest as the checkout has it after the update.
func (r *run) push() error {
	upstream, err := r.repo.Resolve(r.ctx, r.upstream.Tracking)
	if err != nil {
		return err
	}
	ahead, _, err := r.repo.AheadBehind(r.ctx, r.target, upstream)
	if err != nil {
		return err
	}
	ahead += len(r.planned)
	if ahead == 0 {
		return nil
	}
	touched, err := r.repo.ChangedPaths(r.ctx, upstream, r.target)
	if err != nil {
		return err
	}
	for _, folder := range r.planned {
		touched = append(touched, folder+"/")
	}
	scope, err := r.scopeAfterUpdate(upstream)
	if err != nil {
		return err
	}
	if outside := scope.Outside(touched); len(outside) > 0 {
		r.result.Held, r.result.HeldBy = ahead, outside
		r.print(apply.Warn, "held", fmt.Sprintf("%s not pushed: they change files outside own skills (%s); push them yourself",
			commits(ahead), names.List(outside)))
		return nil
	}
	switch {
	case r.opts.DryRun:
		r.result.Pushed = ahead
		r.print(apply.OK, "push", "would push "+commits(ahead)+" of own skills")
	case r.opts.NoPush:
		r.print(apply.Info, "push", commits(ahead)+" of own skills not pushed (--no-push)")
	default:
		if err := r.repo.Push(r.ctx, r.upstream.Remote, r.target, r.upstream.Merge); err != nil {
			message := oneLine(git.Message(err))
			r.result.State = state.SyncPushFailed
			r.result.Reason = &state.Reason{Code: state.ReasonPushFailed, Message: message}
			r.print(apply.Fail, "push", "failed, retried next run: "+message)
			return nil
		}
		r.result.Pushed = ahead
		r.print(apply.OK, "push", "pushed "+commits(ahead)+" of own skills")
	}
	return nil
}

// scopeAfterUpdate reads rig.yaml again, since the update may have changed sync.commit or
// sync.manifest. A dry run's working tree has not moved, so it keeps the rig.yaml it started
// with.
func (r *run) scopeAfterUpdate(upstream string) (config.Scope, error) {
	rig, err := config.LoadRig(r.env.Apply.Repo)
	if err != nil {
		return config.Scope{}, err
	}
	return PushScope(r.ctx, r.repo, rig, upstream, r.target)
}

// ScopeAt is the scope of the working tree, with the skill folders at revs added, so that a
// skill deleted since one of them still counts.
func ScopeAt(ctx context.Context, repo git.Repo, rig config.Rig, revs ...string) (config.Scope, error) {
	scope, err := config.NewScope(repo.Dir, rig)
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
func PushScope(ctx context.Context, repo git.Repo, rig config.Rig, from, to string) (config.Scope, error) {
	scope, err := ScopeAt(ctx, repo, rig, from, to)
	if err != nil {
		return config.Scope{}, err
	}
	data, ok, err := repo.Show(ctx, to, rig.Sync.Manifest)
	if err != nil || !ok {
		return scope, err
	}
	committed, err := config.ParseCopiedSkills(rig.Sync.Manifest, data)
	if err != nil {
		return config.Scope{}, err
	}
	for name := range committed {
		scope.Copied[name] = true
	}
	return scope, nil
}

// apply is step 5: apply when the checkout moved, the last apply failed or stopped, the last
// unattended apply held back, or files waited for values.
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
		why = localLockNotFresh(r.env.Apply.Repo)
	}
	if why == "" {
		return nil
	}
	if r.opts.DryRun {
		r.print(apply.Info, "apply", "would run, "+why)
		return nil
	}
	r.print(apply.Info, "apply", "runs, "+why)
	env := r.env.Apply
	if env.Profile == "" {
		// A config that does not load leaves the profile empty, and apply saves why it stopped.
		// Anything else, such as a profile.local that cannot be read, stops the apply here.
		profile, err := config.ChooseProfile(config.Machine{}, env.Repo, env.OS)
		var broken *config.Error
		if err != nil && !errors.As(err, &broken) {
			return err
		}
		env.Profile = profile
	}
	report, err := apply.Run(r.ctx, env, apply.Options{Unattended: true})
	r.result.Apply = report.Saved
	return err
}

// localLockNotFresh says why a repo with lock: local needs apply although nothing else changed:
// its lock file is missing, stale or edited, and only apply builds it. It is "" otherwise.
func localLockNotFresh(repo string) string {
	rig, err := config.LoadRig(repo)
	if err != nil || rig.Config != config.TypeScript || rig.Lock != config.LockLocal {
		return ""
	}
	status, err := config.CheckLock(repo)
	if err != nil || status.State == config.LockFresh || status.State == config.LockNewer {
		return ""
	}
	return rig.LockPath() + " is " + string(status.State)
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
		text = text[:most] + "..."
	}
	return text
}

// inTheWay lists the local changes, ignored files included, that meet a path the update from
// head to target changes.
func (r *run) inTheWay(head, target string) ([]git.Change, error) {
	incoming, err := r.repo.ChangedPaths(r.ctx, head, target)
	if err != nil {
		return nil, err
	}
	changes, err := r.repo.Status(r.ctx)
	if err != nil {
		return nil, err
	}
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

// lockOnlyInTheWay says whether the one local change in the way of the update is a rig.lock.yaml
// that a build wrote, nobody staged, and that is fresh for the working tree's TypeScript. Sync
// puts that one back rather than stop.
func (r *run) lockOnlyInTheWay(head, target string) ([]byte, error) {
	if !r.committedLock() {
		return nil, nil
	}
	overlap, err := r.inTheWay(head, target)
	if err != nil || len(overlap) != 1 || overlap[0].Path != config.LockFile || overlap[0].Staged {
		return nil, err
	}
	if !r.repo.IndexMatchesHead(r.ctx, config.LockFile) {
		return nil, nil
	}
	repo := r.env.Apply.Repo
	path := filepath.Join(repo, config.LockFile)
	if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() {
		return nil, nil //nolint:nilerr // A lock file that is gone or a link is in the way as git says.
	}
	// One read: the bytes checked are the bytes kept, and compared again before any write.
	checked, err := os.ReadFile(path)
	if err != nil {
		return nil, nil //nolint:nilerr // As above.
	}
	status, err := config.CheckLockWith(r.rig.Runtime.Use, func(file string) ([]byte, error) {
		if file == config.LockFile {
			return checked, nil
		}
		return config.ReadInput(repo, file)
	})
	if err != nil || status.State != config.LockFresh {
		return nil, nil //nolint:nilerr // A lock file that cannot be checked stays in the way.
	}
	return checked, nil
}

// ensureHook makes the clone's pre-push hook match the rig.yaml of the commit the update left the
// checkout on, before the push, so a push the owner makes from a clone only sync ever set up is
// checked too. It reads the committed rig.yaml, never an edit nobody committed. A dry run changes
// nothing, and a rig.yaml that does not load leaves the hook.
func (r *run) ensureHook() error {
	if r.opts.DryRun {
		return nil
	}
	committed, err := r.repo.ReadFilesAt(r.ctx, "HEAD", []string{"rig.yaml"})
	if err != nil {
		return nil //nolint:nilerr // Before the first commit no rig.yaml is committed to follow.
	}
	rig, err := config.ParseRig(committed["rig.yaml"])
	if err != nil {
		return nil //nolint:nilerr // Push and apply report a rig.yaml that does not load.
	}
	result, err := hook.Ensure(r.ctx, r.env.Apply.Repo, hook.Wanted(rig))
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

// committedLock says whether the repo commits rig.lock.yaml, which is when sync merges it with
// the driver and may put it back.
func (r *run) committedLock() bool {
	return r.rig.Config == config.TypeScript && r.rig.Lock == config.LockCommitted
}

// moveTo fast-forwards the checkout from head to target. When git refuses only because of a
// rig.lock.yaml a build wrote and nobody staged, it puts back HEAD's and tries once more, and puts
// the rebuilt bytes back when that fails too. A dry run predicts the same.
func (r *run) moveTo(head, target string) error {
	if r.opts.DryRun {
		checked, err := r.lockOnlyInTheWay(head, target)
		if err != nil {
			return err
		}
		putBack := checked != nil
		if putBack {
			r.print(apply.Info, "lock", "would put back "+config.LockFile+" from HEAD, since a build nobody committed is in the way; the next apply at a terminal builds it again")
		}
		return r.predictRefusal(head, target, putBack)
	}
	if under, err := r.underIncoming(head, target); err != nil || len(under) > 0 {
		if err != nil {
			return err
		}
		return r.blockedBy(under)
	}
	err := r.repo.FastForward(r.ctx, target)
	if !refused(err) {
		return err
	}
	checked, checkErr := r.lockOnlyInTheWay(head, target)
	if checkErr != nil {
		return checkErr
	}
	if checked == nil {
		return r.stopRefused("git refused the update: ", err)
	}
	if err := r.putBackLock(checked); err != nil {
		return err
	}
	if err := r.repo.FastForward(r.ctx, target); err != nil {
		path := filepath.Join(r.env.Apply.Repo, config.LockFile)
		if writeErr := writeThroughRename(path, checked); writeErr != nil {
			return fmt.Errorf("git refused the update after %s was put back from HEAD, and the build could not be written back to %s: %w", config.LockFile, path, writeErr)
		}
		return r.stopRefused("git refused the update: ", err)
	}
	r.print(apply.Info, "lock", "put back "+config.LockFile+" from HEAD, since a build nobody committed was in the way; the next apply at a terminal builds it again")
	return nil
}

// putBackLock writes HEAD's rig.lock.yaml over the working tree's and returns the bytes it
// replaced. It touches only the file, and only when the index entry still equals HEAD's and the
// file still holds what was checked.
func (r *run) putBackLock(checked []byte) error {
	path := filepath.Join(r.env.Apply.Repo, config.LockFile)
	head, err := r.repo.ReadAt(r.ctx, "HEAD", []string{config.LockFile})
	if err != nil {
		return err
	}
	if !r.repo.IndexMatchesHead(r.ctx, config.LockFile) {
		return errors.New(config.LockFile + " was staged meanwhile; it stays")
	}
	if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() {
		return errors.Join(errors.New(config.LockFile+" is no plain file any more; it stays"), err)
	}
	if now, err := os.ReadFile(path); err != nil || !bytes.Equal(now, checked) {
		return errors.Join(errors.New(config.LockFile+" changed meanwhile; it stays"), err)
	}
	return writeThroughRename(path, head[config.LockFile])
}

// writeThroughRename writes data to path through a temporary file beside it, so a write that
// fails leaves the old file whole. The file keeps its mode.
func writeThroughRename(path string, data []byte) error {
	temp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	_, err = temp.Write(data)
	if info, statErr := os.Stat(path); err == nil && statErr == nil {
		err = temp.Chmod(info.Mode().Perm())
	}
	err = errors.Join(err, temp.Close())
	if err == nil {
		err = os.Rename(temp.Name(), path)
	}
	if err != nil {
		return errors.Join(err, os.Remove(temp.Name()))
	}
	return nil
}
