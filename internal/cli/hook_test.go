package cli_test

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/cli"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/rigts"
)

// asBinary makes the test binary run as aqt-rig, so a git hook can start it from PATH.
const asBinary = "AQT_RIG_TEST_AS_BINARY"

// TestMain is also the child that evaluates rig.ts, since a build starts this test binary again.
func TestMain(m *testing.M) {
	code, child := rigts.Child(os.Stdout, os.Stderr)
	switch {
	case child:
	case os.Getenv(asBinary) == "1":
		code = cli.Run(context.Background(), os.Args[1:], cli.Terminal(cli.Version(cli.Build{})))
	default:
		code = m.Run()
	}
	os.Exit(code) //nolint:forbidigo // A test binary has no main to return the code to.
}

// pushWorld is a TypeScript repo with hooks.pre-push on, in a bare remote and two clones, and a
// PATH that holds git and this test binary as aqt-rig, and no other aqt-rig.
type pushWorld struct {
	t        *testing.T
	f        *fixture
	pc, mac  string
	gitOnly  string
	withRig  string
	system   config.OS
	lastPush string
}

func newPushWorld(t *testing.T) *pushWorld {
	t.Helper()
	f := setup(t)
	system, _ := config.CurrentOS()
	bin := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	name := "aqt-rig"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	copyFile(t, exe, filepath.Join(bin, name))
	var path []string
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if _, err := exec.LookPath(filepath.Join(dir, "aqt-rig")); err != nil {
			path = append(path, dir)
		}
	}
	w := &pushWorld{t: t, f: f, system: system, gitOnly: strings.Join(path, string(os.PathListSeparator))}
	w.withRig = bin + string(os.PathListSeparator) + w.gitOnly
	gitconfig := filepath.Join(t.TempDir(), "gitconfig")
	f.write(filepath.Dir(gitconfig), "gitconfig", "[user]\n name = t\n email = t@example.test\n[core]\n autocrlf = false\n[init]\n defaultBranch = main\n")
	t.Setenv("GIT_CONFIG_GLOBAL", gitconfig)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv(asBinary, "1")
	t.Setenv("PATH", w.withRig)

	base := t.TempDir()
	remote := filepath.Join(base, "remote.git")
	w.pc, w.mac = filepath.Join(base, "pc"), filepath.Join(base, "mac")
	w.git(base, "init", "-q", "--bare", "-b", "main", remote)
	w.git(base, "clone", "-q", remote, w.pc)
	f.write(w.pc, "rig.yaml", "config: ts\nhooks: {pre-push: true}\nsync: {quiet: 0s}\n")
	f.write(w.pc, ".gitattributes", config.LockAttribute+"\n")
	f.write(w.pc, ".gitignore", ".rig/\n")
	f.write(w.pc, "rig.ts", "// profiles\n")
	f.write(w.pc, "mods/a.ts", "export const a = 1;\n")
	f.write(w.pc, "mods/a.conf", "a\n")
	w.build(w.pc)
	w.commit(w.pc, "feat: config in TypeScript")
	w.git(w.pc, "push", "-q", "-u", "origin", "main")
	w.git(base, "clone", "-q", remote, w.mac)
	return w
}

func copyFile(t *testing.T, from, to string) {
	t.Helper()
	src, err := os.Open(from)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = src.Close() }()
	dst, err := os.OpenFile(to, os.O_CREATE|os.O_WRONLY, 0o755)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(dst, src); err != nil {
		t.Fatal(err)
	}
	if err := dst.Close(); err != nil {
		t.Fatal(err)
	}
}

// build writes rig.lock.yaml for the clone's sources, as aqt-rig build would.
func (w *pushWorld) build(repo string) {
	w.t.Helper()
	files := map[string][]byte{}
	for _, file := range []string{"rig.ts", "mods/a.ts"} {
		files[file] = []byte(mustRead(w.t, filepath.Join(repo, filepath.FromSlash(file))))
	}
	evaluated := fmt.Sprintf(`{"profiles": {"main": {"os": %q, "include": ["mods/a.ts#a"]}}, "default": {%q: "main"},
		"modules": {"mods/a.ts#a": {"dir": "mods", "link": {"~/a.conf": "a.conf"}}}}`, w.system, w.system)
	lock, err := config.RenderLock(files, []byte(evaluated))
	if err != nil {
		w.t.Fatal(err)
	}
	w.f.write(repo, config.LockFile, string(lock))
}

