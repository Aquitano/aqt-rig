package cli

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"charm.land/huh/v2"
	"github.com/spf13/cobra"

	"github.com/Aquitano/aqt-rig/internal/apply"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/lock"
	"github.com/Aquitano/aqt-rig/internal/skills"
	"github.com/Aquitano/aqt-rig/internal/state"
	rigskill "github.com/Aquitano/aqt-rig/skills"
)

type skillScope string

const (
	scopeGlobal skillScope = "global"
	scopeLocal  skillScope = "local"
)

// askSkillScope is askSkillScopeForm; tests replace it, since they never drive the form.
var askSkillScope = askSkillScopeForm

var errSkillCancelled = errors.New("cancelled, so nothing was written")

type skillInstallResult struct {
	Scope   skillScope           `json:"scope"`
	Version string               `json:"version"`
	Repo    string               `json:"repo,omitempty"`
	Targets []skillInstallTarget `json:"targets"`
}

type skillInstallTarget struct {
	Path    string                `json:"path"`
	Outcome skills.InstallOutcome `json:"outcome"`
}

type skillPrintResult struct {
	Text string `json:"text"`
}

func skillCommand(sys *System, g *globals) *cobra.Command {
	cmd := &cobra.Command{
		Use:                        "skill",
		Short:                      "Install or print the embedded aqt-rig agent skill",
		Args:                       unknownCommand,
		SuggestionsMinimumDistance: 2,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return cmd.Help()
		},
	}
	cmd.AddCommand(skillInstallCommand(sys, g), skillPrintCommand(sys, g))
	return cmd
}

func takeSkillLock(sys *System) (*lock.Lock, error) {
	store := state.Open(sys.Home)
	return takeWriterLock(store, store.SkillsLock())
}

func skillInstallCommand(sys *System, g *globals) *cobra.Command {
	var global, local bool
	cmd := &cobra.Command{
		Use:   "install",
		Short: "Write the embedded aqt-rig agent skill globally or into the config repository",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			scope, err := resolveSkillScope(cmd.Context(), sys, global, local)
			if err != nil {
				return err
			}
			take := takeSkillLock
			if scope == scopeLocal {
				take = takeRunLock
			}
			held, err := take(sys)
			if err != nil {
				return fail(ExitFailed, err)
			}
			defer func() { _ = held.Release() }()
			return runSkillInstall(cmd.Context(), sys, g, scope)
		},
	}
	cmd.Flags().BoolVar(&global, "global", false, "install into each agent's user skills folder (~/.claude/skills and ~/.agents/skills)")
	cmd.Flags().BoolVar(&local, "local", false, "install into the config repository's folder of shared skills, the from of the machine's profile in rig.ts")
	return cmd
}

func skillPrintCommand(sys *System, g *globals) *cobra.Command {
	return &cobra.Command{
		Use:     "print [<file>]",
		Short:   "Write the embedded aqt-rig agent skill, or one of its reference files, to standard output",
		Example: "aqt-rig skill print sync.md",
		Args:    cobra.MaximumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			files, err := rigskill.Files()
			if err != nil {
				return fail(ExitFailed, err)
			}
			name := rigskill.Main
			if len(args) == 1 {
				name = args[0]
			}
			i := slices.IndexFunc(files, func(f rigskill.File) bool { return f.Name == name })
			if i < 0 {
				names := make([]string, len(files))
				for j, f := range files {
					names[j] = f.Name
				}
				return fail(ExitUsage, fmt.Errorf("the skill has no file %s; it has %s", name, strings.Join(names, ", ")))
			}
			if g.json {
				g.result = skillPrintResult{Text: string(files[i].Data)}
				return nil
			}
			if _, err := sys.Stdout.Write(files[i].Data); err != nil {
				return fail(ExitFailed, err)
			}
			return nil
		},
	}
}

func resolveSkillScope(ctx context.Context, sys *System, global, local bool) (skillScope, error) {
	switch {
	case global && local:
		return "", fail(ExitUsage, errors.New("pass either --global or --local, not both"))
	case global:
		return scopeGlobal, nil
	case local:
		return scopeLocal, nil
	case !sys.Terminal:
		return "", fail(ExitUsage, errors.New("pass --global or --local to choose where to install the skill"))
	}
	scope, err := askSkillScope(ctx, sys)
	if err != nil {
		return "", fail(ExitFailed, err)
	}
	return scope, nil
}

