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
	var public bool
	cmd := &cobra.Command{
		Use:     "add <NAME>",
		Short:   "Declare one name in .env.schema, sensitive unless --public, and download Varlock if a repo you chose lacks it",
		Example: "aqt-rig env add GIT_EMAIL --public\naqt-rig env add NPM_TOKEN",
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
			found, _, err := g.readRepo(sys)
			if err != nil {
				return fail(ExitFailed, err)
			}
			held, err := takeRunLock(sys)
			if err != nil {
				return fail(ExitFailed, err)
			}
			defer func() { _ = held.Release() }()
			declared, err := declare(found.Path, name, public)
			if err != nil {
				return fail(ExitFailed, err)
			}
			p := g.printer(sys)
			if declared.created {
				p.line(apply.OK, "env", secrets.Schema+": created, with a header that says how Varlock reads it")
			}
			if declared.added {
				p.line(apply.OK, "env", name+": declared in "+secrets.Schema+", "+pick(public, "public", "sensitive"))
			} else {
				p.line(apply.Info, "env", name+": already in "+secrets.Schema+". To change its sensitivity, edit the declaration there")
			}
			if err := afterDeclare(cmd.Context(), sys, p, found, declared.added); err != nil {
				return fail(ExitFailed, err)
			}
			return nil
		},
	}
	// A pasted value beginning with a dash would otherwise be quoted in the flag error.
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, _ error) error {
		return errors.New("invalid flag for aqt-rig env add. Pass one name, optionally with --public, and no value")
	})
	cmd.Flags().BoolVar(&public, "public", false, "a value output may show, such as an email; without it the value is sensitive and output never shows it")
	return cmd
}

// afterDeclare downloads a missing Varlock and says whether git ignores the values, in a repo the
// user chose. Asking Varlock for its version or git for its ignore rules can start a program the
// repo's config names, such as a version manager's shim or core.fsmonitor.
func afterDeclare(ctx context.Context, sys *System, p printer, found config.Repo, added bool) error {
	keeps := "aqt-rig apply asks for a value it needs at a terminal and keeps it in " + secrets.Local
	if !found.Chosen() {
		if added {
			p.line(apply.Info, "env", keeps+"; make sure .gitignore holds "+secrets.Local+" and .env.*.local")
		}
		return nil
	}
	tools := secretTools(sys, found.Path)
	if !tools.HasVarlock(ctx) {
		if _, err := installTools(ctx, sys, p, tools, installAuto, []secrets.Tool{secrets.Varlock}, "run aqt-rig tools to download it"); err != nil {
			return err
		}
	}
	if added {
		where := "which git ignores"
		if ignored, err := values.LocalIgnored(ctx, found.Path); err != nil || !ignored {
			where = "which git does not ignore here yet; add " + secrets.Local + " and .env.*.local to .gitignore first"
		}
		p.line(apply.Info, "env", keeps+", "+where)
	}
	return nil
}

type declaration struct{ created, added bool }

func declare(repo, name string, public bool) (declaration, error) {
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
	if !declared(text, name) {
		newline := pick(strings.Contains(text, "\r\n"), "\r\n", "\n")
		if text != "" && !strings.HasSuffix(text, "\n") {
			text += newline
		}
		// Written out, since a schema may set @defaultSensitive=false.
		decorator := pick(public, "# @sensitive=false", "# @sensitive")
		text += newline + decorator + newline + name + "=" + newline
		d.added = true
	} else if !d.created {
		return d, nil
	}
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
