package cli_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/command"
)

type copiedModule struct {
	Name     string `json:"name"`
	Path     string `json:"path"`
	Version  string `json:"version"`
	Requires string `json:"requires"`
	Hash     string `json:"hash"`
}

func readManifest(t *testing.T, repo string) []copiedModule {
	t.Helper()
	var manifest struct {
		Modules []copiedModule `json:"modules"`
	}
	if err := json.Unmarshal([]byte(mustRead(t, filepath.Join(repo, "lib", "modules.json"))), &manifest); err != nil {
		t.Fatal(err)
	}
	return manifest.Modules
}

// moduleHash is the hash of the files below dir as the design defines it for lib/modules.json.
func moduleHash(t *testing.T, dir string) string {
	t.Helper()
	files := map[string][]byte{}
	err := filepath.WalkDir(dir, func(file string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(dir, file)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(file)
		files[filepath.ToSlash(rel)] = bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.New()
	for _, name := range slices.Sorted(maps.Keys(files)) {
		sum.Write([]byte(name + "\x00" + strconv.Itoa(len(files[name])) + "\x00"))
		sum.Write(files[name])
	}
	return hex.EncodeToString(sum.Sum(nil))
}

// exampleBeforeAdd is the example as a repo made before it held its own copy looks: it imports
// the agents module from "aqt-rig/agents" and has no lib folder.
func exampleBeforeAdd(t *testing.T) *fixture {
	t.Helper()
	f := exampleRepo(t)
	if err := os.RemoveAll(filepath.Join(f.repo, "lib")); err != nil {
		t.Fatal(err)
	}
	agents := mustRead(t, filepath.Join(f.repo, "modules", "agents.ts"))
	f.write(f.repo, "modules/agents.ts", strings.Replace(agents, `"../lib/agents/index.ts"`, `"aqt-rig/agents"`, 1))
	return f
}

// A repo that imports a module of the library from aqt-rig gets one problem on that line, which
// names aqt-rig module add, and validates after the add.
func TestARepoThatImportsTheLibraryValidatesAfterAdd(t *testing.T) {
	f := exampleBeforeAdd(t)
	withoutTypeCheck(f)
	out := f.expect(1, "--repo", f.repo, "validate", "--json")
	var problems []struct {
		File, Message string
		Line          int
	}
	if err := json.Unmarshal([]byte(out), &problems); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if len(problems) != 1 || problems[0].File != "modules/agents.ts" || problems[0].Line != 2 || !strings.Contains(problems[0].Message, "aqt-rig module add agents") {
		t.Errorf("validate --json before add:\n%s", out)
	}
	f.expect(0, "--repo", f.repo, "module", "add", "agents")
	f.expect(0, "--repo", f.repo, "validate")
}

// copiedFromAnOlderRelease records the copy of agents as one copied from release 1.0.0 with the files it
// holds now, as a copy of an older module looks.
func copiedFromAnOlderRelease(t *testing.T, f *fixture) {
	t.Helper()
	agents := filepath.Join(f.repo, "lib", "agents")
	m := readManifest(t, f.repo)[0]
	m.Version, m.Hash = "1.0.0", moduleHash(t, agents)
	data, err := json.MarshalIndent(map[string][]copiedModule{"modules": {m}}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	f.write(f.repo, "lib/modules.json", string(data)+"\n")
}

func TestAddCopiesTheModuleRecordsItAndPointsTheImportsAtIt(t *testing.T) {
	f := exampleBeforeAdd(t)
	out := f.expect(0, "--repo", f.repo, "module", "add", "agents")
	for _, file := range []string{"modules/agents.ts", "lib/agents/index.ts", "lib/agents/adapter.ts", "lib/agents/adapters/opencode.ts", "lib/modules.json"} {
		if !strings.Contains(out, file) {
			t.Errorf("add did not name %s:\n%s", file, out)
		}
	}
	if module := mustRead(t, filepath.Join(f.repo, "modules", "agents.ts")); !strings.Contains(module, `from "../lib/agents/index.ts"`) {
		t.Errorf("modules/agents.ts still imports the built-in module:\n%s", module)
	}
	index := mustRead(t, filepath.Join(f.repo, "lib", "agents", "index.ts"))
	if strings.HasPrefix(index, "//") || !strings.Contains(index, "export function agents<") {
		t.Errorf("lib/agents/index.ts is not the module as aqt-rig ships it:\n%.300s", index)
	}
	want := copiedModule{Name: "agents", Path: "lib/agents", Version: "1.2.3", Requires: "0.5.0", Hash: moduleHash(t, filepath.Join(f.repo, "lib", "agents"))}
	if got := readManifest(t, f.repo); len(got) != 1 || got[0] != want {
		t.Errorf("lib/modules.json lists %+v, want %+v", got, want)
	}
	f.expect(0, "--repo", f.repo, "validate")
	if strings.Contains(f.err.String(), "lib/agents") {
		t.Errorf("validate says something of the copy right after add:\n%s", f.err.String())
	}
	if out := f.expect(0, "--repo", f.repo, "module", "outdated"); !strings.Contains(out, "lib/agents, copied from 1.2.3, this aqt-rig ships 1.2.3: current") {
		t.Errorf("outdated right after add:\n%s", out)
	}
	if code := f.run("--repo", f.repo, "module", "add", "agents"); code != 1 || !strings.Contains(f.err.String(), "lib/agents is there already; aqt-rig module update agents") {
		t.Errorf("a second add: exit %d, stderr:\n%s", code, f.err.String())
	}
	if code := f.run("--repo", f.repo, "module", "add", "nothing"); code != 1 || !strings.Contains(f.err.String(), "aqt-rig has no module nothing") {
		t.Errorf("add of a module aqt-rig lacks: exit %d, stderr:\n%s", code, f.err.String())
	}
	if err := os.Remove(filepath.Join(f.repo, "lib", "modules.json")); err != nil {
		t.Fatal(err)
	}
	if code := f.run("--repo", f.repo, "module", "add", "agents"); code != 1 || !strings.Contains(f.err.String(), "lib/modules.json does not list it; move it away and add again") {
		t.Errorf("add over a copy the manifest does not list: exit %d, stderr:\n%s", code, f.err.String())
	}
}

func TestArgusAddsPinnedStepsOnlyToParticipatingProfiles(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.write(f.repo, "rig.ts", `import { profile, rig, type Machine } from "aqt-rig";
import { argus, type WorkerRelease } from "aqt-rig/argus";
const asset = { url: "https://example.test/worker", sha256: "ab".repeat(32) } as const;
const release: WorkerRelease = {
  linux_amd64: asset, linux_arm64: asset, mac_amd64: asset, mac_arm64: asset,
  windows_amd64: asset, windows_arm64: asset,
};
const host = (m: Machine) => argus(m, { url: "https://hub.example", release });
export default rig({ profiles: {
  lin: profile("linux", host), mac: profile("mac", host), win: profile("windows", host),
  bundled: profile("linux", (m) => argus(m, { url: "https://hub.example" })),
  local: profile("linux", (m) => argus(m, { url: "https://hub.example", release: "path" })),
  plain: profile("linux", () => {}),
} });
`)
	f.expect(0, "--repo", f.repo, "module", "add", "argus")
	bundled := f.expect(0, "--repo", f.repo, "plan", "bundled")
	if os.Getenv("AQT_RIG_TEST_WORKER_PINS") != "" && !strings.Contains(bundled, "releases/download/v0.0.0/argus-worker-linux_amd64") {
		t.Fatalf("release build did not embed its worker URLs:\n%s", bundled)
	}
	for profile, verify := range map[string]string{"lin": "sha256sum", "mac": "shasum -a 256", "win": "Get-FileHash"} {
		out := f.expect(0, "--repo", f.repo, "plan", profile)
		for _, want := range []string{"../aqt-rig/report.token", "argus-download-amd64", "argus-download-arm64", "https://example.test/worker", verify, "service uninstall"} {
			if !strings.Contains(out, want) {
				t.Fatalf("%s plan missing %s:\n%s", profile, want, out)
			}
		}
	}
	if out := f.expect(0, "--repo", f.repo, "plan", "local"); strings.Contains(out, "argus-download") || !strings.Contains(out, "argus-service") {
		t.Errorf("worker on PATH:\n%s", out)
	}
	if out := f.expect(0, "--repo", f.repo, "plan", "plain"); strings.Contains(out, "argus") {
		t.Errorf("unexpected worker:\n%s", out)
	}
}

func TestArgusUninstallsTheLastSuccessfulWorkerAfterAFailedUpgrade(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("the cached worker here is a POSIX shell script")
	}
	f := setup(t)
	f.expect(0, "--repo", f.repo, "module", "add", "argus")
	const worker = `#!/bin/sh
set -eu
test "$1" = --config && test "$3" = service || exit 1
test ! -f "$HOME/offline" || exit 1
case "$4" in
  status) test -f "$HOME/active" ;;
  install) test -f "$2" && cp "$0" "$HOME/.local/share/argus/argus-worker" && echo installed >> "$HOME/active" ;;
  uninstall) echo stopped >> "$HOME/active" ;;
esac
`
	sum := sha256.Sum256([]byte(worker))
	digest := hex.EncodeToString(sum[:])
	path := filepath.Join(".local", "share", "argus", "workers", digest, "argus-worker")
	f.write(f.home, path, worker)
	if err := os.Chmod(filepath.Join(f.home, path), 0o700); err != nil {
		t.Fatal(err)
	}
	entry := `import { profile, rig } from "aqt-rig";
import { argus } from "./lib/argus/index.ts";
const asset = { url: "https://example.test/worker", sha256: "SHA" } as const;
const release = { linux_amd64: asset, linux_arm64: asset, mac_amd64: asset, mac_arm64: asset, windows_amd64: asset, windows_arm64: asset };
export default rig({ profiles: { main: profile("OS", (m) => {
  argus(m, { url: "https://hub.example", release });
}) }, default: { OS: "main" } });`
	entry = strings.NewReplacer("SHA", digest, "OS", string(f.config.Profiles["main"].OS)).Replace(entry)
	f.write(f.repo, "rig.ts", entry)
	f.expect(0, "--repo", f.repo, "apply")
	f.expect(0, "--repo", f.repo, "apply")
	next := strings.Repeat("a", 64)
	f.write(f.home, strings.Replace(path, digest, next, 1), "wrong digest")
	f.write(f.repo, "rig.ts", strings.Replace(entry, digest, next, 1))
	f.expect(1, "--repo", f.repo, "apply")
	f.write(f.home, "offline", "")
	f.write(f.repo, "rig.ts", strings.Replace(entry, "argus(m, { url: \"https://hub.example\", release });", "", 1))
	f.expect(1, "--repo", f.repo, "apply")
	if err := os.Remove(filepath.Join(f.home, "offline")); err != nil {
		t.Fatal(err)
	}
	f.expect(0, "--repo", f.repo, "apply")
	if got := mustRead(t, filepath.Join(f.home, "active")); got != "installed\nstopped\n" {
		t.Fatalf("worker calls: %q", got)
	}
}

func TestGitUsesTheIdentityForTheMostSpecificRepositoryFolder(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.expect(0, "--repo", f.repo, "module", "add", "git")
	f.write(f.repo, "tsconfig.json", mustRead(t, filepath.Join("..", "..", "examples", "config-repo", "tsconfig.json")))
	entry := `import { profile, rig } from "aqt-rig";
import { gitIdentities } from "./lib/git/index.ts";
export default rig({ profiles: {
  main: profile("OS", (m) => {
    m.gitconfig("~/.gitconfig", { user: { name: m.user, email: "default@example.test" } });
    gitIdentities(m, {
      client: { under: "~/work/client/", email: "client@example.test" },
      work: { under: ["~/work", "~/old projects"], email: "work@example.test" },
    });
  }),
  win: profile("windows", (m) => gitIdentities(m, { work: { under: "~/WÖRK", email: "work@example.test" } })),
}, default: { OS: "main" } });
`
	f.write(f.repo, "rig.ts", strings.ReplaceAll(entry, "OS", string(f.config.Profiles["main"].OS)))
	f.expect(0, "--repo", f.repo, "validate")
	if out := f.expect(0, "--repo", f.repo, "plan", "win"); !strings.Contains(out, "gitdir/i:~/WÖRK/") {
		t.Errorf("Windows include changed the folder name:\n%s", out)
	}
	f.expect(0, "--repo", f.repo, "apply")
	for folder, want := range map[string]string{
		"work/client/a": "client@example.test", "work/b": "work@example.test",
		"old projects/c": "work@example.test", "workbench/d": "default@example.test",
	} {
		dir := filepath.Join(f.home, folder)
		f.git(f.home, "init", "-q", dir)
		cmd := exec.CommandContext(t.Context(), "git", "-C", dir, "config", "--get", "user.email")
		cmd.Env = append(os.Environ(), "HOME="+f.home, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+filepath.Join(f.home, ".gitconfig"))
		out, err := cmd.CombinedOutput()
		if err != nil || strings.TrimSpace(string(out)) != want {
			t.Errorf("git config user.email in %s: %v, %s, want %s", folder, err, out, want)
		}
	}
}

// module list says what each module of the library does, also without a repo, and in a repo how
// its copy of each stands, then each module only the repo's lib/modules.json lists.
func TestModuleListSaysWhatEachModuleDoesAndHowTheRepoCopyStands(t *testing.T) {
	t.Parallel()
	out := setup(t).expect(0, "module", "list")
	for _, want := range []string{"agents   agents() sets up each coding agent", "argus    argus() installs", "git      gitIdentities() chooses"} {
		if !strings.Contains(out, want) {
			t.Errorf("module list without a repo does not say %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "copied") {
		t.Errorf("module list without a repo says something of a copy:\n%s", out)
	}

	f := exampleRepo(t)
	modules := append(readManifest(t, f.repo), copiedModule{Name: "old", Path: "lib/old", Version: "0.6.0", Requires: "0.6.0", Hash: "0"})
	data, err := json.MarshalIndent(map[string][]copiedModule{"modules": modules}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	f.write(f.repo, "lib/modules.json", string(data)+"\n")
	if out := f.expect(0, "--repo", f.repo, "module", "list"); !strings.Contains(out, "\n         no recorded copy; aqt-rig --repo "+command.ShellArg(f.repo)) || !strings.Contains(out, " module add git copies it\n") {
		t.Errorf("module list in a repo without a copy of git does not name that repo in the add command:\n%s", out)
	}
	var result struct {
		Result struct {
			Repo    string `json:"repo"`
			Modules []struct {
				Name string `json:"name"`
				Copy *struct {
					State string `json:"state"`
				} `json:"copy"`
			} `json:"modules"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(f.expect(0, "--repo", f.repo, "module", "list", "--json")), &result); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, m := range result.Result.Modules {
		state := "no copy"
		if m.Copy != nil {
			state = m.Copy.State
		}
		got = append(got, m.Name+": "+state)
	}
	if want := []string{"agents: current", "argus: no copy", "git: no copy", "old: unknown"}; result.Result.Repo != f.repo || !slices.Equal(got, want) {
		t.Errorf("module list --json gives the repo %s and %v, want %s and %v", result.Result.Repo, got, f.repo, want)
	}
}

func TestTwoMachinesAddingOneReleaseWriteTheSameBytes(t *testing.T) {
	a, b := exampleBeforeAdd(t), exampleBeforeAdd(t)
	a.expect(0, "--repo", a.repo, "module", "add", "agents")
	b.expect(0, "--repo", b.repo, "module", "add", "agents")
	for _, file := range []string{"lib/modules.json", "lib/agents/index.ts", "modules/agents.ts"} {
		if mustRead(t, filepath.Join(a.repo, file)) != mustRead(t, filepath.Join(b.repo, file)) {
			t.Errorf("%s differs between two adds of one release", file)
		}
	}
}

func TestOutdatedAndValidateTellAnEditedCopyFromABehindOne(t *testing.T) {
	f := exampleBeforeAdd(t)
	f.expect(0, "--repo", f.repo, "module", "add", "agents")
	claude := filepath.Join(f.repo, "lib", "agents", "adapters", "claude.ts")
	shipped := mustRead(t, claude)
	f.write(f.repo, "lib/agents/adapters/claude.ts", strings.ReplaceAll(shipped, "\n", "\r\n"))
	if out := f.expect(0, "--repo", f.repo, "module", "outdated"); !strings.Contains(out, ": current") {
		t.Errorf("a copy whose line endings git converted is not current:\n%s", out)
	}

	f.write(f.repo, "lib/agents/adapters/claude.ts", shipped+"// mine\n")
	if out := f.expect(0, "--repo", f.repo, "module", "outdated"); !strings.Contains(out, ": edited") {
		t.Errorf("outdated on an edited copy:\n%s", out)
	}
	copiedFromAnOlderRelease(t, f)
	if out := f.expect(0, "--repo", f.repo, "module", "outdated"); !strings.Contains(out, "lib/agents, copied from 1.0.0, this aqt-rig ships 1.2.3: behind") {
		t.Errorf("outdated on a copy of an older module:\n%s", out)
	}
	f.expect(0, "--repo", f.repo, "validate")
	if !strings.Contains(f.err.String(), "lib/agents, copied from 1.0.0, this aqt-rig ships 1.2.3: behind") {
		t.Errorf("validate does not say the copy is behind:\n%s", f.err.String())
	}
	f.write(f.repo, "lib/agents/adapters/claude.ts", shipped+"// mine, and more\n")
	var result struct {
		Result struct {
			Modules []struct {
				Name, State string
			} `json:"modules"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(f.expect(0, "--repo", f.repo, "module", "outdated", "--json")), &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Result.Modules) != 1 || result.Result.Modules[0].State != "edited-and-behind" {
		t.Errorf("outdated --json: %+v", result.Result)
	}
}

func TestAddUpdateReplacesACopyOfAnOlderModuleAndPrintsHowThePlanChanges(t *testing.T) {
	f := exampleBeforeAdd(t)
	f.expect(0, "--repo", f.repo, "module", "add", "agents")
	claude := filepath.Join(f.repo, "lib", "agents", "adapters", "claude.ts")
	shipped := mustRead(t, claude)
	f.write(f.repo, "lib/agents/adapters/claude.ts", strings.Replace(shipped, "~/.claude/CLAUDE.md", "~/.claude/OLD.md", 1))
	f.write(f.repo, "lib/agents/gone.ts", "export const gone = 1;\n")
	copiedFromAnOlderRelease(t, f)

	out := f.expect(0, "--repo", f.repo, "module", "update")
	for _, want := range []string{"lib/agents/adapters/claude.ts", "lib/agents/gone.ts", "added link ~/.claude/CLAUDE.md to common/agents/AGENTS.md", "removed link ~/.claude/OLD.md to common/agents/AGENTS.md"} {
		if !strings.Contains(out, want) {
			t.Errorf("module update does not say %q:\n%s", want, out)
		}
	}
	if mustRead(t, claude) != shipped {
		t.Error("module update left the old adapter")
	}
	if _, err := os.Stat(filepath.Join(f.repo, "lib", "agents", "gone.ts")); err == nil {
		t.Error("module update kept a file the module no longer has")
	}
	if got := readManifest(t, f.repo)[0]; got.Version != "1.2.3" || got.Hash != moduleHash(t, filepath.Join(f.repo, "lib", "agents")) {
		t.Errorf("lib/modules.json after the update: %+v", got)
	}
	if _, err := os.Stat(filepath.Join(f.home, ".claude")); err == nil {
		t.Error("module update applied something to the home folder")
	}
	if out := f.expect(0, "--repo", f.repo, "module", "update", "agents"); !strings.Contains(out, "lib/agents is the module this aqt-rig ships") {
		t.Errorf("module update on a current copy:\n%s", out)
	}
}

func TestAddUpdateShowsAnEditedCopyAsADiffAndChangesNothing(t *testing.T) {
	f := exampleBeforeAdd(t)
	f.expect(0, "--repo", f.repo, "module", "add", "agents")
	claude := filepath.Join(f.repo, "lib", "agents", "adapters", "claude.ts")
	edited := strings.Replace(mustRead(t, claude), "~/.claude/CLAUDE.md", "~/.claude/MINE.md", 1)
	f.write(f.repo, "lib/agents/adapters/claude.ts", edited)
	manifest := mustRead(t, filepath.Join(f.repo, "lib", "modules.json"))

	out := f.expect(3, "--repo", f.repo, "module", "update")
	for _, want := range []string{"lib/agents is edited", "--- lib/agents/adapters/claude.ts", "+++ aqt-rig/agents/adapters/claude.ts", `-  instructionsFile: "~/.claude/MINE.md",`, `+  instructionsFile: "~/.claude/CLAUDE.md",`} {
		if !strings.Contains(out, want) {
			t.Errorf("module update on an edited copy does not show %q:\n%s", want, out)
		}
	}
	if mustRead(t, claude) != edited || mustRead(t, filepath.Join(f.repo, "lib", "modules.json")) != manifest {
		t.Error("module update changed an edited copy")
	}
	if code := f.run("--repo", f.repo, "module", "update", "nothing"); code != 1 || !strings.Contains(f.err.String(), "lib/modules.json lists no module nothing") {
		t.Errorf("module update of a module the manifest lacks: exit %d, stderr:\n%s", code, f.err.String())
	}
}

func TestAddUpdateShowsADeletedCopyAsADiff(t *testing.T) {
	f := exampleBeforeAdd(t)
	f.expect(0, "--repo", f.repo, "module", "add", "agents")
	if err := os.RemoveAll(filepath.Join(f.repo, "lib", "agents")); err != nil {
		t.Fatal(err)
	}
	if out := f.expect(3, "--repo", f.repo, "module", "update"); !strings.Contains(out, "+++ aqt-rig/agents/index.ts") {
		t.Errorf("module update on a deleted copy does not show the module as a diff:\n%s", out)
	}
}

func TestValidateReportsAManifestItCannotTrust(t *testing.T) {
	f := exampleBeforeAdd(t)
	f.expect(0, "--repo", f.repo, "module", "add", "agents")
	manifest := mustRead(t, filepath.Join(f.repo, "lib", "modules.json"))
	rig := mustRead(t, filepath.Join(f.repo, "rig.yaml"))
	for _, tc := range []struct{ name, manifest, rig, want string }{
		{"does not parse", "{", rig, "lib/modules.json: does not parse"},
		{"has no list of modules", `{"modules": null}`, rig, "lib/modules.json: has no list of modules"},
		{"lists a module twice", `{"modules": [{"name": "agents", "path": "lib/agents"}, {"name": "agents", "path": "lib/other"}]}`, rig, "lib/modules.json: lists the module agents twice"},
		{"needs a later release than the floor", manifest, rig + "rig: \">=0.4.0\"\n", "lib/modules.json:4: module agents: needs aqt-rig 0.5.0 or later, and rig.yaml lets 0.4.0 apply the repo"},
		{"needs a later release than the pin", manifest, rig + "rig: \"0.4.9\"\n", "needs aqt-rig 0.5.0 or later, and rig.yaml lets 0.4.9 apply the repo"},
		{"names a folder that is gone", strings.Replace(manifest, `"lib/agents"`, `"lib/gone"`, 1), rig, "module agents: lib/gone is missing; put the copy back there, or set its path to lib/agents if that is the copy"},
	} {
		f.write(f.repo, "lib/modules.json", tc.manifest)
		f.write(f.repo, "rig.yaml", tc.rig)
		if code := f.run("--repo", f.repo, "validate"); code != 1 || !strings.Contains(f.out.String(), tc.want) {
			t.Errorf("%s: exit %d, printed:\n%s%s", tc.name, code, f.out.String(), f.err.String())
		}
	}
	f.write(f.repo, "lib/modules.json", manifest)
	f.write(f.repo, "rig.yaml", rig+"rig: \">=0.5.0\"\n")
	f.expect(0, "--repo", f.repo, "validate")
}
