package sync_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Aquitano/aqt-rig/internal/apply"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/links"
	"github.com/Aquitano/aqt-rig/internal/rigtest"
	"github.com/Aquitano/aqt-rig/internal/state"
	"github.com/Aquitano/aqt-rig/internal/sync"
)

// The scenarios of sim/sim.py, on real git: three machines with their own home folder and
// checkout, and one bare remote, all in a temporary folder.

const (
	quiet    = 10 * time.Minute
	skills   = "common/agents/skills"
	manifest = "common/agents/upstream-skills.json"
	template = "common/settings.template.json"
	ownA     = skills + "/own-a/SKILL.md"
	ownB     = skills + "/own-b/SKILL.md"
	copied   = skills + "/copied/SKILL.md"
)

const settings = `{"model": "opus", "env": {"TIMEOUT": "120000"}, "theme": "dark"}`

type world struct {
	t      *testing.T
	base   string
	remote string
	pc     *machine
	mac    *machine
	devbox *machine
	// clock is the one time every fixture date is counted back from.
	clock  time.Time
	writes int
	// build writes a machine's lock file, as aqt-rig build would from its rig.ts.
	build func(m *machine)
}

type machine struct {
	w     *world
	name  string
	repo  string
	home  string
	lines []string
	// buildFails makes an unattended build of a local lock file fail, as one that runs out of time.
	buildFails bool
	// duringBuild runs while an unattended build of a local lock file is under way.
	duringBuild func()
}

func (w *world) all() []*machine { return []*machine{w.pc, w.mac, w.devbox} }

// TestMain gives the package's tests one git config, set before any of them runs, since a test
// that sets the environment cannot run in parallel. Signing is required but impossible, as on a
// timer without a key agent, so any commit sync makes proves it needs no key.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "aqt-rig-sync-git-")
	if err != nil {
		panic(err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	config := filepath.Join(dir, "gitconfig")
	text := "[user]\n name = sim\n email = sim@example.test\n[init]\n defaultBranch = main\n[core]\n autocrlf = false\n fsmonitor = false\n" +
		"[commit]\n gpgsign = true\n[gpg]\n program = false\n[gc]\n auto = 0\n[maintenance]\n auto = false\n[credential]\n helper =\n"
	if err := os.WriteFile(config, []byte(text), 0o644); err != nil {
		panic(err)
	}
	for name, value := range map[string]string{"GIT_CONFIG_GLOBAL": config, "GIT_CONFIG_NOSYSTEM": "1"} {
		if err := os.Setenv(name, value); err != nil {
			panic(err)
		}
	}
	m.Run()
}

// rigYAML is the world's rig.yaml with more sync settings.
func rigYAML(sync string) string {
	return "sync:\n  branch: main\n" + sync
}

// worldConfig is the world's rig.ts: one profile, main, for this OS.
func worldConfig() rigtest.Config {
	system, _ := config.CurrentOS()
	return rigtest.Config{
		Profiles: map[string]rigtest.Profile{"main": {OS: system, Use: []string{"common"}}},
		Skills:   &rigtest.Skills{Agents: map[string]rigtest.Agent{"agents": {}}},
		Modules: []rigtest.Module{{
			Dir:      "common",
			Install:  []rigtest.Step{{Name: "flaky", Check: `test ! -e "$HOME/FAIL_STEP"`, Run: "exit 1"}},
			Generate: rigtest.Paths{{"~/settings.json", "settings.template.json"}, {"~/gitconfig", "gitconfig.template"}},
		}},
	}
}

// setup makes a world in a folder of its own, so the test runs in parallel with the others.
func setup(t *testing.T) *world {
	t.Helper()
	t.Parallel()
	base := links.Canonical(t.TempDir())
	w := &world{t: t, base: base, remote: filepath.Join(base, "remote.git"), clock: time.Now()}
	gitIn(t, base, "init", "-q", "--bare", "remote.git")
	newMachine := func(name string) *machine {
		m := &machine{w: w, name: name, repo: filepath.Join(base, name, "repo"), home: filepath.Join(base, name, "home")}
		if err := os.MkdirAll(m.home, 0o755); err != nil {
			t.Fatal(err)
		}
		return m
	}
	w.pc, w.mac, w.devbox = newMachine("pc"), newMachine("mac"), newMachine("devbox")
	gitIn(t, base, "clone", "-q", "remote.git", w.pc.repo)
	if _, err := config.CurrentOS(); err != nil {
		t.Fatal(err)
	}
	pc := w.pc
	pc.write("rig.yaml", rigYAML("  quiet: 10m\n"))
	rigtest.Write(t, pc.repo, worldConfig())
	w.build = func(m *machine) {
		_, lock, err := rigtest.Files(worldConfig())
		if err != nil {
			t.Fatal(err)
		}
		m.write(config.LockFile, string(lock))
	}
	pc.write(template, settings)
	pc.write("common/gitconfig.template", "[user]\n  name = me\n")
	pc.write("zshrc", "alias v1\n")
	pc.write(".gitignore", "out/\n.rig/\n")
	pc.write(manifest, `{"sources": [{"skills": {"copied": "skills/copied"}}]}`)
	for _, skill := range []string{"own-a", "own-b", "copied"} {
		pc.write(skills+"/"+skill+"/SKILL.md", fmt.Sprintf("line1\nline2 %s v1\nline3\n", skill))
	}
	pc.commitAll("base")
	pc.git("push", "-q", "origin", "main")
	for _, m := range []*machine{w.mac, w.devbox} {
		gitIn(t, base, "clone", "-q", "remote.git", m.repo)
		w.build(m)
	}
	for _, m := range w.all() {
		m.apply()
	}
	return w
}

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := tryGitIn(dir, args...)
	if err != nil {
		t.Fatalf("git %s in %s: %v", strings.Join(args, " "), dir, err)
	}
	return out
}

