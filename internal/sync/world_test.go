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
	"sync"
	"testing"
	"time"

	"github.com/Aquitano/aqt-rig/internal/apply"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/links"
	"github.com/Aquitano/aqt-rig/internal/rigtest"
	"github.com/Aquitano/aqt-rig/internal/rigts"
	"github.com/Aquitano/aqt-rig/internal/state"
	syncpkg "github.com/Aquitano/aqt-rig/internal/sync"
)

// The scenarios of sim/sim.py, on real git: three machines with their own home folder and
// checkout, and one bare remote, all in a temporary folder.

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
}

func (w *world) all() []*machine { return []*machine{w.pc, w.mac, w.devbox} }

// TestMain gives the package's tests one git config, set before any of them runs, since a test
// that sets the environment cannot run in parallel. Signing is required but impossible, as on a
// timer without a key agent, so any commit sync makes proves it needs no key.
func TestMain(m *testing.M) {
	if code, child := rigts.Child(os.Args[1:], os.Stdout, os.Stderr); child {
		os.Exit(code) //nolint:forbidigo // A test binary has no main to return the code to.
	}
	os.Exit(runMain(m)) //nolint:forbidigo // A test binary has no main to return the code to.
}

func runMain(m *testing.M) int {
	dir, err := os.MkdirTemp("", "aqt-rig-sync-git-")
	if err != nil {
		panic(err)
	}
	defer func() {
		_ = os.RemoveAll(dir)
		if worldTemplate.root != "" {
			_ = os.RemoveAll(worldTemplate.root)
		}
	}()
	config := filepath.Join(dir, "gitconfig")
	text := "[user]\n name = sim\n email = sim@example.test\n[init]\n defaultBranch = main\n[core]\n autocrlf = false\n fsmonitor = false\n fscache = true\n preloadIndex = true\n" +
		"[commit]\n gpgsign = true\n[gpg]\n program = false\n[gc]\n auto = 0\n[maintenance]\n auto = false\n[credential]\n helper =\n"
	if err := os.WriteFile(config, []byte(text), 0o644); err != nil {
		panic(err)
	}
	for name, value := range map[string]string{"GIT_CONFIG_GLOBAL": config, "GIT_CONFIG_NOSYSTEM": "1"} {
		if err := os.Setenv(name, value); err != nil {
			panic(err)
		}
	}
	return m.Run()
}

// rigYAML is the world's rig.yaml with more sync settings.
func rigYAML(sync string) string {
	return "sync:\n  branch: main\n" + sync
}

// worldConfig is the world's rig.ts: one profile, main, for this OS, whose module writes
// ~/settings.json and ~/gitconfig, and the files of more.
func worldConfig(t *testing.T, settings, gitconfig string, more ...rigtest.File) rigtest.Config {
	t.Helper()
	return worldConfigWithSteps(t, settings, gitconfig, nil, more...)
}

func worldConfigWithSteps(t *testing.T, settings, gitconfig string, install []rigtest.Step, more ...rigtest.File) rigtest.Config {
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
			Install: install,
			Files:   append([]rigtest.File{{Target: "~/settings.json", JSON: data}, {Target: "~/gitconfig", Text: []any{gitconfig}}}, more...),
		}},
	}
}

// declare writes the module's rig.ts with the content of the files it declares.
func (m *machine) declare(settings, gitconfig string, more ...rigtest.File) {
	m.w.t.Helper()
	m.declareAged(2*quiet, settings, gitconfig, more...)
}

func (m *machine) declareAged(age time.Duration, settings, gitconfig string, more ...rigtest.File) {
	m.w.t.Helper()
	files, _, err := rigtest.Files(worldConfig(m.w.t, settings, gitconfig, more...))
	if err != nil {
		m.w.t.Fatal(err)
	}
	m.writeAged(module, string(files[module]), age)
}

var (
	worldTemplate struct {
		once   sync.Once
		root   string
		remote string
		plan   config.Built
		err    error
	}
	evalCache sync.Map
)

