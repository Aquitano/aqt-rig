package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/Aquitano/aqt-rig/examples"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/git"
	"github.com/Aquitano/aqt-rig/internal/rigts"
	"github.com/Aquitano/aqt-rig/internal/secrets"
)

// writeExample builds the example repository in a new folder next to dir and moves it into
// place, so a failure removes only what it built. dir must be missing or an empty folder. The repo
// gets its lock file, built with rt, so it validates and applies at once.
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
	if err := git.Init(ctx, build, rig.Sync.Branch); err != nil {
		return "", err
	}
	if err := (git.Repo{Dir: build}).WithoutFSMonitor(ctx, func() error {
		_, err := rt.Build(ctx, build)
		return err
	}); err != nil {
		return "", err
	}
	return rig.Sync.Branch, moveInto(build, dir, empty)
}

// The parts of the examples that the options replace, as the examples write them.
const (
	sopsHeader    = "# @setValuesBulk(exec(\"sops -d --output-type json secrets.sops.json || echo {}\"), format=json)\n# ---\n"
	defaultAgents = "    agents: { claude: {}, agents: {} },\n"
	workflowFile  = ".github/workflows/aqt-rig.yml"
)

// adjust writes the options into the example the build folder holds.
func (o newOptions) adjust(build string) error {
	if !o.prePush {
		if err := replaceIn(filepath.Join(build, "rig.yaml"), "pre-push: true", "pre-push: false"); err != nil {
			return err
		}
	}
	if err := replaceIn(filepath.Join(build, config.EntryFile), defaultAgents, agentsTS(o.agentDirs())); err != nil {
		return err
	}
	switch o.secrets {
	case secretsSOPS:
	case secretsOnePassword:
		provider, err := secrets.OnePasswordReference(o.onePasswordRef)
		if err != nil {
			return err
		}
		if err := replaceIn(filepath.Join(build, secrets.Schema), sopsHeader, provider.Header()); err != nil {
			return err
		}
	case secretsNone:
		if err := replaceIn(filepath.Join(build, secrets.Schema), sopsHeader, ""); err != nil {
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

// agentDirs are the chosen agents in the order new offers them, with their folders.
func (o newOptions) agentDirs() []agentChoice {
	return slices.DeleteFunc(slices.Clone(agentChoices), func(choice agentChoice) bool { return !slices.Contains(o.agents, choice.name) })
}

// agentsTS is the agents line of rig.ts, on one line while no agent names a folder.
func agentsTS(agents []agentChoice) string {
	entries := make([]string, len(agents))
	withDir := false
	for i, a := range agents {
		entries[i] = a.name + ": {}"
		if a.dir != "" {
			entries[i] = fmt.Sprintf("%s: { dir: %q }", a.name, a.dir)
			withDir = true
		}
	}
	switch {
	case len(agents) == 0:
		return "    agents: {},\n"
	case !withDir:
		return "    agents: { " + strings.Join(entries, ", ") + " },\n"
	}
	return "    agents: {\n      " + strings.Join(entries, ",\n      ") + ",\n    },\n"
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
      # Node and TypeScript as mise.toml pins them.
      - uses: jdx/mise-action@236a21c3b91f5db6d4e174b348674a0f0caac06d # v5.2.9
      - name: Install aqt-rig %[1]s
        run: |
          url=https://github.com/Aquitano/aqt-rig/releases/download/v%[1]s
          curl -fsSLO "$url/%[2]s"
          curl -fsSL "$url/checksums.txt" | grep ' %[2]s$' | sha256sum -c -
          tar -xzf %[2]s aqt-rig
          sudo install aqt-rig /usr/local/bin/aqt-rig
      # Fails when rig.ts does not build, and writes the lock file validate reads and
      # .rig/aqt-rig.ts for tsc.
      - run: aqt-rig build
      - run: aqt-rig validate
      - run: mise exec -- tsc --noEmit
`, o.release, archive)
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

// rename retries for about a second on Windows, where a virus scanner or indexer that opened a
// file new just wrote denies the rename until it closes the file.
func rename(from, to string) error {
	err := os.Rename(from, to)
	for wait := 10 * time.Millisecond; err != nil && runtime.GOOS == "windows" && errors.Is(err, fs.ErrPermission) && wait < time.Second; wait *= 2 {
		time.Sleep(wait)
		err = os.Rename(from, to)
	}
	return err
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
	if !strings.Contains(string(data), old) {
		return fmt.Errorf("%s has no %q to replace", path, old)
	}
	return os.WriteFile(path, []byte(strings.Replace(string(data), old, replacement, 1)), 0o600)
}
