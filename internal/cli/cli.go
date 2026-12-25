// Package cli is aqt-rig's command line: commands, flags, and the lines it prints.
package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/Aquitano/aqt-rig/internal/apply"
	"github.com/Aquitano/aqt-rig/internal/command"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/names"
	"github.com/Aquitano/aqt-rig/internal/report"
	"github.com/Aquitano/aqt-rig/internal/rigts"
	"github.com/Aquitano/aqt-rig/internal/secrets"
	"github.com/Aquitano/aqt-rig/internal/state"
	"github.com/Aquitano/aqt-rig/internal/status"
	"github.com/Aquitano/aqt-rig/internal/values"
)

// Exit codes, as the spec's table gives them.
const (
	ExitOK        = 0
	ExitFailed    = 1
	ExitUsage     = 2
	ExitAttention = 3
)

// System is everything a command reads from the machine. main fills it in; tests use a
// temporary home folder.
type System struct {
	Version string
	Home    string
	// Dir is the folder aqt-rig runs in. It, or the nearest folder above it with a rig.yaml, is
	// the repo unless --repo or AQT_RIG_REPO names one.
	Dir string
	// Hostname names this machine in sync's commits and in status.
	Hostname string
	Stdin    io.Reader
	Stdout   io.Writer
	Stderr   io.Writer
	Getenv   func(string) string
	Environ  []string
	// Terminal says whether standard input is a terminal. No command asks a question without one.
	Terminal bool
	// Color says whether standard output is a terminal that shows colours.
	Color bool
	// Prompter reads answers when Terminal is set.
	Prompter values.Prompter
	Now      func() time.Time
	// Runner runs the scheduler and the package managers from a home folder, the one --home or
	// AQT_RIG_HOME names once the flags are read. Without it, timer and upgrade fail and status
	// reports the timer as unknown.
	Runner func(home string) command.Runner
	// Executable is the absolute path of this binary, which the scheduled job runs.
	Executable string
	// HandOver runs another release of aqt-rig, by its path, in place of this process with the same
	// arguments, and returns its exit code. Without it, the timer's sync upgrades no aqt-rig.
	HandOver func(ctx context.Context, binary string, args []string) (int, error)
	// UID is the user launchd runs the agents for.
	UID int
	// LingerDir has a file for each user whose systemd starts at boot rather than at login.
	// Without it, nothing says whether the timer runs without a login.
	LingerDir string
	// HTTP sends the report machine.yaml asks for and downloads tools. Without it, both fail.
	HTTP *http.Client
	// Downloads are the pinned tools init and tools may install on this OS and
	// architecture. A tool left out has no download here.
	Downloads map[secrets.Tool]secrets.Asset

	// ownHome is Home as it was before the flags were read: the user's own home folder.
	ownHome string
}

// atOwnHome says the home folder is the user's own. Another home still shares this machine:
// its scheduler, and whatever install steps change outside HOME.
func (sys *System) atOwnHome() bool {
	return filepath.Clean(sys.Home) == filepath.Clean(sys.ownHome) || config.SameFolder(sys.Home, sys.ownHome)
}

// exitError ends a command with a code other than 0 or 2.
type exitError struct {
	code int
	err  error
}

func (e *exitError) Error() string { return e.err.Error() }

func (e *exitError) Unwrap() error { return e.err }

// fail gives err the exit code, unless an error it wraps already carries one from closer to the
// cause.
func fail(code int, err error) error {
	if _, ok := errors.AsType[*exitError](err); ok {
		return err
	}
	if errors.Is(err, state.ErrRollbackHold) {
		code = ExitAttention
	}
	return &exitError{code, err}
}

// argError is a wrong command name or positional argument count, which gets a usage line.
type argError struct {
	err error
}

func (e *argError) Error() string { return e.err.Error() }

func (e *argError) Unwrap() error { return e.err }

// errQuiet ends a command whose lines already said what went wrong.
var errQuiet = errors.New("")

