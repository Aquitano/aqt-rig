package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"

	"github.com/Aquitano/aqt-rig/internal/apply"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/git"
	"github.com/Aquitano/aqt-rig/internal/lock"
	"github.com/Aquitano/aqt-rig/internal/state"
	"github.com/Aquitano/aqt-rig/internal/sync"
	"github.com/Aquitano/aqt-rig/internal/timer"
	"github.com/Aquitano/aqt-rig/internal/upgrade"
)

func initCommand(sys *System, g *globals) *cobra.Command {
	var profile string
	var noTimer bool
	cmd := &cobra.Command{
		Use:   "init [<git-url>]",
		Short: "Set this machine up from the config repository and turn the timer on",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			p := g.printer(sys)
			m, err := g.machine(sys)
			if err != nil {
				return fail(ExitFailed, err)
			}
			report, err := setUp(ctx, sys, p, &m, profile, args)
			if err != nil {
				return fail(ExitFailed, err)
			}
			if !noTimer {
				if err := turnOn(ctx, sys, p, m); err != nil {
					return fail(ExitFailed, err)
				}
			}
			if len(report.Failed) > 0 {
				p.line(apply.Fail, "failed", joinNames(report.Failed))
				return fail(ExitFailed, errQuiet)
			}
			p.line(apply.OK, "done", "this machine is set up")
			return nil
		},
	}
	cmd.Flags().StringVar(&profile, "profile", "", "the profile this machine uses (default: the one it remembers, else the one for its OS)")
	cmd.Flags().BoolVar(&noTimer, "no-timer", false, "leave the timer as it is")
	return cmd
}

// checkout clones the repo when it is missing and a URL is given, and otherwise uses the
// checkout that is there.
func checkout(ctx context.Context, sys *System, p printer, repo string, args []string) error {
	_, err := os.Stat(repo)
	switch {
	case err == nil:
		if len(args) == 1 {
			p.line(apply.Info, "repo", repo+" exists, so nothing is cloned")
		}
		return nil
	case !errors.Is(err, fs.ErrNotExist):
		return err
	case len(args) == 0:
		return fmt.Errorf("there is no checkout at %s; give the URL of the config repository to clone it there", repo)
	}
	p.line(apply.Info, "clone", args[0]+" into "+repo)
	var terminal io.Reader
	if sys.Terminal {
		terminal = sys.Stdin
	}
	return git.Clone(ctx, args[0], repo, terminal, sys.Stderr)
}

// rememberedProfile is the profile machine.yaml remembers, else the one the old installer
// remembered in the repo, else the OS default. g.machine chose it before the repo existed.
func rememberedProfile(sys *System, m machine) (string, error) {
	remembered, err := config.LoadMachine(sys.Home)
	if err != nil {
		return "", err
	}
	return config.ChooseProfile(remembered, m.repo, m.os)
}

var errRunning = errors.New("another aqt-rig run is in progress; run this again when it ends")

// takeRunLock takes the lock sync holds, so a manual apply and the one a sync runs never
// change the same files at once.
func takeRunLock(sys *System) (*lock.Lock, error) {
	held, err := lock.Take(sync.LockFile(state.Open(sys.Home)))
	if errors.Is(err, lock.ErrHeld) {
		return nil, errRunning
	}
	return held, err
}

// setUp clones the repo if needed, saves the machine's profile and applies it, all under the
// run lock. The lock is released before the timer is turned on, since launchd starts a sync
// right away.
func setUp(ctx context.Context, sys *System, p printer, m *machine, profile string, args []string) (apply.Report, error) {
	held, err := takeRunLock(sys)
	if err != nil {
		return apply.Report{}, err
	}
	defer func() { _ = held.Release() }()
	if err := checkout(ctx, sys, p, m.repo, args); err != nil {
		return apply.Report{}, err
	}
	if profile != "" {
		m.profile = profile
	} else if m.profile, err = rememberedProfile(sys, *m); err != nil {
		return apply.Report{}, err
	}
	if _, err := config.Load(m.repo, m.profile, m.os); err != nil {
		return apply.Report{}, err
	}
	changed, err := config.SaveMachine(sys.Home, config.Machine{Repo: m.repo, Profile: m.profile})
	if err != nil {
		return apply.Report{}, err
	}
	p.line(apply.OK, "machine", fmt.Sprintf("profile %s, repo %s%s", m.profile, m.repo, pick(changed, "", ", unchanged")))
	return runApply(ctx, sys, *m, p, apply.Options{})
}

// runApply runs apply; the caller holds the run lock unless this is a dry run.
func runApply(ctx context.Context, sys *System, m machine, p printer, opts apply.Options) (apply.Report, error) {
	env := m.applyEnv(sys, p.line)
	if sys.Terminal && !opts.DryRun {
		env.Prompter = sys.Prompter
	}
	return apply.Run(ctx, env, opts)
}

