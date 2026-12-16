package cli

import (
	"context"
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
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/secrets"
	"github.com/Aquitano/aqt-rig/internal/values"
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

func envAddCommand(sys *System, g *globals) *cobra.Command {
	var (
		public bool
		from   string
	)
	cmd := &cobra.Command{
		Use:     "add <NAME>",
		Short:   "Declare one name in .env.schema, sensitive unless --public, optionally read from 1Password with --from, and download Varlock if a repo you chose lacks it",
		Example: "aqt-rig env add GIT_EMAIL --public\naqt-rig env add NPM_TOKEN\naqt-rig env add MODELS_KEY --from op://Machines/Models/key",
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) != 1 || strings.Contains(args[0], "=") {
				return errors.New("aqt-rig env add takes one name and no value. Run aqt-rig apply at a terminal to set the value")
			}
			if !values.ValidName(args[0]) {
				return errors.New("a name must use letters, digits and _ and cannot start with a digit")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			name := args[0]
			if cmd.Flags().Changed("from") {
				if err := checkFrom(name, from); err != nil {
					return fail(ExitUsage, err)
				}
			}
			found, _, err := g.readRepo(sys)
			if err != nil {
				return fail(ExitFailed, err)
			}
			held, err := takeRunLock(sys)
			if err != nil {
				return fail(ExitFailed, err)
			}
			defer func() { _ = held.Release() }()
			declared, err := declare(found.Path, name, public, from)
			if err != nil {
				return fail(ExitFailed, err)
			}
			p := g.printer(sys)
			if declared.created {
				p.line(apply.OK, "env", secrets.Schema+": created, with a header that says how Varlock reads it")
			}
			sayDeclared(p, name, declared.added, public, from)
			if declared.plugin {
				p.line(apply.Info, "env", "1Password: "+secrets.Schema+" now loads Varlock's plugin. Each machine needs the 1Password app with its op command and CLI integration turned on, or OP_TOKEN, a service account token, in "+secrets.Local+", which a machine whose timer runs unattended needs")
			}
			if err := afterDeclare(cmd.Context(), sys, p, found, declared.keeps(from)); err != nil {
				return fail(ExitFailed, err)
			}
			return nil
		},
	}
	// A pasted value beginning with a dash would otherwise be quoted in the flag error.
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, _ error) error {
		return errors.New("invalid flag for aqt-rig env add. Pass one name, optionally with --public or --from op://vault/item/field, and no value")
	})
	cmd.Flags().BoolVar(&public, "public", false, "a value output may show, such as an email; without it the value is sensitive and output never shows it")
	cmd.Flags().StringVar(&from, "from", "", "a 1Password reference, op://vault/item/field, that Varlock reads the value from on each machine; the first sets up Varlock's 1Password plugin in "+secrets.Schema)
	return cmd
}

func sayDeclared(p printer, name string, added, public bool, from string) {
	switch {
	case added:
		p.line(apply.OK, "env", name+": declared in "+secrets.Schema+", "+pick(public, "public", "sensitive")+pick(from == "", "", ", and Varlock reads its value from 1Password"))
	case from != "":
		p.line(apply.Warn, "env", name+": already in "+secrets.Schema+", so --from changed nothing. To read it from 1Password, remove its declaration there and run this again")
	default:
		p.line(apply.Info, "env", name+": already in "+secrets.Schema+". To change its sensitivity, edit the declaration there")
	}
}

// afterDeclare downloads a missing Varlock and, when keeps says what goes in .env.local, says
// whether git ignores that file, in a repo the user chose. Asking Varlock for its version or git for its
// ignore rules can start a program the repo's config names, such as a version manager's shim or
// core.fsmonitor.
func afterDeclare(ctx context.Context, sys *System, p printer, found config.Repo, keeps string) error {
	if !found.Chosen() {
		if keeps != "" {
			p.line(apply.Info, "env", keeps+"; make sure .gitignore holds "+secrets.Local)
		}
		return nil
	}
	tools := secretTools(sys, found.Path)
	if !tools.HasVarlock(ctx) {
		if _, err := installTools(ctx, sys, p, tools, installAuto, []secrets.Tool{secrets.Varlock}, "run aqt-rig tools to download it"); err != nil {
			return err
		}
	}
	if keeps != "" {
		where := "which git ignores"
		if ignored, err := values.LocalIgnored(ctx, found.Path); err != nil || !ignored {
			where = "which git does not ignore here yet; add " + secrets.Local + " to .gitignore first"
		}
		p.line(apply.Info, "env", keeps+", "+where)
	}
	return nil
}