// Run runs the command line and returns the exit code. Ending ctx stops the run as an interrupt
// does.
func Run(ctx context.Context, args []string, sys System) int {
	if code, child := rigts.Child(args, sys.Stdin, sys.Stdout, sys.Stderr); child {
		return code
	}
	sys.ownHome = sys.Home
	g := &globals{stdout: sys.Stdout, args: args}
	root := newRoot(&sys, g)
	root.SetArgs(args)
	// An interrupt or a stop request cancels the run, which also ends the steps it started.
	// A second one ends the process at once, as without this handler.
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	context.AfterFunc(ctx, stop)
	cmd, err := root.ExecuteContextC(ctx)
	switch {
	case !g.json:
		_, _ = io.WriteString(sys.Stdout, g.cobraOut.String())
	case g.cobraOut.Len() > 0:
		g.result = map[string]string{"text": g.cobraOut.String()}
	}
	code, message := exitCode(err)
	if message != "" {
		errOut := newPrinter(sys.Stderr, false)
		errOut.line(apply.Fail, "error", message)
		var argErr *argError
		if errors.As(err, &argErr) {
			if line := usageLine(cmd); line != "" {
				errOut.line(apply.Info, "usage", line)
			}
		}
	}
	if g.json || code == ExitUsage && jsonAsked(args) {
		if err := g.writeEnvelope(cmd, code, message, errorCodeOf(err, code)); err != nil {
			newPrinter(sys.Stderr, false).line(apply.Fail, "error", err.Error())
			return cmp.Or(code, ExitFailed)
		}
	}
	return code
}

// jsonAsked says an argument before -- asks for --json. After wrong usage the parse has stopped,
// so no parser can say what it would have read.
func jsonAsked(args []string) bool {
	for _, arg := range args {
		if arg == "--" {
			return false
		}
		value, isJSON := strings.CutPrefix(arg, "--json=")
		asked, _ := strconv.ParseBool(value)
		if arg == "--json" || isJSON && asked {
			return true
		}
	}
	return false
}

// exitCode is the exit code err ends the run with, and the message to print for it.
func exitCode(err error) (int, string) {
	var exit *exitError
	switch {
	case err == nil:
		return ExitOK, ""
	case errors.As(err, &exit):
		return exit.code, pick(errors.Is(exit.err, errQuiet), "", exit.err.Error())
	}
	var invalid *pflag.InvalidValueError
	if errors.As(err, &invalid) {
		if _, folder := invalid.GetFlag().Value.(folderFlag); folder {
			err = invalid.Unwrap()
		}
	}
	return ExitUsage, err.Error()
}

type globals struct {
	// args are the arguments of this process.
	args    []string
	repo    string
	home    string
	noColor bool
	json    bool
	// stdout is standard output. With --json it holds only the one document, and sys.Stdout
	// is standard error.
	stdout io.Writer
	// lines and result are the envelope --json prints, unless the command printed its own document.
	lines   []jsonLine
	result  any
	printed bool
	// cobraOut is what cobra prints itself, help and the version, which --json puts into the envelope.
	cobraOut strings.Builder
}

func newRoot(sys *System, g *globals) *cobra.Command {
	root := &cobra.Command{
		Use:                        "aqt-rig",
		Short:                      "Make this machine match its config repository",
		Example:                    "aqt-rig status",
		Version:                    sys.Version,
		SilenceUsage:               true,
		SilenceErrors:              true,
		SuggestionsMinimumDistance: 2,
		Args:                       unknownCommand,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return cmd.Help()
		},
		CompletionOptions: cobra.CompletionOptions{DisableDefaultCmd: true},
	}
	root.SetIn(sys.Stdin)
	root.SetOut(&g.cobraOut)
	root.SetErr(sys.Stderr)
	root.PersistentFlags().Var(folderFlag{"repo", &g.repo}, "repo", "the config repository (default: $AQT_RIG_REPO, else the current folder or the nearest one above it with a rig.yaml, else the repo machine.yaml remembers, else ~/.dotfiles)")
	root.PersistentFlags().Var(folderFlag{"home", &g.home}, "home", "the home folder to work on (default: $AQT_RIG_HOME, else your own)")
	root.PersistentFlags().BoolVar(&g.noColor, "no-color", false, "print without colours")
	root.PersistentFlags().BoolVar(&g.json, "json", false, "print one JSON document on standard output, and ask nothing")
	root.PersistentPreRunE = func(*cobra.Command, []string) error {
		sys.Terminal = sys.Terminal && !g.json
		if g.json {
			sys.Stdout = sys.Stderr
			root.SetOut(&g.cobraOut)
		}
		return g.applyHome(sys)
	}
	root.AddCommand(
		newCommand(sys, g), initCommand(sys, g), planCommand(sys, g), applyCommand(sys, g), diffCommand(sys, g), whyCommand(sys, g), syncCommand(sys, g), statusCommand(sys, g),
		upgradeCommand(sys, g), selfUpgradeCommand(sys, g), timerCommand(sys, g), toolsCommand(sys, g), validateCommand(sys, g), profilesCommand(sys, g), pinCommand(sys, g), moduleCommand(sys, g), envCommand(sys, g), skillCommand(sys, g), hookCommand(sys),
	)
	wrapArgs(root)
	return root
}