var errNoRunner = errors.New("this build cannot run other programs")

func scheduler(sys *System, m machine) (*timer.Scheduler, error) {
	if sys.Runner == nil {
		return nil, errNoRunner
	}
	host := timer.Host{
		OS: m.os, Home: sys.Home, UID: sys.UID,
		SystemRoot: cmp.Or(sys.Getenv("SystemRoot"), `C:\Windows`), StateDir: state.Open(sys.Home).Dir(),
	}
	return timer.New(cmp.Or(sys.Getenv("AQT_RIG_TIMER_NAME"), timer.DefaultName), host, sys.Runner(sys.Home))
}

func turnOn(ctx context.Context, sys *System, p printer, m machine) error {
	rig, err := config.LoadRig(m.repo)
	if err != nil {
		return err
	}
	if sys.Executable == "" {
		return errors.New("cannot tell where this binary is, so the jobs could not run it")
	}
	s, err := scheduler(sys, m)
	if err != nil {
		return err
	}
	scheduled, err := s.On(ctx, timer.Spec{Binary: sys.Executable, Home: sys.Home, Repo: m.repo, SyncEvery: rig.Sync.Every, UpgradeEvery: rig.Upgrade.Every})
	for _, job := range scheduled {
		every := string(rig.Upgrade.Every)
		if job == s.Name(timer.Sync) {
			every = "every " + interval(rig.Sync.Every)
		}
		p.line(apply.OK, "timer", fmt.Sprintf("%s scheduled, %s", job, every))
	}
	return err
}

func interval(d time.Duration) string {
	if d%time.Hour == 0 {
		return fmt.Sprintf("%dh", d/time.Hour)
	}
	return fmt.Sprintf("%dm", d/time.Minute)
}

func timerCommand(sys *System, g *globals) *cobra.Command {
	return &cobra.Command{
		Use:       "timer on|off",
		Short:     "Schedule sync and upgrade, or remove them from the scheduler",
		Args:      cobra.MatchAll(cobra.ExactArgs(1), cobra.OnlyValidArgs),
		ValidArgs: []string{"on", "off"},
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			p := g.printer(sys)
			m, err := g.machine(sys)
			if err != nil {
				return fail(ExitFailed, err)
			}
			if args[0] == "on" {
				if err := turnOn(ctx, sys, p, m); err != nil {
					return fail(ExitFailed, err)
				}
				return nil
			}
			s, err := scheduler(sys, m)
			if err != nil {
				return fail(ExitFailed, err)
			}
			changes, err := s.Off(ctx)
			for _, c := range changes {
				p.line(apply.OK, "timer", c.Job+" "+pick(c.Changed, "removed", "was not scheduled"))
			}
			if err != nil {
				return fail(ExitFailed, err)
			}
			return nil
		},
	}
}

func upgradeCommand(sys *System, g *globals) *cobra.Command {
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "upgrade",
		Short: "Upgrade the tools mise and Homebrew installed, within the versions their files allow",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			p := g.printer(sys)
			m, err := g.machine(sys)
			if err != nil {
				return fail(ExitFailed, err)
			}
			rig, err := config.LoadRig(m.repo)
			if err != nil {
				return fail(ExitFailed, err)
			}
			if sys.Runner == nil {
				return fail(ExitFailed, errNoRunner)
			}
			env := upgrade.Env{Run: sys.Runner(sys.Home), Managers: rig.Upgrade.Managers, Store: state.Open(sys.Home), Print: p.line, Now: sys.Now}
			if !sys.Terminal {
				env.Limit = upgrade.UnattendedLimit
			}
			result, err := upgrade.Run(cmd.Context(), env, dryRun)
			switch {
			case errors.Is(err, upgrade.ErrBusy):
				p.line(apply.Info, "upgrade", "another upgrade is running; this one stops")
				return nil
			case err != nil:
				return fail(ExitFailed, err)
			}
			var failed []string
			for _, manager := range result.Managers {
				if manager.Outcome == state.UpgradeFailed {
					failed = append(failed, manager.Manager)
				}
			}
			switch {
			case len(failed) > 0:
				p.line(apply.Fail, "failed", joinNames(failed))
				return fail(ExitFailed, errQuiet)
			case dryRun:
				p.line(apply.OK, "done", "dry run, nothing changed")
			default:
				p.line(apply.OK, "done", "upgraded")
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "list what is outdated and change nothing")
	return cmd
}

func pick(first bool, a, b string) string {
	if first {
		return a
	}
	return b
}

// executable is the absolute path of the running binary, with links resolved.
func executable() string {
	path, err := os.Executable()
	if err != nil {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved
	}
	return path
}
