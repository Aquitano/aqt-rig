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
		Use:   "sync",
		Short: "Commit own skills, take in the remote's changes, push own skills, and apply",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			p := g.printer(sys)
			say := p.line
			busy := false
			events := []report.Event{report.Sync}
			var log io.WriteCloser
			defer func() {
				if !opts.DryRun && !busy {
					g.afterRun(cmd.Context(), sys, events, reportSource(scheduled), say)
				}
				if log != nil {
					_ = log.Close()
				}
			}()
			m, remembered, err := g.repoAndOS(sys)
			if err != nil {
				return fail(ExitFailed, err)
			}
			if !opts.DryRun {
				if log, err = openLog(status.SyncLog(state.Open(sys.Home))); err != nil {
					return fail(ExitFailed, err)
				}
				say = func(level apply.Level, label, text string) {
					p.line(level, label, text)
					fmt.Fprintf(log, "%s %-8s %s\n", sys.Now().UTC().Format(time.RFC3339), label, text)
				}
			}
			// Sync's apply step chooses the profile, since machines.yaml and the profiles may change
			// with the update.
			env := sync.Env{Apply: m.applyEnv(sys, say), Machine: sys.Hostname}
			env.Apply.Machine = remembered
			result, err := sync.Run(cmd.Context(), env, opts)
			switch {
			case errors.Is(err, sync.ErrBusy):
				busy = true
				say(apply.Info, "sync", "another aqt-rig run is in progress; this sync stops")
				return nil
			case err != nil:
				if scheduled && cmd.Context().Err() == nil {
					verifyScheduledSecrets(cmd.Context(), sys, say, m.repo, opts.DryRun)
				}
				return fail(ExitFailed, err)
			}
			g.result = syncResultOf(sys, m.repo, result, opts.DryRun)
			end := syncEnd(say, result, opts)
			if (scheduled || opts.DryRun) && cmd.Context().Err() == nil {
				verifyScheduledSecrets(cmd.Context(), sys, say, m.repo, opts.DryRun)
				if upgradeWhenDue(cmd.Context(), sys, m, say, opts.DryRun) {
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

// syncResult is how a sync ended and what its apply did, as status --json says them.
type syncResult struct {
	Sync  status.Sync  `json:"sync"`
	Apply *applyResult `json:"apply,omitempty"`
}

// syncResultOf is the result of the sync that ended with last. A dry run saves no record, so only
// last says how it would end. The saved apply holds the changes, which last leaves out.
func syncResultOf(sys *System, repo string, last state.SyncResult, dryRun bool) syncResult {
	st, err := state.Open(sys.Home).Load()
	record := &state.SyncRecord{Last: last}
	if err == nil && st.Sync != nil && !dryRun {
		record = st.Sync
	}
	rig, rigErr := config.LoadRig(repo)
	if rigErr != nil {
		rig = config.DefaultRig()
	}
	result := syncResult{Sync: status.SyncOf(record, rig, repo)}
	if err == nil && last.Apply != nil && st.Apply != nil {
		applied := applyResultOf(st.Apply, repo)
		result.Apply = &applied
	}
	return result
}

// syncEnd prints how the run ended and picks the exit code: 3 when sync stopped safely and
// needs the owner, 1 when something failed, 0 otherwise, offline included.
func syncEnd(say apply.Printer, result state.SyncResult, opts sync.Options) error {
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

// upgradeWhenDue runs the upgrade an unattended sync owes when none ran here or the last one is
// at least `upgrade.every` old, and says whether one ran. What goes wrong is said in lines and
// never changes sync's exit code; another upgrade holding the lock is no failure.
func upgradeWhenDue(ctx context.Context, sys *System, m machine, say apply.Printer, dryRun bool) bool {
	failed := func(err error) { say(apply.Fail, "upgrade", "failed: "+err.Error()) }
	rig, err := config.LoadRig(m.repo)
	if err != nil {
		failed(err)
		return false
	}
	due, err := upgrade.History{Store: state.Open(sys.Home)}.Due(rig.Upgrade.Every, sys.Now())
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
	case err != nil:
		failed(err)
	}
	return true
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
	var brief bool
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Show what this machine knows about itself, without fetching",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if g.json && brief {
				return fail(ExitUsage, errors.New("--json and --brief say the status in different ways; give one of them"))
			}
			repo, remembered, err := g.repoPath(sys)
			if err != nil {
				return fail(ExitFailed, err)
			}
			env, err := statusEnv(cmd.Context(), sys, repo, remembered, brief)
			if err != nil {
				return fail(ExitFailed, err)
			}
			s, err := status.Collect(cmd.Context(), env)
			if err != nil {
				return fail(ExitFailed, err)
			}
			switch {
			case g.json:
				if err := g.document(s); err != nil {
					return fail(ExitFailed, err)
				}
			case brief:
				if line := status.Brief(s, sys.Now()); line != "" {
					fmt.Fprintln(sys.Stdout, line)
				}
			default:
				status.Text(sys.Stdout, s, sys.Home, values.User(sys.Getenv), timerAdvice(sys, g, env.OS, env.Repo), sys.Now())
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&brief, "brief", false, "say one line, and only when something needs the owner")
	return cmd
}

// statusEnv is the machine status describes. A profile that cannot be chosen, such as an
// assigned one the repo does not declare, leaves the one machine.yaml remembers, so status still
// says everything else.
func statusEnv(ctx context.Context, sys *System, repo string, remembered config.Machine, brief bool) (status.Env, error) {
	system, err := config.CurrentOS()
	if err != nil {
		return status.Env{}, err
	}
	if err := runRig(ctx, sys, repo, false); err != nil {
		return status.Env{}, err
	}
	m := machine{repo: repo, os: system, profile: remembered.Profile}
	env := status.Env{
		Home: sys.Home, Repo: repo, OS: system, Machine: sys.Hostname, ID: remembered.ID, ExtensionsOff: remembered.ExtensionsOff, Version: sys.Version,
		Getenv: sys.Getenv, Environ: sys.Environ, Now: sys.Now, Upgrades: upgrade.History{Store: state.Open(sys.Home)}, Brief: brief,
	}
	if choice, err := config.ChooseProfile(remembered, repo, system); err != nil {
		env.ProfileError = err.Error()
	} else {
		m.profile, m.source = choice.Profile, choice.Source
	}
	env.Profile, env.ProfileSource = m.profile, m.source
	// The login line never shows the timer, so it does not wait for the scheduler.
	if job, err := scheduledFor(sys, m); err == nil && !brief {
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
	if spec, err := jobSpec(sys, m); err == nil {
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
