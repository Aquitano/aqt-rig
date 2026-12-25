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
	"github.com/Aquitano/aqt-rig/internal/rigts"
	"github.com/Aquitano/aqt-rig/internal/state"
	"github.com/Aquitano/aqt-rig/internal/sync"
)

const (
	quiet    = 10 * time.Minute
	skills   = "common/agents/skills"
	manifest = "common/agents/upstream-skills.json"
	module   = "common/rig.ts"
	ownA     = skills + "/own-a/SKILL.md"
	ownB     = skills + "/own-b/SKILL.md"
	copied   = skills + "/copied/SKILL.md"
)

const (
	settings  = `{"model": "opus", "env": {"TIMEOUT": "120000"}, "theme": "dark"}`
	gitconfig = "[user]\n  name = me\n"
)

// Each machine has its own home folder and checkout. They share a bare Git remote.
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
	// build runs a machine's rig.ts, as aqt-rig would, and makes what it gives the plan the
	// machine's runs read.
	build func(m *machine)
}

type machine struct {
	w     *world
	name  string
	repo  string
	home  string
	lines []string
	// buildFails makes an unattended run of rig.ts fail, as one that runs out of time.
	buildFails bool
	version    string
	// signers is the allowed signers file machine.yaml names, and "" when it names none.
	signers string
}

func (w *world) all() []*machine { return []*machine{w.pc, w.mac, w.devbox} }

// TestMain gives the package's tests one git config, in which signing is required but impossible,
// as on a timer without a key agent, so any commit sync makes proves it needs no key.
func TestMain(m *testing.M) {
	code, child := rigts.Child(os.Args[1:], os.Stdin, os.Stdout, os.Stderr)
	if !child {
		code = rigtest.Run(m, "[commit]\n\tgpgsign = true\n[gpg]\n\tprogram = false\n")
	}
	os.Exit(code) //nolint:forbidigo // A test binary has no main to return the code to.
}

// rigYAML is the world's rig.yaml.
const rigYAML = "sync:\n  branch: main\n"

// worldConfig is the world's rig.ts: one profile, main, for this OS, whose module writes
// ~/settings.json and ~/gitconfig, and the files of more.
func worldConfig(t *testing.T, settings, gitconfig string, more ...rigtest.File) rigtest.Config {
	t.Helper()
	var data any
	if err := json.Unmarshal([]byte(settings), &data); err != nil {
		t.Fatal(err)
	}
	system, _ := config.CurrentOS()
	return rigtest.Config{
		Profiles: map[string]rigtest.Profile{"main": {OS: system, Use: []string{"common"}}},
		Skills:   &rigtest.Skills{Agents: map[string]rigtest.Agent{"agents": {}}},
		Modules: []rigtest.Module{{
			Dir:     "common",
			Install: []rigtest.Step{{Name: "flaky", Check: `test ! -e "$HOME/FAIL_STEP"`, Run: "exit 1"}},
			Files:   append([]rigtest.File{{Target: "~/settings.json", JSON: data}, {Target: "~/gitconfig", Text: []any{gitconfig}}}, more...),
		}},
	}
}

// declare writes the module's rig.ts with the content of the files it declares.
func (m *machine) declare(settings, gitconfig string, more ...rigtest.File) {
	m.w.t.Helper()
	m.declareAged(2*quiet, settings, gitconfig, more...)
}

// declareLocal is declare with the settings in local(), so an app's change to them is kept.
func (m *machine) declareLocal(settings, gitconfig string) {
	m.w.t.Helper()
	declared := worldConfig(m.w.t, settings, gitconfig)
	declared.Modules[0].Files[0].JSON = rigtest.Local(declared.Modules[0].Files[0].JSON)
	files, _, err := rigtest.Files(declared)
	if err != nil {
		m.w.t.Fatal(err)
	}
	m.writeAged(module, string(files[module]), 2*quiet)
}