// unknownCommand refuses an unknown subcommand and suggests the closest ones.
func unknownCommand(cmd *cobra.Command, args []string) error {
	if len(args) == 0 {
		return nil
	}
	msg := fmt.Sprintf("unknown command %q for %q", args[0], cmd.CommandPath())
	if suggestions := cmd.SuggestionsFor(args[0]); args[0] != "" && len(suggestions) > 0 {
		msg += "; did you mean " + strings.Join(suggestions, ", ") + "?"
	}
	return errors.New(msg)
}

// wrapArgs marks positional argument errors so Run prints one usage line for them without
// changing flag errors.
func wrapArgs(cmd *cobra.Command) {
	if check := cmd.Args; check != nil {
		cmd.Args = func(c *cobra.Command, args []string) error {
			err := check(c, args)
			var exit *exitError
			if err != nil && !errors.As(err, &exit) {
				return &argError{err}
			}
			return err
		}
	}
	for _, sub := range cmd.Commands() {
		wrapArgs(sub)
	}
}

func usageLine(cmd *cobra.Command) string {
	if cmd == nil {
		return ""
	}
	use := cmd.UseLine()
	if !cmd.HasParent() {
		use = cmd.CommandPath() + " <command> [flags]"
	}
	if cmd.Example == "" {
		return use
	}
	return use + ", for example: " + cmd.Example
}

// machine is the checkout, profile and OS a command works on, and where the profile came from.
type machine struct {
	repo    string
	profile string
	source  config.ProfileSource
	os      config.OS
	// notChosen is set for a repo the user did not choose, whose programs do not run.
	notChosen bool
}

// folderFlag is the value of --home or --repo. pflag takes the argument after a flag as its value
// even when that is another flag, as in apply --home --dry-run, so Set refuses any value that
// starts with -. It runs for every occurrence, before cobra acts on --help or --version.
type folderFlag struct {
	name   string
	folder *string
}

func (f folderFlag) String() string { return *f.folder }

func (f folderFlag) Type() string { return "string" }

func (f folderFlag) Set(value string) error {
	switch {
	case value == "":
		return fmt.Errorf("--%s needs a folder", f.name)
	case strings.HasPrefix(value, "-"):
		return fmt.Errorf("--%s needs a folder, and got %s, which reads as a flag; write ./%[2]s for a folder of that name", f.name, value)
	}
	*f.folder = value
	return nil
}

// applyHome sets the home --home or AQT_RIG_HOME names.
func (g *globals) applyHome(sys *System) error {
	home := cmp.Or(g.home, sys.Getenv("AQT_RIG_HOME"))
	if home == "" {
		return nil
	}
	home, err := filepath.Abs(home)
	if err != nil {
		return err
	}
	sys.Home = home
	return nil
}

// repoPath is the path of the repo readRepo picks.
func (g *globals) repoPath(sys *System) (string, error) {
	repo, _, err := g.readRepo(sys)
	return repo.Path, err
}

