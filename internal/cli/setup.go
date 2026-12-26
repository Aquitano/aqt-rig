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
	"strings"
	"time"

	"charm.land/huh/v2"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/Aquitano/aqt-rig/internal/apply"
	"github.com/Aquitano/aqt-rig/internal/command"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/git"
	"github.com/Aquitano/aqt-rig/internal/lock"
	"github.com/Aquitano/aqt-rig/internal/report"
	"github.com/Aquitano/aqt-rig/internal/state"
	"github.com/Aquitano/aqt-rig/internal/status"
	"github.com/Aquitano/aqt-rig/internal/sync"
	"github.com/Aquitano/aqt-rig/internal/timer"
	"github.com/Aquitano/aqt-rig/internal/upgrade"
	"github.com/Aquitano/aqt-rig/internal/values"
)

func initCommand(sys *System, g *globals) *cobra.Command {
	var profile string
	var noTimer, replace bool
	var installFlag string
	var fleet fleetFlags
	cmd := &cobra.Command{
		Use:     "init [<git-url>]",
		Short:   "Set this machine up from the config repository and turn the timer on",
		Example: "aqt-rig init https://github.com/you/dotfiles.git",
		Args: func(cmd *cobra.Command, args []string) error {
			// pflag takes the flag after a bare --profile as its name, and that flag's value as an argument.
			if name, _, _ := strings.Cut(profile, "="); strings.HasPrefix(name, "--") && cmd.Flag(name[2:]) != nil {
				return fail(ExitUsage, fmt.Errorf("--profile needs a name, and got %s, which is another flag", name))
			}
			return cobra.MaximumNArgs(1)(cmd, args)
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			p := g.printer(sys)
			install, err := initUsage(sys, installFlag, fleet, noTimer)
			if err != nil {
				return err
			}
			m, err := g.initTarget(sys, args)
			if err != nil {
				return fail(ExitFailed, err)
			}
			held, err := takeRunLock(sys)
			if err != nil {
				return fail(ExitFailed, err)
			}
			remembered, err := fleet.save(sys, p)
			if err != nil {
				_ = held.Release()
				return fail(ExitFailed, err)
			}
			// init makes m.repo this machine's checkout, so it reports on it even when it failed.
			defer reportOn(ctx, sys, remembered, report.Init, report.Manual, p.line, func(ctx context.Context) ([]byte, error) {
				saved, err := config.LoadMachine(sys.Home)
				if err != nil {
					return nil, err
				}
				return statusOf(sys, m.repo, saved)(ctx)
			})
			applied, err := setUp(ctx, sys, p, held, &m, remembered, profile, args, install, apply.Options{ReplaceInTheWay: replace})
			switch {
			case errors.Is(err, errQuiet):
				return err
			case err != nil:
				return fail(ExitFailed, err)
			}
			branch, _ := git.Repo{Dir: m.repo}.Branch(ctx)
			g.result = setupResult{Repo: m.repo, Branch: branch, Profile: m.profile, ID: remembered.ID, Apply: applyResultOf(applied, m.repo, sys.Home)}
			if !noTimer {
				if err := turnOn(ctx, sys, p, m); err != nil {
					return fail(ExitFailed, err)
				}
			}
			return initDone(sys, p, applied)
		},
	}
	cmd.Flags().StringVar(&profile, "profile", "", "the profile this machine uses (default: the one it remembers, else the one for its OS)")
	cmd.Flags().BoolVar(&noTimer, "no-timer", false, "leave the timer as it is")
	cmd.Flags().BoolVar(&replace, "replace-in-the-way", false, "replace everything in the way without asking, as a yes to apply's question does, also without a terminal")
	cmd.Flags().StringVar(&installFlag, "install-tools", "ask", installToolsUsage)
	cmd.Flags().StringVar(&fleet.id, "id", "", "the id machines.yaml assigns a profile to, saved in machine.yaml (default: the one machine.yaml has)")
	cmd.Flags().StringVar(&fleet.reportURL, "report-url", "", "where this machine reports its status, saved in machine.yaml (default: the one machine.yaml has)")
	cmd.Flags().StringVar(&fleet.tokenFile, "report-token-file", "", "a file whose token the report sends, copied to report.token (default: the token there)")
	cmd.SetFlagErrorFunc(func(cmd *cobra.Command, err error) error {
		var missing *pflag.ValueRequiredError
		if !errors.As(err, &missing) || missing.GetFlag().Name != "profile" {
			return err
		}
		return g.profileNeedsName(cmd.Context(), sys)
	})
	return cmd
}