func (m *machine) declareAged(age time.Duration, settings, gitconfig string, more ...rigtest.File) {
	m.w.t.Helper()
	files, _, err := rigtest.Files(worldConfig(m.w.t, settings, gitconfig, more...))
	if err != nil {
		m.w.t.Fatal(err)
	}
	m.writeAged(module, string(files[module]), age)
}

// setup makes a world in a folder of its own, so the test runs in parallel with the others.
func setup(t *testing.T) *world {
	t.Helper()
	t.Parallel()
	return newWorld(t)
}

func newWorld(t *testing.T) *world {
	t.Helper()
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
	pc.write("rig.yaml", rigYAML)
	rigtest.Write(t, pc.repo, worldConfig(t, settings, gitconfig))
	w.build = func(m *machine) {
		built, err := rigts.Runtime{Home: m.home}.Build(context.Background(), m.repo)
		built.Err = err
		t.Cleanup(config.UsePlan(m.repo, built))
	}
	pc.write("zshrc", "alias v1\n")
	pc.write(".gitignore", "out/\n.rig/\n.env.local\n")
	pc.write(manifest, `{"sources": [{"skills": {"copied": "skills/copied"}}]}`)
	for _, skill := range []string{"own-a", "own-b", "copied"} {
		pc.write(skills+"/"+skill+"/SKILL.md", fmt.Sprintf("line1\nline2 %s v1\nline3\n", skill))
	}
	pc.commitAll("base")
	pc.git("push", "-q", "origin", "main")
	for _, m := range []*machine{w.mac, w.devbox} {
		gitIn(t, base, "clone", "-q", "remote.git", m.repo)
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
	return m.homeJSON("settings.json")[key]
}

func (m *machine) homeJSON(path string) map[string]any {
	m.w.t.Helper()
	var data map[string]any
	if err := json.Unmarshal([]byte(m.readHome(path)), &data); err != nil {
		m.w.t.Fatalf("%s on %s: %v", path, m.name, err)
	}
	return data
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
		Home: m.home, Repo: m.repo, OS: system, Profile: "main", Machine: config.Machine{Signers: m.signers},
		Getenv: func(name string) string {
			return map[string]string{"USER": "tester", "PATH": os.Getenv("PATH"), "PATHEXT": os.Getenv("PATHEXT")}[name]
		},
		Environ: os.Environ(), Stdout: io.Discard, Stderr: io.Discard,
		Print: func(_ apply.Level, label, text string) { m.lines = append(m.lines, label+" "+text) },
		Now:   func() time.Time { return m.w.clock },
		Build: func(ctx context.Context) {
			built := config.Built{Err: errors.New("could not run rig.ts: stopped after 3m0s")}
			if !m.buildFails {
				var err error
				built, err = rigts.Runtime{Home: m.home}.Evaluate(ctx, m.repo)
				built.Err = err
			}
			config.UsePlan(m.repo, built)
		},
	}
}

// apply runs apply as from a terminal, which first runs rig.ts.
func (m *machine) apply() {
	m.w.t.Helper()
	m.applyWith(apply.Options{})
}

func (m *machine) applyWith(opts apply.Options) {
	m.w.t.Helper()
	m.lines = nil
	m.w.build(m)
	if _, err := apply.Run(context.Background(), m.applyEnv(), opts); err != nil {
		m.w.t.Fatalf("apply on %s: %v", m.name, err)
	}
}

func (m *machine) sync() state.SyncResult {
	m.w.t.Helper()
	return m.syncWith(sync.Options{})
}

func (m *machine) syncWith(opts sync.Options) state.SyncResult {
	m.w.t.Helper()
	result, err := m.trySync(opts)
	if err != nil {
		m.w.t.Fatalf("sync on %s: %v", m.name, err)
	}
	return result
}

func (m *machine) trySync(opts sync.Options) (state.SyncResult, error) {
	m.w.t.Helper()
	m.lines = nil
	compare := m.twin(opts)
	result, err := sync.Run(context.Background(), sync.Env{Apply: m.applyEnv(), Machine: m.name, Version: m.version}, opts)
	if err == nil {
		compare(result)
	}
	return result.SyncResult, err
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
