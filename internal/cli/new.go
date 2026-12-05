package cli

import (
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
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
	format         config.Format
	install        config.InstallPolicy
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
	{"claude", ""}, {"agents", ""}, {"opencode", "~/.config/opencode/skills"}, {"codex", "~/.codex/skills"},
}

func defaultNewOptions(release string) newOptions {
	return newOptions{
		format: config.TypeScript, install: config.InstallAuto, secrets: secretsSOPS,
		agents: []string{"claude", "agents"}, prePush: true, release: release,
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
	format, install, secrets, onePasswordRef string
	agents                                   []string
	prePush, workflow, yes                   bool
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
				if err := o.together(cmd.Flags().Changed); err != nil {
					return fail(ExitUsage, err)
				}
			}
			if o.secrets == secretsOnePassword {
				if _, err := secrets.OnePasswordReference(o.onePasswordRef); err != nil {
					return fail(ExitUsage, fmt.Errorf("--onepassword-probe: %w", err))
				}
			} else if cmd.Flags().Changed("onepassword-probe") {
				return fail(ExitUsage, errors.New("--onepassword-probe is for --secrets 1password"))
			}
			branch, err := writeExample(cmd.Context(), dir, o, runtimeFor(cmd.Context(), sys))
			if err != nil {
				return fail(ExitFailed, err)
			}
			p := g.printer(sys)
			p.line(apply.OK, "new", "example config repository in "+dir+", branch "+branch)
			for i, line := range nextSteps(sys, dir) {
				p.line(apply.Info, pick(i == 0, "next", ""), line)
			}
			return nil
		},
	}
	flags := cmd.Flags()
	flags.StringVar(&f.format, "config", "", "write the profiles in ts or yaml (default ts)")
	flags.StringVar(&f.install, "runtime-install", "", "for ts: may mise install the Node extensions run with, auto, ask or never (default auto)")
	flags.StringVar(&f.secrets, "secrets", "", "where shared secrets come from, sops, 1password or none (default sops)")
	flags.StringVar(&f.onePasswordRef, "onepassword-probe", "", "existing op://vault/item/field to check when connecting; never a secret value")
	flags.StringSliceVar(&f.agents, "agents", nil, "the agents that get the shared skills, of claude, agents, opencode and codex (default claude,agents)")
	flags.BoolVar(&f.prePush, "pre-push", true, "for ts: a git hook that refuses a push whose rig.ts does not build")
	flags.BoolVar(&f.workflow, "workflow", false, "write a GitHub Actions workflow that checks the config with this aqt-rig's release")
	flags.BoolVar(&f.yes, "yes", false, "take the flags and the defaults without asking, also at a terminal")
	return cmd
}

// options checks the flags and turns them into the options, with the defaults for the rest.
func (f newFlags) options(cmd *cobra.Command, release string) (newOptions, error) {
	o := defaultNewOptions(release)
	given := cmd.Flags().Changed
	if err := choose(&o.format, f.format, config.TypeScript, config.YAML); err != nil {
		return o, fmt.Errorf("--config: %w", err)
	}
	if err := choose(&o.install, f.install, config.InstallAuto, config.InstallAsk, config.InstallNever); err != nil {
		return o, fmt.Errorf("--runtime-install: %w", err)
	}
	if err := choose(&o.secrets, f.secrets, secretsSOPS, secretsOnePassword, secretsNone); err != nil {
		return o, fmt.Errorf("--secrets: %w", err)
	}
	o.onePasswordRef = strings.TrimSpace(f.onePasswordRef)
	if given("agents") {
		o.agents = nil
		for _, name := range f.agents {
			if !slices.ContainsFunc(agentChoices, func(a agentChoice) bool { return a.name == name }) {
				return o, fmt.Errorf("--agents: %s is none of claude, agents, opencode, codex", name)
			}
			o.agents = append(o.agents, name)
		}
	}
	o.prePush, o.workflow = f.prePush, f.workflow
	return o, o.together(given)
}

// together refuses flags that do not go with the other choices.
func (o newOptions) together(given func(flag string) bool) error {
	for _, flag := range []string{"runtime-install", "pre-push"} {
		if given(flag) && o.format != config.TypeScript {
			return fmt.Errorf("--%s is for --config ts", flag)
		}
	}
	if o.workflow && o.release == "" {
		return errors.New("--workflow downloads this aqt-rig's release, and this build is none; use a released aqt-rig")
	}
	return nil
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

// nextSteps are the commands to type after new. Without AQT_RIG_REPO, the current folder picks
// the repo.
func nextSteps(sys *System, dir string) []string {
	var lines []string
	if !config.SameFolder(sys.Dir, dir) {
		lines = append(lines, "cd "+quoteSpaces(dir))
	}
	repo := ""
	if sys.Getenv("AQT_RIG_REPO") != "" {
		repo = " --repo " + quoteSpaces(dir)
	}
	commands := [][2]string{
		{"aqt-rig apply --dry-run" + repo, "shows what would change on this machine, and changes nothing"},
		{"aqt-rig init" + repo, "sets this machine up, remembers this repo, and turns the hourly timer on"},
	}
	width := len(commands[0][0])
	for _, c := range commands {
		lines = append(lines, fmt.Sprintf("%-*s  %s", width, c[0], c[1]))
	}
	return append(lines, "the first commit is yours to make, and a remote is optional")
}

func quoteSpaces(path string) string {
	if strings.ContainsRune(path, ' ') {
		return `"` + path + `"`
	}
	return path
}
