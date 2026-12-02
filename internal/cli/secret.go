package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Aquitano/aqt-rig/internal/apply"
	"github.com/Aquitano/aqt-rig/internal/secrets"
)

func secretCommand(sys *System, g *globals) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "secret",
		Short: "Keep the secrets every machine shares, encrypted in the repo",
		Args:  cobra.NoArgs,
	}
	tools := func() (secrets.Tools, error) {
		repo, _, err := g.repoPath(sys)
		return secrets.Tools{Home: sys.Home, Repo: repo, Getenv: sys.Getenv, Environ: sys.Environ}, err
	}
	cmd.AddCommand(
		&cobra.Command{
			Use:   "key",
			Short: "Print this machine's public key, and make the key first when there is none",
			Args:  cobra.NoArgs,
			RunE: func(*cobra.Command, []string) error {
				public, created, err := secrets.Key(sys.Home)
				if err != nil {
					return fail(ExitFailed, err)
				}
				if created {
					newPrinter(sys.Stderr, false).line(apply.OK, "key", "created "+secrets.KeyFile(sys.Home))
				}
				fmt.Fprintln(sys.Stdout, public)
				return nil
			},
		},
		&cobra.Command{
			Use:   "allow [<public-key>]",
			Short: "Let a machine, by default this one, decrypt the secrets",
			Args:  cobra.MaximumNArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				t, err := tools()
				if err != nil {
					return fail(ExitFailed, err)
				}
				return allowKey(cmd.Context(), sys, g.printer(sys), t, args)
			},
		},
		&cobra.Command{
			Use:   "set <name>",
			Short: "Store a secret, read at the terminal or from standard input",
			Args:  cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				t, err := tools()
				if err != nil {
					return fail(ExitFailed, err)
				}
				declared, err := secrets.Declared(t.Repo)
				if err != nil {
					return fail(ExitFailed, err)
				}
				if !slices.Contains(declared, args[0]) {
					return fail(ExitFailed, fmt.Errorf("%s is not declared in %s; declare it there first", args[0], secrets.Schema))
				}
				value, err := readValue(cmd, sys, args[0])
				if err != nil {
					return fail(ExitFailed, err)
				}
				if err := t.Set(cmd.Context(), args[0], value); err != nil {
					return fail(ExitFailed, err)
				}
				g.printer(sys).line(apply.OK, "set", args[0]+" stored in "+secrets.File+"; commit and push it")
				return nil
			},
		},
		&cobra.Command{
			Use:   "check",
			Short: "Check that the repo declares every name it uses, and each value against its type",
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, _ []string) error {
				t, err := tools()
				if err != nil {
					return fail(ExitFailed, err)
				}
				report, err := t.Check(cmd.Context())
				if err != nil {
					return fail(ExitFailed, err)
				}
				printCheck(g.printer(sys), report)
				if report.Failed() {
					return fail(ExitFailed, errQuiet)
				}
				return nil
			},
		},
	)
	return cmd
}

func allowKey(ctx context.Context, sys *System, p printer, t secrets.Tools, args []string) error {
	var recipient string
	who := "this machine"
	if len(args) == 1 {
		recipient, who = args[0], secrets.Short(args[0])
	} else {
		var created bool
		var err error
		if recipient, created, err = secrets.Key(sys.Home); err != nil {
			return fail(ExitFailed, err)
		}
		if created {
			p.line(apply.OK, "key", "created "+secrets.KeyFile(sys.Home))
		}
	}
	added, err := t.Allow(ctx, recipient)
	if err != nil {
		return fail(ExitFailed, err)
	}
	if !added {
		p.line(apply.OK, "allow", who+" was already allowed; "+secrets.File+" is encrypted for it, commit and push it if it changed")
		return nil
	}
	p.line(apply.OK, "allow", who+" can decrypt "+secrets.File+"; commit and push "+secrets.Rules+" and "+secrets.File)
	return nil
}

var errNoValue = errors.New("no value given")

// readValue reads the value without echo at a terminal, else all of standard input without
// its final line break.
func readValue(cmd *cobra.Command, sys *System, name string) (string, error) {
	var value string
	if sys.Terminal && sys.Prompter != nil {
		answer, err := sys.Prompter.ReadSecret(cmd.Context(), name+": ")
		if err != nil {
			return "", err
		}
		value = answer
	} else {
		data, err := io.ReadAll(sys.Stdin)
		if err != nil {
			return "", err
		}
		value = strings.TrimSuffix(strings.TrimSuffix(string(data), "\n"), "\r")
	}
	if value == "" {
		return "", errNoValue
	}
	return value, nil
}

func printCheck(p printer, r secrets.Report) {
	for _, name := range r.Undeclared {
		p.line(apply.Fail, "secrets", name+" is in "+secrets.File+" but not declared in "+secrets.Schema)
	}
	for _, u := range r.Undefined {
		p.line(apply.Fail, "profile", u.Profile+": templates use "+joinNames(u.Names)+", which nothing defines")
	}
	for _, name := range slices.Sorted(maps.Keys(r.Broken)) {
		p.line(apply.Fail, "value", name+": "+r.Broken[name])
	}
	for _, problem := range r.Problems {
		p.line(apply.Fail, "values", problem)
	}
	if r.Unchecked != "" {
		p.line(apply.Warn, "values", "not checked against their types: "+r.Unchecked)
	}
	if !r.Failed() {
		p.line(apply.OK, "check", "every name is declared")
	}
}
