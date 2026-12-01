package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"

	"github.com/Aquitano/aqt-rig/internal/apply"
	"github.com/Aquitano/aqt-rig/internal/state"
	"github.com/Aquitano/aqt-rig/internal/status"
	"github.com/Aquitano/aqt-rig/internal/sync"
	"github.com/Aquitano/aqt-rig/internal/upgrade"
)

func syncCommand(sys *System, g *globals) *cobra.Command {
	var opts sync.Options
	cmd := &cobra.Command{
		Use:   "sync",
		Short: "Commit own skills, take in the remote's changes, push own skills, and apply",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			m, err := g.machine(sys)
			if err != nil {
				return fail(ExitFailed, err)
			}
			p := g.printer(sys)
			say := p.line
			if !opts.DryRun {
				log, err := openLog(status.SyncLog(state.Open(sys.Home)))
				if err != nil {
					return fail(ExitFailed, err)
				}
				defer func() { _ = log.Close() }()
				say = func(level apply.Level, label, text string) {
					p.line(level, label, text)
					fmt.Fprintf(log, "%s %-8s %s\n", sys.Now().UTC().Format(time.RFC3339), label, text)
				}
			}
			env := sync.Env{Apply: m.applyEnv(sys, say), Machine: sys.Hostname}
			result, err := sync.Run(context.Background(), env, opts)
			switch {
			case errors.Is(err, sync.ErrBusy):
				say(apply.Info, "sync", "another sync is running; this one stops")
				return nil
			case err != nil:
				return fail(ExitFailed, err)
			}
			return syncEnd(say, result, opts)
		},
	}
	cmd.Flags().BoolVar(&opts.DryRun, "dry-run", false, "fetch and say what sync would do; change nothing else")
	cmd.Flags().BoolVar(&opts.NoPush, "no-push", false, "do everything except pushing")
	return cmd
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
	if opts.DryRun {
		say(apply.OK, "done", "dry run; fetched, nothing else changed")
	} else {
		say(apply.OK, "done", "ok")
	}
	return nil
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
	var asJSON, brief bool
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Show what this machine knows about itself, without fetching",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			m, err := g.machine(sys)
			if err != nil {
				return fail(ExitFailed, err)
			}
			env := status.Env{
				Home: sys.Home, Repo: m.repo, OS: m.os, Profile: m.profile, Machine: sys.Hostname,
				Getenv: sys.Getenv, Now: sys.Now, Upgrades: upgrade.History{Store: state.Open(sys.Home)},
			}
			// The login line never shows the timer, so it does not wait for the scheduler.
			if s, err := scheduler(sys, m); err == nil && !brief {
				env.Scheduler = s
			}
			s, err := status.Collect(context.Background(), env)
			if err != nil {
				return fail(ExitFailed, err)
			}
			switch {
			case asJSON:
				data, err := json.MarshalIndent(s, "", "  ")
				if err != nil {
					return fail(ExitFailed, err)
				}
				fmt.Fprintln(sys.Stdout, string(data))
			case brief:
				if line := status.Brief(s, sys.Now()); line != "" {
					fmt.Fprintln(sys.Stdout, line)
				}
			default:
				status.Text(sys.Stdout, s, sys.Home, sys.Now())
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "say the status as JSON")
	cmd.Flags().BoolVar(&brief, "brief", false, "say one line, and only when something needs the owner")
	cmd.MarkFlagsMutuallyExclusive("json", "brief")
	return cmd
}
