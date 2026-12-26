package cli

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"charm.land/huh/v2"
	"github.com/spf13/cobra"

	"github.com/Aquitano/aqt-rig/internal/apply"
	"github.com/Aquitano/aqt-rig/internal/command"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/secrets"
	"github.com/Aquitano/aqt-rig/internal/skills"
	rigskill "github.com/Aquitano/aqt-rig/skills"
)

type skillInstall string

const (
	skillLocal  skillInstall = "local"
	skillGlobal skillInstall = "global"
	skillNone   skillInstall = "none"
)

// upgradeChoice is which package managers the new repo's timer upgrades.
type upgradeChoice string

const (
	upgradeNone upgradeChoice = "none"
	upgradeMise upgradeChoice = "mise"
	upgradeBrew upgradeChoice = "brew-formulae"
	upgradeAll  upgradeChoice = "all"
)

func (c upgradeChoice) managers() []config.Manager {
	switch c {
	case upgradeMise, upgradeBrew:
		return []config.Manager{config.Manager(c)}
	case upgradeAll:
		return config.Managers()
	case upgradeNone:
	}
	return nil
}

// newOptions are everything new writes differently. The flags and the defaults fill them, and at
// a terminal the form asks for the rest.
type newOptions struct {
	// agents are the coding agents the example sets up, of agentChoices.
	agents []string
	// values says the repo holds values, which .env.schema declares for Varlock.
	values   bool
	workflow bool
	skill    skillInstall
	upgrade  upgradeChoice
	// release is the version of this aqt-rig, which the workflow downloads; "" for a build that
	// is no release.
	release string
}

const editorSetup = "https://github.com/Aquitano/aqt-rig/blob/main/docs/typed-data.md#set-up-your-editor"

var agentChoices = []string{"claude", "codex", "opencode"}

func defaultNewOptions(release string) newOptions {
	return newOptions{agents: []string{"claude", "codex"}, skill: skillLocal, upgrade: upgradeNone, release: release}
}

// newFlags are new's flags. Set says which of them were given.
type newFlags struct {
	agents                []string
	skill, upgrade        string
	values, workflow, yes bool
}

func newCommand(sys *System, g *globals) *cobra.Command {
	var f newFlags
	cmd := &cobra.Command{
		Use:     "new [<dir>]",
		Short:   "Start a config repository from the example",
		Example: "aqt-rig new ~/.dotfiles",
		Args:    cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			o, err := f.options(cmd, config.ReleaseVersion(sys.Version))
			if err != nil {
				return fail(ExitUsage, err)
			}
			dir, err := g.destination(sys)
			if err != nil {
				return fail(ExitFailed, err)
			}
			if len(args) == 1 {
				if dir, err = filepath.Abs(config.ExpandHome(filepath.ToSlash(args[0]), sys.Home)); err != nil {
					return fail(ExitFailed, err)
				}
			}
			if _, err := emptyFolder(dir); err != nil {
				return fail(ExitFailed, err)
			}
			if sys.Terminal && !f.yes {
				if err := askForm(cmd.Context(), sys, &o, cmd.Flags().Changed); err != nil {
					return fail(ExitFailed, err)
				}
			}
			if o.skill == skillGlobal {
				held, err := takeSkillLock(sys)
				if err != nil {
					return fail(ExitFailed, err)
				}
				defer func() { _ = held.Release() }()
			}
			branch, err := writeExample(cmd.Context(), dir, o, runtimeFor(sys))
			if err != nil {
				return fail(ExitFailed, err)
			}
			g.result = setupResult{Repo: dir, Branch: branch}
			p := g.printer(sys)
			p.line(apply.OK, "new", "example config repository in "+dir+", branch "+branch)
			if err := finishNewSkill(sys, p, o.skill); err != nil {
				return fail(ExitFailed, err)
			}
			remembered, other := profileSwitch(cmd.Context(), sys, dir)
			for i, line := range nextSteps(sys, g, dir, remembered, other) {
				p.line(apply.Info, pick(i == 0, "next", ""), line)
			}
			p.line(apply.Info, "editor", "types that follow your files need TypeScript "+secrets.TypeScript.Version()+" with content mappers allowed; see "+editorSetup)
			printAgentPrompt(sys, g, p, dir)
			return nil
		},
	}
	flags := cmd.Flags()
	flags.StringSliceVar(&f.agents, "agents", nil, "the coding agents that get the instructions and the shared skills, of claude, codex and opencode (default claude,codex)")
	flags.BoolVar(&f.values, "values", false, "the repo holds values or secrets, such as a git email or a token, which aqt-rig reads with Varlock: write .env.schema with an example")
	flags.BoolVar(&f.workflow, "workflow", false, "write a GitHub Actions workflow that checks the config with this aqt-rig's release")
	flags.StringVar(&f.skill, "skill", "", "where to install the aqt-rig agent skill: local, global or none (default local)")
	flags.StringVar(&f.upgrade, "upgrade", "", "what the timer upgrades weekly: none, mise, brew-formulae or all (default none)")
	flags.BoolVar(&f.yes, "yes", false, "take the flags and the defaults without asking, also at a terminal")
	return cmd
}

