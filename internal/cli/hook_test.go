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
	"time"

	"github.com/Aquitano/aqt-rig/internal/cli"
	"github.com/Aquitano/aqt-rig/internal/command"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/rigtest"
	"github.com/Aquitano/aqt-rig/internal/rigts"
)

// asBinary makes the test binary run as aqt-rig, so a git hook can start it from PATH.
const asBinary = "AQT_RIG_TEST_AS_BINARY"

// TestMain is also the child that evaluates rig.ts, since a build starts this test binary again.
// Signing is required but impossible, as on a timer without a key agent, so any commit aqt-rig
// makes proves it needs no key.
func TestMain(m *testing.M) {
	code, child := rigts.Child(os.Args[1:], os.Stdin, os.Stdout, os.Stderr)
	switch {
	case child:
	case os.Getenv(asBinary) == "1":
		code = cli.Run(context.Background(), os.Args[1:], cli.Terminal(cli.Version(cli.Build{})))
	default:
		code = rigtest.Run(m, "[commit]\n\tgpgsign = true\n[gpg]\n\tprogram = false\n")
	}
	os.Exit(code) //nolint:forbidigo // A test binary has no main to return the code to.
}

// pushWorld is a repo in a bare remote and two clones, and the PATH a push runs with, which holds
// this test binary as aqt-rig ahead of every other.
type pushWorld struct {
	t        *testing.T
	f        *fixture
	pc, mac  string
	path     string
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
	// A link saves a copy of the test binary per test, and a file written here could still be open
	// for writing in a process another test forked, which Linux then refuses to start. Windows may
	// not let the test remove a link to a program that is running, so it gets the copy.
	if runtime.GOOS == "windows" || os.Link(exe, filepath.Join(bin, name)) != nil {
		copyFile(t, exe, filepath.Join(bin, name))
	}
	w := &pushWorld{t: t, f: f, path: bin + string(os.PathListSeparator) + os.Getenv("PATH")}

	base := t.TempDir()
	remote := filepath.Join(base, "remote.git")
	w.pc, w.mac = filepath.Join(base, "pc"), filepath.Join(base, "mac")
	w.f.git(base, "init", "-q", "--bare", "-b", "main", remote)
	w.f.git(base, "clone", "-q", remote, w.pc)
	f.write(w.pc, "rig.yaml", "")
	f.write(w.pc, ".gitignore", ".rig/\n")
	f.write(w.pc, "rig.ts", fmt.Sprintf(`import { profile, rig } from "aqt-rig";
import { a } from "./mods/a.ts";

export default rig({ profiles: { main: profile(%q, (m) => { a(m); }) }, default: { %s: "main" } });
`, system, system))
	f.write(w.pc, "mods/a.ts", moduleA)
	f.write(w.pc, "mods/a.conf", "a\n")
	w.commit(w.pc, "feat: config in TypeScript")
	w.f.git(w.pc, "push", "-q", "-u", "origin", "main")
	w.f.git(base, "clone", "-q", remote, w.mac)
	return w
}