func (w *pushWorld) git(dir string, args ...string) string {
	w.t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		w.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (w *pushWorld) commit(repo, message string) {
	w.t.Helper()
	w.git(repo, "add", "-A")
	w.git(repo, "commit", "-qm", message)
}

// push pushes the clone's main and says whether git took it; what git and the hook printed is in
// lastPush.
func (w *pushWorld) push(repo string, args ...string) bool {
	w.t.Helper()
	out, err := exec.Command("git", append([]string{"-C", repo, "push", "origin", "main"}, args...)...).CombinedOutput()
	w.lastPush = string(out)
	return err == nil
}

// apply runs a real apply on the clone, which sets up its hook.
func (w *pushWorld) apply(repo string) string {
	w.t.Helper()
	return w.f.expect(0, "--repo", repo, "apply")
}

func TestThePrePushHookRefusesAStaleLockFileAndPassesAFreshOne(t *testing.T) {
	w := newPushWorld(t)
	if out := w.apply(w.pc); !strings.Contains(out, "installed") || !strings.Contains(mustRead(t, filepath.Join(w.pc, ".git", "hooks", "pre-push")), `aqt-rig hook pre-push "$@"`) {
		t.Fatalf("apply did not install the hook:\n%s", out)
	}
	w.f.write(w.pc, "mods/a.ts", "export const a = 2;\n")
	w.commit(w.pc, "feat: a without a build")
	stale := w.git(w.pc, "rev-parse", "--short=7", "HEAD")
	want := "aqt-rig: refused the push of refs/heads/main: rig.lock.yaml at " + stale + " is stale (mods/a.ts changed since it was generated), and the push changes mods/a.ts; run aqt-rig build, commit rig.lock.yaml, and push again"
	if w.push(w.pc) || !strings.Contains(w.lastPush, want) {
		t.Errorf("a stale lock file is refused:\n%s", w.lastPush)
	}
	w.build(w.pc)
	w.commit(w.pc, "chore: build")
	if !w.push(w.pc) {
		t.Errorf("a fresh lock file passes:\n%s", w.lastPush)
	}
}

// An input the pushed commit has as a link is stale, even when the link's target text is the
// content the lock file hashed.
func TestThePrePushHookRefusesAnInputThatBecameALink(t *testing.T) {
	w := newPushWorld(t)
	w.apply(w.pc)
	blob := w.git(w.pc, "hash-object", "-w", "mods/a.ts")
	w.git(w.pc, "update-index", "--cacheinfo", "120000,"+blob+",mods/a.ts")
	w.git(w.pc, "commit", "-qm", "chore: mods/a.ts as a link")
	if w.push(w.pc) || !strings.Contains(w.lastPush, "is stale (mods/a.ts changed since it was generated)") {
		t.Errorf("a push whose input became a link:\n%s", w.lastPush)
	}
}

func TestASkillsOnlyPushPassesWithAStaleLockFileInHistory(t *testing.T) {
	w := newPushWorld(t)
	w.f.write(w.pc, "mods/a.ts", "export const a = 3;\n")
	w.commit(w.pc, "feat: a without a build")
	if !w.push(w.pc, "--no-verify") {
		t.Fatalf("push: %s", w.lastPush)
	}
	w.git(w.mac, "pull", "-q", "--ff-only")
	w.f.write(w.mac, "common/agents/skills/review/SKILL.md", "# review\n")
	out := w.f.expect(0, "--repo", w.mac, "sync")
	if !strings.Contains(out, "installed") || !strings.Contains(out, "pushed 1 commit of own skills") {
		t.Errorf("sync's push of own skills over a stale lock file:\n%s", out)
	}
}

func TestAPushGoesAheadWhenAqtRigIsNotOnPath(t *testing.T) {
	w := newPushWorld(t)
	w.apply(w.pc)
	w.f.write(w.pc, "mods/a.ts", "export const a = 4;\n")
	w.commit(w.pc, "feat: a without a build")
	t.Setenv("PATH", w.gitOnly)
	if !w.push(w.pc) || !strings.Contains(w.lastPush, "aqt-rig: not on PATH, so this push goes ahead without a check of rig.lock.yaml") {
		t.Errorf("push without aqt-rig:\n%s", w.lastPush)
	}
}

func TestAnOwnersPrePushHookStaysAndTurningTheSettingOffRemovesOnlyOurs(t *testing.T) {
	w := newPushWorld(t)
	own := "#!/bin/sh\necho mine\n"
	w.f.write(w.mac, ".git/hooks/pre-push", own)
	out := w.apply(w.mac)
	if !strings.Contains(out, `pre-push is not aqt-rig's, so it stays; to check pushes, add this line to it before anything reads standard input: aqt-rig hook pre-push "$@" || exit 1`) {
		t.Errorf("apply with the owner's hook:\n%s", out)
	}
	if mustRead(t, filepath.Join(w.mac, ".git", "hooks", "pre-push")) != own {
		t.Error("apply changed the owner's hook")
	}
	w.f.write(w.mac, "rig.yaml", "config: ts\nsync: {quiet: 0s}\n")
	w.apply(w.mac)
	if mustRead(t, filepath.Join(w.mac, ".git", "hooks", "pre-push")) != own {
		t.Error("turning the setting off removed the owner's hook")
	}
	w.apply(w.pc)
	w.f.write(w.pc, "rig.yaml", "config: ts\nsync: {quiet: 0s}\n")
	if out := w.apply(w.pc); !strings.Contains(out, "removed aqt-rig's") {
		t.Errorf("turning the setting off:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(w.pc, ".git", "hooks", "pre-push")); err == nil {
		t.Error("aqt-rig's hook stayed after the setting went off")
	}
}
