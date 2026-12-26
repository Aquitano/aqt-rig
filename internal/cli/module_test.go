package cli_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"go.yaml.in/yaml/v4"

	"github.com/Aquitano/aqt-rig/internal/command"
	"github.com/Aquitano/aqt-rig/internal/lock"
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
	asAnOlderReleaseCopied(t, f, "agents")
}

func asAnOlderReleaseCopied(t *testing.T, f *fixture, module string) {
	t.Helper()
	m := readManifest(t, f.repo)[0]
	m.Version, m.Hash = "1.0.0", moduleHash(t, filepath.Join(f.repo, "lib", module))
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
	want := copiedModule{Name: "agents", Path: "lib/agents", Version: "1.2.3", Requires: "0.9.0", Hash: moduleHash(t, filepath.Join(f.repo, "lib", "agents"))}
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
	for _, name := range []string{"nothing", "git/", "./git", "argus/skills"} {
		if code := f.run("--repo", f.repo, "module", "add", name); code != 1 || !strings.Contains(f.err.String(), "aqt-rig has no module "+name+";") {
			t.Errorf("add of %s, which aqt-rig lacks: exit %d, stderr:\n%s", name, code, f.err.String())
		}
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
  managed: profile("windows", (m) => argus(m, { url: "https://hub.example", release, managed: true })),
  plain: profile("linux", () => {}),
} });
`)
	f.expect(0, "--repo", f.repo, "module", "add", "argus")
	bundled := f.expect(0, "--repo", f.repo, "plan", "bundled")
	tag := os.Getenv("AQT_RIG_TEST_WORKER_PINS")
	if tag == "1" {
		tag = "v0.0.0"
	}
	if tag != "" && !strings.Contains(bundled, "releases/download/"+tag+"/argus-worker-linux_amd64") {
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
	managed := f.expect(0, "--repo", f.repo, "plan", "managed")
	for _, want := range []string{"rig-worker.json", "ARGUS_POLICY", "--managed service status", "--managed service install", "--managed service uninstall"} {
		if !strings.Contains(managed, want) {
			t.Errorf("managed Windows plan missing %s:\n%s", want, managed)
		}
	}
	if out := f.expect(0, "--repo", f.repo, "plan", "plain"); strings.Contains(out, "argus") {
		t.Errorf("unexpected worker:\n%s", out)
	}
}

func TestArgusReplacesTheWholePolicyAndRefusesAnOutsideEdit(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("the cached worker here is a POSIX shell script")
	}
	f := setup(t)
	f.expect(0, "--repo", f.repo, "module", "add", "argus")
	const worker = `#!/bin/sh
set -eu
test "$1" = --config && test "$2" = "$HOME/.config/argus/rig-worker.json" || exit 1
test "$3" = --managed && test "$4" = service || exit 1
echo "$5" >> "$HOME/calls"
case "$5" in
  status) cmp -s "$2" "$HOME/active" ;;
  install)
    printf '%s' "$ARGUS_POLICY" | cmp -s - "$2"
    cp "$0" "$HOME/.local/share/argus/argus-worker"
    cp "$2" "$HOME/active"
    ;;
  uninstall) echo stopped > "$HOME/active" ;;
  *) exit 1 ;;
esac
`
	sum := sha256.Sum256([]byte(worker))
	digest := hex.EncodeToString(sum[:])
	path := filepath.Join(".local", "share", "argus", "workers", digest, "argus-worker")
	f.write(f.home, path, worker)
	if err := os.Chmod(filepath.Join(f.home, path), 0o700); err != nil {
		t.Fatal(err)
	}
	const legacy = `{"my":"manual policy"}`
	f.write(f.home, ".config/argus/worker.json", legacy)
	f.env["USER"] = "47fb44ab-3516-47c0-be79-95e4dad65f4c"
	declare := func(call string) {
		t.Helper()
		source := `import { profile, rig } from "aqt-rig";