func ensureTemplate() {
	worldTemplate.once.Do(func() {
		system, err := config.CurrentOS()
		if err != nil {
			worldTemplate.err = err
			return
		}
		rawDir, err := os.MkdirTemp("", "aqt-rig-sync-tmpl-")
		if err != nil {
			worldTemplate.err = err
			return
		}
		worldTemplate.root = links.Canonical(rawDir)
		worldTemplate.remote = filepath.Join(worldTemplate.root, "remote.git")
		if _, err := tryGitIn(worldTemplate.root, "init", "-q", "--bare", "remote.git"); err != nil {
			worldTemplate.err = err
			return
		}
		repo := filepath.Join(worldTemplate.root, "repo")
		if _, err := tryGitIn(worldTemplate.root, "clone", "-q", "remote.git", repo); err != nil {
			worldTemplate.err = err
			return
		}
		var data any
		if err := json.Unmarshal([]byte(settings), &data); err != nil {
			worldTemplate.err = err
			return
		}
		cfg := rigtest.Config{
			Profiles: map[string]rigtest.Profile{"main": {OS: system, Use: []string{"common"}}},
			Skills:   &rigtest.Skills{Agents: map[string]rigtest.Agent{"agents": {}}},
			Modules: []rigtest.Module{{
				Dir:   "common",
				Files: []rigtest.File{{Target: "~/settings.json", JSON: data}, {Target: "~/gitconfig", Text: []any{gitconfig}}},
			}},
		}
		files, _, err := rigtest.Files(cfg)
		if err != nil {
			worldTemplate.err = err
			return
		}
		clock := time.Now()
		writes := 0
		writeDated := func(rel, text string) error {
			file := filepath.Join(repo, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
				return err
			}
			if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
				return err
			}
			writes += 2
			stamp := clock.Add(-2*quiet - time.Duration(writes)*time.Second)
			for p := file; p != repo; p = filepath.Dir(p) {
				if err := os.Chtimes(p, stamp, stamp); err != nil {
					return err
				}
			}
			return nil
		}
		if err := writeDated("rig.yaml", rigYAML("  quiet: 10m\n")); err != nil {
			worldTemplate.err = err
			return
		}
		for rel, content := range files {
			if err := writeDated(rel, string(content)); err != nil {
				worldTemplate.err = err
				return
			}
		}
		for rel, text := range map[string]string{
			"zshrc":      "alias v1\n",
			".gitignore": "out/\n.rig/\n.env.local\n",
			manifest:     `{"sources": [{"skills": {"copied": "skills/copied"}}]}`,
		} {
			if err := writeDated(rel, text); err != nil {
				worldTemplate.err = err
				return
			}
		}
		for _, skill := range []string{"own-a", "own-b", "copied"} {
			if err := writeDated(skills+"/"+skill+"/SKILL.md", fmt.Sprintf("line1\nline2 %s v1\nline3\n", skill)); err != nil {
				worldTemplate.err = err
				return
			}
		}
		home := filepath.Join(worldTemplate.root, "home")
		if err := os.MkdirAll(home, 0o755); err != nil {
			worldTemplate.err = err
			return
		}
		built, err := rigts.Runtime{Home: home}.Build(context.Background(), repo)
		if err != nil {
			worldTemplate.err = err
			return
		}
		worldTemplate.plan = built
		if key, ok := evalCacheKey(repo); ok {
			evalCache.Store(key, built)
		}
		for _, args := range [][]string{{"add", "-A"}, {"commit", "-q", "-m", "base"}, {"push", "-q", "origin", "main"}} {
			if _, err := tryGitIn(repo, args...); err != nil {
				worldTemplate.err = err
				return
			}
		}
		for _, hooks := range []string{filepath.Join(worldTemplate.remote, "hooks"), filepath.Join(repo, ".git", "hooks")} {
			_ = os.RemoveAll(hooks)
			_ = os.MkdirAll(hooks, 0o755)
		}
	})
}

func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if err := os.WriteFile(target, data, info.Mode().Perm()); err != nil {
			return err
		}
		return os.Chtimes(target, info.ModTime(), info.ModTime())
	})
}

