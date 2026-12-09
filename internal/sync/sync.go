// Package sync keeps the owner's own skills in step between machines: it commits them, takes
// in what the remote has, pushes what is only own skills, and applies the result. Anything it
// cannot do safely it leaves for the owner and records why.
package sync

import (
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
		if st, err := r.store.Load(); err == nil && st.Sync != nil {
			r.result.WantedRelease = st.Sync.Last.WantedRelease
		}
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
		r.result.WantedRelease = st.Sync.Last.WantedRelease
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
	// planned is what a dry run would commit: a skill's folder with a slash at its end, and a
	// marked file's path. Push and apply count them as commits.
	planned []string
	// target is the commit the checkout is on after the update, or would be in a dry run.
	target string
	// head is HEAD after step 1, and upstreamHead is the tracking commit after fetch.
	head         string
	upstreamHead string
	ahead        int
	aheadKnown   bool
	// headRigYAML is the committed rig.yaml of target, reused by ensureHook.
	headRigYAML    []byte
	hasHeadRigYAML bool
	// hooksDir and commonDir are resolved in ready and reused by ensureHook.
	hooksDir  string
	commonDir string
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
		if config.CheckPin(r.rig.Pin, r.env.Version).Verdict == config.PinMismatch {
			return r.holdForPin(r.rig.Pin)
		}
		return err
	}
	// Step 1 reads the marks from what rig.ts builds.
	if r.env.Apply.Build != nil {
		r.env.Apply.Build(r.ctx)
	}
	if err := r.ready(); err != nil {
		return err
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
	want := r.rig.Sync.Branch
	st, err := r.repo.SyncReady(r.ctx, want)
	if err != nil {
		return err
	}
	if st.Operation != git.NoOperation {
		return stop(state.SyncBlocked, state.ReasonInProgress, fmt.Sprintf("a %s is in progress; finish or abort it", st.Operation))
	}
	switch {
	case st.Branch == "":
		return stop(state.SyncBlocked, state.ReasonDetached, "HEAD is detached; sync works only on "+want)
	case st.Branch != want:
		return stop(state.SyncBlocked, state.ReasonNotOnBranch, fmt.Sprintf("the checkout is on %s; sync works only on %s", st.Branch, want))
	}
	r.repo = st.Repo
	r.head = st.Head
	r.hooksDir = st.HooksDir
	r.commonDir = st.CommonDir
	if st.HasUpstream {
		r.upstream = st.Upstream
		return nil
	}
	hasRemote, err := r.repo.HasRemote(r.ctx)
	switch {
	case err != nil:
		return err
	case hasRemote:
		return stop(state.SyncBlocked, state.ReasonNoUpstream, st.Branch+" has no upstream on a remote")
	}
	r.result.LocalOnly = true
	return nil
}

// stayLocal stands in for steps 2 to 4 in a repo without a remote: there is nothing to fetch,
// take in or push.
func (r *run) stayLocal() error {
	r.target = r.head
	r.print(apply.Info, "remote", "none, the repo is local only; sync commits and applies, and fetches and pushes nothing")
	if r.target == "" {
		return r.holdForPin(r.rig.Pin)
	}
	return r.holdForPinAt(r.target)
}

// commit is step 1: commit each own skill that has been quiet, one commit per skill, limited
// to its folder, then each repo file a link marks with sync: true.
func (r *run) commit() error {
	head := r.head
	if head == "" {
		head = git.Head(r.ctx, r.repo.Dir)
		r.head = head
	}
	changes, err := r.repo.Status(r.ctx)
	if err != nil {
		return err
	}
	if len(changes) == 0 {
		_, err = config.NewScope(r.repo.Dir, r.rig)
		return err
	}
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
		if r.opts.DryRun {
			r.planned = append(r.planned, skill.Folder+"/")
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
		r.head = hash
		r.result.Committed = append(r.result.Committed, state.Commit{Skill: skill.Name, Hash: hash})
		r.print(apply.OK, "commit", skill.Name+": committed")
	}
	return r.commitFiles(pending.Files)
}