import { argus } from "./lib/argus/index.ts";
const asset = { url: "https://example.test/worker", sha256: "SHA" } as const;
const release = { linux_amd64: asset, linux_arm64: asset, mac_amd64: asset, mac_arm64: asset, windows_amd64: asset, windows_arm64: asset };
export default rig({ profiles: { main: profile("OS", (m) => {
  CALL
}) }, default: { OS: "main" } });`
		f.write(f.repo, "rig.ts", strings.NewReplacer("SHA", digest, "OS", string(f.config.Profiles["main"].OS), "CALL", call).Replace(source))
	}
	const opts = `argus(m, { url: "https://hub.example", release, managed: true, turnstashId: m.user, `
	const both = `projects: { demo: { repo: "~/work", jobs: { test: { command: ["run", "a\"b"] }, build: { command: ["build"] } } } }`
	const one = `projects: { demo: { repo: "~/work", jobs: { test: { command: ["run", "a\"b"] } } } }`
	policy := filepath.Join(f.home, ".config", "argus", "rig-worker.json")
	check := func(projects string, count int) {
		t.Helper()
		declare(opts + projects + " });")
		f.expect(0, "--repo", f.repo, "apply")
		got := mustRead(t, policy)
		var applied struct {
			TurnstashID string `json:"turnstashId"`
			Projects    map[string]struct {
				Jobs map[string]struct {
					Command []string `json:"command"`
				} `json:"jobs"`
			} `json:"projects"`
		}
		if err := json.Unmarshal([]byte(got), &applied); err != nil {
			t.Fatal(err)
		}
		jobs := applied.Projects["demo"].Jobs
		if len(jobs) != count || count > 0 && !slices.Equal(jobs["test"].Command, []string{"run", `a"b`}) || count == 0 && len(applied.Projects) != 0 ||
			applied.TurnstashID != f.env["USER"] || got != mustRead(t, filepath.Join(f.home, "active")) {
			t.Fatalf("want %d jobs, got %s", count, got)
		}
	}
	check(both, 2)
	check(both, 2)
	check(one, 1)
	check("", 0)
	f.write(f.home, ".config/argus/rig-worker.json", legacy)
	f.expect(1, "--repo", f.repo, "apply")
	if got := mustRead(t, policy); got != legacy {
		t.Fatalf("overwrote the outside edit: %q", got)
	}
	f.expect(0, "--repo", f.repo, "apply", "--overwrite", "~/.config/argus/rig-worker.json")
	declare("")
	f.expect(0, "--repo", f.repo, "apply")
	if _, err := os.Lstat(policy); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("removed module kept its policy: %v", err)
	}
	if got := mustRead(t, filepath.Join(f.home, ".config", "argus", "worker.json")); got != legacy {
		t.Fatalf("changed the manual policy: %q", got)
	}
	if got := mustRead(t, filepath.Join(f.home, "calls")); got != "status\ninstall\nstatus\nstatus\ninstall\nstatus\ninstall\nstatus\nuninstall\n" {
		t.Fatalf("worker calls: %q", got)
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

// withCliproxy copies the cliproxy module into the repo, gives the steps a systemctl that writes down
// what it was asked.
func withCliproxy(t *testing.T, f *fixture) {
	t.Helper()
	f.expect(0, "--repo", f.repo, "module", "add", "cliproxy")
	const systemctl = `#!/bin/sh
echo "$2" >> "$HOME/calls"
case "$2" in
  is-active) test -f "$HOME/active" ;;
  restart) touch "$HOME/active" ;;
  stop) rm "$HOME/active" ;;
esac
`
	f.write(f.home, ".local/bin/systemctl", systemctl)
	if err := os.Chmod(filepath.Join(f.home, ".local", "bin", "systemctl"), 0o700); err != nil {
		t.Fatal(err)
	}
}

// pinCliproxy pins the copy to a release whose proxy is program, with its archive downloaded.
func pinCliproxy(t *testing.T, f *fixture, version, program string) {
	t.Helper()
	var archive bytes.Buffer
	zipped := gzip.NewWriter(&archive)
	files := tar.NewWriter(zipped)
	if err := files.WriteHeader(&tar.Header{Name: "cli-proxy-api", Mode: 0o755, Size: int64(len(program))}); err != nil {
		t.Fatal(err)
	}
	if _, err := files.Write([]byte(program)); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(files.Close(), zipped.Close()); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(archive.Bytes())
	digest := hex.EncodeToString(sum[:])
	f.write(f.home, ".local/share/cliproxyapi/"+version+".tar.gz", archive.String())
	asset := `{ url: "https://example.test/proxy.tar.gz", sha256: "` + digest + `" }`
	f.write(f.repo, "lib/cliproxy/release.ts", "export const release = { version: \""+version+"\", amd64: "+asset+", arm64: "+asset+" } as const;\n")
}

// The service restarts only when its release, its config or its unit changed, and removing the call
// stops it. The owner's logins stay.
func TestCliproxyRestartsTheServiceOnAChangeAndStopsItOnceItsCallIsGone(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" {
		t.Skip("the proxy runs as a systemd service")
	}
	f := setup(t)
	withCliproxy(t, f)
	pinCliproxy(t, f, "1", "first")
	const entry = `import { profile, rig } from "aqt-rig";
import { cliproxy } from "./lib/cliproxy/index.ts";
export default rig({ profiles: { main: profile("linux", (m) => {
  cliproxy(m, { key: "client", managementKey: "manage" });
}) }, default: { linux: "main" } });`
	restarts := func() int {
		return strings.Count(mustRead(t, filepath.Join(f.home, "calls")), "restart\n")
	}
	config := filepath.Join(f.home, ".config", "cliproxyapi", "rig.yaml")
	f.write(f.home, ".cli-proxy-api/claude-me@example.com.json", "{}")

	f.write(f.repo, "rig.ts", entry)
	f.expect(0, "--repo", f.repo, "apply")
	f.expect(0, "--repo", f.repo, "apply")
	if got := restarts(); got != 1 {
		t.Fatalf("two applies of one config restarted the service %d times", got)
	}
	pinCliproxy(t, f, "2", "second")
	f.expect(0, "--repo", f.repo, "apply")
	if got := mustRead(t, filepath.Join(f.home, ".local", "share", "cliproxyapi", "cli-proxy-api")); restarts() != 2 || got != "second" {
		t.Errorf("with another release, the service restarted %d times, want 2, on the program %q", restarts(), got)
	}
	var written struct {
		Server     struct{ Host string }
		Access     map[string][]string
		Management map[string]any
	}
	if err := yaml.Unmarshal([]byte(mustRead(t, config)), &written); err != nil {
		t.Fatal(err)
	}
	if written.Server.Host != "127.0.0.1" || !slices.Equal(written.Access["api-keys"], []string{"client"}) || written.Management["secret-key"] != "manage" {
		t.Errorf("config = %+v", written)
	}

	f.write(f.repo, "rig.ts", strings.Replace(entry, `key: "client", managementKey: "manage"`, `key: "rotated"`, 1))
	f.expect(0, "--repo", f.repo, "apply")
	if got := mustRead(t, config); restarts() != 3 || strings.Contains(got, "'client'") || strings.Contains(got, "'manage'") {
		t.Errorf("with other keys, the service restarted %d times, want 3, on:\n%s", restarts(), got)
	}
	f.write(f.repo, "rig.ts", strings.Replace(entry, `cliproxy(m, { key: "client", managementKey: "manage" });`, "", 1))
	f.expect(0, "--repo", f.repo, "apply")
	for _, gone := range []string{"active", ".local/share/cliproxyapi/cli-proxy-api", ".config/cliproxyapi/rig.yaml", ".config/systemd/user/cliproxyapi.service"} {
		if _, err := os.Stat(filepath.Join(f.home, filepath.FromSlash(gone))); err == nil {
			t.Errorf("%s is still there after its call is gone", gone)
		}
	}
	mustRead(t, filepath.Join(f.home, ".cli-proxy-api", "claude-me@example.com.json"))
}

