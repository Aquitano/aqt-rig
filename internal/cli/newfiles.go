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

	"github.com/Aquitano/aqt-rig/examples"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/git"
	"github.com/Aquitano/aqt-rig/internal/names"
	"github.com/Aquitano/aqt-rig/internal/rigts"
	"github.com/Aquitano/aqt-rig/internal/secrets"
	"github.com/Aquitano/aqt-rig/internal/skills"
)

// writeExample builds the example repository in a new folder next to dir and moves it into
// place, so a failure removes only what it built. dir must be missing or an empty folder. The repo
// gets .rig/aqt-rig.ts, and its rig.ts runs once with rt, so a repo that does not build is never
// moved into place.
func writeExample(ctx context.Context, dir string, o newOptions, rt rigts.Runtime) (branch string, err error) {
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
	example, err := fs.Sub(examples.ConfigRepo, "config-repo")
	if err != nil {
		return "", err
	}
	if err := os.CopyFS(build, example); err != nil {
		return "", err
	}
	if err := o.adjust(build); err != nil {
		return "", err
	}
	rig, err := config.LoadRig(build)
	if err != nil {
		return "", err
	}
	inBuild := git.Scaffold(ctx)
	if err := git.Init(inBuild, build, rig.Sync.Branch); err != nil {
		return "", err
	}
	if _, err := rt.Build(inBuild, build); err != nil {
		return "", err
	}
	return rig.Sync.Branch, moveInto(build, dir, empty)
}

// The parts of the examples that the options replace, as the examples write them.
const (
	defaultCoding = "for: { claude: {}, codex: {} }"
	codingModule  = "modules/agents.ts"
	// scaffoldSkills is the folder the example's agents() takes the shared skills from.
	scaffoldSkills = "common/agents/skills"
	// The example holds values; without them, the one module that reads one reads none.
	baseModule   = "modules/base.ts"
	valuesImport = `import { env, onPath, shell, type Machine } from "aqt-rig";`
	noneImport   = `import { onPath, shell, type Machine } from "aqt-rig";`
	valueRead    = `{ name: m.user, email: env.GIT_EMAIL }`
	noValueRead  = `{ name: m.user }`
	workflowFile = ".github/workflows/aqt-rig.yml"
	// upgradeHint is the upgrade key the example's rig.yaml leaves commented out.
	upgradeHint = "# upgrade:\n#   every: weekly\n#   managers: [mise, brew-formulae]\n"
	// exampleCopiedFrom is the release the example's lib/modules.json says its copy came from, which
	// a release's new replaces with itself, as its add would write it.
	exampleCopiedFrom = `"version": "dev"`
)

// adjust writes the options into the example the build folder holds.
func (o newOptions) adjust(build string) error {
	if err := replaceIn(filepath.Join(build, filepath.FromSlash(codingModule)), defaultCoding, o.agentsForField()); err != nil {
		return err
	}
	if managers := o.upgrade.managers(); len(managers) > 0 {
		if err := replaceIn(filepath.Join(build, "rig.yaml"), upgradeHint, upgradeKey(managers)); err != nil {
			return err
		}
	}
	if !o.values {
		if err := withoutValues(build); err != nil {
			return err
		}
	}
	if o.release != "" {
		if err := appendTo(filepath.Join(build, "rig.yaml"), `rig: "`+o.release+`"`+"\n"); err != nil {
			return err
		}
		if err := replaceIn(filepath.Join(build, filepath.FromSlash(rigts.ModulesManifest)), exampleCopiedFrom, `"version": "`+o.release+`"`); err != nil {
			return err
		}
	}
	if o.skill == skillLocal {
		if _, err := skills.InstallLocal(build, scaffoldSkills, o.release); err != nil {
			return err
		}
	}
	if !o.workflow {
		return nil
	}
	path := filepath.Join(build, filepath.FromSlash(workflowFile))
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(o.workflowYAML()), 0o600)
}

