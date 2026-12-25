package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"

	"github.com/Aquitano/aqt-rig/internal/apply"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/report"
	"github.com/Aquitano/aqt-rig/internal/state"
	"github.com/Aquitano/aqt-rig/internal/status"
	"github.com/Aquitano/aqt-rig/internal/sync"
	"github.com/Aquitano/aqt-rig/internal/timer"
	"github.com/Aquitano/aqt-rig/internal/upgrade"
	"github.com/Aquitano/aqt-rig/internal/values"
)

func syncCommand(sys *System, g *globals) *cobra.Command {
	var opts sync.Options
	var scheduled bool
	cmd := &cobra.Command{
		Use:     "sync",
		Short:   "Commit own skills, take in the remote's changes, push own skills, and apply",
		Example: "aqt-rig sync --dry-run",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			say := g.printer(sys).line
			// left is a run another aqt-rig process does the work of, and the reporting.
			left := false
			events := []report.Event{report.Sync}
			var log io.WriteCloser
			defer func() {
				if !opts.DryRun && !left {
					g.afterRun(cmd.Context(), sys, events, reportSource(scheduled), say)
				}
				if log != nil {
					_ = log.Close()
				}
			}()
			m, remembered, err := g.repoAndOS(sys, "sync")
			if err != nil {
				return fail(ExitFailed, err)
			}
			if !opts.DryRun {
				if say, log, err = logged(sys, say); err != nil {
					return fail(ExitFailed, err)
				}
			}
			// Sync's apply step chooses the profile, since machines.yaml and the profiles may change
			// with the update.
			env := sync.Env{Apply: m.applyEnv(sys, say), Machine: sys.Hostname, Version: sys.Version}
			env.Apply.Machine = remembered
			opts.Scheduled = scheduled
			opts.Terminal = sys.Terminal
			result, err := sync.Run(cmd.Context(), env, opts)
			if err != nil {
				left, err = syncFailure(err, say)
				return err
			}
			g.result = syncResultOf(sys, m.repo, result, opts.DryRun)
			if binary := pinnedBinary(cmd.Context(), sys, say, m, remembered, result, opts); binary != "" {
				// Windows renames no open file, and the other process may rotate the log.
				_ = log.Close()
				left, err = g.handOver(cmd.Context(), sys, binary)
				return err
			}
			if !scheduled && !heldForPin(result.SyncResult) {
				followUpgrade(cmd.Context(), sys, say, m, opts.DryRun)
			}
			end := syncEnd(say, result, opts)
			if scheduled || opts.DryRun {
				if upgradeWhenDue(cmd.Context(), sys, m, result.SyncResult, say, opts.DryRun) {
					events = append(events, report.Upgrade)
				}
			}
			return end
		},
	}
	cmd.Flags().BoolVar(&opts.DryRun, "dry-run", false, "fetch and say what sync would do; change nothing else")
	cmd.Flags().BoolVar(&opts.NoPush, "no-push", false, "do everything except pushing")
	cmd.Flags().BoolVar(&scheduled, timer.ScheduledFlag, false, "run as the timer does: also upgrade when an upgrade is due")
	_ = cmd.Flags().MarkHidden(timer.ScheduledFlag)
	return cmd
}

func syncFailure(err error, say apply.Printer) (bool, error) {
	switch {
	case errors.Is(err, sync.ErrBusy):
		say(apply.Info, "sync", "another aqt-rig run is in progress; this sync stops")
		return true, nil
	case errors.Is(err, state.ErrRollbackHold):
		// A line, since the log of the timer's sync keeps only those.
		say(apply.Fail, "stopped", err.Error())
		return false, fail(ExitAttention, errQuiet)
	default:
		return false, fail(ExitFailed, err)
	}
}

// heldForPin says the incoming commit's pin held the sync back, so the working tree still has the
// pin from before, which may allow a release the incoming one refuses.
func heldForPin(result state.SyncResult) bool {
	return result.Reason != nil && result.Reason.Code == state.ReasonRigVersion
}

// syncResult is how a sync ended and what its apply did, as status --json says them.
type syncResult struct {
	Sync     status.Sync  `json:"sync"`
	DryRun   bool         `json:"dry_run"`
	Apply    *applyResult `json:"apply,omitempty"`
	Settings *applyResult `json:"settings,omitempty"`
}