// evalCacheKey hashes rig.yaml and every JS/TS file in repo when no symlink is present, so
// identical configs reuse a real rigts.Runtime.Evaluate result across tests and sync phases.
func evalCacheKey(repo string) (string, bool) {
	type entry struct {
		rel  string
		path string
	}
	var list []entry
	symlink := false
	err := filepath.WalkDir(repo, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type()&fs.ModeSymlink != 0 {
			symlink = true
			return fs.SkipAll
		}
		if d.IsDir() {
			if p != repo && (d.Name() == ".git" || d.Name() == ".rig") {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(repo, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if rel == "rig.yaml" || strings.HasSuffix(rel, ".ts") || strings.HasSuffix(rel, ".mts") || strings.HasSuffix(rel, ".js") || strings.HasSuffix(rel, ".mjs") {
			list = append(list, entry{rel: rel, path: p})
		}
		return nil
	})
	if err != nil || symlink {
		return "", false
	}
	slices.SortFunc(list, func(a, b entry) int { return strings.Compare(a.rel, b.rel) })
	sum := sha256.New()
	for _, e := range list {
		data, err := os.ReadFile(e.path)
		if err != nil {
			return "", false
		}
		sum.Write([]byte(e.rel))
		sum.Write([]byte{0})
		sum.Write(data)
		sum.Write([]byte{0})
	}
	return hex.EncodeToString(sum.Sum(nil)), true
}

func evaluateCached(ctx context.Context, home, repo string) (config.Built, error) {
	key, cacheable := evalCacheKey(repo)
	if cacheable {
		if cached, ok := evalCache.Load(key); ok {
			return cached.(config.Built), nil
		}
	}
	built, err := rigts.Runtime{Home: home}.Evaluate(ctx, repo)
	if err == nil && cacheable && allRegular(repo, built.Files) {
		evalCache.Store(key, built)
	}
	return built, err
}

func allRegular(repo string, files []string) bool {
	for _, file := range files {
		info, err := os.Lstat(filepath.Join(repo, filepath.FromSlash(file)))
		if err != nil || !info.Mode().IsRegular() {
			return false
		}
	}
	return true
}

// setup makes a world in a folder of its own, so the test runs in parallel with the others.
func setup(t *testing.T) *world {
	t.Helper()
	t.Parallel()
	ensureTemplate()
	if worldTemplate.err != nil {
		t.Fatal(worldTemplate.err)
	}
	base := links.Canonical(t.TempDir())
	w := &world{t: t, base: base, remote: filepath.Join(base, "remote.git"), clock: time.Now()}
	if err := copyTree(worldTemplate.remote, w.remote); err != nil {
		t.Fatal(err)
	}
	newMachine := func(name string) *machine {
		m := &machine{w: w, name: name, repo: filepath.Join(base, name, "repo"), home: filepath.Join(base, name, "home")}
		if err := os.MkdirAll(m.home, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := copyTree(filepath.Join(worldTemplate.root, "repo"), m.repo); err != nil {
			t.Fatal(err)
		}
		cfgPath := filepath.Join(m.repo, ".git", "config")
		cfgBytes, err := os.ReadFile(cfgPath)
		if err != nil {
			t.Fatal(err)
		}
		text := strings.ReplaceAll(string(cfgBytes), worldTemplate.remote, filepath.ToSlash(w.remote))
		text = strings.ReplaceAll(text, filepath.ToSlash(worldTemplate.remote), filepath.ToSlash(w.remote))
		if err := os.WriteFile(cfgPath, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(config.UsePlan(m.repo, worldTemplate.plan))
		return m
	}
	w.pc, w.mac, w.devbox = newMachine("pc"), newMachine("mac"), newMachine("devbox")
	w.build = func(m *machine) {
		built, err := evaluateCached(context.Background(), m.home, m.repo)
		built.Err = err
		t.Cleanup(config.UsePlan(m.repo, built))
	}
	for _, m := range w.all() {
		if _, err := apply.Run(context.Background(), m.applyEnv(), apply.Options{}); err != nil {
			t.Fatalf("apply on %s: %v", m.name, err)
		}
	}
	return w
}

// setupWithSteps builds a fresh world whose common module starts with install steps.
func setupWithSteps(t *testing.T, install []rigtest.Step) *world {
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
	rigtest.Write(t, pc.repo, worldConfigWithSteps(t, settings, gitconfig, install))
	w.build = func(m *machine) {
		built, err := evaluateCached(context.Background(), m.home, m.repo)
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
		Home: m.home, Repo: m.repo, OS: system, Profile: "main",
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
				built, err = evaluateCached(ctx, m.home, m.repo)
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
	return m.syncWith(syncpkg.Options{})
}

func (m *machine) syncWith(opts syncpkg.Options) state.SyncResult {
	m.w.t.Helper()
	m.lines = nil
	result, err := syncpkg.Run(context.Background(), syncpkg.Env{Apply: m.applyEnv(), Machine: m.name, Version: m.version}, opts)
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