// withoutAqtRig is a PATH without the folders that hold an aqt-rig, the passing one rigtest.Run puts
// first included.
func withoutAqtRig(path string) string {
	var kept []string
	for _, dir := range filepath.SplitList(path) {
		if _, err := exec.LookPath(filepath.Join(dir, "aqt-rig")); err != nil {
			kept = append(kept, dir)
		}
	}
	return strings.Join(kept, string(os.PathListSeparator))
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
var (
	moduleA  = moduleWith(`m.link("~/a.conf", "mods/a.conf");`)
	throwing = "throw new Error(\"not yet\");\n"
)

// moduleWith is mods/a.ts with the calls of module a, one per line from line 4.
func moduleWith(calls ...string) string {
	return "import type { Machine } from \"aqt-rig\";\n\nexport function a(m: Machine) {\n  " + strings.Join(calls, "\n  ") + "\n}\n"
}

func (w *pushWorld) commit(repo, message string) {
	w.t.Helper()
	w.f.git(repo, "add", "-A")
	w.f.git(repo, "commit", "-qm", message)
}

// push pushes the clone's main and says whether git took it; what git and the hook printed is in
// lastPush.
func (w *pushWorld) push(repo string, args ...string) bool {
	w.t.Helper()
	cmd := exec.Command("git", append([]string{"-C", repo, "push", "origin", "main"}, args...)...)
	cmd.Env = command.WithEnv(os.Environ(), map[string]string{"PATH": w.path, asBinary: "1"})
	out, err := cmd.CombinedOutput()
	w.lastPush = string(out)
	return err == nil
}

// apply runs a real apply on the clone, which sets up its hook.
func (w *pushWorld) apply(repo string) string {
	w.t.Helper()
	return w.f.expect(0, "--repo", repo, "apply")
}

func TestThePrePushHookRefusesACommitWhoseRigTSThrows(t *testing.T) {
	t.Parallel()
	w := newPushWorld(t)
	if out := w.apply(w.pc); !strings.Contains(out, "installed") || !strings.Contains(mustRead(t, filepath.Join(w.pc, ".git", "hooks", "pre-push")), `aqt-rig hook pre-push "$@"`) {
		t.Fatalf("apply did not install the hook:\n%s", out)
	}
	w.f.write(w.pc, "mods/a.ts", throwing)
	w.commit(w.pc, "feat: a module that throws")
	commit := w.f.git(w.pc, "rev-parse", "--short=7", "HEAD")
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

// Each push the hook refuses, from a clone of its own: change commits it and returns what the
// refusal says.
func TestThePrePushHookRefuses(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name   string
		change func(w *pushWorld) (says []string)
	}{
		{"a config that builds but that every machine's sync would refuse", func(w *pushWorld) []string {
			w.f.write(w.pc, "mods/a.ts", moduleWith(`m.link("~/a.conf", "mods/a.cnf");`, `m.text("~/a.conf", "a\\n");`))
			w.commit(w.pc, "feat: a module with typos")
			return []string{"aqt-rig: refused the push of refs/heads/main: the config at " + w.f.git(w.pc, "rev-parse", "--short=7", "HEAD") + " has problems:\n" +
				"mods/a.ts:4: link ~/a.conf: mods/a.cnf does not exist; did you mean mods/a.conf?\n" +
				"mods/a.ts:5: file ~/a.conf: is also a link at mods/a.ts:4; make it a link or a file\n"}
		}},
		{"a misspelt skill name in a module the build reads", func(w *pushWorld) []string {
			w.f.write(w.pc, "common/agents/skills/review/SKILL.md", "# review\n")
			w.f.write(w.pc, "mods/a.ts", moduleWith(`m.link("~/a.conf", "mods/a.conf");`, `m.skills("~/.claude/skills", "common/agents/skills", { exclude: ["reviwe"] });`))
			w.commit(w.pc, "feat: skills with a typo")
			return []string{"mods/a.ts:5: skills: exclude: reviwe is not a skill in common/agents/skills; did you mean review?"}
		}},
		{"a deleted source, which changes no file the build reads but breaks the config", func(w *pushWorld) []string {
			w.f.git(w.pc, "rm", "-q", "mods/a.conf")
			w.f.git(w.pc, "commit", "-qm", "chore: drop a.conf")
			return []string{"link ~/a.conf: mods/a.conf does not exist"}
		}},
		{"a rig.yaml that is a link, which no machine reads, whatever it points at", func(w *pushWorld) []string {
			w.f.write(w.pc, "bad-rig.yaml", "bogus: 1\n")
			w.f.git(w.pc, "add", "bad-rig.yaml")
			w.f.git(w.pc, "update-index", "--cacheinfo", "120000,"+w.linkBlob("bad-rig.yaml")+",rig.yaml")
			w.f.git(w.pc, "commit", "-qm", "chore: rig.yaml as a link")
			return []string{"refused the push of refs/heads/main: rig.yaml at " + w.f.git(w.pc, "rev-parse", "--short=7", "HEAD") + " is a link, where aqt-rig reads a file"}
		}},
		{"a pushed commit that does not build, though a fix nobody committed does", func(w *pushWorld) []string {
			w.f.write(w.pc, "mods/a.ts", throwing)
			w.commit(w.pc, "feat: a module that throws")
			w.f.write(w.pc, "mods/a.ts", moduleA)
			return []string{"does not build"}
		}},
		{"a shared value that sync() does not allow, alone in its commit", func(w *pushWorld) []string {
			w.f.write(w.pc, "mods/a.ts", strings.Replace(moduleWith(`m.link("~/a.conf", "mods/a.conf");`, `m.json("~/app.json", { theme: sync("dark", ["dark", "light"]) });`), "import type { Machine }", "import { sync, type Machine }", 1))
			w.commit(w.pc, "feat: share the theme")
			if !w.push(w.pc) {
				w.t.Fatalf("the module that shares the theme is refused:\n%s", w.lastPush)
			}
			file := config.PreferenceFile("~/app.json", []string{"theme"})
			w.f.write(w.pc, file, `{"target": "~/app.json", "key": ["theme"], "value": "dim"}`)
			w.commit(w.pc, "chore(settings): a theme sync() does not allow")
			return []string{file + `: is the shared value of theme in file ~/app.json at mods/a.ts:5, and holds "dim", which sync() there does not allow`}
		}},
		{"a folder where a shared value's file belongs", func(w *pushWorld) []string {
			w.f.write(w.pc, "mods/a.ts", strings.Replace(moduleWith(`m.link("~/a.conf", "mods/a.conf");`, `m.json("~/app.json", { theme: sync("dark", ["dark", "light"]) });`), "import type { Machine }", "import { sync, type Machine }", 1))
			w.commit(w.pc, "feat: share the theme")
			if !w.push(w.pc) {
				w.t.Fatalf("the module that shares the theme is refused:\n%s", w.lastPush)
			}
			file := config.PreferenceFile("~/app.json", []string{"theme"})
			w.f.write(w.pc, file+"/README.txt", "not a value\n")
			w.commit(w.pc, "chore: a folder at the theme's file")
			return []string{file + `: is the shared value of theme in file ~/app.json at mods/a.ts:5, and is no file`}
		}},
		{"a rig.yaml that does not parse, which stops every machine that pulls it", func(w *pushWorld) []string {
			w.f.write(w.pc, "rig.yaml", "sync: [\n")
			w.commit(w.pc, "chore: a rig.yaml that does not parse")
			return []string{"rig.yaml at", "does not parse"}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			w := newPushWorld(t)
			w.apply(w.pc)
			says := c.change(w)
			if w.push(w.pc) {
				t.Errorf("the push went through:\n%s", w.lastPush)
			}
			for _, want := range says {
				if !strings.Contains(w.lastPush, want) {
					t.Errorf("the refusal does not say %q:\n%s", want, w.lastPush)
				}
			}
		})
	}
}

// The hook follows a link in the commit as a clone would, and a submodule is the empty folder a
// clone leaves for it.
func TestThePrePushHookFollowsLinksAndSubmodulesAsAClone(t *testing.T) {
	t.Parallel()
	w := newPushWorld(t)
	w.apply(w.pc)
	w.f.git(w.pc, "update-index", "--cacheinfo", "120000,"+w.linkBlob("missing.conf")+",mods/a.conf")
	w.f.git(w.pc, "commit", "-qm", "chore: a.conf as a link to nothing")
	if w.push(w.pc) || !strings.Contains(w.lastPush, "link ~/a.conf: mods/a.conf does not exist") {
		t.Errorf("a link to nothing as a source is refused:\n%s", w.lastPush)
	}
	w.f.write(w.pc, "mods/b.conf", "b\n")
	w.f.git(w.pc, "add", "mods/b.conf")
	w.f.git(w.pc, "update-index", "--cacheinfo", "120000,"+w.linkBlob("b.conf")+",mods/a.conf")
	w.f.git(w.pc, "commit", "-qm", "chore: a.conf as a link to b.conf")
	if !w.push(w.pc) {
		t.Errorf("a link to a file as a source passes:\n%s", w.lastPush)
	}
	// Each target is the only change of its push, and a Linux checkout cannot resolve it.
	for _, target := range []string{"missing.conf", "missing-dir/../b.conf", "b.conf/"} {
		w.f.git(w.pc, "update-index", "--cacheinfo", "120000,"+w.linkBlob(target)+",mods/a.conf")
		w.f.git(w.pc, "commit", "-qm", "chore: a.conf as a link to "+target)
		if w.push(w.pc) || !strings.Contains(w.lastPush, "link ~/a.conf: mods/a.conf does not exist") {
			t.Errorf("a link pointed at %s is refused:\n%s", target, w.lastPush)
		}
		w.f.git(w.pc, "reset", "-q", "--soft", "HEAD~1")
	}
	w.f.git(w.pc, "update-index", "--cacheinfo", "120000,"+w.linkBlob("b.conf")+",mods/a.conf")
	w.f.git(w.pc, "update-index", "--add", "--cacheinfo", "160000,"+w.f.git(w.pc, "rev-parse", "HEAD")+",mods/sub")
	w.f.write(w.pc, "mods/a.ts", moduleWith(`m.link("~/a.conf", "mods/a.conf");`, `m.link("~/sub", "mods/sub");`))
	w.f.git(w.pc, "add", "mods/a.ts")
	w.f.git(w.pc, "commit", "-qm", "feat: a submodule as a link source")
	if !w.push(w.pc) {
		t.Errorf("a submodule as a link source passes:\n%s", w.lastPush)
	}
}

// A .env.schema that is a folder fails the build whatever it holds, so the hook refuses it.
func TestThePrePushHookRefusesAnEnvSchemaThatIsAFolder(t *testing.T) {
	t.Parallel()
	w := newPushWorld(t)
	w.apply(w.pc)
	w.f.git(w.pc, "update-index", "--add", "--cacheinfo", "120000,"+w.linkBlob("mods/a.conf")+",.env.schema/link")
	w.f.git(w.pc, "commit", "-qm", "chore: .env.schema as a folder")
	if w.push(w.pc) || !strings.Contains(w.lastPush, ".env.schema at ") || !strings.Contains(w.lastPush, " is a folder, where aqt-rig reads a file") {
		t.Errorf("a .env.schema folder that holds only a link is refused:\n%s", w.lastPush)
	}
	w.f.git(w.pc, "rm", "-q", "rig.yaml")
	w.f.git(w.pc, "commit", "-qm", "chore: no longer a config repo")
	if !w.push(w.pc) {
		t.Errorf("a commit without rig.yaml passes, whatever .env.schema is:\n%s", w.lastPush)
	}
}

// The hook takes git's names as they are: a name Windows reserves, and a link whose name holds a
// line break, are sources like any other.
func TestThePrePushHookTakesGitNamesAsTheyAre(t *testing.T) {
	t.Parallel()
	w := newPushWorld(t)
	w.apply(w.pc)
	// Git for Windows refuses a name that Windows cannot hold unless core.protectNTFS is off.
	w.f.git(w.pc, "config", "core.protectNTFS", "false")
	w.f.git(w.pc, "update-index", "--add", "--cacheinfo", "100644,"+w.f.git(w.pc, "hash-object", "-w", "mods/a.conf")+",mods/aux")
	w.f.git(w.pc, "update-index", "--add", "--cacheinfo", "120000,"+w.linkBlob("a.conf")+",mods/a\nb.conf")
	w.f.write(w.pc, "mods/a.ts", moduleWith(`m.link("~/a.conf", "mods/a.conf");`, `m.link("~/aux", "mods/aux");`, `m.link("~/nl", "mods/a\nb.conf");`))
	w.f.git(w.pc, "add", "mods/a.ts")
	w.f.git(w.pc, "commit", "-qm", "feat: sources with odd names")
	if !w.push(w.pc) {
		t.Errorf("sources with names Windows reserves or with a line break pass:\n%s", w.lastPush)
	}
}

// linkBlob stores target as the content of a link and returns its object name.
func (w *pushWorld) linkBlob(target string) string {
	w.t.Helper()
	dir := w.t.TempDir()
	w.f.write(dir, "target", target)
	return w.f.git(w.pc, "hash-object", "-w", filepath.Join(dir, "target"))
}

// Links in the pushed commit are not written for the build: one rig.ts never imports passes, and
// an import through one is refused.
func TestThePrePushHookBuildsWithoutTheLinksInTheCommit(t *testing.T) {
	t.Parallel()
	w := newPushWorld(t)
	w.apply(w.pc)
	blob := w.f.git(w.pc, "hash-object", "-w", "mods/a.ts")
	w.f.git(w.pc, "update-index", "--add", "--cacheinfo", "120000,"+blob+",mods/b.ts")
	w.f.git(w.pc, "commit", "-qm", "chore: mods/b.ts as a link")
	if !w.push(w.pc) {
		t.Errorf("a push of a link rig.ts never imports:\n%s", w.lastPush)
	}
	w.f.git(w.pc, "update-index", "--cacheinfo", "120000,"+blob+",mods/a.ts")
	w.f.git(w.pc, "commit", "-qm", "chore: mods/a.ts as a link")
	if w.push(w.pc) || !strings.Contains(w.lastPush, "does not build") || !strings.Contains(w.lastPush, "mods/a.ts") {
		t.Errorf("a push of a link rig.ts imports:\n%s", w.lastPush)
	}
}

// The hook writes only the files the build reads, so one it never reads cannot fail the push, even
// with a name no folder can hold, and a $rig.tsx, which fails the build, counts as one it reads.
func TestThePrePushHookWritesOnlyWhatTheBuildReads(t *testing.T) {
	t.Parallel()
	w := newPushWorld(t)
	w.apply(w.pc)
	blob := w.f.git(w.pc, "hash-object", "-w", "mods/a.conf")
	// Git for Windows refuses a name that Windows cannot hold unless core.protectNTFS is off.
	w.f.git(w.pc, "config", "core.protectNTFS", "false")
	w.f.git(w.pc, "update-index", "--add", "--cacheinfo", "100644,"+blob+",notes/a\nb.md")
	w.f.write(w.pc, "mods/a.ts", moduleA+"// changed\n")
	w.f.git(w.pc, "add", "mods/a.ts")
	w.f.git(w.pc, "commit", "-qm", "feat: a module and a note")
	if !w.push(w.pc) {
		t.Errorf("a push with a file the build never reads:\n%s", w.lastPush)
	}
}

// A push of skills alone, as sync makes one, changes no file the build reads, so it passes without
// a build, also over a rig.ts that does not build.
func TestASkillsOnlyPushPassesOverARigTSThatDoesNotBuild(t *testing.T) {
	t.Parallel()
	w := newPushWorld(t)
	if out := w.apply(w.mac); !strings.Contains(out, "installed") {
		t.Fatalf("apply did not install the hook:\n%s", out)
	}
	w.f.write(w.pc, "mods/a.ts", throwing)
	w.commit(w.pc, "feat: a module that throws")
	if !w.push(w.pc, "--no-verify") {
		t.Fatalf("push: %s", w.lastPush)
	}
	w.f.git(w.mac, "pull", "-q", "--ff-only")
	w.f.write(w.mac, "common/agents/skills/review/SKILL.md", "# review\n")
	w.f.write(w.mac, "common/agents/skills/review/agents/openai.yaml", "interface:\n  display_name: Review\n")
	w.f.write(w.mac, "common/agents/skills/review/scripts/run.ts", "export {};\n")
	w.commit(w.mac, "chore(skills): sync review from mac")
	if !w.push(w.mac) {
		t.Errorf("a push of skills alone over a rig.ts that does not build:\n%s", w.lastPush)
	}
}

// Sync's push of a skill it deleted goes out through the hook while an exclude still names the
// skill, which validate reports.
func TestSyncPushesTheDeletionOfASkillAnExcludeStillNames(t *testing.T) {
	w := newPushWorld(t)
	w.f.write(w.pc, "mods/a.ts", moduleWith(`m.link("~/a.conf", "mods/a.conf");`, `m.skills("~/.claude/skills", "common/agents/skills", { exclude: ["review"] });`))
	w.f.write(w.pc, "common/agents/skills/review/SKILL.md", "# review\n")
	w.f.write(w.pc, "common/agents/skills/pdf/SKILL.md", "# pdf\n")
	w.commit(w.pc, "feat: skills")
	w.apply(w.pc)
	if !w.push(w.pc) {
		t.Fatalf("push: %s", w.lastPush)
	}
	w.f.git(w.mac, "pull", "-q", "--ff-only")
	skills := filepath.Join(w.mac, "common", "agents", "skills")
	if err := os.RemoveAll(filepath.Join(skills, "review")); err != nil {
		t.Fatal(err)
	}
	// Sync dates the deletion by the folder that held the skill, and commits it once that is past
	// the quiet period.
	quiet := time.Now().Add(-time.Hour)
	if err := os.Chtimes(skills, quiet, quiet); err != nil {
		t.Fatal(err)
	}
	// sync pushes with this process's environment, so the hook finds aqt-rig only on its PATH.
	t.Setenv("PATH", w.path)
	t.Setenv(asBinary, "1")
	w.f.run("--repo", w.mac, "sync")
	if out := w.f.out.String(); !strings.Contains(out, "installed") || !strings.Contains(out, "pushed 1 commit of own skills") {
		t.Errorf("sync's push of a deleted skill:\n%s%s", out, w.f.err.String())
	}
	w.f.git(w.pc, "fetch", "-q")
	if listed := w.f.git(w.pc, "ls-tree", "-r", "--name-only", "origin/main", "common/agents/skills"); strings.Contains(listed, "review") || !strings.Contains(listed, "pdf") {
		t.Errorf("the remote holds these skills after the sync:\n%s", listed)
	}
	if code := w.f.run("--repo", w.mac, "validate"); code != 1 || !strings.Contains(w.f.out.String(), "skills: exclude: review is not a skill in common/agents/skills") {
		t.Errorf("validate after the deletion: exit %d\n%s", code, w.f.out.String())
	}
}

// A push that deletes the last skill of a from folder leaves the folder out of every clone, whose
// apply would then fail on it, so the hook refuses it; a .gitkeep keeps the folder.
func TestThePrePushHookRefusesAPushThatDeletesAFolderOfSkills(t *testing.T) {
	t.Parallel()
	w := newPushWorld(t)
	w.f.write(w.pc, "mods/a.ts", moduleWith(`m.link("~/a.conf", "mods/a.conf");`, `m.skills("~/.claude/skills", "shared/skills");`))
	w.f.write(w.pc, "shared/skills/review/SKILL.md", "# review\n")
	w.commit(w.pc, "feat: shared skills")
	w.apply(w.pc)
	if !w.push(w.pc) {
		t.Fatalf("push of the skills: %s", w.lastPush)
	}
	w.f.git(w.pc, "rm", "-q", "-r", "shared/skills/review")
	w.commit(w.pc, "chore(skills): drop review")
	if w.push(w.pc) || !strings.Contains(w.lastPush, "skills: from: shared/skills does not exist; to keep a folder without skills, add shared/skills/.gitkeep") {
		t.Errorf("a push that deletes the folder of skills:\n%s", w.lastPush)
	}
	w.f.write(w.pc, "shared/skills/.gitkeep", "")
	w.commit(w.pc, "chore(skills): keep the folder")
	if !w.push(w.pc) {
		t.Errorf("a push that keeps the folder with .gitkeep:\n%s", w.lastPush)
	}
}

func TestAPushGoesAheadWhenAqtRigIsNotOnPath(t *testing.T) {
	t.Parallel()
	w := newPushWorld(t)
	w.apply(w.pc)
	w.f.write(w.pc, "mods/a.ts", throwing)
	w.commit(w.pc, "feat: a module that throws")
	w.path = withoutAqtRig(os.Getenv("PATH"))
	if !w.push(w.pc) || !strings.Contains(w.lastPush, "aqt-rig: not on PATH, so this push goes ahead without a check of rig.ts") {
		t.Errorf("push without aqt-rig:\n%s", w.lastPush)
	}
}

func TestAnOwnersPrePushHookStays(t *testing.T) {
	t.Parallel()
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
}

func TestPrePushChecksTheCommittedDataEvenWhenOnlyTheDataChanged(t *testing.T) {
	t.Parallel()
	w := newPushWorld(t)
	w.apply(w.pc)
	w.f.write(w.pc, "mods/a.ts", "import prefs from \"./prefs.toml\";\n"+moduleWith(`m.text("~/test", prefs.theme);`))
	w.f.write(w.pc, "mods/prefs.toml", "theme = 'dark'\n")
	w.commit(w.pc, "feat: import preferences")
	if !w.push(w.pc) {
		t.Fatal(w.lastPush)
	}
	w.f.write(w.pc, "mods/prefs.toml", "theme = !\n")
	w.commit(w.pc, "test: break preferences")
	w.f.write(w.pc, "mods/prefs.toml", "theme = 'dark'\n")
	if w.push(w.pc) || !strings.Contains(w.lastPush, "mods/prefs.toml:1") {
		t.Errorf("the push should fail on the committed TOML:\n%s", w.lastPush)
	}
}
