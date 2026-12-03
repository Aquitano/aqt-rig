package cli

import (
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Aquitano/aqt-rig/internal/apply"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/generated"
	"github.com/Aquitano/aqt-rig/internal/secrets"
	"github.com/Aquitano/aqt-rig/internal/state"
	"github.com/Aquitano/aqt-rig/internal/values"
)

func diffCommand(sys *System, g *globals) *cobra.Command {
	var exitCode bool
	cmd := &cobra.Command{
		Use:   "diff [<file>]",
		Short: "Show how generated files differ from their templates",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			m, stop, err := g.builtMachine(cmd.Context(), sys, false)
			defer stop()
			if err != nil {
				return fail(ExitFailed, err)
			}
			plan, err := config.Load(m.repo, m.profile, m.os)
			if err != nil {
				return fail(ExitFailed, err)
			}
			files := generated.Files(plan)
			if len(args) == 1 {
				if files, err = only(files, args[0]); err != nil {
					return err
				}
			}
			tools := secrets.Tools{Home: sys.Home, Repo: m.repo, Getenv: sys.Getenv, Environ: sys.Environ}
			machine, err := values.Load(cmd.Context(), tools, plan, values.User(sys.Getenv))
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
				Repo: m.repo, Home: sys.Home, Store: state.Open(sys.Home), Recorded: before.LinkPaths(),
				Variables: machine.Variables, Secrets: machine.Sensitive, Unavailable: machine.Unavailable,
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

var errNoSuchFile = errors.New("no generated file has this name")

func only(files []generated.File, name string) ([]generated.File, error) {
	for _, f := range files {
		if f.Name == name || f.Target == name {
			return []generated.File{f}, nil
		}
	}
	return nil, fmt.Errorf("%s: %w", name, errNoSuchFile)
}

func printComparisons(p printer, sys *System, comparisons []generated.Comparison) bool {
	differ := false
	for _, c := range comparisons {
		if c.Difference == generated.Same {
			continue
		}
		differ = true
		switch c.Difference {
		case generated.Differs:
			if c.Hidden {
				p.line(apply.Warn, "file", c.Name+" differs from its template; it holds sensitive values, so the diff is hidden")
				continue
			}
			p.line(apply.Warn, "file", c.Name+" differs from its template:")
			fmt.Fprint(sys.Stdout, withFinalNewline(c.Diff))
		case generated.NotGenerated:
			p.line(apply.Warn, "file", c.Name+": not generated yet")
		case generated.WaitsForValues:
			p.line(apply.Warn, "file", c.Name+": waits for "+joinNames(c.Missing))
		case generated.CannotRender:
			p.line(apply.Fail, "file", fmt.Sprintf("%s: the template cannot render: %v", c.Name, c.Err))
		case generated.CannotRead:
			p.line(apply.Fail, "file", fmt.Sprintf("%s: cannot be read: %v", c.Name, c.Err))
		case generated.Obstructed:
			p.line(apply.Warn, "file", fmt.Sprintf("%s: %s is in the way; apply in a terminal asks to replace it", c.Name, c.Found))
		case generated.Same:
		}
	}
	if !differ {
		p.line(apply.OK, "files", "all generated files match their templates")
	}
	return differ
}

func withFinalNewline(text string) string {
	if text == "" || strings.HasSuffix(text, "\n") {
		return text
	}
	return text + "\n"
}
