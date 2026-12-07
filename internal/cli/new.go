package cli

import (
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Aquitano/aqt-rig/internal/apply"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/secrets"
)

// newOptions are everything new writes differently. The flags and the defaults fill them, and at
// a terminal the form asks for the rest.
type newOptions struct {
	secrets        secretsSource
	onePasswordRef string
	// agents get the shared skills, as names of agentChoices.
	agents   []string
	prePush  bool
	workflow bool
	// release is the version of this aqt-rig, which the workflow downloads; "" for a build that
	// is no release.
	release string
}

// secretsSource is where the values every machine shares come from.
type secretsSource string

const (
	secretsSOPS        secretsSource = "sops"
	secretsOnePassword secretsSource = "1password"
	secretsNone        secretsSource = "none"
)

// agentChoice is an agent new offers, and its skills folder when it is not ~/.<name>/skills.
type agentChoice struct {
	name, dir string
}

var agentChoices = []agentChoice{
	{"claude", ""}, {"agents", ""}, {"opencode", "~/.config/opencode/skills"},
}

func defaultNewOptions(release string) newOptions {
	return newOptions{
		secrets: secretsSOPS,
		agents:  []string{"claude", "agents"}, prePush: true, release: release,
	}
}

// releaseVersion is the version a GitHub release of this aqt-rig has, or "" for a build that is
// no release, such as dev or a version with a suffix.
func releaseVersion(described string) string {
	version, _, _ := strings.Cut(described, " ")
	if !regexp.MustCompile(`^\d+\.\d+\.\d+$`).MatchString(version) {
		return ""
	}
	return version
}

// newFlags are new's flags. Set says which of them were given.
type newFlags struct {
	secrets, onePasswordRef string
	agents                  []string
	prePush, workflow, yes  bool
}

func newCommand(sys *System, g *globals) *cobra.Command {
	var f newFlags
	cmd := &cobra.Command{
		Use:   "new [<dir>]",
		Short: "Start a config repository from the example",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			o, err := f.options(cmd, releaseVersion(sys.Version))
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
			if o.secrets == secretsOnePassword {
				if _, err := secrets.OnePasswordReference(o.onePasswordRef); err != nil {
					return fail(ExitUsage, fmt.Errorf("--onepassword-probe: %w", err))
				}
			} else if cmd.Flags().Changed("onepassword-probe") {
				return fail(ExitUsage, errors.New("--onepassword-probe is for --secrets 1password"))
			}
			branch, err := writeExample(cmd.Context(), dir, o, runtimeFor(sys))
			if err != nil {
				return fail(ExitFailed, err)
			}
			g.result = setupResult{Repo: dir, Branch: branch}
			p := g.printer(sys)
			p.line(apply.OK, "new", "example config repository in "+dir+", branch "+branch)
			for i, line := range nextSteps(sys, g, dir) {
				p.line(apply.Info, pick(i == 0, "next", ""), line)
			}
			return nil
		},
	}
	flags := cmd.Flags()
	flags.StringVar(&f.secrets, "secrets", "", "where shared secrets come from, sops, 1password or none (default sops)")
	flags.StringVar(&f.onePasswordRef, "onepassword-probe", "", "existing op://vault/item/field to check when connecting; never a secret value")
	flags.StringSliceVar(&f.agents, "agents", nil, "the agents that get the shared skills, of claude, agents and opencode (default claude,agents)")
	flags.BoolVar(&f.prePush, "pre-push", true, "a git hook that refuses a push whose rig.ts does not build")
	flags.BoolVar(&f.workflow, "workflow", false, "write a GitHub Actions workflow that checks the config with this aqt-rig's release")
	flags.BoolVar(&f.yes, "yes", false, "take the flags and the defaults without asking, also at a terminal")
	return cmd
}

// options checks the flags and turns them into the options, with the defaults for the rest.
func (f newFlags) options(cmd *cobra.Command, release string) (newOptions, error) {
	o := defaultNewOptions(release)
	given := cmd.Flags().Changed
	if err := choose(&o.secrets, f.secrets, secretsSOPS, secretsOnePassword, secretsNone); err != nil {
		return o, fmt.Errorf("--secrets: %w", err)
	}
	o.onePasswordRef = strings.TrimSpace(f.onePasswordRef)
	if given("agents") {
		o.agents = nil
		for _, name := range f.agents {
			if !slices.ContainsFunc(agentChoices, func(a agentChoice) bool { return a.name == name }) {
				return o, fmt.Errorf("--agents: %s is none of claude, agents, opencode", name)
			}
			o.agents = append(o.agents, name)
		}
	}
	o.prePush, o.workflow = f.prePush, f.workflow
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
	flags := " --repo " + shellArg(dir) + g.homeFlag(sys)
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
