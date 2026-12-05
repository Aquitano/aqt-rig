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
	code, child := rigts.Child(os.Args[1:], os.Stdout, os.Stderr)
	switch {
	case child:
	case os.Getenv(asBinary) == "1":
		code = cli.Run(context.Background(), os.Args[1:], cli.Terminal(cli.Version(cli.Build{})))
	default:
		code = m.Run()
	}
	os.Exit(code) //nolint:forbidigo // A test binary has no main to return the code to.
}

// pushWorld is a repo with hooks.pre-push on, in a bare remote and two clones, and a
// PATH that holds git and this test binary as aqt-rig, and no other aqt-rig.
type pushWorld struct {
	t        *testing.T
	f        *fixture
	pc, mac  string
	gitOnly  string
	withRig  string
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
	w := &pushWorld{t: t, f: f, gitOnly: strings.Join(path, string(os.PathListSeparator))}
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
	f.write(w.pc, "rig.yaml", "hooks: {pre-push: true}\nsync: {quiet: 0s}\n")
	f.write(w.pc, ".gitignore", ".rig/\n")
	f.write(w.pc, "rig.ts", fmt.Sprintf(`import { rig } from "./$rig.ts";
import { a } from "./mods/a.ts";

export default rig({ profiles: { main: { os: %q, use: [a] } }, default: { %s: "main" } });
`, system, system))
	f.write(w.pc, "mods/a.ts", moduleA)
	f.write(w.pc, "mods/a.conf", "a\n")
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

// moduleA is a module that builds, and throwing one that does not.
const (
	moduleA  = "import { module } from \"./$rig.ts\";\n\nexport const a = module(import.meta, { link: { \"~/a.conf\": \"a.conf\" } });\n"
	throwing = "throw new Error(\"not yet\");\n"
)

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

func TestThePrePushHookRefusesACommitWhoseRigTSThrows(t *testing.T) {
	w := newPushWorld(t)
	if out := w.apply(w.pc); !strings.Contains(out, "installed") || !strings.Contains(mustRead(t, filepath.Join(w.pc, ".git", "hooks", "pre-push")), `aqt-rig hook pre-push "$@"`) {
		t.Fatalf("apply did not install the hook:\n%s", out)
	}
	w.f.write(w.pc, "mods/a.ts", throwing)
	w.commit(w.pc, "feat: a module that throws")
	commit := w.git(w.pc, "rev-parse", "--short=7", "HEAD")
	want := "aqt-rig: refused the push of refs/heads/main: rig.ts at " + commit + " does not build: could not run rig.ts:\nError: not yet at mods/a.ts:1:7\n"
	if w.push(w.pc) || !strings.Contains(w.lastPush, want) || strings.Contains(w.lastPush, "aqt-rig-pre-push") {
		t.Errorf("a rig.ts that throws is refused:\n%s", w.lastPush)
	}
	w.f.write(w.pc, "mods/a.ts", moduleA)
	w.commit(w.pc, "fix: a module that builds")
	if !w.push(w.pc) {
		t.Errorf("a rig.ts that builds passes:\n%s", w.lastPush)
	}
}

// A config that builds but that every machine's sync would refuse is refused too.
func TestThePrePushHookRefusesAConfigWithProblems(t *testing.T) {
	w := newPushWorld(t)
	w.apply(w.pc)
	w.f.write(w.pc, "mods/a.ts", strings.Replace(moduleA, `{ link: { "~/a.conf": "a.conf" } }`, `{ instal: [], link: { "~/a.conf": "a.cnf" } }`, 1))
	w.commit(w.pc, "feat: a module with typos")
	commit := w.git(w.pc, "rev-parse", "--short=7", "HEAD")
	want := "aqt-rig: refused the push of refs/heads/main: the config at " + commit + " has problems:\n" +
		"mods/a.ts:3: module mods/a.ts#a: link: ~/a.conf: a.cnf does not exist; did you mean a.conf?\n" +
		"mods/a.ts:3: module mods/a.ts#a: unknown key instal; did you mean install?\n"
	if w.push(w.pc) || !strings.Contains(w.lastPush, want) {
		t.Errorf("a config with problems is refused:\n%s", w.lastPush)
	}
}

// A push that deletes a source changes no file the build reads, but breaks the config all the same.
func TestThePrePushHookChecksAPushThatDeletesASource(t *testing.T) {
	w := newPushWorld(t)
	w.apply(w.pc)
	w.git(w.pc, "rm", "-q", "mods/a.conf")
	w.git(w.pc, "commit", "-qm", "chore: drop a.conf")
	if w.push(w.pc) || !strings.Contains(w.lastPush, "link: ~/a.conf: a.conf does not exist") {
		t.Errorf("a push that deletes a source is refused:\n%s", w.lastPush)
	}
}

// The hook follows a link in the commit as a clone would, and a submodule is the empty folder a
// clone leaves for it.
func TestThePrePushHookFollowsLinksAndSubmodulesAsAClone(t *testing.T) {
	w := newPushWorld(t)
	w.apply(w.pc)
	w.git(w.pc, "update-index", "--cacheinfo", "120000,"+w.linkBlob("missing.conf")+",mods/a.conf")
	w.git(w.pc, "commit", "-qm", "chore: a.conf as a link to nothing")
	if w.push(w.pc) || !strings.Contains(w.lastPush, "link: ~/a.conf: a.conf does not exist") {
		t.Errorf("a link to nothing as a source is refused:\n%s", w.lastPush)
	}
	w.f.write(w.pc, "mods/b.conf", "b\n")
	w.git(w.pc, "add", "mods/b.conf")
	w.git(w.pc, "update-index", "--cacheinfo", "120000,"+w.linkBlob("b.conf")+",mods/a.conf")
	w.git(w.pc, "commit", "-qm", "chore: a.conf as a link to b.conf")
	if !w.push(w.pc) {
		t.Errorf("a link to a file as a source passes:\n%s", w.lastPush)
	}
	// Each target is the only change of its push, and a Linux checkout cannot resolve it.
	for _, target := range []string{"missing.conf", "missing-dir/../b.conf", "b.conf/"} {
		w.git(w.pc, "update-index", "--cacheinfo", "120000,"+w.linkBlob(target)+",mods/a.conf")
		w.git(w.pc, "commit", "-qm", "chore: a.conf as a link to "+target)
		if w.push(w.pc) || !strings.Contains(w.lastPush, "link: ~/a.conf: a.conf does not exist") {
			t.Errorf("a link pointed at %s is refused:\n%s", target, w.lastPush)
		}
		w.git(w.pc, "reset", "-q", "--soft", "HEAD~1")
	}
	w.git(w.pc, "update-index", "--cacheinfo", "120000,"+w.linkBlob("b.conf")+",mods/a.conf")
	w.git(w.pc, "update-index", "--add", "--cacheinfo", "160000,"+w.git(w.pc, "rev-parse", "HEAD")+",mods/sub")
	w.f.write(w.pc, "mods/a.ts", strings.Replace(moduleA, `{ link: { "~/a.conf": "a.conf" } }`, `{ link: { "~/a.conf": "a.conf" }, generate: { "~/sub": "sub" } }`, 1))
	w.git(w.pc, "add", "mods/a.ts")
	w.git(w.pc, "commit", "-qm", "feat: a submodule as a template")
	if w.push(w.pc) || !strings.Contains(w.lastPush, "generate: ~/sub: sub does not exist") {
		t.Errorf("a submodule as a template is refused:\n%s", w.lastPush)
	}
}

// A rig.yaml that is a link is one no machine reads, so the hook refuses it whatever it points at.
func TestThePrePushHookRefusesARigYAMLThatIsNotAFile(t *testing.T) {
	w := newPushWorld(t)
	w.apply(w.pc)
	w.f.write(w.pc, "bad-rig.yaml", "hooks: {pre-push: true}\nbogus: 1\n")
	w.git(w.pc, "add", "bad-rig.yaml")
	w.git(w.pc, "update-index", "--cacheinfo", "120000,"+w.linkBlob("bad-rig.yaml")+",rig.yaml")
	w.git(w.pc, "commit", "-qm", "chore: rig.yaml as a link")
	commit := w.git(w.pc, "rev-parse", "--short=7", "HEAD")
	if w.push(w.pc) || !strings.Contains(w.lastPush, "refused the push of refs/heads/main: rig.yaml at "+commit+" is a link, where aqt-rig reads a file") {
		t.Errorf("a rig.yaml that is a link is refused:\n%s", w.lastPush)
	}
}

// What takes a reserved name fails the build whatever kind of entry it is, so the hook refuses it.
func TestThePrePushHookRefusesAReservedNameOfAnyKind(t *testing.T) {
	w := newPushWorld(t)
	w.apply(w.pc)
	w.f.write(w.pc, "mods/$rig.tsx/marker.txt", "x\n")
	w.git(w.pc, "add", "mods/$rig.tsx/marker.txt")
	w.git(w.pc, "commit", "-qm", "chore: a folder called $rig.tsx")
	if w.push(w.pc) || !strings.Contains(w.lastPush, "mods/$rig.tsx is a file of the repo") {
		t.Errorf("a folder called $rig.tsx is refused:\n%s", w.lastPush)
	}
	w.git(w.pc, "reset", "-q", "--hard", "HEAD~1")
	w.git(w.pc, "update-index", "--add", "--cacheinfo", "120000,"+w.linkBlob("mods/a.conf")+",.env.schema/link")
	w.git(w.pc, "commit", "-qm", "chore: .env.schema as a folder")
	if w.push(w.pc) || !strings.Contains(w.lastPush, ".env.schema at ") || !strings.Contains(w.lastPush, " is a folder, where aqt-rig reads a file") {
		t.Errorf("a .env.schema folder that holds only a link is refused:\n%s", w.lastPush)
	}
	w.git(w.pc, "rm", "-q", "rig.yaml")
	w.git(w.pc, "commit", "-qm", "chore: no longer a config repo")
	if !w.push(w.pc) {
		t.Errorf("a commit without rig.yaml passes, whatever .env.schema is:\n%s", w.lastPush)
	}
}

// The hook takes git's names as they are: a name Windows reserves, and a link whose name holds a
// line break, are sources like any other.
func TestThePrePushHookTakesGitNamesAsTheyAre(t *testing.T) {
	w := newPushWorld(t)
	w.apply(w.pc)
	// Git for Windows refuses a name that Windows cannot hold unless core.protectNTFS is off.
	w.git(w.pc, "config", "core.protectNTFS", "false")
	w.git(w.pc, "update-index", "--add", "--cacheinfo", "100644,"+w.git(w.pc, "hash-object", "-w", "mods/a.conf")+",mods/aux")
	w.git(w.pc, "update-index", "--add", "--cacheinfo", "120000,"+w.linkBlob("a.conf")+",mods/a\nb.conf")
	w.f.write(w.pc, "mods/a.ts", strings.Replace(moduleA, `{ link: { "~/a.conf": "a.conf" } }`, `{ link: { "~/a.conf": "a.conf", "~/aux": "aux", "~/nl": "a\nb.conf" } }`, 1))
	w.git(w.pc, "add", "mods/a.ts")
	w.git(w.pc, "commit", "-qm", "feat: sources with odd names")
	if !w.push(w.pc) {
		t.Errorf("sources with names Windows reserves or with a line break pass:\n%s", w.lastPush)
	}
}

// linkBlob stores target as the content of a link and returns its object name.
func (w *pushWorld) linkBlob(target string) string {
	w.t.Helper()
	dir := w.t.TempDir()
	w.f.write(dir, "target", target)
	return w.git(w.pc, "hash-object", "-w", filepath.Join(dir, "target"))
}

// The hook builds the commit that is pushed, so a fix nobody committed does not let it through.
func TestThePrePushHookBuildsThePushedCommitNotTheWorkingTree(t *testing.T) {
	w := newPushWorld(t)
	w.apply(w.pc)
	w.f.write(w.pc, "mods/a.ts", throwing)
	w.commit(w.pc, "feat: a module that throws")
	w.f.write(w.pc, "mods/a.ts", moduleA)
	if w.push(w.pc) || !strings.Contains(w.lastPush, "does not build") {
		t.Errorf("a push of a commit that does not build, from a working tree that does:\n%s", w.lastPush)
	}
}

// A rig.yaml that does not parse stops every machine that pulls it, so the hook refuses the push.
func TestThePrePushHookRefusesARigYAMLThatDoesNotParse(t *testing.T) {
	w := newPushWorld(t)
	w.apply(w.pc)
	w.f.write(w.pc, "rig.yaml", "sync: [\n")
	w.commit(w.pc, "chore: a rig.yaml that does not parse")
	if w.push(w.pc) || !strings.Contains(w.lastPush, "rig.yaml at") || !strings.Contains(w.lastPush, "does not parse") {
		t.Errorf("a push of a rig.yaml that does not parse:\n%s", w.lastPush)
	}
}

// Links in the pushed commit are not written for the build: one rig.ts never imports passes, and
// an import through one is refused.
func TestThePrePushHookBuildsWithoutTheLinksInTheCommit(t *testing.T) {
	w := newPushWorld(t)
	w.apply(w.pc)
	blob := w.git(w.pc, "hash-object", "-w", "mods/a.ts")
	w.git(w.pc, "update-index", "--add", "--cacheinfo", "120000,"+blob+",mods/b.ts")
	w.git(w.pc, "commit", "-qm", "chore: mods/b.ts as a link")
	if !w.push(w.pc) {
		t.Errorf("a push of a link rig.ts never imports:\n%s", w.lastPush)
	}
	w.git(w.pc, "update-index", "--cacheinfo", "120000,"+blob+",mods/a.ts")
	w.git(w.pc, "commit", "-qm", "chore: mods/a.ts as a link")
	if w.push(w.pc) || !strings.Contains(w.lastPush, "does not build") || !strings.Contains(w.lastPush, "mods/a.ts") {
		t.Errorf("a push of a link rig.ts imports:\n%s", w.lastPush)
	}
}

// The hook writes only the files the build reads, so one it never reads cannot fail the push, even
// with a name no folder can hold, and a $rig.tsx, which fails the build, counts as one it reads.
func TestThePrePushHookWritesOnlyWhatTheBuildReads(t *testing.T) {
	w := newPushWorld(t)
	w.apply(w.pc)
	blob := w.git(w.pc, "hash-object", "-w", "mods/a.conf")
	// Git for Windows refuses a name that Windows cannot hold unless core.protectNTFS is off.
	w.git(w.pc, "config", "core.protectNTFS", "false")
	w.git(w.pc, "update-index", "--add", "--cacheinfo", "100644,"+blob+",notes/a\nb.md")
	w.f.write(w.pc, "mods/a.ts", moduleA+"// changed\n")
	w.git(w.pc, "add", "mods/a.ts")
	w.git(w.pc, "commit", "-qm", "feat: a module and a note")
	if !w.push(w.pc) {
		t.Errorf("a push with a file the build never reads:\n%s", w.lastPush)
	}
	w.f.write(w.pc, "mods/$rig.tsx", "export {};\n")
	w.git(w.pc, "add", "mods/$rig.tsx")
	w.git(w.pc, "commit", "-qm", "feat: a $rig.tsx")
	if w.push(w.pc) || !strings.Contains(w.lastPush, "mods/$rig.tsx is a file of the repo") {
		t.Errorf("a push of a $rig.tsx:\n%s", w.lastPush)
	}
}

// Sync's push of own skills changes no file the build reads, so it passes without a build, also
// over a rig.ts that does not build.
func TestASkillsOnlyPushPassesOverARigTSThatDoesNotBuild(t *testing.T) {
	w := newPushWorld(t)
	w.f.write(w.pc, "mods/a.ts", throwing)
	w.commit(w.pc, "feat: a module that throws")
	if !w.push(w.pc, "--no-verify") {
		t.Fatalf("push: %s", w.lastPush)
	}
	w.git(w.mac, "pull", "-q", "--ff-only")
	w.f.write(w.mac, "common/agents/skills/review/SKILL.md", "# review\n")
	out := w.f.expect(0, "--repo", w.mac, "sync")
	if !strings.Contains(out, "installed") || !strings.Contains(out, "pushed 1 commit of own skills") {
		t.Errorf("sync's push of own skills over a rig.ts that does not build:\n%s", out)
	}
}

func TestAPushGoesAheadWhenAqtRigIsNotOnPath(t *testing.T) {
	w := newPushWorld(t)
	w.apply(w.pc)
	w.f.write(w.pc, "mods/a.ts", throwing)
	w.commit(w.pc, "feat: a module that throws")
	t.Setenv("PATH", w.gitOnly)
	if !w.push(w.pc) || !strings.Contains(w.lastPush, "aqt-rig: not on PATH, so this push goes ahead without a check of rig.ts") {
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
	w.f.write(w.mac, "rig.yaml", "sync: {quiet: 0s}\n")
	w.apply(w.mac)
	if mustRead(t, filepath.Join(w.mac, ".git", "hooks", "pre-push")) != own {
		t.Error("turning the setting off removed the owner's hook")
	}
	w.apply(w.pc)
	w.f.write(w.pc, "rig.yaml", "sync: {quiet: 0s}\n")
	if out := w.apply(w.pc); !strings.Contains(out, "removed aqt-rig's") {
		t.Errorf("turning the setting off:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(w.pc, ".git", "hooks", "pre-push")); err == nil {
		t.Error("aqt-rig's hook stayed after the setting went off")
	}
}
