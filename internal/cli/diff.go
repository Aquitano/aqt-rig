package cli

import (
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Aquitano/aqt-rig/internal/apply"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/doc"
	"github.com/Aquitano/aqt-rig/internal/engine"
	"github.com/Aquitano/aqt-rig/internal/generated"
	"github.com/Aquitano/aqt-rig/internal/secrets"
	"github.com/Aquitano/aqt-rig/internal/state"
	"github.com/Aquitano/aqt-rig/internal/values"
)

func diffCommand(sys *System, g *globals) *cobra.Command {
	var exitCode bool
	cmd := &cobra.Command{
		Use:   "diff [<file>]",
		Short: "Show how generated files differ from what the profile wants",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			m, err := g.builtMachine(cmd.Context(), sys, false)
			if err != nil {
				return fail(ExitFailed, err)
			}
			plan, err := config.Load(m.repo, m.profile, m.os)
			if err != nil {
				return fail(ExitFailed, err)
			}
			files := generated.Files(plan)
			if len(args) == 1 {
				file, ok := generated.Find(files, args[0], sys.Home)
				if !ok {
					return fmt.Errorf("%s: %w", args[0], errNoSuchFile)
				}
				files = []generated.File{file}
			}
			tools := secrets.Tools{Home: sys.Home, Repo: m.repo, Getenv: sys.Getenv, Environ: sys.Environ}
			machine, err := values.Load(cmd.Context(), tools, plan, values.Facts(sys.Home, values.User(sys.Getenv), plan.OS))
			if err != nil {
				return fail(ExitFailed, err)
			}
			before, err := state.Open(sys.Home).Load()
			if err != nil {
				return fail(ExitFailed, err)
			}
			p := g.printer(sys)
			for _, problem := range machine.Problems {
				p.line(apply.Warn, "values", problem)
			}
			env := generated.Env{
				Repo: m.repo, Home: sys.Home, Store: state.Open(sys.Home), Profile: plan.Profile, Recorded: before.LinkPaths(), Known: machine.Known(),
			}
			if len(args) == 0 {
				released, err := generated.Released(env, files)
				if err != nil {
					return fail(ExitFailed, err)
				}
				files = append(files, released...)
			}
			differ := printComparisons(p, sys, generated.Compare(env, files, machine.Hidden()))
			if differ && exitCode {
				return fail(ExitAttention, errQuiet)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&exitCode, "exit-code", false, "exit with 3 when a file differs")
	return cmd
}

var errNoSuchFile = errors.New("no generated file is at this path; name the file by its target, as ~/.gitconfig, or by its absolute path with no .. in it")

func printComparisons(p printer, sys *System, comparisons []generated.Comparison) bool {
	differ := false
	for _, c := range comparisons {
		if c.Difference == generated.Same {
			continue
		}
		differ = true
		switch c.Difference {
		case generated.Differs:
			if len(c.Leaves) > 0 {
				p.line(apply.Warn, "file", c.Target+" differs from what the profile wants:")
				printLeaves(sys, c)
				continue
			}
			if c.Hidden {
				p.line(apply.Warn, "file", c.Target+" differs from what the profile wants; it holds sensitive values, so the diff is hidden")
				continue
			}
			p.line(apply.Warn, "file", c.Target+" differs from what the profile wants:")
			fmt.Fprint(sys.Stdout, withFinalNewline(c.Diff))
		case generated.NotGenerated:
			p.line(apply.Warn, "file", c.Target+": not generated yet")
		case generated.WaitsForValues:
			p.line(apply.Warn, "file", c.Target+": waits for "+joinNames(c.Missing))
		case generated.CannotRender:
			p.line(apply.Fail, "file", fmt.Sprintf("%s: its parts cannot render: %v", c.Target, c.Err))
		case generated.CannotRead:
			p.line(apply.Fail, "file", fmt.Sprintf("%s: cannot be read: %v", c.Target, c.Err))
		case generated.Obstructed:
			p.line(apply.Warn, "file", fmt.Sprintf("%s: %s is in the way; apply in a terminal asks to replace it", c.Target, c.Found))
		case generated.Same:
		}
	}
	if !differ {
		p.line(apply.OK, "files", "all generated files hold what the profile wants")
	}
	return differ
}

// printLeaves prints a file leaf by leaf: what the profile wants, what the file holds, and what
// apply does about it. A value apply gives back is never shown, since it comes from the records.
func printLeaves(sys *System, c generated.Comparison) {
	overwrite := false
	for _, leaf := range c.Leaves {
		name := leaf.Path.String()
		if len(leaf.Path) == 0 {
			name = "its content"
		}
		if leaf.Outcome == engine.GaveBack {
			fmt.Fprintf(sys.Stdout, "  %s: apply gives back what was there before aqt-rig, since %s\n", name, leaf.Why)
			continue
		}
		want, holds := shown(leaf.Want, leaf.Hidden), shown(leaf.Holds, leaf.Hidden)
		then := "apply writes it"
		switch {
		case leaf.Blocked:
			then = "kept, the file's own keys are in the way; clear them by hand"
		case leaf.Outcome == engine.ChangedOutside:
			then = "kept, an app changed what aqt-rig wrote"
		case leaf.Outcome == engine.Conflict:
			then = "kept, changed outside aqt-rig and in the config"
		case leaf.Outcome == engine.InTheWay:
			then = "kept, the file holds its own value; apply in a terminal asks to replace it, and gives it back when the line is removed"
		}
		overwrite = overwrite || leaf.Outcome.Kept() && !leaf.Blocked
		fmt.Fprintf(sys.Stdout, "  %s: the profile wants %s, the file holds %s; %s\n", name, want, holds, then)
	}
	if overwrite {
		fmt.Fprintf(sys.Stdout, "  apply --overwrite %s takes the profile's value for the kept leaves\n", c.Target)
	}
}

// shown is a leaf's value as diff prints it.
func shown(v *doc.Value, hidden bool) string {
	switch {
	case v == nil:
		return "nothing"
	case hidden:
		return "a value not shown"
	}
	data, err := v.MarshalJSON()
	if err != nil {
		return "a value that cannot be shown"
	}
	return string(data)
}

func withFinalNewline(text string) string {
	if text == "" || strings.HasSuffix(text, "\n") {
		return text
	}
	return text + "\n"
}