// commitFiles commits each marked file that is ready, one commit per file or folder.
func (r *run) commitFiles(marks []config.Mark) error {
	for _, mark := range marks {
		if r.opts.DryRun {
			r.planned = append(r.planned, mark.Path)
			r.result.Committed = append(r.result.Committed, state.Commit{File: mark.Path})
			r.print(apply.OK, "commit", mark.Path+": would be committed")
			continue
		}
		if err := r.ctx.Err(); err != nil {
			return err
		}
		hash, err := r.repo.Commit(r.ctx, fmt.Sprintf("chore(files): sync %s from %s", mark.Path, r.env.Machine), mark.Path)
		if err != nil {
			return err
		}
		r.head = hash
		r.result.Committed = append(r.result.Committed, state.Commit{File: mark.Path, Hash: hash})
		r.print(apply.OK, "commit", mark.Path+": committed")
	}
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
	head, upstream, headRig, rigChecked, err := r.resolveUpdate()
	if err != nil {
		return err
	}
	r.target, r.upstreamHead = head, upstream
	ahead, behind, err := r.repo.AheadBehind(r.ctx, head, upstream)
	switch {
	case err != nil:
		return err
	case behind == 0:
		r.ahead, r.aheadKnown = ahead, true
		if rigChecked {
			r.headRigYAML, r.hasHeadRigYAML = headRig, true
			rig, _ := config.ParseRig(headRig)
			return r.holdForPin(rig.Pin)
		}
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
	if err := r.holdForPinAt(tree); err != nil {
		return err
	}
	if ahead > 0 {
		message := fmt.Sprintf("chore(sync): merge %s on %s", strings.TrimPrefix(r.upstream.Tracking, "refs/remotes/"), r.env.Machine)
		if target, err = r.repo.CommitTree(r.ctx, tree, message, head, upstream); err != nil {
			return err
		}
	} else {
		r.ahead, r.aheadKnown = 0, true
	}
	if err := r.moveTo(head, target); err != nil {
		return err
	}
	r.target, r.result.Update, r.result.Incoming = target, update, behind
	r.print(apply.OK, "update", fmt.Sprintf("%s %s, %s incoming", would(r.opts.DryRun, "would", "did a"), update, commits(behind)))
	return nil
}

func (r *run) resolveUpdate() (head, upstream string, headRig []byte, rigChecked bool, err error) {
	head = r.head
	if head == "" {
		if head, err = r.repo.Resolve(r.ctx, "HEAD"); err != nil {
			return "", "", nil, false, err
		}
	}
	if r.opts.DryRun {
		upstream, err = r.repo.Resolve(r.ctx, r.upstream.Tracking)
		return head, upstream, nil, false, err
	}
	upstream, headRig, rigChecked, err = r.repo.ResolveAndReadFile(r.ctx, r.upstream.Tracking, head, "rig.yaml")
	return head, upstream, headRig, rigChecked, err
}

func (r *run) holdForPinAt(commit string) error {
	var data []byte
	if r.opts.DryRun {
		var err error
		if data, _, err = r.repo.Show(r.ctx, commit, "rig.yaml"); err != nil {
			return err
		}
	} else {
		committed, err := r.repo.ReadFilesAt(r.ctx, commit, []string{"rig.yaml"})
		if err != nil {
			return err
		}
		data = committed["rig.yaml"]
		r.headRigYAML, r.hasHeadRigYAML = data, true
	}
	// Apply reports the other problems, since the pinned release may know keys this one does not.
	rig, _ := config.ParseRig(data)
	return r.holdForPin(rig.Pin)
}

func (r *run) holdForPin(pin config.Pin) error {
	check := config.CheckPin(pin, r.env.Version)
	if !apply.HeldByPin(r.print, check) {
		r.result.WantedRelease = ""
		return nil
	}
	r.result.WantedRelease = string(check.Want)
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

// push is step 4: push only when everything the remote lacks is own skills, judged by the tree
// difference and by the manifest as the checkout has it after the update.
func (r *run) push() error {
	upstream := r.upstreamHead
	ahead := r.ahead
	if !r.aheadKnown {
		var err error
		if ahead, _, err = r.repo.AheadBehind(r.ctx, r.target, upstream); err != nil {
			return err
		}
	}
	ahead += len(r.planned)
	if ahead == 0 {
		return nil
	}
	touched, err := r.repo.ChangedPaths(r.ctx, upstream, r.target)
	if err != nil {
		return err
	}
	touched = append(touched, r.planned...)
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
	what := ownWhat(scope, touched)
	switch {
	case r.opts.DryRun:
		r.result.Pushed = ahead
		r.print(apply.OK, "push", "would push "+commits(ahead)+" of "+what)
	case r.opts.NoPush:
		r.print(apply.Info, "push", commits(ahead)+" of "+what+" not pushed (--no-push)")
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
// unattended apply held back, or files waited for values. Otherwise a rig.ts that did not build
// at the start still stops the run.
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
	}
	if why == "" {
		_, err := config.LoadProfiles(r.env.Apply.Repo)
		return err
	}
	if r.opts.DryRun {
		r.print(apply.Info, "apply", "would run, "+why)
		return nil
	}
	r.print(apply.Info, "apply", "runs, "+why)
	report, err := apply.Run(r.ctx, r.env.Apply, apply.Options{Unattended: true, Head: r.target})
	if saved := report.Saved; saved != nil {
		withoutChanges := *saved
		withoutChanges.Changes = state.Changes{}
		r.result.Apply = &withoutChanges
	}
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

// ensureHook makes the clone's pre-push hook match the rig.yaml of the commit the update left the
// checkout on, before the push, so a push the owner makes from a clone only sync ever set up is
// checked too. It reads the committed rig.yaml, never an edit nobody committed. A dry run changes
// nothing, and a rig.yaml that does not load leaves the hook.
func (r *run) ensureHook() error {
	if r.opts.DryRun || !r.hasHeadRigYAML {
		return nil
	}
	rig, err := config.ParseRig(r.headRigYAML)
	if err != nil {
		return nil //nolint:nilerr // Push and apply report a rig.yaml that does not load.
	}
	var result hook.Result
	if r.hooksDir != "" && r.commonDir != "" {
		result, err = hook.EnsureIn(r.hooksDir, r.commonDir, rig.Hooks.PrePush)
	} else {
		result, err = hook.Ensure(r.ctx, r.env.Apply.Repo, rig.Hooks.PrePush)
	}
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