// T3 Code reads the management key from a file of its own, byte for byte, and adds keys of its own
// to settings.json, which a later apply leaves alone.
func TestT3codeWritesTheKeyWhereT3CodeReadsItAndKeepsWhatT3CodeAdds(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.expect(0, "--repo", f.repo, "module", "add", "t3code")
	f.write(f.repo, "rig.ts", `import { profile, rig } from "aqt-rig";
import { t3code } from "./lib/t3code/index.ts";
export default rig({ profiles: { main: profile("`+string(f.config.Profiles["main"].OS)+`", (m) => {
  t3code(m, { agents: ["claude", "opencode"], limits: { url: "https://models.example.test", managementKey: "s3cret" } });
}) }, default: { `+string(f.config.Profiles["main"].OS)+`: "main" } });`)
	settings := filepath.Join(f.home, ".t3", "userdata", "settings.json")
	secret := filepath.Join(f.home, ".t3", "userdata", "secrets", "usage-limit-source-Y2xpcHJveHk.bin")

	f.expect(0, "--repo", f.repo, "apply")
	var written struct {
		ProviderInstances map[string]struct {
			Driver  string
			Enabled bool
		}
		UsageLimitSources map[string]map[string]string
	}
	if err := json.Unmarshal([]byte(mustRead(t, settings)), &written); err != nil {
		t.Fatal(err)
	}
	enabled := map[string]bool{}
	for name, instance := range written.ProviderInstances {
		enabled[name] = instance.Enabled && instance.Driver == name
	}
	source := map[string]string{"kind": "cliproxy", "label": "CLIProxyAPI", "url": "https://models.example.test", "managementKey": "••••••"}
	if !maps.Equal(enabled, map[string]bool{"claudeAgent": true, "codex": false, "opencode": true}) || !maps.Equal(written.UsageLimitSources["cliproxy"], source) {
		t.Errorf("settings.json:\n%s", mustRead(t, settings))
	}
	if got := mustRead(t, secret); got != "s3cret" {
		t.Errorf("the key file holds %q", got)
	}
	if info, err := os.Stat(filepath.Dir(secret)); runtime.GOOS != "windows" && (err != nil || info.Mode().Perm()&0o077 != 0) {
		t.Errorf("the folder of the key is %v, %v", info.Mode(), err)
	}

	byT3 := strings.Replace(mustRead(t, settings), `"cliproxy": {`, `"cliproxy": {"enabled": true, `, 1)
	byT3 = strings.Replace(byT3, "{", `{"providerDisplayNamesMigrated": true, `, 1)
	f.write(f.home, ".t3/userdata/settings.json", byT3)
	f.expect(0, "--repo", f.repo, "apply")
	if got := mustRead(t, settings); got != byT3 || mustRead(t, secret) != "s3cret" {
		t.Errorf("a second apply changed settings.json to:\n%s", got)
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
	for _, want := range []string{"agents   agents() sets up each coding agent", "argus    argus() installs", "cliproxy cliproxy() runs", "git      gitIdentities() chooses", "t3code   t3code() sets"} {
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
	if want := []string{"agents: current", "argus: no copy", "cliproxy: no copy", "git: no copy", "t3code: no copy", "old: unknown"}; result.Result.Repo != f.repo || !slices.Equal(got, want) {
		t.Errorf("module list --json gives the repo %s and %v, want %s and %v", result.Result.Repo, got, f.repo, want)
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

// An add or an update that was cut off left the copy out of its place, or in it without its line in
// the manifest. The next one finishes it.
func TestTheNextRunFinishesAnAddOrUpdateThatWasCutOff(t *testing.T) {
	older := func(t *testing.T, f *fixture) (lib, shipped string) {
		t.Helper()
		f.expect(0, "--repo", f.repo, "module", "add", "agents")
		lib = filepath.Join(f.repo, "lib")
		shipped = moduleHash(t, filepath.Join(lib, "agents"))
		f.write(f.repo, "lib/agents/gone.ts", "export const gone = 1;\n")
		copiedFromAnOlderRelease(t, f)
		return lib, shipped
	}
	must := func(t *testing.T, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	for name, cutOff := range map[string]func(t *testing.T, f *fixture) (shipped string, next []string){
		"an update before the new copy is in place": func(t *testing.T, f *fixture) (string, []string) {
			t.Helper()
			lib, shipped := older(t, f)
			must(t, os.Rename(filepath.Join(lib, "agents"), filepath.Join(lib, ".agents.aqt-rig-old")))
			return shipped, []string{"module", "update"}
		},
		"an update before its line in the manifest": func(t *testing.T, f *fixture) (string, []string) {
			t.Helper()
			lib, shipped := older(t, f)
			must(t, os.CopyFS(filepath.Join(lib, ".agents.aqt-rig-old"), os.DirFS(filepath.Join(lib, "agents"))))
			must(t, os.Remove(filepath.Join(lib, "agents", "gone.ts")))
			return shipped, []string{"module", "update"}
		},
		"an add before its copy is in place": func(t *testing.T, f *fixture) (string, []string) {
			t.Helper()
			f.expect(0, "--repo", f.repo, "module", "add", "agents")
			shipped := moduleHash(t, filepath.Join(f.repo, "lib", "agents"))
			must(t, os.Rename(filepath.Join(f.repo, "lib", "agents"), filepath.Join(f.repo, "lib", ".agents.aqt-rig-new")))
			return shipped, []string{"module", "add", "agents"}
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := exampleBeforeAdd(t)
			shipped, next := cutOff(t, f)
			f.expect(0, append([]string{"--repo", f.repo}, next...)...)
			manifest := readManifest(t, f.repo)
			entries, err := os.ReadDir(filepath.Join(f.repo, "lib"))
			if err != nil || len(entries) != 2 || len(manifest) != 1 || manifest[0].Hash != shipped || moduleHash(t, filepath.Join(f.repo, "lib", "agents")) != shipped {
				t.Errorf("lib holds %v (%v), and the manifest %+v, want %s", entries, err, manifest, shipped)
			}
			if module := mustRead(t, filepath.Join(f.repo, "modules", "agents.ts")); !strings.Contains(module, `from "../lib/agents/index.ts"`) {
				t.Errorf("modules/agents.ts does not import the copy:\n%s", module)
			}
		})
	}
}

// Two home folders can share a checkout, so the run lock of one keeps no run of the other out.
func TestModuleCommandsLeaveACheckoutAloneThatARunForAnotherHomeChanges(t *testing.T) {
	f := exampleBeforeAdd(t)
	f.expect(0, "--repo", f.repo, "module", "add", "agents")
	copiedFromAnOlderRelease(t, f)
	// What the other run has not put in place yet looks like what one that was cut off left.
	if err := os.Rename(filepath.Join(f.repo, "lib", "agents"), filepath.Join(f.repo, "lib", ".agents.aqt-rig-old")); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(f.home, "alias")
	if err := os.Symlink(f.repo, alias); err != nil {
		alias = f.repo
	}
	before := f.shot(f.repo)
	other, err := lock.TakeFolder(f.repo)
	if err != nil {
		t.Fatal(err)
	}
	for _, repo := range []string{f.repo, alias} {
		for _, args := range [][]string{{"add", "git"}, {"update"}, {"update", "agents", "--json"}} {
			f.expect(1, append([]string{"--repo", repo, "module"}, args...)...)
			if said := f.out.String() + f.err.String(); !strings.Contains(said, "another aqt-rig run is in progress") {
				t.Errorf("module %v says %s", args, said)
			}
		}
	}
	f.expect(0, "--repo", f.repo, "module", "outdated")
	if after := f.shot(f.repo); !reflect.DeepEqual(after, before) {
		t.Errorf("the checkout holds\n%v\nand before\n%v", after, before)
	}

	elsewhere := exampleBeforeAdd(t)
	elsewhere.expect(0, "--repo", elsewhere.repo, "module", "add", "git")

	if err := other.Release(); err != nil {
		t.Fatal(err)
	}
	f.expect(0, "--repo", alias, "module", "update")
	f.expect(0, "--repo", f.repo, "module", "add", "git")
	var names []string
	for _, copied := range readManifest(t, f.repo) {
		names = append(names, copied.Name)
	}
	if !slices.Equal(names, []string{"agents", "git"}) {
		t.Errorf("the manifest lists %v", names)
	}
}

// An edit saved right before an update that was cut off is in the copy that was moved aside.
func TestAnEditInACopyThatWasMovedAsideIsKept(t *testing.T) {
	f := exampleBeforeAdd(t)
	f.expect(0, "--repo", f.repo, "module", "add", "agents")
	lib := filepath.Join(f.repo, "lib")
	f.write(f.repo, "lib/agents/mine.ts", "export const mine = 1;\n")
	if err := os.Rename(filepath.Join(lib, "agents"), filepath.Join(lib, ".agents.aqt-rig-old")); err != nil {
		t.Fatal(err)
	}
	f.expect(3, "--repo", f.repo, "module", "update")
	if got := mustRead(t, filepath.Join(lib, "agents", "mine.ts")); got != "export const mine = 1;\n" {
		t.Errorf("mine.ts holds %q", got)
	}
	// With a copy in its place again, the one moved aside is named and stays.
	if err := os.CopyFS(filepath.Join(lib, ".agents.aqt-rig-old"), os.DirFS(filepath.Join(lib, "agents"))); err != nil {
		t.Fatal(err)
	}
	f.expect(1, "--repo", f.repo, "module", "update")
	if _, err := os.Stat(filepath.Join(lib, ".agents.aqt-rig-old", "mine.ts")); err != nil || !strings.Contains(f.err.String(), "lib/.agents.aqt-rig-old") {
		t.Errorf("%v\n%s", err, f.err.String())
	}
}

// What is left of an old copy whose removal stopped halfway does not read as an edited one.
func TestAnOldCopyRemovedHalfwayDoesNotStopTheNextUpdate(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a folder this user cannot delete from")
	}
	f := exampleBeforeAdd(t)
	f.expect(0, "--repo", f.repo, "module", "add", "agents")
	lib := filepath.Join(f.repo, "lib")
	old := filepath.Join(lib, ".agents.aqt-rig-old")
	if err := os.CopyFS(old, os.DirFS(filepath.Join(lib, "agents"))); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(old, "adapters"), 0o500); err != nil {
		t.Fatal(err)
	}
	f.once = "how much of a folder is gone when its removal fails is up to each program"
	f.expect(1, "--repo", f.repo, "module", "update")
	f.once = ""
	locked, err := filepath.Glob(filepath.Join(lib, ".agents.aqt-rig-*", "adapters"))
	if err != nil || len(locked) != 1 {
		t.Fatalf("left: %v, %v", locked, err)
	}
	if err := os.Chmod(locked[0], 0o700); err != nil {
		t.Fatal(err)
	}
	f.expect(0, "--repo", f.repo, "module", "update")
	if entries, err := os.ReadDir(lib); err != nil || len(entries) != 2 {
		t.Errorf("lib holds %v, %v", entries, err)
	}
}

// What stands where an add or an update keeps a copy for a moment is removed only when all of it is
// known to be aqt-rig's. Everything else stops the command, and stays with the copy as it is.
func TestModuleCommandsRemoveNothingTheyCannotVerify(t *testing.T) {
	const mine = "export const mine = 1;\n"
	write := func(t *testing.T, file, text string) {
		t.Helper()
		if err := errors.Join(os.MkdirAll(filepath.Dir(file), 0o700), os.WriteFile(file, []byte(text), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	link := func(t *testing.T, to, at string) {
		t.Helper()
		if err := os.Symlink(to, at); err != nil {
			t.Skipf("no links here: %v", err)
		}
	}
	rename := func(t *testing.T, from, to string) {
		t.Helper()
		if err := os.Rename(from, to); err != nil {
			t.Fatal(err)
		}
	}
	// Each gets where the copy goes, the two folders beside it, and a folder of the owner elsewhere.
	leftovers := map[string]struct {
		leave func(t *testing.T, at, staged, old, elsewhere string)
		// name is the folder that the command names, and update says that it needs a copy to update.
		name   string
		update bool
	}{
		"a file of the owner in the new copy": {func(t *testing.T, _, staged, _, _ string) {
			t.Helper()
			write(t, filepath.Join(staged, "mine.ts"), mine)
		}, "new", false},
		"an edited file in the new copy": {func(t *testing.T, _, staged, _, _ string) {
			t.Helper()
			write(t, filepath.Join(staged, "index.ts"), mine)
		}, "new", false},
		"a file named as a temporary one": {func(t *testing.T, _, staged, _, _ string) {
			t.Helper()
			write(t, filepath.Join(staged, ".aqt-rig-tmp-abcdef"), mine)
		}, "new", false},
		"a link as the new copy": {func(t *testing.T, _, staged, _, elsewhere string) {
			t.Helper()
			link(t, elsewhere, staged)
		}, "new", false},
		"a link in the new copy": {func(t *testing.T, _, staged, _, elsewhere string) {
			t.Helper()
			write(t, filepath.Join(staged, "index.ts"), mine)
			if err := os.Remove(filepath.Join(staged, "index.ts")); err != nil {
				t.Fatal(err)
			}
			link(t, filepath.Join(elsewhere, "mine.ts"), filepath.Join(staged, "index.ts"))
		}, "new", false},
		"a file as the new copy": {func(t *testing.T, _, staged, _, _ string) {
			t.Helper()
			write(t, staged, mine)
		}, "new", false},
		"a folder of the owner in place of the old copy": {func(t *testing.T, at, _, old, _ string) {
			t.Helper()
			rename(t, at, old)
			write(t, filepath.Join(at, "mine.ts"), mine)
		}, "old", true},
		"an edited copy beside the old one": {func(t *testing.T, at, _, old, _ string) {
			t.Helper()
			if err := os.CopyFS(old, os.DirFS(at)); err != nil {
				t.Fatal(err)
			}
			write(t, filepath.Join(at, "index.ts"), mine)
		}, "old", true},
		"a link as the old copy, and none in its place": {func(t *testing.T, at, _, old, elsewhere string) {
			t.Helper()
			rename(t, at, filepath.Join(elsewhere, "moved"))
			link(t, elsewhere, old)
		}, "old", true},
	}
	for _, module := range []string{"agents", "argus"} {
		for name, leftover := range leftovers {
			for _, command := range []string{"add", "update"} {
				if command == "add" && leftover.update {
					continue
				}
				t.Run(module+" "+command+" with "+name, func(t *testing.T) {
					f := exampleBeforeAdd(t)
					lib, elsewhere := filepath.Join(f.repo, "lib"), filepath.Join(f.home, "elsewhere")
					at := filepath.Join(lib, module)
					if command == "update" {
						f.expect(0, "--repo", f.repo, "module", "add", module)
						f.write(f.repo, "lib/"+module+"/gone.ts", "export const gone = 1;\n")
						asAnOlderReleaseCopied(t, f, module)
					}
					write(t, filepath.Join(elsewhere, "mine.ts"), mine)
					leftover.leave(t, at, filepath.Join(lib, "."+module+".aqt-rig-new"), filepath.Join(lib, "."+module+".aqt-rig-old"), elsewhere)
					before := []map[string]string{f.shot(f.repo), f.shot(elsewhere)}
					f.expect(1, "--repo", f.repo, "module", command, module)
					if after := []map[string]string{f.shot(f.repo), f.shot(elsewhere)}; !reflect.DeepEqual(after, before) {
						t.Errorf("the command changed\n%v\nto\n%v", before, after)
					}
					named := "lib/." + module + ".aqt-rig-" + leftover.name
					if !strings.Contains(f.err.String(), named) || !strings.Contains(f.err.String(), "remove") {
						t.Errorf("it does not say what to do about %s:\n%s", named, f.err.String())
					}
				})
			}
		}
	}
}

// A link at lib leads into a folder of someone else, whose temporary files are not of a run in this repo.
func TestModuleCommandsCleanNothingBehindALinkedLib(t *testing.T) {
	for _, command := range []string{"add", "update"} {
		t.Run(command, func(t *testing.T) {
			f := exampleBeforeAdd(t)
			elsewhere := filepath.Join(f.home, "elsewhere")
			left := filepath.Join(elsewhere, ".aqt-rig-tmp-abcdef")
			f.write(elsewhere, ".aqt-rig-tmp-abcdef", "mine")
			if err := os.Symlink(elsewhere, filepath.Join(f.repo, "lib")); err != nil {
				t.Skipf("no links here: %v", err)
			}
			old := time.Now().Add(-15 * time.Minute)
			if err := os.Chtimes(left, old, old); err != nil {
				t.Fatal(err)
			}
			before := f.shot(elsewhere)
			f.expect(1, "--repo", f.repo, "module", command, "argus")
			if after := f.shot(elsewhere); !reflect.DeepEqual(after, before) {
				t.Errorf("behind the link is\n%v\nand before\n%v", after, before)
			}
		})
	}
}

// A run that is killed while it writes the new copy leaves some of its files, and the start of one under
// a temporary name, which differs between the two programs.
func TestTheNextRunFinishesANewCopyThatWasCutOffWhileItWasWritten(t *testing.T) {
	for name, temporary := range map[string]string{"Go": ".index.ts.ABCDEFGHIJKLMNOPQRSTUVWXYZ", "Rust": ".aqt-rig-tmp-a1B2c3"} {
		for _, command := range []string{"add", "update"} {
			t.Run(command+" after "+name, func(t *testing.T) {
				f := exampleBeforeAdd(t)
				f.expect(0, "--repo", f.repo, "module", "add", "agents")
				lib := filepath.Join(f.repo, "lib")
				shipped := moduleHash(t, filepath.Join(lib, "agents"))
				adapter, index := mustRead(t, filepath.Join(lib, "agents", "adapter.ts")), mustRead(t, filepath.Join(lib, "agents", "index.ts"))
				if command == "update" {
					f.write(f.repo, "lib/agents/gone.ts", "export const gone = 1;\n")
					copiedFromAnOlderRelease(t, f)
				} else if err := os.RemoveAll(filepath.Join(lib, "agents")); err != nil {
					t.Fatal(err)
				}
				f.write(f.repo, "lib/.agents.aqt-rig-new/adapter.ts", adapter)
				f.write(f.repo, "lib/.agents.aqt-rig-new/"+temporary, index[:len(index)/2])
				f.expect(0, "--repo", f.repo, "module", command, "agents")
				if entries, err := os.ReadDir(lib); err != nil || len(entries) != 2 || moduleHash(t, filepath.Join(lib, "agents")) != shipped {
					t.Errorf("lib holds %v, %v", entries, err)
				}
			})
		}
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
		{"needs a later release than the floor", manifest, rig + "rig: \">=0.4.0\"\n", "lib/modules.json:4: module agents: needs aqt-rig 0.9.0 or later, and rig.yaml lets 0.4.0 apply the repo"},
		{"needs a later release than the pin", manifest, rig + "rig: \"0.4.9\"\n", "needs aqt-rig 0.9.0 or later, and rig.yaml lets 0.4.9 apply the repo"},
		{"names a folder that is gone", strings.Replace(manifest, `"lib/agents"`, `"lib/gone"`, 1), rig, "module agents: lib/gone is missing; put the copy back there, or set its path to lib/agents if that is the copy"},
	} {
		f.write(f.repo, "lib/modules.json", tc.manifest)
		f.write(f.repo, "rig.yaml", tc.rig)
		if code := f.run("--repo", f.repo, "validate"); code != 1 || !strings.Contains(f.out.String(), tc.want) {
			t.Errorf("%s: exit %d, printed:\n%s%s", tc.name, code, f.out.String(), f.err.String())
		}
	}
	f.write(f.repo, "lib/modules.json", manifest)
	f.write(f.repo, "rig.yaml", rig+"rig: \">=0.9.0\"\n")
	f.expect(0, "--repo", f.repo, "validate")
}