// The saved sync record has the history. Only this run's report has the apply decisions.
func syncResultOf(sys *System, repo string, run sync.Result, dryRun bool) syncResult {
	st, err := state.Open(sys.Home).Load()
	record := &state.SyncRecord{Last: run.SyncResult}
	if err == nil && st.Sync != nil && !dryRun {
		record = st.Sync
	}
	rig, rigErr := config.LoadRig(repo)
	if rigErr != nil {
		rig = config.DefaultRig()
	}
	result := syncResult{Sync: status.SyncOf(record, rig, repo), DryRun: dryRun}
	if run.Report != nil {
		result.Apply = applyResultOf(*run.Report, repo, sys.Home)
	}
	if s := run.Settings; s != nil && s.Settings != nil {
		result.Settings = &applyResult{decisionsOf(*s, dryRun), status.ApplyOf(s.Settings, repo, sys.Home), s.Settings.Waiting}
	}
	return result
}

// syncEnd prints how the run ended and picks the exit code: 3 when sync stopped safely and
// needs the owner, 1 when something failed, 0 otherwise, offline included.
func syncEnd(say apply.Printer, run sync.Result, opts sync.Options) error {
	result := run.SyncResult
	message := ""
	if result.Reason != nil {
		message = ": " + result.Reason.Message
	}
	switch result.State {
	case state.SyncConflict, state.SyncBlocked:
		say(apply.Fail, "stopped", string(result.State)+message+"; sync needs you before it continues")
		return fail(ExitAttention, errQuiet)
	case state.SyncPushFailed, state.SyncError:
		say(apply.Fail, "failed", string(result.State)+message)
		return fail(ExitFailed, errQuiet)
	case state.SyncOffline:
		say(apply.Warn, "done", "offline, the next sync tries again")
		return nil
	case state.SyncOK, state.SyncNever:
	}
	if a := result.Apply; a != nil && len(a.Failed) > 0 {
		say(apply.Fail, "failed", "apply failed: "+joinNames(a.Failed))
		return fail(ExitFailed, errQuiet)
	}
	for _, s := range []*apply.Report{run.Settings, run.AfterShare} {
		if s != nil && len(s.Failed) > 0 {
			say(apply.Fail, "failed", "the settings check failed: "+joinNames(s.Failed))
			return fail(ExitFailed, errQuiet)
		}
	}
	switch {
	case opts.DryRun && result.LocalOnly:
		say(apply.OK, "done", "dry run; nothing changed")
	case opts.DryRun:
		say(apply.OK, "done", "dry run; fetched, nothing else changed")
	default:
		say(apply.OK, "done", "ok")
	}
	return nil
}

// upgradeWhenDue runs the upgrade an unattended sync owes when rig.yaml names a package manager
// and none ran here or the last one is at least `upgrade.every` old, and says whether one ran.
// What goes wrong is said in lines and never changes sync's exit code; another upgrade holding
// the lock is no failure.
func upgradeWhenDue(ctx context.Context, sys *System, m machine, last state.SyncResult, say apply.Printer, dryRun bool) bool {
	if ctx.Err() != nil {
		return false
	}
	failed := func(err error) { say(apply.Fail, "upgrade", "failed: "+err.Error()) }
	rig, err := config.LoadRig(m.repo)
	if err == nil && len(rig.Upgrade.Managers) == 0 {
		return false
	}
	if status.HeldBack(&state.SyncRecord{Last: last}, m.repo, rig, sys.Version) {
		say(apply.Info, "upgrade", "waits until this machine runs the release the repo pins")
		return false
	}
	if err != nil {
		failed(err)
		return false
	}
	due, err := upgrade.History{Store: state.Open(sys.Home)}.Due(rig.Upgrade.Every, rig.Sync.Every, sys.Now())
	switch {
	case err != nil:
		failed(err)
		return false
	case dryRun:
		say(apply.Info, "upgrade", pick(due, "due, the timer's next sync runs it", "not due"))
		return false
	case !due:
		return false
	}
	env, err := upgradeEnv(sys, rig, say)
	if err != nil {
		failed(err)
		return false
	}
	_, err = upgrade.Run(ctx, env, false)
	switch {
	case errors.Is(err, upgrade.ErrBusy):
		return false
	case errors.Is(err, state.ErrRollbackHold):
		// A rollback began after the sync.
		say(apply.Info, "upgrade", "waits: "+err.Error())
		return false
	case err != nil:
		failed(err)
	}
	return true
}