func tryGitIn(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", dir, "--no-optional-locks", "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("%w: %s", err, out)
	}
	return strings.TrimSpace(string(out)), nil
}

func (m *machine) git(args ...string) string {
	m.w.t.Helper()
	return gitIn(m.w.t, m.repo, args...)
}

func (m *machine) tryGit(args ...string) error {
	_, err := tryGitIn(m.repo, args...)
	return err
}

func (m *machine) commitAll(message string) {
	m.w.t.Helper()
	m.git("add", "-A")
	m.git("commit", "-q", "-m", message)
}

// write writes a file in the checkout, dated age before the world's clock. Every write also
// gets its own second, because on Windows git takes a file of equal size and time for
// unchanged. The folders up to the checkout get the same date, as the model's writes do.
func (m *machine) write(path, text string) {
	m.w.t.Helper()
	m.writeAged(path, text, 2*quiet)
}

func (m *machine) writeAged(path, text string, age time.Duration) {
	t := m.w.t
	t.Helper()
	file := filepath.Join(m.repo, filepath.FromSlash(path))
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	m.w.writes += 2
	stamp := m.w.clock.Add(-age - time.Duration(m.w.writes)*time.Second)
	for p := file; p != m.repo; p = filepath.Dir(p) {
		if err := os.Chtimes(p, stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}
}

// settle dates every folder under path long ago, as if the last change there were old.
func (m *machine) settle(path string) {
	t := m.w.t
	t.Helper()
	stamp := m.w.clock.Add(-2 * quiet)
	err := filepath.WalkDir(filepath.Join(m.repo, filepath.FromSlash(path)), func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return err
		}
		return os.Chtimes(p, stamp, stamp)
	})
	if err != nil {
		t.Fatal(err)
	}
}

func (m *machine) remove(path string) {
	m.w.t.Helper()
	if err := os.RemoveAll(filepath.Join(m.repo, filepath.FromSlash(path))); err != nil {
		m.w.t.Fatal(err)
	}
}

// read is a file of the checkout, and "" when it is missing.
func (m *machine) read(path string) string {
	data, err := os.ReadFile(filepath.Join(m.repo, filepath.FromSlash(path)))
	if err != nil {
		return ""
	}
	return string(data)
}

func (m *machine) exists(path string) bool {
	_, err := os.Lstat(filepath.Join(m.repo, filepath.FromSlash(path)))
	return err == nil
}

func (m *machine) homeFile(path string) string {
	return filepath.Join(m.home, filepath.FromSlash(path))
}

func (m *machine) readHome(path string) string {
	data, err := os.ReadFile(m.homeFile(path))
	if err != nil {
		return ""
	}
	return string(data)
}

func (m *machine) writeHome(path, text string) {
	m.w.t.Helper()
	if err := os.WriteFile(m.homeFile(path), []byte(text), 0o644); err != nil {
		m.w.t.Fatal(err)
	}
}