// readRepo is the repo a command that only reads works on, and machine.yaml. A repo the user did
// not choose is read without the programs it names, and a line on standard error says so, which
// keeps one-line and JSON output as they are.
func (g *globals) readRepo(sys *System) (config.Repo, config.Machine, error) {
	found, remembered, err := g.foundRepo(sys)
	if err != nil {
		return config.Repo{}, config.Machine{}, err
	}
	if !found.Chosen() {
		newPrinter(sys.Stderr, false).line(apply.Warn, "repo", notChosen(found, remembered, sys.Home)+
			", so aqt-rig starts no program it names, such as Varlock or a step check; --repo "+command.PathArg(found.Path)+" runs them")
	}
	return found, remembered, nil
}

// chosenRepo is the repo a command that changes the machine, or rewrites the repo's files beyond
// the ones it names, works on, and machine.yaml. It refuses a repo the user did not choose.
func (g *globals) chosenRepo(sys *System, command string) (config.Repo, config.Machine, error) {
	found, remembered, err := g.foundRepo(sys)
	if err != nil {
		return config.Repo{}, config.Machine{}, err
	}
	if !found.Chosen() {
		return config.Repo{}, config.Machine{}, refuseNotChosen(command, found, remembered, sys.Home)
	}
	return found, remembered, nil
}

func repoDisplay(path string) string {
	if !command.Printable(path) {
		return strconv.Quote(path)
	}
	return path
}

func refuseNotChosen(name string, found config.Repo, remembered config.Machine, home string) error {
	what := name + " changes this machine only from a repo you chose"
	repo := command.PathArg(found.Path)
	fix := "pass --repo " + repo + " to this command"
	switch name {
	case "init":
		fix = "pass --repo " + repo + " to set this machine up from it instead"
	case "module add":
		what = "module add rewrites imports only in a repo you chose"
	}
	return fail(ExitAttention, notChosenError{fmt.Errorf("%s, and found %s\n%s", what, notChosen(found, remembered, home), fix)})
}

// foundRepo is the repo config.FindRepo picks, and machine.yaml as it is.
func (g *globals) foundRepo(sys *System) (config.Repo, config.Machine, error) {
	remembered, err := config.LoadMachine(sys.Home)
	if err != nil {
		return config.Repo{}, config.Machine{}, err
	}
	found, err := config.FindRepo(g.repo, sys.Getenv("AQT_RIG_REPO"), sys.Dir, remembered, sys.Home)
	if found.Skipped != "" {
		hint := "To choose " + repoDisplay(found.Skipped) + ", pass --repo " + command.PathArg(found.Skipped)
		if err != nil {
			return config.Repo{}, config.Machine{}, fmt.Errorf("%w\n%s", err, hint)
		}
		if !config.SameFolder(found.Skipped, found.Path) {
			newPrinter(sys.Stderr, false).line(apply.Warn, "repo", "skipped "+repoDisplay(found.Skipped)+" because ownership could not be confirmed, using "+repoDisplay(found.Path)+" instead. "+hint)
		}
	}
	return found, remembered, err
}

// notChosen says where a repo the user did not choose came from.
func notChosen(found config.Repo, remembered config.Machine, home string) string {
	if remembered.Repo == "" {
		return repoDisplay(found.Path) + " from the current folder, which machine.yaml does not name"
	}
	return repoDisplay(found.Path) + " from the current folder, not " + repoDisplay(filepath.Clean(config.ExpandHome(remembered.Repo, home))) + " that machine.yaml remembers"
}

// repoAndOS is the machine without its profile, which sync chooses later and upgrade and timer on
// never read, and machine.yaml as chosenRepo read it. command, which changes the machine, refuses a
// repo the user did not choose.
func (g *globals) repoAndOS(sys *System, command string) (machine, config.Machine, error) {
	repo, remembered, err := g.chosenRepo(sys, command)
	if err != nil {
		return machine{}, config.Machine{}, err
	}
	system, err := config.CurrentOS()
	return machine{repo: repo.Path, os: system}, remembered, err
}

func machineAt(repo string, remembered config.Machine) (machine, error) {
	system, err := config.CurrentOS()
	if err != nil {
		return machine{}, err
	}
	choice, err := config.ChooseProfile(remembered, repo, system)
	if err != nil {
		return machine{}, err
	}
	return machine{repo: repo, profile: choice.Profile, source: choice.Source, os: system}, nil
}