func finishNewSkill(sys *System, p printer, choice skillInstall) error {
	switch choice {
	case skillLocal:
		p.line(apply.OK, "skill", fmt.Sprintf("%s/%s: installed (%s)", scaffoldSkills, rigskill.Name, skills.VersionTag(sys.Version)))
	case skillGlobal:
		results, err := skills.InstallGlobal(sys.Home, sys.Version)
		printSkillResults(p, results)
		if err != nil {
			return err
		}
	case skillNone:
	}
	return nil
}

// options checks the flags and turns them into the options, with the defaults for the rest.
func (f newFlags) options(cmd *cobra.Command, release string) (newOptions, error) {
	o := defaultNewOptions(release)
	given := cmd.Flags().Changed
	if given("agents") {
		o.agents = nil
		for _, name := range f.agents {
			if !slices.Contains(agentChoices, name) {
				return o, fmt.Errorf("--agents: %s is none of claude, codex, opencode", name)
			}
			o.agents = append(o.agents, name)
		}
	}
	o.values, o.workflow = f.values, f.workflow
	if err := choose(&o.skill, f.skill, skillLocal, skillGlobal, skillNone); err != nil {
		return o, fmt.Errorf("--skill: %w", err)
	}
	if err := choose(&o.upgrade, f.upgrade, upgradeNone, upgradeMise, upgradeBrew, upgradeAll); err != nil {
		return o, fmt.Errorf("--upgrade: %w", err)
	}
	if o.workflow && o.release == "" {
		return o, errors.New("--workflow downloads this aqt-rig's release, and this build is none; use a released aqt-rig")
	}
	return o, nil
}

// choose sets choice to value when it is one of the options, and leaves the default for "".
func choose[T ~string](choice *T, value string, options ...T) error {
	if value == "" {
		return nil
	}
	if !slices.Contains(options, T(value)) {
		names := make([]string, len(options))
		for i, option := range options {
			names[i] = string(option)
		}
		return fmt.Errorf("%s is none of %s", value, strings.Join(names, ", "))
	}
	*choice = T(value)
	return nil
}

// profileSwitch is the profile machine.yaml remembers and the default for this OS of the repo new
// made in dir, when the repo does not declare the remembered one, so init has to name a profile.
// Otherwise both are "".
func profileSwitch(ctx context.Context, sys *System, dir string) (remembered, other string) {
	machine, err := config.LoadMachine(sys.Home)
	if err != nil || machine.Profile == "" {
		return "", ""
	}
	system, err := config.CurrentOS()
	if err != nil {
		return "", ""
	}
	if _, err := runRig(ctx, sys, dir, false); err != nil {
		return "", ""
	}
	profiles, err := config.LoadProfiles(dir)
	if _, declared := profiles.Named[machine.Profile]; err != nil || declared {
		return "", ""
	}
	return machine.Profile, profiles.Default[system]
}

// nextSteps are the commands to type after new. Each names the repo, and the home whenever --home
// or AQT_RIG_HOME chose it, so they work from any folder of the same shell. With other, the
// machine's remembered profile is one the repo does not declare, so they preview other with plan
// and init names it.
func nextSteps(sys *System, g *globals, dir, remembered, other string) []string {
	const last = "the first commit is yours to make, and a remote is optional"
	if !copyable(dir, sys.Home) {
		return []string{"a path holds a line break, so type aqt-rig apply --dry-run and then aqt-rig init by hand, with --repo" + pick(g.homeFlag(sys) == "", "", " and --home"), last}
	}
	flags := repoFlags(sys, g, dir)
	preview := [2]string{"aqt-rig apply --dry-run" + flags, "shows what would change on this machine, and changes nothing"}
	initFlags, with := flags, ""
	if other != "" {
		name := command.ShellArg(other)
		preview = [2]string{"aqt-rig plan " + name + flags, "shows what profile " + other + " declares, and changes nothing"}
		initFlags, with = flags+" --profile "+name, " with "+other+" in place of its profile "+remembered
	}
	setUp := [2]string{"aqt-rig init" + initFlags, "sets this machine up" + with + ", remembers this repo, and turns the hourly timer on"}
	if system, err := config.CurrentOS(); err == nil && timerUsable(sys, system) != nil {
		setUp = [2]string{"aqt-rig init" + initFlags + " --no-timer", "sets this machine up" + with + " and remembers this repo"}
	}
	commands := [][2]string{preview, setUp}
	width := max(len(commands[0][0]), len(commands[1][0]))
	var lines []string
	for _, c := range commands {
		lines = append(lines, fmt.Sprintf("%-*s  %s", width, c[0], c[1]))
	}
	if runtime.GOOS == "windows" {
		lines = append(lines, "these commands are for PowerShell")
	}
	return append(lines, last)
}

