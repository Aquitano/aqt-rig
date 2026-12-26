package cli

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Aquitano/aqt-rig/internal/apply"
	"github.com/Aquitano/aqt-rig/internal/command"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/lock"
	"github.com/Aquitano/aqt-rig/internal/rigts"
)

// addResult is the module add copied into the repo, every file it wrote or changed, and the
// places that still name the module, which it left for a person.
type addResult struct {
	Module    string   `json:"module"`
	Files     []string `json:"files"`
	Untouched []string `json:"untouched,omitempty"`
}

// updateResult is each module update looked at, with the state it found, and the
// difference the update made to the plan of each profile.
type updateResult struct {
	Modules []moduleUpdate          `json:"modules"`
	Plan    []config.ProfileChanges `json:"plan,omitempty"`
}

// moduleUpdate is a module update looked at: the files it wrote or removed, or, for a copy
// the repo edited, the diff of that copy against the module this aqt-rig ships.
type moduleUpdate struct {
	rigts.ModuleStatus
	Files []string `json:"files,omitempty"`
	Diff  string   `json:"diff,omitempty"`
}

func moduleCommand(sys *System, g *globals) *cobra.Command {
	cmd := &cobra.Command{
		Use:                        "module",
		Short:                      "List the modules of aqt-rig's library, copy one into the repo, update a copy, or say which copies are behind",
		Args:                       unknownCommand,
		SuggestionsMinimumDistance: 2,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return cmd.Help()
		},
	}
	cmd.AddCommand(moduleListCommand(sys, g), moduleAddCommand(sys, g), moduleUpdateCommand(sys, g), moduleOutdatedCommand(sys, g))
	return cmd
}

// listResult is the repo whose copies the list shows, "" outside a repo, and each module.
type listResult struct {
	Repo    string               `json:"repo,omitempty"`
	Modules []rigts.ListedModule `json:"modules"`
}

func moduleListCommand(sys *System, g *globals) *cobra.Command {
	return &cobra.Command{
		Use:     "list",
		Short:   "Say what each module of aqt-rig's library does, and how the repo's copy of it stands",
		Example: "aqt-rig module list",
		Args:    cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			found, _, err := g.foundRepo(sys)
			if err != nil && !errors.Is(err, config.ErrNoRepo) {
				return fail(ExitFailed, err)
			}
			modules, err := rigts.List(found.Path, release(sys.Version))
			if err != nil {
				return fail(ExitFailed, err)
			}
			g.result = listResult{Repo: found.Path, Modules: modules}
			p := g.printer(sys)
			flags := ""
			if found.Path != "" {
				flags = repoFlags(sys, g, found.Path)
			}
			for _, m := range modules {
				p.line(apply.Info, m.Name, listLine(m, flags))
			}
			return nil
		},
	}
}

// listLine is what a module does, then, in a repo, how the repo's copy of it stands. flags name
// that repo, so the add command it suggests copies into the repo listed, whatever the folder.
func listLine(m rigts.ListedModule, flags string) string {
	switch {
	case m.Copy != nil && m.Purpose == "":
		return moduleLine(*m.Copy)
	case m.Copy != nil:
		return m.Purpose + "\n" + moduleLine(*m.Copy)
	case flags != "":
		return m.Purpose + "\nno recorded copy; aqt-rig" + flags + " module add " + m.Name + " copies it"
	}
	return m.Purpose
}

func moduleAddCommand(sys *System, g *globals) *cobra.Command {
	return &cobra.Command{
		Use:     "add <module>",
		Short:   "Copy a TypeScript module into the repo and update any imports from aqt-rig/<module>",
		Long:    "aqt-rig module list says what each module does. Each copy belongs to the repo and can be edited there. It works only in a repo you chose with --repo or machine.yaml.",
		Example: "aqt-rig module add agents\naqt-rig module add argus\naqt-rig module add git",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			repo, _, err := g.chosenRepo(sys, "module add")
			if err != nil {
				return fail(ExitFailed, err)
			}
			held, err := takeModules(sys, repo.Path)
			if err != nil {
				return fail(ExitFailed, err)
			}
			defer held()
			done, err := rigts.Add(cmd.Context(), repo.Path, args[0], release(sys.Version))
			p := g.printer(sys)
			for _, file := range done.Files {
				p.line(apply.OK, "add", file)
			}
			if err != nil {
				return fail(ExitFailed, err)
			}
			g.result = addResult{Module: args[0], Files: done.Files, Untouched: done.Untouched}
			for _, place := range done.Untouched {
				p.line(apply.Warn, "add", place+" still names aqt-rig/"+args[0]+" outside an import with a plain string; change it by hand if it imports the module")
			}
			if len(done.Untouched) > 0 {
				return fail(ExitAttention, errQuiet)
			}
			p.line(apply.Info, "add", "the import path from rig.ts is ./"+rigts.ModulesFolder+"/"+args[0]+"/index.ts. Commit the copy and "+rigts.ModulesManifest+" with any changed imports")
			return nil
		},
	}
}

