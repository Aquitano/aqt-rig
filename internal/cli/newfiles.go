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
	"github.com/Aquitano/aqt-rig/internal/rigts"
	"github.com/Aquitano/aqt-rig/internal/secrets"
)

// writeExample builds the example repository in a new folder next to dir and moves it into
// place, so a failure removes only what it built. dir must be missing or an empty folder.
func writeExample(ctx context.Context, dir string, o newOptions) (branch string, err error) {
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
	if o.format == config.TypeScript {
		source = "config-repo-ts"
	}
	example, err := fs.Sub(examples.ConfigRepo, source)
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
	if o.format == config.TypeScript {
		if _, err := rigts.WriteHelper(ctx, build); err != nil {
			return "", err
		}
	}
	return rig.Sync.Branch, moveInto(build, dir, empty)
}

// The parts of the examples that the options replace, as the examples write them.
const (
	sopsHeader      = "# @setValuesBulk(exec(\"sops -d --output-type json secrets.sops.json || echo {}\"), format=json)\n# ---\n"
	committedLock   = "lock: committed\n"
	hooksBlock      = "# A git hook that refuses a push whose rig.lock.yaml is stale for its rig.ts.\nhooks:\n  pre-push: true\n"
	defaultAgentsTS = "    agents: { claude: {}, agents: {} },\n"
	defaultAgentsYM = "  agents:\n    claude: {}\n    agents: {}\n"
	workflowFile    = ".github/workflows/aqt-rig.yml"
)

// adjust writes the options into the example the build folder holds.
func (o newOptions) adjust(build string) error {
	if o.format == config.TypeScript {
		if err := o.adjustTypeScript(build); err != nil {
			return err
		}
	} else if err := replaceIn(filepath.Join(build, "rig.yaml"), defaultAgentsYM, agentsYAML(o.agentDirs())); err != nil {
		return err
	}
	if o.secrets == secretsNone {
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

func (o newOptions) adjustTypeScript(build string) error {
	rigYAML := filepath.Join(build, "rig.yaml")
	if err := replaceIn(rigYAML, "install: auto", "install: "+string(o.install)); err != nil {
		return err
	}
	switch o.lock {
	case config.LockLocal:
		if err := replaceIn(rigYAML, committedLock+hooksBlock, "lock: local\n"); err != nil {
			return err
		}
		for _, file := range []string{config.LockFile, ".gitattributes"} {
			if err := os.Remove(filepath.Join(build, file)); err != nil {
				return err
			}
		}
	case config.LockCommitted:
		if !o.prePush {
			if err := replaceIn(rigYAML, "pre-push: true", "pre-push: false"); err != nil {
				return err
			}
		}
	}
	agents := o.agentDirs()
	if err := replaceIn(filepath.Join(build, config.EntryFile), defaultAgentsTS, agentsTS(agents)); err != nil {
		return err
	}
	if o.lock != config.LockCommitted {
		return nil
	}
	lockPath := filepath.Join(build, config.LockFile)
	lock, err := os.ReadFile(lockPath)
	if err != nil {
		return err
	}
	relocked, err := config.RelockAgents(lock, func(file string) ([]byte, error) {
		return os.ReadFile(filepath.Join(build, filepath.FromSlash(file)))
	}, agents)
	if err != nil {
		return err
	}
	return os.WriteFile(lockPath, relocked, 0o600)
}

// agentDirs are the chosen agents in the order new offers them, with their folders.
func (o newOptions) agentDirs() []config.AgentDir {
	var agents []config.AgentDir
	for _, choice := range agentChoices {
		if slices.Contains(o.agents, choice.name) {
			agents = append(agents, config.AgentDir{Name: choice.name, Dir: choice.dir})
		}
	}
	return agents
}

// agentsTS is the agents line of rig.ts, on one line while no agent names a folder.
func agentsTS(agents []config.AgentDir) string {
	entries := make([]string, len(agents))
	withDir := false
	for i, a := range agents {
		entries[i] = a.Name + ": {}"
		if a.Dir != "" {
			entries[i] = fmt.Sprintf("%s: { dir: %q }", a.Name, a.Dir)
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

// agentsYAML is the agents block of a YAML repo's rig.yaml.
func agentsYAML(agents []config.AgentDir) string {
	if len(agents) == 0 {
		return "  agents: {}\n"
	}
	var b strings.Builder
	b.WriteString("  agents:\n")
	for _, a := range agents {
		if a.Dir == "" {
			fmt.Fprintf(&b, "    %s: {}\n", a.Name)
		} else {
			fmt.Fprintf(&b, "    %s: {dir: %s}\n", a.Name, a.Dir)
		}
	}
	return b.String()
}

// workflowYAML is a GitHub Actions workflow that checks the config with this aqt-rig's release,
// downloaded and checked against the release's checksums.
func (o newOptions) workflowYAML() string {
	archive := fmt.Sprintf("aqt-rig_%s_linux_amd64.tar.gz", o.release)
	var b strings.Builder
	fmt.Fprintf(&b, `# Checks the config on every push and pull request with aqt-rig %[1]s, the release that wrote it.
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
`, o.release)
	if o.format == config.TypeScript {
		b.WriteString("      # Node and TypeScript as mise.toml pins them.\n      - uses: jdx/mise-action@236a21c3b91f5db6d4e174b348674a0f0caac06d # v5.2.9\n")
	}
	fmt.Fprintf(&b, `      - name: Install aqt-rig %[1]s
        run: |
          url=https://github.com/Aquitano/aqt-rig/releases/download/v%[1]s
          curl -fsSLO "$url/%[2]s"
          curl -fsSL "$url/checksums.txt" | grep ' %[2]s$' | sha256sum -c -
          tar -xzf %[2]s aqt-rig
          sudo install aqt-rig /usr/local/bin/aqt-rig
`, o.release, archive)
	if o.format == config.TypeScript {
		b.WriteString(`      - run: aqt-rig build --check
      # Writes .rig/aqt-rig.ts for tsc, and with lock: local the lock file validate reads.
      - run: aqt-rig build
`)
	}
	b.WriteString("      - run: aqt-rig validate\n")
	if o.format == config.TypeScript {
		b.WriteString("      - run: mise exec -- tsc --noEmit\n")
	}
	return b.String()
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