// repoFlags name the repo new made, and the home whenever --home or AQT_RIG_HOME chose it, so a
// command reads that repo from any folder of the same shell, not the one machine.yaml remembers.
func repoFlags(sys *System, g *globals, dir string) string {
	return " --repo " + command.ShellArg(dir) + g.homeFlag(sys)
}

// agentPrompt is the prompt new prints for a coding agent that sets up or migrates the config in
// dir. README.md shows the same text for ~/.dotfiles. On Windows flags are quoted for PowerShell,
// and Git Bash, which agents also run there, would drop the backslashes of a path.
func agentPrompt(dir, flags string) string {
	return "Set up my config with aqt-rig in " + dir + ".\n" +
		"If I have dotfiles already, migrate them. First read the aqt-rig skill\n" +
		"(`aqt-rig skill print`) and run `aqt-rig" + flags + " module list`.\n" +
		pick(runtime.GOOS == "windows", "Run aqt-rig commands in PowerShell, which these paths are written for.\n", "") +
		"Build the config from the modules and m.* calls aqt-rig ships instead of\n" +
		"porting my old setup file by file, and give me a reason for each shell step."
}

// printAgentPrompt says where a coding agent learns aqt-rig, and what to paste into one. A path
// with a line break gets no prompt, since the output indents the line after it.
func printAgentPrompt(sys *System, g *globals, p printer, dir string) {
	p.line(apply.Info, "agent", "aqt-rig skill print prints the skill that teaches a coding agent aqt-rig, and aqt-rig skill install --global installs it for every project")
	if copyable(dir, sys.Home) {
		p.line(apply.Info, "", "to have an agent set up or migrate this config, paste:\n"+agentPrompt(dir, repoFlags(sys, g, dir)))
	}
}

// askForm is askNew; tests replace it, since they never drive the form.
var askForm = askNew

// errNewCancelled is a form someone left; new writes nothing then.
var errNewCancelled = errors.New("cancelled, so nothing was written")

// askNew asks, in one form, every question whose flag was not given and that the answers before
// it make matter. Only a terminal gets here: huh draws its menu even without one.
func askNew(ctx context.Context, sys *System, o *newOptions, given func(flag string) bool) error {
	skip := func(flag string, applies func() bool) func() bool {
		return func() bool { return given(flag) || !applies() }
	}
	always := func() bool { return true }
	agentOptions := make([]huh.Option[string], len(agentChoices))
	for i, name := range agentChoices {
		folder := config.SkillFolder(name)
		chosen := slices.Contains(o.agents, name)
		if chosen {
			folder += ", default"
		}
		agentOptions[i] = huh.NewOption(name+" ("+folder+")", name).Selected(chosen)
	}
	skillOptions := []huh.Option[skillInstall]{
		huh.NewOption("Local (in this repo's shared skills, default)", skillLocal),
		huh.NewOption("Global ("+config.SkillFolder("claude")+" and "+config.SkillFolder("codex")+")", skillGlobal),
		huh.NewOption("None (install later with aqt-rig skill install)", skillNone),
	}
	upgradeOptions := []huh.Option[upgradeChoice]{
		huh.NewOption("None (default)", upgradeNone),
		huh.NewOption("mise", upgradeMise),
		huh.NewOption("Homebrew formulae", upgradeBrew),
		huh.NewOption("Both", upgradeAll),
	}
	form := huh.NewForm(
		huh.NewGroup(huh.NewMultiSelect[string]().Title("Coding agents").
			Description("Agents that get your instructions and shared skills, linked into their skill folders.").Options(agentOptions...).
			Value(&o.agents)).WithHideFunc(skip("agents", always)),
		huh.NewGroup(huh.NewConfirm().Title("Will this repo hold values or secrets, such as your git email or a token?").
			Description("aqt-rig reads them with Varlock.").
			Affirmative("Yes").Negative("No (default)").
			Value(&o.values)).WithHideFunc(skip("values", always)),
		huh.NewGroup(huh.NewConfirm().Title("Add GitHub Actions workflow?").
			Description("Validates the config in CI with aqt-rig "+o.release+".").
			Affirmative("Yes").Negative("No (default)").
			Value(&o.workflow)).WithHideFunc(skip("workflow", func() bool { return o.release != "" })),
		huh.NewGroup(huh.NewSelect[skillInstall]().Title("Install the aqt-rig agent skill?").
			Description("Lets coding agents operate aqt-rig and resolve sync issues.").
			Options(skillOptions...).
			Value(&o.skill)).WithHideFunc(skip("skill", always)),
		huh.NewGroup(huh.NewSelect[upgradeChoice]().Title("Which tools should the timer upgrade weekly?").
			Description("Within the versions their files allow. upgrade: in rig.yaml changes this later.").
			Options(upgradeOptions...).
			Value(&o.upgrade)).WithHideFunc(skip("upgrade", always)),
	).WithInput(sys.Stdin).WithOutput(sys.Stdout)
	err := form.RunWithContext(ctx)
	if errors.Is(err, huh.ErrUserAborted) {
		return errNewCancelled
	}
	return err
}