type declaration struct{ created, added, plugin bool }

// keeps says what the declaration leads to in .env.local, if anything.
func (d declaration) keeps(from string) string {
	switch {
	case d.plugin:
		return "a machine that needs OP_TOKEN keeps it in " + secrets.Local
	case d.added && from == "":
		return "aqt-rig apply asks for a value it needs at a terminal and keeps it in " + secrets.Local
	}
	return ""
}

// declare adds name to the schema, with its value read from the 1Password reference from when
// that is not empty.
func declare(repo, name string, public bool, from string) (declaration, error) {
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
	if declared(text, name) {
		return d, nil
	}
	newline := pick(strings.Contains(text, "\r\n"), "\r\n", "\n")
	value := ""
	if from != "" {
		text, d.plugin = withOnePassword(text, newline)
		value = `op("` + from + `")`
	}
	if text != "" && !strings.HasSuffix(text, "\n") {
		text += newline
	}
	if d.plugin && !declared(text, "OP_TOKEN") {
		text += newline + "# A 1Password service account token. Leave it empty where the 1Password app is unlocked by a person." + newline +
			"# @optional @sensitive @type=opServiceAccountToken" + newline + "OP_TOKEN=" + newline
	}
	// Written out, since a schema may set @defaultSensitive=false.
	decorator := pick(public, "# @sensitive=false", "# @sensitive")
	text += newline + decorator + newline + name + "=" + value + newline
	d.added = true
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		return declaration{}, fmt.Errorf("write %s: %w", secrets.Schema, err)
	}
	return d, nil
}

// A line inside a multiline value is part of that value, even if it looks like a declaration.
func declared(schema, name string) bool {
	lines := strings.Split(strings.ReplaceAll(schema, "\r\n", "\n"), "\n")
	for i := 0; i < len(lines); i++ {
		if m := itemLine.FindStringSubmatch(lines[i]); m != nil {
			if m[1] == name {
				return true
			}
			i += spanned(lines[i+1:], strings.TrimLeft(m[2], " \t"))
		}
	}
	return false
}

var itemLine = regexp.MustCompile(`^[ \t]*(?:export[ \t]+)?([A-Za-z_][A-Za-z0-9_.-]*)[ \t]*=(.*)$`)

// spanned is how many of the lines after an item's own line its value takes.
func spanned(after []string, value string) int {
	for _, quote := range []string{`"""`, "```", `"`, "'"} {
		if strings.HasPrefix(value, quote) {
			if unescapedIndex(value[len(quote):], quote) >= 0 {
				return 0
			}
			for i, line := range after {
				if unescapedIndex(line, quote) >= 0 {
					return i + 1
				}
			}
			return 0
		}
	}
	if strings.HasPrefix(value, "{") || strings.HasPrefix(value, "[") || functionCall.MatchString(value) {
		depth := 0
		for i, line := range append([]string{value}, after...) {
			if depth += bracketDepth(line); depth <= 0 {
				return i
			}
		}
	}
	return 0
}

var functionCall = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_]*\(`)

// unescapedIndex is where quote first stands in text without a backslash right before it, or -1.
// As in the grammar, a backslash escapes only the quote after it, so `\\"` still ends a value.
func unescapedIndex(text, quote string) int {
	for i := 0; i+len(quote) <= len(text); i++ {
		switch {
		case text[i] == '\\' && strings.HasPrefix(text[i+1:], quote):
			i += len(quote)
		case strings.HasPrefix(text[i:], quote):
			return i
		}
	}
	return -1
}

// bracketDepth is how many brackets line opens minus how many it closes, outside quoted strings
// and a # comment.
func bracketDepth(line string) int {
	depth := 0
	for i := 0; i < len(line); i++ {
		switch c := line[i]; c {
		case '"', '\'', '`':
			end := unescapedIndex(line[i+1:], string(c))
			if end < 0 {
				return depth
			}
			i += end + 1
		case '#':
			return depth
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			depth--
		}
	}
	return depth
}

// schemaHeader is the example's .env.schema up to its one example value, which is its last
// item: the text that explains how Varlock reads the values.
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