func askSkillScopeForm(ctx context.Context, sys *System) (skillScope, error) {
	chosen := scopeLocal
	err := huh.NewForm(huh.NewGroup(huh.NewSelect[skillScope]().Title("Install the aqt-rig agent skill").
		Description("Choose where to write the skill.").
		Options(
			huh.NewOption("Local (config repository's shared skills folder)", scopeLocal),
			huh.NewOption("Global ("+config.SkillFolder("claude")+" and "+config.SkillFolder("codex")+")", scopeGlobal),
		).Value(&chosen))).
		WithInput(sys.Stdin).WithOutput(sys.Stdout).RunWithContext(ctx)
	if errors.Is(err, huh.ErrUserAborted) {
		return "", errSkillCancelled
	}
	return chosen, err
}

func runSkillInstall(ctx context.Context, sys *System, g *globals, scope skillScope) error {
	p := g.printer(sys)
	switch scope {
	case scopeGlobal:
		results, err := skills.InstallGlobal(sys.Home, sys.Version)
		printSkillResults(p, results)
		if err != nil {
			return fail(ExitFailed, err)
		}
		g.result = skillInstallResultOf(scopeGlobal, "", sys.Version, results)
		return nil
	case scopeLocal:
		repo, source, err := localSkills(ctx, sys, g)
		if err != nil {
			return fail(ExitFailed, err)
		}
		res, err := skills.InstallLocal(repo, source, sys.Version)
		if err != nil {
			return fail(ExitFailed, err)
		}
		results := []skills.InstallResult{res}
		printSkillResults(p, results)
		g.result = skillInstallResultOf(scopeLocal, repo, sys.Version, results)
		return nil
	}
	return nil
}

// localSkills is the repo and the folder its rig.ts takes the shared skills from for the profile
// this machine uses.
func localSkills(ctx context.Context, sys *System, g *globals) (repo, source string, err error) {
	found, remembered, err := g.readRepo(sys)
	if err != nil {
		return "", "", err
	}
	m, err := g.builtMachine(ctx, sys, found, remembered, false, false)
	if err != nil {
		return "", "", err
	}
	if m.profile == "" {
		return "", "", fmt.Errorf("this machine has no profile and rig.ts names no default for %s, so no profile says where the shared skills are; run aqt-rig init --profile <name>", m.os)
	}
	settings, err := config.LoadSkills(found.Path, m.profile)
	switch {
	case err != nil:
		return "", "", err
	case settings.Source == "":
		return "", "", fmt.Errorf("profile %s links no shared skills, so it names no folder for them; pass skills: { from } to agents(), or call m.skills(dir, from, options)", m.profile)
	}
	return found.Path, settings.Source, nil
}

func skillInstallResultOf(scope skillScope, repo, versionLine string, results []skills.InstallResult) skillInstallResult {
	targets := make([]skillInstallTarget, len(results))
	for i, r := range results {
		targets[i] = skillInstallTarget{Path: r.Display, Outcome: r.Outcome}
	}
	return skillInstallResult{
		Scope:   scope,
		Version: skills.VersionTag(versionLine),
		Repo:    repo,
		Targets: targets,
	}
}

func printSkillResults(p printer, results []skills.InstallResult) {
	for _, r := range results {
		switch r.Outcome {
		case skills.Installed:
			p.line(apply.OK, "skill", fmt.Sprintf("%s: installed (%s)", r.Display, r.Version))
		case skills.Updated:
			if r.Previous != "" && r.Previous != r.Version {
				p.line(apply.OK, "skill", fmt.Sprintf("%s: updated from %s to %s", r.Display, r.Previous, r.Version))
			} else {
				p.line(apply.OK, "skill", fmt.Sprintf("%s: updated (%s)", r.Display, r.Version))
			}
		case skills.Unchanged:
			p.line(apply.Info, "skill", fmt.Sprintf("%s: already up to date (%s)", r.Display, r.Version))
		case skills.Foreign:
			p.line(apply.Warn, "skill", r.Display+": not written by aqt-rig, so it stays")
		}
	}
}
