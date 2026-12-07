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
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/secrets"
	"github.com/Aquitano/aqt-rig/internal/validate"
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
	var fromStdin bool
	set := &cobra.Command{
		Use:   "set <name>",
		Short: "Store a secret, read at the terminal without echo or with --stdin from standard input",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, err := tools()
			if err != nil {
				return fail(ExitFailed, err)
			}
			schema, err := t.Load(cmd.Context())
			if err != nil {
				return fail(ExitFailed, err)
			}
			if !slices.Contains(schema.Names, args[0]) {
				return fail(ExitFailed, fmt.Errorf("%s is not declared in %s; declare it there first", args[0], secrets.Schema))
			}
			value, err := readValue(cmd, sys, args[0], fromStdin)
			if err != nil {
				return fail(ExitFailed, err)
			}
			if err := t.Set(cmd.Context(), args[0], value); err != nil {
				return fail(ExitFailed, err)
			}
			g.printer(sys).line(apply.OK, "set", args[0]+" stored in "+secrets.File+"; commit and push it")
			return nil
		},
	}
	set.Flags().BoolVar(&fromStdin, "stdin", false, "read the value from standard input")
	cmd.AddCommand(
		secretConnectCommand(sys, g),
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
				fmt.Fprintln(g.printer(sys).w, public)
				g.result = struct {
					PublicKey string `json:"public_key"`
				}{public}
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
		set,
		&cobra.Command{
			Use:   "check",
			Short: "Check that the repo declares every name it uses, and each value against its type",
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, _ []string) error {
				t, err := tools()
				if err != nil {
					return fail(ExitFailed, err)
				}
				if err := runRig(cmd.Context(), sys, t.Repo, false); err != nil {
					return fail(ExitFailed, err)
				}
				report, err := t.Check(cmd.Context())
				if err != nil {
					return fail(ExitFailed, err)
				}
				g.result = problemsResult{printCheck(g.printer(sys), report)}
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

var (
	errNoValue    = errors.New("no value given")
	errNoTerminal = errors.New("no terminal to read the value without echo; pipe it in with --stdin")
)

// readValue reads the value without echo at a terminal, or with fromStdin all of standard input
// without its final line break. Without either it fails: a console it cannot recognise, such as
// mintty's, would show the value as it is typed.
func readValue(cmd *cobra.Command, sys *System, name string, fromStdin bool) (string, error) {
	var value string
	switch {
	case fromStdin:
		return readStdinSecret(sys.Stdin)
	case sys.Terminal && sys.Prompter != nil:
		answer, err := sys.Prompter.ReadSecret(cmd.Context(), name+": ")
		if err != nil {
			return "", err
		}
		value = answer
	default:
		return "", errNoTerminal
	}
	if value == "" {
		return "", errNoValue
	}
	return value, nil
}

func readStdinSecret(input io.Reader) (string, error) {
	data, err := io.ReadAll(input)
	if err != nil {
		return "", err
	}
	value := strings.TrimSuffix(strings.TrimSuffix(string(data), "\n"), "\r")
	if value == "" {
		return "", errNoValue
	}
	return value, nil
}

// problemsResult is the result of a command that lists problems as validate --json does.
type problemsResult struct {
	Problems []validate.Problem `json:"problems"`
}

// printCheck prints what the check found and returns its problems, each in the file it is about.
func printCheck(p printer, r secrets.Report) []validate.Problem {
	problems := []validate.Problem{}
	problem := func(label, file, message string) {
		p.line(apply.Fail, label, message)
		problems = append(problems, validate.Problem{File: file, Message: message})
	}
	for _, name := range r.Undeclared {
		problem("secrets", secrets.File, name+" is in "+secrets.File+" but not declared in "+secrets.Schema)
	}
	for _, u := range r.Undefined {
		problem("profile", config.EntryFile, u.Profile+" uses "+joinNames(u.Names)+", which nothing defines")
	}
	for _, name := range slices.Sorted(maps.Keys(r.Rules)) {
		problem("schema", secrets.Schema, name+": "+r.Rules[name])
	}
	for _, name := range slices.Sorted(maps.Keys(r.Broken)) {
		problem("value", secrets.File, name+": "+r.Broken[name])
	}
	for _, message := range r.Problems {
		problem("values", secrets.Schema, message)
	}
	if r.Unchecked != "" {
		p.line(apply.Warn, "values", "not checked against their types: "+r.Unchecked)
	}
	if !r.Failed() {
		p.line(apply.OK, "check", "every name is declared")
	}
	return problems
}