// initDone says how init ended, naming what keeps the machine from matching the checkout, as
// apply does.
func initDone(sys *System, p printer, applied apply.Report) error {
	switch except := exceptions(sys, applied); {
	case len(applied.Failed) > 0:
		p.line(apply.Fail, "failed", joinNames(applied.Failed))
		return fail(ExitFailed, errQuiet)
	case except != "":
		p.line(apply.Warn, "done", "this machine is set up, except "+except)
	default:
		p.line(apply.OK, "done", "this machine is set up")
	}
	return nil
}

// setupResult is the checkout new or init made, and what init chose for this machine.
type setupResult struct {
	Repo    string       `json:"repo"`
	Branch  string       `json:"branch"`
	Profile string       `json:"profile,omitempty"`
	ID      string       `json:"id,omitempty"`
	Apply   *applyResult `json:"apply,omitempty"`
}

// initUsage refuses flags init cannot work with, before it changes anything, and returns how it
// installs tools.
func initUsage(sys *System, installFlag string, fleet fleetFlags, noTimer bool) (toolInstall, error) {
	install := installAsk
	if err := choose(&install, installFlag, installAsk, installAuto, installNever); err != nil {
		return install, fail(ExitUsage, fmt.Errorf("--install-tools: %w", err))
	}
	if err := fleet.check(); err != nil {
		return install, fail(ExitUsage, err)
	}
	if noTimer {
		return install, nil
	}
	system, err := config.CurrentOS()
	if err != nil {
		return install, fail(ExitFailed, err)
	}
	return install, timerUsable(sys, system)
}

// fleetFlags are the settings init writes to machine.yaml and report.token. A flag left out keeps
// what the machine has.
type fleetFlags struct {
	id, reportURL, tokenFile string
}

// check refuses a value machine.yaml would refuse, before init changes anything.
func (f fleetFlags) check() error {
	if f.id != "" {
		if err := config.CheckID(f.id); err != nil {
			return fmt.Errorf("--id: %w", err)
		}
	}
	if f.reportURL != "" {
		if err := config.CheckReportURL(f.reportURL); err != nil {
			return fmt.Errorf("--report-url: %w", err)
		}
	}
	return nil
}

// save writes the settings the flags give over those of machine.yaml, read here under the run lock
// so that another init's settings are not lost, and returns machine.yaml as it is then.
func (f fleetFlags) save(sys *System, p printer) (config.Machine, error) {
	machine, err := config.LoadMachine(sys.Home)
	if err != nil {
		return machine, err
	}
	var token []byte
	if f.tokenFile != "" {
		path := f.tokenFile
		if !filepath.IsAbs(path) {
			path = filepath.Join(sys.Dir, path)
		}
		if token, err = os.ReadFile(path); err != nil {
			return machine, fmt.Errorf("read the report token: %w", err)
		}
	}
	if f.id != "" || f.reportURL != "" {
		machine.ID = cmp.Or(f.id, machine.ID)
		machine.ReportURL = cmp.Or(f.reportURL, machine.ReportURL)
		if _, err := config.SaveMachine(sys.Home, machine); err != nil {
			return machine, err
		}
		p.line(apply.OK, "fleet", "saved in "+config.MachineFile(sys.Home))
	}
	if token == nil {
		return machine, nil
	}
	if err := config.SaveReportToken(sys.Home, token); err != nil {
		return machine, err
	}
	p.line(apply.OK, "token", "saved in "+config.ReportTokenFile(sys.Home))
	return machine, nil
}

// profileNeedsName is the error of --profile without a name. It lists the profiles of the repo
// init works on without a URL, unless that repo cannot be found or read.
func (g *globals) profileNeedsName(ctx context.Context, sys *System) error {
	// pflag stops before --home is applied.
	if err := g.applyHome(sys); err != nil {
		return fail(ExitFailed, err)
	}
	found, _, err := g.foundRepo(sys)
	if err != nil {
		return fail(ExitFailed, err)
	}
	repo := found.Path
	if _, err := runRig(ctx, sys, repo, false); err != nil {
		return fail(ExitFailed, err)
	}
	profiles, err := config.LoadProfiles(repo)
	if err != nil {
		return fail(ExitFailed, err)
	}
	if len(profiles.Named) == 0 {
		return fail(ExitUsage, fmt.Errorf("--profile needs a name, and %s declares no profile yet", filepath.Join(repo, config.EntryFile)))
	}
	return fail(ExitUsage, fmt.Errorf("--profile needs a name; the profiles in %s are:\n%s", filepath.Join(repo, config.EntryFile), profiles.Describe()))
}

