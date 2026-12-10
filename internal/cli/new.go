package cli

import (
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Aquitano/aqt-rig/internal/apply"
	"github.com/Aquitano/aqt-rig/internal/command"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/skills"
	rigskill "github.com/Aquitano/aqt-rig/skills"
)

type skillInstall string

const (
	skillLocal  skillInstall = "local"
	skillGlobal skillInstall = "global"
	skillNone   skillInstall = "none"
)

// newOptions are everything new writes differently. The flags and the defaults fill them, and at
// a terminal the form asks for the rest.
type newOptions struct {
	// agents are the coding agents the example sets up, of agentChoices.
	agents  []string
	prePush bool
	// values says the repo holds values, which .env.schema declares for Varlock.
	values   bool
	workflow bool
	skill    skillInstall
	// release is the version of this aqt-rig, which the workflow downloads; "" for a build that
	// is no release.
	release string
}

var agentChoices = []string{"claude", "codex", "opencode"}

func defaultNewOptions(release string) newOptions {
	return newOptions{agents: []string{"claude", "codex"}, prePush: true, skill: skillLocal, release: release}
}

// newFlags are new's flags. Set says which of them were given.
type newFlags struct {
	agents                         []string
	skill                          string
	prePush, values, workflow, yes bool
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
			dir, _, err := g.destination(sys)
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
			for i, line := range nextSteps(sys, g, dir) {
				p.line(apply.Info, pick(i == 0, "next", ""), line)
			}
			return nil
		},
	}
	flags := cmd.Flags()
	flags.StringSliceVar(&f.agents, "agents", nil, "the coding agents that get the instructions and the shared skills, of claude, codex and opencode (default claude,codex)")
	flags.BoolVar(&f.prePush, "pre-push", true, "a git hook that refuses a push whose rig.ts does not build")
	flags.BoolVar(&f.values, "values", false, "the repo holds values or secrets, such as a git email or a token, which aqt-rig reads with Varlock: write .env.schema with an example")
	flags.BoolVar(&f.workflow, "workflow", false, "write a GitHub Actions workflow that checks the config with this aqt-rig's release")
	flags.StringVar(&f.skill, "skill", "", "where to install the aqt-rig agent skill: local, global or none (default local)")
	flags.BoolVar(&f.yes, "yes", false, "take the flags and the defaults without asking, also at a terminal")
	return cmd
}

func finishNewSkill(sys *System, p printer, choice skillInstall) error {
	switch choice {
	case skillLocal:
		p.line(apply.OK, "skill", fmt.Sprintf("%s/%s: installed (%s)", config.DefaultSkillSource, rigskill.Name, skills.VersionTag(sys.Version)))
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
	o.prePush, o.values, o.workflow = f.prePush, f.values, f.workflow
	if err := choose(&o.skill, f.skill, skillLocal, skillGlobal, skillNone); err != nil {
		return o, fmt.Errorf("--skill: %w", err)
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

// nextSteps are the commands to type after new. Each names the repo, and the home whenever --home
// or AQT_RIG_HOME chose it, so they work from any folder of the same shell.
func nextSteps(sys *System, g *globals, dir string) []string {
	const last = "the first commit is yours to make, and a remote is optional"
	if !copyable(dir, sys.Home) {
		return []string{"a path holds a line break, so type aqt-rig apply --dry-run and then aqt-rig init by hand, with --repo" + pick(g.homeFlag(sys) == "", "", " and --home"), last}
	}
	flags := " --repo " + command.ShellArg(dir) + g.homeFlag(sys)
	setUp := [2]string{"aqt-rig init" + flags, "sets this machine up, remembers this repo, and turns the hourly timer on"}
	if system, err := config.CurrentOS(); err == nil && timerUsable(sys, system) != nil {
		setUp = [2]string{"aqt-rig init" + flags + " --no-timer", "sets this machine up and remembers this repo"}
	}
	commands := [][2]string{
		{"aqt-rig apply --dry-run" + flags, "shows what would change on this machine, and changes nothing"},
		setUp,
	}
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