func (m machine) applyEnv(sys *System, say apply.Printer) apply.Env {
	return apply.Env{
		Home: sys.Home, Repo: m.repo, OS: m.os, Profile: m.profile,
		Getenv: sys.Getenv, Environ: sys.Environ, Stdout: sys.Stdout, Stderr: sys.Stderr,
		Print: say, Now: sys.Now, NotChosen: m.notChosen,
		Build: func(ctx context.Context) {
			_, _ = runRig(ctx, sys, m.repo, false)
		},
	}
}

func (g *globals) printer(sys *System) printer {
	if g.json {
		return printer{w: io.Discard, lines: &g.lines}
	}
	return newPrinter(sys.Stdout, sys.Color && !g.noColor && sys.Getenv("NO_COLOR") == "")
}

func applyCommand(sys *System, g *globals) *cobra.Command {
	var opts apply.Options
	var requireValues bool
	cmd := &cobra.Command{
		Use:     "apply",
		Short:   "Make this machine match the checkout as it is",
		Example: "aqt-rig apply --dry-run",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			p := g.printer(sys)
			var found config.Repo
			var remembered config.Machine
			g.result = unsavedResult{decisions: decisionsOf(apply.Report{Incomplete: []apply.Gap{apply.GapStopped}}, opts.DryRun)}
			if opts.DryRun {
				var err error
				if found, remembered, err = g.readRepo(sys); err != nil {
					return fail(ExitFailed, err)
				}
			} else {
				if _, _, err := g.chosenRepo(sys, "apply"); err != nil {
					return fail(ExitFailed, err)
				}
				held, err := takeRunLock(sys)
				if err != nil {
					return fail(ExitFailed, err)
				}
				// Chosen again under the lock, as machine.yaml may have changed while it waited. A
				// refusal is no apply, so it saves no result and sends no report.
				if found, remembered, err = g.chosenRepo(sys, "apply"); err != nil {
					_ = held.Release()
					return fail(ExitFailed, err)
				}
				// Deferred in this order so the lock is released before the extensions and the report run.
				defer g.afterRun(cmd.Context(), sys, []report.Event{report.Apply}, report.Manual, p.line)
				defer func() { _ = held.Release() }()
			}
			m, err := g.builtMachine(cmd.Context(), sys, found, remembered, !opts.DryRun, true)
			if errors.Is(err, errQuiet) {
				return err
			}
			if err != nil && !opts.DryRun {
				err = g.saveStopped(sys, remembered, err)
			}
			if err != nil {
				return fail(ExitFailed, err)
			}
			report, err := runApply(cmd.Context(), sys, m, p, opts)
			followUpgrade(cmd.Context(), sys, p.line, m, opts.DryRun)
			switch {
			case report.Saved != nil:
				g.result = applyResultOf(report, m.repo, sys.Home)
			default:
				g.result = unsavedResult{decisionsOf(report, opts.DryRun), report.Waiting}
			}
			if err := applyEnd(sys, p, m, report, err, opts.DryRun); err != nil {
				return err
			}
			if requireValues && lacksValues(report) {
				return fail(ExitAttention, errQuiet)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&opts.DryRun, "dry-run", false, "print what would change and change nothing")
	cmd.Flags().BoolVar(&requireValues, "require-values", false, "exit 3 if a file or step waits for values or Varlock gave none, and nothing failed")
	cmd.Flags().StringSliceVar(&opts.Overwrite, "overwrite", nil, "replace this generated file with what the profile wants, even if an app changed it")
	return cmd
}

// saveStopped saves the apply that err stopped before it changed anything as the last one. On
// another checkout, a profile the repo does not declare changed nothing of this machine, so the
// last apply stands.
func (g *globals) saveStopped(sys *System, remembered config.Machine, err error) error {
	if _, own := g.reportedCheckout(sys, remembered); !own && errors.Is(err, config.ErrUnknownProfile) {
		return err
	}
	stopped := &state.ApplyResult{At: sys.Now(), Error: err.Error()}
	if saveErr := state.Open(sys.Home).Update(func(st *state.State) { st.Apply = stopped }); saveErr != nil {
		return errors.Join(err, fmt.Errorf("save the state: %w", saveErr))
	}
	g.result = applyResultOf(apply.Report{Saved: stopped, Incomplete: []apply.Gap{apply.GapStopped}}, "", sys.Home)
	return err
}

// applyEnd says how an apply ended, and returns why it failed.
func applyEnd(sys *System, p printer, m machine, done apply.Report, err error, dryRun bool) error {
	switch {
	case errors.Is(err, apply.ErrUnknownFile):
		return err
	case err != nil:
		return fail(ExitFailed, err)
	case len(done.Failed) > 0:
		p.line(apply.Fail, "failed", joinNames(done.Failed))
		return fail(ExitFailed, errQuiet)
	}
	applyDone(sys, p, m, done, dryRun)
	return nil
}

func lacksValues(done apply.Report) bool {
	return len(done.Waiting) > 0 || slices.Contains(done.Incomplete, apply.GapValuesUnread)
}

// applyDone says how an apply that did not fail ended.
func applyDone(sys *System, p printer, m machine, done apply.Report, dryRun bool) {
	switch {
	case dryRun && m.notChosen:
		p.line(apply.Warn, "done", "dry run, nothing changed, and without Varlock or a step check, which a repo you chose gets")
	case dryRun:
		p.line(apply.OK, "done", "dry run, nothing changed")
	case exceptions(sys, done) != "":
		p.line(apply.Warn, "done", "this machine matches the checkout, except "+exceptions(sys, done))
	default:
		p.line(apply.OK, "done", "this machine matches the checkout")
	}
}

// applyResult is what an apply changed, failed, held back, waits for and left in the way, as
// status --json says it with the files that wait for values.
type applyResult struct {
	decisions
	status.Apply
	Waiting []string `json:"waiting"`
}

func applyResultOf(report apply.Report, repo, home string) *applyResult {
	if report.Saved == nil {
		return nil
	}
	return &applyResult{decisionsOf(report, false), status.ApplyOf(report.Saved, repo, home), report.Saved.Waiting}
}

// decisions is what an apply decided for each target, and whether it decided everything: complete
// is false when a part of the run was not evaluated, which incomplete names.
type decisions struct {
	DryRun     bool         `json:"dry_run"`
	Profile    string       `json:"profile"`
	Complete   bool         `json:"complete"`
	Incomplete []apply.Gap  `json:"incomplete"`
	Items      []apply.Item `json:"items"`
}

func decisionsOf(report apply.Report, dryRun bool) decisions {
	return decisions{
		DryRun: dryRun, Profile: report.Profile, Complete: len(report.Incomplete) == 0,
		Incomplete: append([]apply.Gap{}, report.Incomplete...), Items: append([]apply.Item{}, report.Items...),
	}
}

// An unsavedResult covers previews and runs that stopped without saving their state.
type unsavedResult struct {
	decisions
	Waiting []string `json:"waiting"`
}

// exceptions says what keeps the machine from matching the checkout after an apply that did not
// fail: what is in the way, files that wait for values, and files that keep values of their own,
// or "" when nothing does.
func exceptions(sys *System, done apply.Report) string {
	var parts []string
	if len(done.InTheWay) > 0 {
		inTheWay := make([]string, len(done.InTheWay))
		for i, path := range done.InTheWay {
			inTheWay[i] = homePath(sys, path)
		}
		parts = append(parts, "what is in the way: "+names.List(inTheWay))
	}
	if len(done.Waiting) > 0 {
		parts = append(parts, "what waits for values: "+joinNames(done.Waiting))
	}
	switch len(done.Kept) {
	case 0:
	case 1:
		parts = append(parts, "1 file that keeps values of its own: "+done.Kept[0])
	default:
		parts = append(parts, fmt.Sprintf("%d files that keep values of their own: %s", len(done.Kept), names.List(done.Kept)))
	}
	return strings.Join(parts, "; and ")
}
