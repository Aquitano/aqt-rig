package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Aquitano/aqt-rig/examples"
	"github.com/Aquitano/aqt-rig/internal/apply"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/git"
	"github.com/Aquitano/aqt-rig/internal/rigts"
	"github.com/Aquitano/aqt-rig/internal/secrets"
)

// choices are what new asks at a terminal, or takes from flags.
type choices struct {
	format  string
	install string
	secrets string
}

const (
	secretsSOPS = "sops"
	secretsNone = "none"
)

func newCommand(sys *System, g *globals) *cobra.Command {
	var c choices
	cmd := &cobra.Command{
		Use:   "new [<dir>]",
		Short: "Start a config repository from the example",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := c.ask(cmd, sys); err != nil {
				return err
			}
			repo, _, err := g.repoPath(sys)
			if err != nil {
				return fail(ExitFailed, err)
			}
			dir := repo
			if len(args) == 1 {
				if dir, err = filepath.Abs(config.ExpandHome(filepath.ToSlash(args[0]), sys.Home)); err != nil {
					return fail(ExitFailed, err)
				}
			}
			branch, err := writeExample(cmd.Context(), dir, c)
			if err != nil {
				return fail(ExitFailed, err)
			}
			p := g.printer(sys)
			p.line(apply.OK, "new", "example config repository in "+dir+", branch "+branch)
			next := "commit it, push it to a private remote, then run aqt-rig init"
			if g.repo != "" || dir != repo {
				next += " with --repo naming this folder"
			}
			p.line(apply.Info, "next", next)
			return nil
		},
	}
	cmd.Flags().StringVar(&c.format, "config", "", "write the profiles in ts or yaml (default: ask at a terminal, else ts)")
	cmd.Flags().StringVar(&c.install, "runtime-install", "", "for ts: may mise install the runtime, auto, ask or never (default: ask at a terminal, else auto)")
	cmd.Flags().StringVar(&c.secrets, "secrets", "", "where shared secrets come from, sops or none (default: ask at a terminal, else sops)")
	return cmd
}

// ask fills in each choice no flag made, asking at a terminal and taking the default without
// one, and refuses a value that is none of the choices.
func (c *choices) ask(cmd *cobra.Command, sys *System) error {
	for _, q := range []struct {
		value    *string
		question string
		options  []string
		skip     bool
	}{
		{&c.format, "Write the profiles in TypeScript or YAML", []string{string(config.TypeScript), string(config.YAML)}, false},
		{&c.install, "May mise install the TypeScript runtime when a command needs it", []string{string(config.InstallAuto), string(config.InstallAsk), string(config.InstallNever)}, c.format == string(config.YAML)},
		{&c.secrets, "Where do values every machine shares come from", []string{secretsSOPS, secretsNone}, false},
	} {
		if q.skip {
			continue
		}
		if *q.value == "" && sys.Terminal && sys.Prompter != nil {
			answer, err := sys.Prompter.ReadLine(cmd.Context(), fmt.Sprintf("%s? (%s) [%s] ", q.question, strings.Join(q.options, ", "), q.options[0]))
			if err != nil {
				return fail(ExitFailed, err)
			}
			*q.value = strings.TrimSpace(answer)
		}
		if *q.value == "" {
			*q.value = q.options[0]
		}
		if !slices.Contains(q.options, *q.value) {
			return fmt.Errorf("%s is none of %s", *q.value, strings.Join(q.options, ", "))
		}
	}
	return nil
}

// writeExample builds the example repository in a new folder next to dir and moves it into
// place, so a failure removes only what it built. dir must be missing or an empty folder.
func writeExample(ctx context.Context, dir string, c choices) (branch string, err error) {
	empty, err := emptyFolder(dir)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0o750); err != nil {
		return "", err
	}
	build, err := os.MkdirTemp(filepath.Dir(dir), ".aqt-rig-new-*")
	if err != nil {
		return "", err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, os.RemoveAll(build))
		}
	}()
	source := "config-repo"
	if c.format == string(config.TypeScript) {
		source = "config-repo-ts"
	}
	example, err := fs.Sub(examples.ConfigRepo, source)
	if err != nil {
		return "", err
	}
	if err := os.CopyFS(build, example); err != nil {
		return "", err
	}
	if err := c.adjust(build); err != nil {
		return "", err
	}
	if c.format == string(config.TypeScript) {
		if _, err := rigts.WriteHelper(build); err != nil {
			return "", err
		}
	}
	rig, err := config.LoadRig(build)
	if err != nil {
		return "", err
	}
	if err := git.Init(ctx, build, rig.Sync.Branch); err != nil {
		return "", err
	}
	return rig.Sync.Branch, moveInto(build, dir, empty)
}

// moveInto renames build to dir, or moves its entries into dir when dir is an existing folder,
// which Windows cannot remove while it is the working folder. It never replaces an entry that
// appeared in dir meanwhile, and on failure it takes back the entries it moved. The emptied
// build folder may stay behind, since the repository is in place by then.
func moveInto(build, dir string, existing bool) error {
	if !existing {
		return os.Rename(build, dir)
	}
	entries, err := os.ReadDir(build)
	if err != nil {
		return err
	}
	var moved []string
	for _, entry := range entries {
		target := filepath.Join(dir, entry.Name())
		_, err := os.Lstat(target)
		if err == nil {
			err = fmt.Errorf("%s appeared while the example was written", target)
		} else if errors.Is(err, fs.ErrNotExist) {
			err = os.Rename(filepath.Join(build, entry.Name()), target)
		}
		if err != nil {
			var errs []error
			for _, name := range moved {
				errs = append(errs, os.Rename(filepath.Join(dir, name), filepath.Join(build, name)))
			}
			return errors.Join(append(errs, err)...)
		}
		moved = append(moved, entry.Name())
	}
	_ = os.Remove(build)
	return nil
}

// emptyFolder says whether dir is an empty folder, and fails when it is anything else that
// exists, a link included.
func emptyFolder(dir string) (bool, error) {
	info, err := os.Lstat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.IsDir() {
		return false, fmt.Errorf("%s exists; give a new or empty folder", dir)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false, err
	}
	if len(entries) > 0 {
		return false, fmt.Errorf("%s is not empty; give a new or empty folder", dir)
	}
	return true, nil
}

// adjust writes the choices into the example: the install policy into rig.yaml, and without
// shared secrets a .env.schema that loads no secrets.sops.json.
func (c choices) adjust(build string) error {
	if c.format == string(config.TypeScript) {
		if err := replaceIn(filepath.Join(build, "rig.yaml"), "install: auto", "install: "+c.install); err != nil {
			return err
		}
	}
	if c.secrets == secretsNone {
		return replaceIn(filepath.Join(build, secrets.Schema), sopsHeader, "")
	}
	return nil
}

const sopsHeader = "# @setValuesBulk(exec(\"sops -d --output-type json secrets.sops.json || echo {}\"), format=json)\n# ---\n"

func replaceIn(path, old, replacement string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if !strings.Contains(string(data), old) {
		return fmt.Errorf("%s has no %q to replace", path, old)
	}
	return os.WriteFile(path, []byte(strings.Replace(string(data), old, replacement, 1)), 0o600)
}