// withoutValues takes the values out of the example: .env.schema goes, and the module that reads
// one reads none.
func withoutValues(build string) error {
	module := filepath.Join(build, filepath.FromSlash(baseModule))
	return errors.Join(
		os.Remove(filepath.Join(build, secrets.Schema)),
		replaceIn(module, valuesImport, noneImport),
		replaceIn(module, valueRead, noValueRead),
	)
}

func upgradeKey(managers []config.Manager) string {
	names := make([]string, len(managers))
	for i, m := range managers {
		names[i] = string(m)
	}
	return fmt.Sprintf("upgrade:\n  every: %s\n  managers: [%s]\n", config.Weekly, strings.Join(names, ", "))
}

func (o newOptions) agentsForField() string {
	var entries []string
	for _, name := range agentChoices {
		if slices.Contains(o.agents, name) {
			entries = append(entries, name+": {}")
		}
	}
	if len(entries) == 0 {
		return "for: {}"
	}
	return "for: { " + strings.Join(entries, ", ") + " }"
}

// workflowYAML is a GitHub Actions workflow that checks the config with this aqt-rig's release,
// downloaded and checked against the release's checksums.
func (o newOptions) workflowYAML() string {
	archive := fmt.Sprintf("aqt-rig_%s_linux_amd64.tar.gz", o.release)
	return fmt.Sprintf(`# Checks the config on every push and pull request with aqt-rig %[1]s, the release that wrote it.
name: aqt-rig
on: [push, pull_request]
permissions:
  contents: read
jobs:
  check:
    runs-on: ubuntu-latest
    env:
      AQT_RIG_REPO: ${{ github.workspace }}
    steps:
      - uses: actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7.0.1
      - name: Install aqt-rig %[1]s
        run: |
          url=%[3]s/download/v%[1]s
          curl -fsSLO "$url/%[2]s"
          curl -fsSL "$url/checksums.txt" | grep ' %[2]s$' | sha256sum -c -
          tar -xzf %[2]s aqt-rig
          sudo install aqt-rig /usr/local/bin/aqt-rig
      # The Varlock and TypeScript this aqt-rig pins, so validate checks the values and the types.
      - run: aqt-rig tools --install-tools auto
      - run: aqt-rig validate --require-types
`, o.release, archive, config.Releases)
}

// moveInto renames build to dir, or moves its entries into dir when dir is an existing folder,
// which Windows cannot remove while it is the working folder. It never replaces an entry that
// appeared in dir meanwhile, and on failure it takes back the entries it moved. The emptied
// build folder may stay behind, since the repository is in place by then.
func moveInto(build, dir string, existing bool) error {
	if !existing {
		return rename(build, dir)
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
			err = rename(filepath.Join(build, entry.Name()), target)
		}
		if err != nil {
			return errors.Join(err, takeBack(build, dir, moved))
		}
		moved = append(moved, entry.Name())
	}
	_ = os.Remove(build)
	return nil
}

// takeBack moves the entries moveInto moved into dir back to build, and names those that stay in
// dir.
func takeBack(build, dir string, moved []string) error {
	var left []string
	var errs []error
	for _, name := range moved {
		if err := rename(filepath.Join(dir, name), filepath.Join(build, name)); err != nil {
			left = append(left, name)
			errs = append(errs, err)
		}
	}
	if len(left) == 0 {
		return nil
	}
	return fmt.Errorf("could not take back %s, which stay in %s: %w", names.List(left), dir, errors.Join(errs...))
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

func replaceIn(path, old, replacement string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if n := strings.Count(string(data), old); n != 1 {
		return fmt.Errorf("%s has %d of %q to replace, not one", path, n, old)
	}
	return os.WriteFile(path, []byte(strings.Replace(string(data), old, replacement, 1)), 0o600)
}

func appendTo(path, text string) error {
	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	_, err = file.WriteString(text)
	return errors.Join(err, file.Close())
}