// logged is say that also writes each line to the sync log.
func logged(sys *System, say apply.Printer) (apply.Printer, io.WriteCloser, error) {
	log, err := openLog(status.SyncLog(state.Open(sys.Home)))
	if err != nil {
		return say, nil, err
	}
	return func(level apply.Level, label, text string) {
		say(level, label, text)
		fmt.Fprintf(log, "%s %-8s %s\n", sys.Now().UTC().Format(time.RFC3339), label, text)
	}, log, nil
}

// openLog opens the sync log for appending. A log over a megabyte becomes sync.log.1 first.
func openLog(path string) (io.WriteCloser, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	const most = 1 << 20
	if info, err := os.Stat(path); err == nil && info.Size() > most {
		if err := os.Rename(path, path+".1"); err != nil {
			return nil, err
		}
	}
	return os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
}

func statusCommand(sys *System, g *globals) *cobra.Command {
	return &cobra.Command{
		Use:     "status",
		Short:   "Show what this machine knows about itself, without fetching",
		Example: "aqt-rig status",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			repo, remembered, err := g.readRepo(sys)
			if err != nil {
				return fail(ExitFailed, err)
			}
			env, err := statusEnv(cmd.Context(), sys, repo.Path, remembered)
			if err != nil {
				return fail(ExitFailed, err)
			}
			env.NotChosen = !repo.Chosen()
			s, err := status.Collect(cmd.Context(), env)
			if err != nil {
				return fail(ExitFailed, err)
			}
			switch {
			case g.json:
				if err := g.document(s); err != nil {
					return fail(ExitFailed, err)
				}
			default:
				status.Text(sys.Stdout, s, sys.Home, values.User(sys.Getenv), timerAdvice(sys, g, env.OS, env.Repo), sys.Now())
			}
			return nil
		},
	}
}

// statusEnv is the machine status describes. A profile that cannot be chosen, such as an
// assigned one the repo does not declare, leaves the one machine.yaml remembers, so status still
// says everything else.
func statusEnv(ctx context.Context, sys *System, repo string, remembered config.Machine) (status.Env, error) {
	system, err := config.CurrentOS()
	if err != nil {
		return status.Env{}, err
	}
	if _, err := runRig(ctx, sys, repo, false); err != nil {
		return status.Env{}, err
	}
	m := machine{repo: repo, os: system, profile: remembered.Profile}
	env := status.Env{
		Home: sys.Home, Repo: repo, OS: system, Machine: sys.Hostname, ID: remembered.ID, ExtensionsOff: remembered.ExtensionsOff, Version: sys.Version,
		Getenv: sys.Getenv, Environ: sys.Environ, Now: sys.Now,
	}
	if choice, err := config.ChooseProfile(remembered, repo, system); err != nil {
		env.ProfileError = err.Error()
	} else {
		m.profile, m.source = choice.Profile, choice.Source
	}
	env.Profile, env.ProfileSource = m.profile, m.source
	if job, err := scheduledFor(sys, m); err == nil {
		env.Scheduler = job
	}
	return env, nil
}

// scheduledFor is the scheduler as status asks it about the job of m.
func scheduledFor(sys *System, m machine) (scheduledJob, error) {
	s, err := scheduler(sys, m)
	if err != nil {
		return scheduledJob{}, err
	}
	job := scheduledJob{Scheduler: s}
	if spec, _, err := jobSpec(sys, m); err == nil {
		job.want = &spec
	}
	return job, nil
}

// scheduledJob is the scheduler as status asks it, with the job `timer on` would schedule now.
type scheduledJob struct {
	*timer.Scheduler
	want *timer.Spec
}

func (j scheduledJob) State(ctx context.Context) (status.TimerState, error) {
	return j.Scheduler.State(ctx, j.want)
}