// initTarget is the repo init works on. A URL names where to clone, which need not exist yet, so
// the current folder plays no part then. init chooses a repo found from the current folder only
// while machine.yaml remembers none.
func (g *globals) initTarget(sys *System, args []string) (machine, error) {
	system, err := config.CurrentOS()
	if err != nil {
		return machine{}, err
	}
	if len(args) == 1 {
		repo, err := g.destination(sys)
		return machine{repo: repo, os: system}, err
	}
	found, remembered, err := g.foundRepo(sys)
	if err != nil {
		return machine{}, err
	}
	if !found.Chosen() && remembered.Repo != "" {
		return machine{}, refuseNotChosen("init", found, remembered, sys.Home)
	}
	return machine{repo: found.Path, os: system}, nil
}

// destination is where new and init <git-url> write a repo that need not exist yet.
func (g *globals) destination(sys *System) (string, error) {
	remembered, err := config.LoadMachine(sys.Home)
	if err != nil {
		return "", err
	}
	return filepath.Abs(config.RepoPath(g.repo, sys.Getenv("AQT_RIG_REPO"), remembered, sys.Home))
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

var errRunning = errors.New("another aqt-rig run is in progress; run this again when it ends")

// takeRunLock takes the lock sync holds, so a manual apply and the one a sync runs never
// change the same files at once. It fails while a rollback holds the machine.
func takeRunLock(sys *System) (*lock.Lock, error) {
	store := state.Open(sys.Home)
	return takeWriterLock(store, sync.LockFile(store))
}

func takeWriterLock(store state.Store, path string) (*lock.Lock, error) {
	held, err := store.LockToWrite(path)
	if errors.Is(err, lock.ErrHeld) {
		return nil, errRunning
	}
	return held, err
}

// setUp clones the repo if needed, saves the machine's profile and applies it, all under the
// run lock held, which it releases before the timer is turned on, since launchd starts a sync
// right away.
func setUp(ctx context.Context, sys *System, p printer, held *lock.Lock, m *machine, remembered config.Machine, profile string, args []string, install toolInstall, opts apply.Options) (apply.Report, error) {
	defer func() { _ = held.Release() }()
	if err := checkout(ctx, sys, p, m.repo, args); err != nil {
		return apply.Report{}, err
	}
	if err := holdForPin(p, m.repo, sys.Version); err != nil {
		return apply.Report{}, err
	}
	prepareClone(ctx, p, m.repo)
	if _, err := runRig(ctx, sys, m.repo, true); err != nil {
		return apply.Report{}, err
	}
	var assigned bool
	var err error
	if m.profile, assigned, err = initProfile(p, remembered, *m, profile); err != nil {
		return apply.Report{}, err
	}
	if m.profile == "" && sys.Terminal {
		if m.profile, err = pickProfile(ctx, sys, *m); err != nil {
			return apply.Report{}, err
		}
	}
	if _, err := config.Load(m.repo, m.profile, m.os); err != nil {
		return apply.Report{}, err
	}
	saved := remembered
	saved.Repo = m.repo
	if !assigned {
		saved.Profile = m.profile
	}
	changed, err := config.SaveMachine(sys.Home, saved)
	if err != nil {
		return apply.Report{}, err
	}
	p.line(apply.OK, "machine", fmt.Sprintf("profile %s%s, repo %s%s", m.profile, pick(assigned, " as "+config.MachinesFile+" assigns", ""), m.repo, pick(changed, "", ", unchanged")))
	if err := prepareTools(ctx, sys, p, m.repo, saved.ExtensionsOff, install); err != nil {
		return apply.Report{}, err
	}
	return runApply(ctx, sys, *m, p, opts)
}

// initProfile is the profile init applies: the flag, else the one Profile assignment picks.
// assigned says machines.yaml picked it, so machine.yaml keeps the profile it remembers. A flag
// that differs from an assignment gets a line, since the assignment wins at the next sync.
func initProfile(p printer, remembered config.Machine, m machine, flag string) (profile string, assigned bool, err error) {
	choice, err := config.ChooseProfile(remembered, m.repo, m.os)
	if flag == "" {
		return choice.Profile, choice.Source == config.ProfileAssigned, err
	}
	if err == nil && choice.Source == config.ProfileAssigned && choice.Profile != flag {
		p.line(apply.Warn, "profile", fmt.Sprintf("%s assigns this machine (%s) the profile %s, which the next sync applies instead of %s", config.MachinesFile, remembered.ID, choice.Profile, flag))
	}
	return flag, false, nil
}

// runApply runs apply; the caller holds the run lock unless this is a dry run.
func runApply(ctx context.Context, sys *System, m machine, p printer, opts apply.Options) (apply.Report, error) {
	if !opts.DryRun && !sys.atOwnHome() {
		p.line(apply.Warn, "home", homeWarning(m.os))
	}
	env := m.applyEnv(sys, p.line)
	if sys.Terminal && !opts.DryRun {
		env.Prompter = sys.Prompter
	}
	return apply.Run(ctx, env, opts)
}

func homeWarning(system config.OS) string {
	if system == config.Windows {
		return "install steps run their commands on this machine; --home only changes HOME for them, not USERPROFILE, which Windows tools read"
	}
	return "install steps run their commands on this machine; --home only changes HOME for them"
}

var errNoRunner = errors.New("this build cannot run other programs")

func scheduler(sys *System, m machine) (*timer.Scheduler, error) {
	if sys.Runner == nil {
		return nil, errNoRunner
	}
	host := timer.Host{
		OS: m.os, Home: sys.Home, UID: sys.UID,
		SystemRoot: cmp.Or(sys.Getenv("SystemRoot"), `C:\Windows`), StateDir: state.Open(sys.Home).Dir(),
		LingerDir: sys.LingerDir, User: values.User(sys.Getenv), OtherHome: !sys.atOwnHome(),
	}
	return timer.New(cmp.Or(sys.Getenv("AQT_RIG_TIMER_NAME"), timer.DefaultName), host, sys.Runner(sys.Home))
}

// jobSpec is the job `timer on` schedules now, which status compares the scheduled one with, and
// the rig.yaml it read.
func jobSpec(sys *System, m machine) (timer.Spec, config.Rig, error) {
	rig, err := config.LoadRig(m.repo)
	if err != nil {
		return timer.Spec{}, rig, err
	}
	if sys.Executable == "" {
		return timer.Spec{}, rig, errors.New("cannot tell where this binary is, so the job could not run it")
	}
	return timer.Spec{Binary: sys.Executable, Home: sys.Home, Repo: m.repo, SyncEvery: rig.Sync.Every}, rig, nil
}

// timerAdvice is what status suggests for the job of repo when it is off or outdated.
func timerAdvice(sys *System, g *globals, system config.OS, repo string) string {
	switch {
	case timerUsable(sys, system) != nil:
		return "systemd runs no timer for a home that is not your own"
	case !copyable(repo, sys.Home):
		return "aqt-rig timer on, typed by hand with --repo" + pick(g.homeFlag(sys) == "", "", " and --home") + ", since a path holds a line break"
	}
	return "aqt-rig timer on --repo " + command.ShellArg(repo) + g.homeFlag(sys)
}

// timerUsable refuses a timer systemd would never load: it reads user units only from the
// user's own home folder.
func timerUsable(sys *System, system config.OS) error {
	if system == config.Linux && !sys.atOwnHome() {
		return fail(ExitUsage, fmt.Errorf("systemd loads user timers only from your own home folder, so %s cannot have one; pass --no-timer to init", sys.Home))
	}
	return nil
}

// launchd can start sync during registration, so the timer needs its own lock.
func takeTimerLock(sys *System) (*lock.Lock, error) {
	store := state.Open(sys.Home)
	return takeWriterLock(store, filepath.Join(store.Dir(), "timer.lock"))
}

func turnOn(ctx context.Context, sys *System, p printer, m machine) error {
	held, err := takeTimerLock(sys)
	if err != nil {
		return err
	}
	defer func() { _ = held.Release() }()
	spec, rig, err := jobSpec(sys, m)
	if err != nil {
		return err
	}
	s, err := scheduler(sys, m)
	if err != nil {
		return err
	}
	if err := s.On(ctx, spec); err != nil {
		return err
	}
	p.line(apply.OK, "timer", fmt.Sprintf("%s scheduled, every %s", s.Job(), interval(spec.SyncEvery)))
	p.line(apply.Info, "timer", timerSummary(rig))
	if m.os == config.Mac && !sys.atOwnHome() {
		p.line(apply.Warn, "timer", "launchd loads it only until you log out, since its agent is not in your own home")
	}
	if linger := s.Linger(); linger != nil && !*linger {
		p.line(apply.Warn, "timer", status.LingerHint(values.User(sys.Getenv)))
	}
	return nil
}

// versionWait bounds the wait for the --version of the binary the job runs.
const versionWait = 10 * time.Second

// followUpgrade moves the job to this binary by the rules of moveJob, when this release may apply
// the repo. A dev build moves nothing.
func followUpgrade(ctx context.Context, sys *System, say apply.Printer, m machine, dryRun bool) {
	running := config.ReleaseVersion(sys.Version)
	if running == "" || sys.Runner == nil {
		return
	}
	spec, rig, err := jobSpec(sys, m)
	if err != nil || config.CheckPin(rig.Pin, sys.Version).Verdict.Holds() || state.Open(sys.Home).EnsureNoRollbackHold() != nil {
		return
	}
	if s, err := scheduler(sys, m); err == nil {
		moveJob(ctx, sys, s, spec, running, say, dryRun, false)
	}
}

// moveJob moves the job to the binary of spec, which is release running, when it runs an older
// release of aqt-rig or a binary that is gone, and nothing else in it differs from what timer on
// would schedule now. With back it also moves a job that runs a newer release. A dry run only says
// what it would move. It says false when the job stays.
func moveJob(ctx context.Context, sys *System, s *timer.Scheduler, spec timer.Spec, running string, say apply.Printer, dryRun, back bool) bool {
	old, err := s.OtherBinary(ctx, spec)
	if err != nil || old == "" {
		return false
	}
	from := old + ", which is gone, to release"
	if _, err := os.Stat(old); !errors.Is(err, fs.ErrNotExist) {
		asked, cancel := context.WithTimeout(ctx, versionWait)
		defer cancel()
		release, err := upgrade.ReleaseOf(asked, sys.Runner(sys.Home), old)
		if err != nil || release == "" || release == running || !back && config.CompareReleases(running, release) < 0 {
			return false
		}
		from = "release " + release + " to"
	}
	moved := fmt.Sprintf("%s from %s %s", s.Job(), from, running)
	if dryRun {
		say(apply.Info, "timer", "would move "+moved)
		return true
	}
	held, err := takeTimerLock(sys)
	if err != nil {
		say(apply.Warn, "timer", "the job stays as it is: "+err.Error())
		return true
	}
	defer func() { _ = held.Release() }()
	// Asked again, since the owner may have turned the job off or changed it meanwhile.
	if now, err := s.OtherBinary(ctx, spec); err != nil || now != old {
		return false
	}
	if err := s.On(ctx, spec); err != nil {
		say(apply.Warn, "timer", "could not move "+moved+": "+err.Error())
		return true
	}
	say(apply.OK, "timer", "moved "+moved)
	return true
}

func interval(d time.Duration) string {
	if d%time.Hour == 0 {
		return fmt.Sprintf("%dh", d/time.Hour)
	}
	return fmt.Sprintf("%dm", d/time.Minute)
}

// timerSummary says how often the timer syncs and what its sync upgrades.
func timerSummary(rig config.Rig) string {
	syncs := "syncs every " + interval(rig.Sync.Every)
	if len(rig.Upgrade.Managers) == 0 {
		return syncs + ", no scheduled upgrades; set upgrade: in rig.yaml to add them"
	}
	names := map[config.Manager]string{config.Mise: "mise", config.BrewFormulae: "Homebrew formulae"}
	tools := make([]string, len(rig.Upgrade.Managers))
	for i, m := range rig.Upgrade.Managers {
		tools[i] = names[m]
	}
	return syncs + " and upgrades " + strings.Join(tools, " and ") + " " + string(rig.Upgrade.Every)
}

func timerCommand(sys *System, g *globals) *cobra.Command {
	return &cobra.Command{
		Use:       "timer on|off",
		Short:     "Schedule sync, or remove it from the scheduler",
		Example:   "aqt-rig timer on",
		Args:      cobra.MatchAll(cobra.ExactArgs(1), cobra.OnlyValidArgs),
		ValidArgs: []string{"on", "off"},
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			p := g.printer(sys)
			system, err := config.CurrentOS()
			if err != nil {
				return fail(ExitFailed, err)
			}
			if args[0] == "on" {
				if err := timerUsable(sys, system); err != nil {
					return err
				}
				m, _, err := g.repoAndOS(sys, "timer on")
				if err != nil {
					return fail(ExitFailed, err)
				}
				if err := turnOn(ctx, sys, p, m); err != nil {
					return fail(ExitFailed, err)
				}
				if job, err := scheduledFor(sys, m); err == nil && g.json {
					g.result = status.TimerOf(ctx, job)
				}
				return nil
			}
			s, err := scheduler(sys, machine{os: system})
			if err != nil {
				return fail(ExitFailed, err)
			}
			changed, err := s.Off(ctx)
			if err != nil {
				return fail(ExitFailed, err)
			}
			p.line(apply.OK, "timer", cmp.Or(s.Job(), "the job of this home")+" "+pick(changed, "removed", "was not scheduled"))
			if g.json {
				g.result = status.TimerOf(ctx, scheduledJob{Scheduler: s})
			}
			return nil
		},
	}
}

