package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Aquitano/aqt-rig/examples"
	"github.com/Aquitano/aqt-rig/internal/apply"
	"github.com/Aquitano/aqt-rig/internal/secrets"
)

func envCommand(sys *System, g *globals) *cobra.Command {
	cmd := &cobra.Command{
		Use:                        "env",
		Short:                      "Declare the values rig.ts reads as env.NAME, which aqt-rig reads with Varlock",
		Args:                       unknownCommand,
		SuggestionsMinimumDistance: 2,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return cmd.Help()
		},
	}
	cmd.AddCommand(envAddCommand(sys, g))
	return cmd
}

// valueName is a name Varlock and the shells of steps read alike.
var valueName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func envAddCommand(sys *System, g *globals) *cobra.Command {
	var public bool
	cmd := &cobra.Command{
		Use:     "add <NAME>...",
		Short:   "Declare values in .env.schema, sensitive unless --public, and download Varlock when it is missing; it takes no value",
		Example: "aqt-rig env add GIT_EMAIL --public\naqt-rig env add NPM_TOKEN",
		Args:    cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			for _, name := range args {
				if before, _, found := strings.Cut(name, "="); found {
					return fail(ExitUsage, fmt.Errorf("aqt-rig env add declares %s and takes no value, so it printed none of it; aqt-rig apply asks for it at a terminal, or set it in %s", before, secrets.Local))
				}
				if !valueName.MatchString(name) {
					return fail(ExitUsage, fmt.Errorf("%s is not a name: letters, digits and _, not starting with a digit", name))
				}
			}
			repo, _, err := g.repoPath(sys)
			if err != nil {
				return fail(ExitFailed, err)
			}
			declared, err := declare(repo, args, public)
			p := g.printer(sys)
			if declared.created {
				p.line(apply.OK, "env", secrets.Schema+": created, with a header that says how Varlock reads it")
			}
			for _, name := range declared.added {
				p.line(apply.OK, "env", name+": declared in "+secrets.Schema+", "+pick(public, "public", "sensitive"))
			}
			for _, name := range declared.present {
				p.line(apply.Info, "env", name+": already in "+secrets.Schema+", so it stays as it is")
			}
			if err != nil {
				return fail(ExitFailed, err)
			}
			tools := secretTools(sys, repo)
			if !tools.HasVarlock(cmd.Context()) {
				held, err := takeRunLock(sys)
				if err != nil {
					return fail(ExitFailed, err)
				}
				defer func() { _ = held.Release() }()
				if _, err := installTools(cmd.Context(), sys, p, tools, installAuto, []secrets.Tool{secrets.Varlock}, "run aqt-rig tools to download it"); err != nil {
					return fail(ExitFailed, err)
				}
			}
			if len(declared.added) > 0 {
				p.line(apply.Info, "env", "aqt-rig apply asks for a value it needs at a terminal and keeps it in "+secrets.Local+", which git ignores")
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&public, "public", false, "a value output may show, such as an email; without it the value is sensitive and output never shows it")
	return cmd
}

type declaration struct {
	created        bool
	added, present []string
}

// declare adds each name .env.schema does not declare yet, with no value, and creates the file
// with the example's header when it is missing.
func declare(repo string, names []string, public bool) (declaration, error) {
	path := filepath.Join(repo, secrets.Schema)
	var d declaration
	if info, err := os.Lstat(path); err == nil && !info.Mode().IsRegular() {
		return d, fmt.Errorf("%s is a link or not a file; env add edits only a file of the repo", secrets.Schema)
	}
	data, err := os.ReadFile(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		header, err := schemaHeader()
		if err != nil {
			return d, err
		}
		data, d.created = []byte(header), true
	case err != nil:
		return d, fmt.Errorf("read %s: %w", secrets.Schema, err)
	}
	text := string(data)
	newline := "\n"
	if strings.Contains(text, "\r\n") {
		newline = "\r\n"
	}
	if text != "" && !strings.HasSuffix(text, "\n") {
		text += newline
	}
	for _, name := range names {
		if declares(text, name) {
			d.present = append(d.present, name)
			continue
		}
		text += newline
		// Written out, since a schema may set @defaultSensitive=false.
		if public {
			text += "# @sensitive=false" + newline
		} else {
			text += "# @sensitive" + newline
		}
		text += name + "=" + newline
		d.added = append(d.added, name)
	}
	if len(d.added) == 0 && !d.created {
		return d, nil
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		return declaration{present: d.present}, fmt.Errorf("write %s: %w", secrets.Schema, err)
	}
	return d, nil
}

// declares says whether a line of the schema sets name, as Varlock reads an item.
func declares(schema, name string) bool {
	return regexp.MustCompile(`(?m)^\s*(?:export\s+)?` + regexp.QuoteMeta(name) + `\s*=`).MatchString(schema)
}

// schemaHeader is the example's .env.schema up to its one example value, which is its last
// item: what a new schema needs to read values per profile, and the text that explains it.
func schemaHeader() (string, error) {
	data, err := fs.ReadFile(examples.ConfigRepo, "config-repo/"+secrets.Schema)
	if err != nil {
		return "", err
	}
	text := string(data)
	end := strings.LastIndex(text, "\n\n")
	if end < 0 {
		return "", errors.New("the example's " + secrets.Schema + " has no example value to leave out")
	}
	return text[:end+1], nil
}