func moduleUpdateCommand(sys *System, g *globals) *cobra.Command {
	return &cobra.Command{
		Use:     "update [<module>...]",
		Short:   "Update the named copies, or every copy lib/modules.json lists, to the modules this aqt-rig ships",
		Example: "aqt-rig module update\naqt-rig module update agents",
		RunE: func(cmd *cobra.Command, args []string) error {
			repo, err := g.repoPath(sys)
			if err != nil {
				return fail(ExitFailed, err)
			}
			held, err := takeModules(sys, repo)
			if err != nil {
				return fail(ExitFailed, err)
			}
			defer held()
			return updateModules(cmd.Context(), sys, g, repo, args)
		},
	}
}

// takeModules takes the run lock and the lock of the repo, which runs for other home folders may share,
// so no two runs change the copies at once. Then it finishes an add or update that was cut off.
func takeModules(sys *System, repo string) (release func(), err error) {
	run, err := takeRunLock(sys)
	if err != nil {
		return nil, err
	}
	copies, err := lock.TakeFolder(repo)
	if err != nil {
		if errors.Is(err, lock.ErrHeld) {
			err = errRunning
		}
		return nil, errors.Join(err, run.Release())
	}
	release = func() {
		_ = copies.Release()
		_ = run.Release()
	}
	if err := rigts.FinishCutOff(repo); err != nil {
		release()
		return nil, err
	}
	return release, nil
}

// updateModules updates each copy that is as it was copied and differs from the module this
// aqt-rig ships, and prints how the plan of each profile changes. It shows a copy the repo edited
// as a diff and changes nothing of it. It runs rig.ts before and after, and no step.
func updateModules(ctx context.Context, sys *System, g *globals, repo string, names []string) error {
	version := release(sys.Version)
	statuses, err := namedModules(repo, version, names)
	if err != nil {
		return fail(ExitFailed, err)
	}
	p := g.printer(sys)
	result := updateResult{Modules: []moduleUpdate{}}
	var behind []string
	attention := false
	for _, s := range statuses {
		m := moduleUpdate{ModuleStatus: s}
		switch s.State {
		case rigts.ModuleCurrent:
			p.line(apply.OK, "update", s.Path+" is the module this aqt-rig ships")
		case rigts.ModuleBehind:
			behind = append(behind, s.Name)
		case rigts.ModuleEdited, rigts.ModuleEditedBehind:
			attention = true
			if m.Diff, err = rigts.EditedDiff(repo, s.Name); err != nil {
				return fail(ExitFailed, err)
			}
			p.line(apply.Warn, "update", s.Path+" is edited, so it stays as it is; this is how it differs from the module this aqt-rig ships:")
			if !g.json {
				fmt.Fprint(sys.Stdout, m.Diff)
			}
		case rigts.ModuleUnknown:
			attention = true
			p.line(apply.Warn, "update", "this aqt-rig ships no module "+s.Name+", so "+s.Path+" stays as it is")
		}
		result.Modules = append(result.Modules, m)
	}
	g.result = &result
	if len(behind) > 0 {
		if err := updateBehind(ctx, sys, p, repo, behind, &result); err != nil {
			return err
		}
	}
	if attention {
		return fail(ExitAttention, errQuiet)
	}
	return nil
}

// namedModules are the copies lib/modules.json lists with how each stands, only those named
// when names are given. A name it does not list is an error.
func namedModules(repo, version string, names []string) ([]rigts.ModuleStatus, error) {
	statuses, err := rigts.Outdated(repo, version)
	if err != nil || len(names) == 0 {
		return statuses, err
	}
	for _, name := range names {
		if !slices.ContainsFunc(statuses, func(s rigts.ModuleStatus) bool { return s.Name == name }) {
			return nil, fmt.Errorf("%s lists no module %s; aqt-rig module add %[2]s copies it", rigts.ModulesManifest, name)
		}
	}
	return slices.DeleteFunc(statuses, func(s rigts.ModuleStatus) bool { return !slices.Contains(names, s.Name) }), nil
}