func upgradeCommand(sys *System, g *globals) *cobra.Command {
	var dryRun bool
	cmd := &cobra.Command{
		Use:     "upgrade",
		Short:   "Upgrade the tools mise and Homebrew installed, within the versions their files allow",
		Example: "aqt-rig upgrade --dry-run",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			p := g.printer(sys)
			skipped := false
			defer func() {
				if !dryRun && !skipped {
					g.afterRun(cmd.Context(), sys, []report.Event{report.Upgrade}, report.Manual, p.line)
				}
			}()
			if !dryRun {
				if err := state.Open(sys.Home).EnsureNoRollbackHold(); err != nil {
					return fail(ExitFailed, err)
				}
			}
			m, _, err := g.repoAndOS(sys, "upgrade")
			if err != nil {
				return fail(ExitFailed, err)
			}
			rig, err := config.LoadRig(m.repo)
			if err != nil {
				return fail(ExitFailed, err)
			}
			rig.Upgrade.Managers = rig.Upgrade.ByHand()
			if len(rig.Upgrade.Managers) == 0 {
				skipped = true
				p.line(apply.Info, "upgrade", "upgrade.managers is empty; nothing to upgrade")
				return nil
			}
			env, err := upgradeEnv(sys, rig, p.line)
			if err != nil {
				return fail(ExitFailed, err)
			}
			result, err := upgrade.Run(cmd.Context(), env, dryRun)
			switch {
			case errors.Is(err, upgrade.ErrBusy):
				skipped = true
				p.line(apply.Info, "upgrade", "another upgrade is running; this one stops")
				return nil
			case err != nil:
				return fail(ExitFailed, err)
			}
			upgraded := status.UpgradeOf(result)
			g.result = upgraded
			switch {
			case len(upgraded.Failed) > 0:
				p.line(apply.Fail, "failed", joinNames(upgraded.Failed))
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

func upgradeEnv(sys *System, rig config.Rig, say apply.Printer) (upgrade.Env, error) {
	if sys.Runner == nil {
		return upgrade.Env{}, errNoRunner
	}
	env := upgrade.Env{Run: sys.Runner(sys.Home), Managers: rig.Upgrade.Managers, Store: state.Open(sys.Home), Print: say, Now: sys.Now}
	if !sys.Terminal {
		env.Limit = upgrade.UnattendedLimit
	}
	return env, nil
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

// askProfile is askProfileForm; tests replace it, since they never drive the form.
var askProfile = askProfileForm

var errProfileCancelled = errors.New("cancelled before a profile was saved, so nothing was applied")

// pickProfile lets init's user pick one of the profiles for this OS when the repo has no default
// for it. With none for this OS it picks nothing, and config.Load says why.
func pickProfile(ctx context.Context, sys *System, m machine) (string, error) {
	profiles, err := config.LoadProfiles(m.repo)
	if err != nil {
		return "", err
	}
	names := profiles.For(m.os)
	if len(names) == 0 {
		return "", nil
	}
	return askProfile(ctx, sys, names)
}

func askProfileForm(ctx context.Context, sys *System, names []string) (string, error) {
	chosen := names[0]
	err := huh.NewForm(huh.NewGroup(huh.NewSelect[string]().Title("Profile").
		Description("The repo names no default profile for this OS.").
		Options(huh.NewOptions(names...)...).Value(&chosen))).
		WithInput(sys.Stdin).WithOutput(sys.Stdout).RunWithContext(ctx)
	if errors.Is(err, huh.ErrUserAborted) {
		return "", errProfileCancelled
	}
	return chosen, err
}