func (m *machine) setting(key string) any {
	m.w.t.Helper()
	var data map[string]any
	if err := json.Unmarshal([]byte(m.readHome("settings.json")), &data); err != nil {
		m.w.t.Fatalf("settings.json on %s: %v", m.name, err)
	}
	return data[key]
}

func (m *machine) head() string { return m.git("rev-parse", "HEAD") }

func (m *machine) state() state.State {
	m.w.t.Helper()
	st, err := state.Open(m.home).Load()
	if err != nil {
		m.w.t.Fatal(err)
	}
	return st
}

func (m *machine) applyEnv() apply.Env {
	system, _ := config.CurrentOS()
	return apply.Env{
		Home: m.home, Repo: m.repo, OS: system, Profile: "main",
		Getenv:  func(name string) string { return map[string]string{"USER": "tester", "PATH": os.Getenv("PATH")}[name] },
		Environ: os.Environ(), Stdout: io.Discard, Stderr: io.Discard,
		Print: func(_ apply.Level, label, text string) { m.lines = append(m.lines, label+" "+text) },
		Now:   func() time.Time { return m.w.clock },
		BuildLock: func(context.Context) error {
			if m.buildFails {
				return errors.New("could not run rig.ts: stopped after 3m0s")
			}
			if m.duringBuild != nil {
				m.duringBuild()
			}
			m.w.build(m)
			return nil
		},
	}
}

// apply runs apply as from a terminal.
func (m *machine) apply() apply.Report {
	m.w.t.Helper()
	m.lines = nil
	report, err := apply.Run(context.Background(), m.applyEnv(), apply.Options{})
	if err != nil {
		m.w.t.Fatalf("apply on %s: %v", m.name, err)
	}
	return report
}

func (m *machine) sync() state.SyncResult {
	m.w.t.Helper()
	return m.syncWith(sync.Options{})
}

func (m *machine) syncWith(opts sync.Options) state.SyncResult {
	m.w.t.Helper()
	m.lines = nil
	result, err := sync.Run(context.Background(), sync.Env{Apply: m.applyEnv(), Machine: m.name}, opts)
	if err != nil {
		m.w.t.Fatalf("sync on %s: %v", m.name, err)
	}
	return result
}

func (m *machine) printed(text string) bool {
	return slices.ContainsFunc(m.lines, func(line string) bool { return strings.Contains(line, text) })
}

func (w *world) rounds(count int) {
	w.t.Helper()
	for range count {
		for _, m := range w.all() {
			m.sync()
		}
	}
}

func (w *world) sameHead() bool {
	return w.pc.head() == w.mac.head() && w.mac.head() == w.devbox.head()
}

// snapshot is HEAD, the status and every file of the checkout.
func (m *machine) snapshot() string {
	t := m.w.t
	t.Helper()
	digest := sha256.New()
	digest.Write([]byte(m.head() + m.git("status", "--porcelain", "-uall")))
	err := filepath.WalkDir(m.repo, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Name() == ".git" {
			return filepath.SkipDir
		}
		if d.IsDir() {
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		digest.Write([]byte(p))
		digest.Write(data)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(digest.Sum(nil))
}

func (m *machine) markers() int {
	count := 0
	err := filepath.WalkDir(m.repo, func(p string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case d.IsDir() && d.Name() == ".git":
			return filepath.SkipDir
		case d.IsDir():
			return nil
		}
		data, err := os.ReadFile(p)
		if strings.Contains(string(data), "<<<<<<<") {
			count++
		}
		return err
	})
	if err != nil {
		m.w.t.Fatal(err)
	}
	return count
}

func (m *machine) mergeOpen() bool {
	_, err := os.Stat(filepath.Join(m.repo, ".git", "MERGE_HEAD"))
	return err == nil
}

func skillNames(commits []state.Commit) []string {
	names := []string{}
	for _, c := range commits {
		names = append(names, c.Skill)
	}
	return names
}

func waitingPaths(result state.SyncResult) []string {
	var paths []string
	for _, w := range result.Waiting {
		paths = append(paths, w.Path)
	}
	return paths
}

func reason(result state.SyncResult) string {
	if result.Reason == nil {
		return ""
	}
	return fmt.Sprintf("%s: %s %v", result.Reason.Code, result.Reason.Message, result.Reason.Files)
}

func (m *machine) linked(skill string) bool {
	return links.Exists(m.homeFile(".agents/skills/" + skill))
}