// updateBehind updates the copies named, which are as they were copied, and prints what the
// update changed in the plan of each profile.
func updateBehind(ctx context.Context, sys *System, p printer, repo string, names []string, result *updateResult) error {
	rt := runtimeFor(sys)
	before, beforeErr := rt.Evaluate(ctx, repo)
	if ctx.Err() != nil {
		return fail(ExitFailed, fmt.Errorf("interrupted before the update, which changed nothing: %w", ctx.Err()))
	}
	updated, err := rigts.Update(repo, names, release(sys.Version))
	var copies []string
	for _, u := range updated {
		for _, file := range u.Files {
			p.line(apply.OK, "update", file)
		}
		i := slices.IndexFunc(result.Modules, func(m moduleUpdate) bool { return m.Name == u.Name })
		result.Modules[i].Files = u.Files
		copies = append(copies, result.Modules[i].Path)
	}
	if err != nil {
		var named []string
		for _, m := range result.Modules {
			if slices.Contains(names, m.Name) {
				named = append(named, m.Path)
			}
		}
		return fail(ExitFailed, fmt.Errorf("the update stopped partway; %s: %w", goBack(repo, named), err))
	}
	after, afterErr := rt.Evaluate(ctx, repo)
	switch {
	case ctx.Err() != nil:
		return fail(ExitFailed, fmt.Errorf("interrupted: %w", ctx.Err()))
	case afterErr != nil && beforeErr != nil:
		return fail(ExitFailed, fmt.Errorf("rig.ts did not build before the update and does not build with it, which stays on disk: %w", afterErr))
	case afterErr != nil:
		return fail(ExitFailed, fmt.Errorf("rig.ts does not build with the update, which stays on disk; %s: %w", goBack(repo, copies), afterErr))
	case beforeErr != nil:
		p.line(apply.Warn, "plan", "rig.ts did not build before the update, so there is no plan to compare: "+beforeErr.Error())
		return nil //nolint:nilerr // The update holds; only the plan to compare it with is missing.
	}
	changes, err := config.PlanChanges(before, after)
	if err != nil {
		return fail(ExitFailed, err)
	}
	result.Plan = changes
	printPlan(p, changes)
	p.line(apply.Info, "update", "nothing ran; review the plan above, then commit the files and aqt-rig apply")
	return nil
}

// printPlan prints each call the update added, changed, removed or moved, per profile.
func printPlan(p printer, changes []config.ProfileChanges) {
	for _, profile := range changes {
		for _, c := range profile.Calls {
			p.line(apply.Info, "plan", "profile "+profile.Profile+": "+describeChange(c))
		}
	}
	if len(changes) == 0 {
		p.line(apply.Info, "plan", "no profile makes another call with the update")
	}
}

func describeChange(c config.CallChange) string {
	text := string(c.Change) + " " + c.Call
	if c.Was != "" {
		text += "\nwas " + c.Was
	}
	if c.Change == config.CallMoved {
		text += "\nnow " + runsAfter(c.After) + ", was " + runsAfter(c.WasAfter)
	}
	return text
}

// runsAfter says where a moved call runs among the calls both builds make.
func runsAfter(call string) string {
	if call == "" {
		return "first"
	}
	return "after " + call
}

// goBack is the advice that brings the copies and lib/modules.json back to what git has.
func goBack(repo string, copies []string) string {
	git := "git -C " + command.ShellArg(repo)
	folders := make([]string, len(copies))
	for i, c := range copies {
		folders[i] = command.ShellArg(c)
	}
	paths := strings.Join(folders, " ")
	return fmt.Sprintf("%s restore -- %s %s and %s clean -f -- %s go back to the copies before it", git, rigts.ModulesManifest, paths, git, paths)
}

// outdatedResult is how each copy lib/modules.json lists stands to the module this aqt-rig ships.
type outdatedResult struct {
	Modules []rigts.ModuleStatus `json:"modules"`
}

func moduleOutdatedCommand(sys *System, g *globals) *cobra.Command {
	return &cobra.Command{
		Use:     "outdated",
		Short:   "Say how each module the repo copied stands to the one this aqt-rig ships",
		Example: "aqt-rig module outdated",
		Args:    cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			repo, err := g.repoPath(sys)
			if err != nil {
				return fail(ExitFailed, err)
			}
			statuses, err := rigts.Outdated(repo, release(sys.Version))
			if err != nil {
				return fail(ExitFailed, err)
			}
			g.result = outdatedResult{Modules: statuses}
			p := g.printer(sys)
			for _, s := range statuses {
				p.line(apply.Info, s.Name, moduleLine(s))
			}
			if len(statuses) == 0 {
				p.line(apply.Info, "outdated", rigts.ModulesManifest+" lists no module; aqt-rig module add <module> copies one")
			}
			return nil
		},
	}
}

func moduleLine(s rigts.ModuleStatus) string {
	shipped := "this aqt-rig ships " + s.Shipped
	if s.State == rigts.ModuleUnknown {
		shipped = "this aqt-rig ships none"
	}
	return fmt.Sprintf("%s, copied from %s, %s: %s", s.Path, s.Copied, shipped, s.State)
}
