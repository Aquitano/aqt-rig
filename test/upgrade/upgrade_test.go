// Package upgrade_test runs the last published release and this checkout one after the other on
// the same home folder, as an upgrade does.
package upgrade_test

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const editedSettings = `{"theme": "dark", "env": {"BASH_DEFAULT_TIMEOUT_MS": "120000", "MINE": "kept"}, "attribution": {"commit": "", "pr": ""}}`

type machine struct {
	t    *testing.T
	home string
	repo string
}

// A change that breaks a repo adds the edits its release notes ask for before the first apply
// after the upgrade, so the test also covers the notes.
func TestUpgradeFromTheLastRelease(t *testing.T) {
	released := os.Getenv("AQT_RIG_TEST_RELEASE")
	if released == "" {
		t.Skip("set AQT_RIG_TEST_RELEASE to the program of a published release")
	}
	current := filepath.Join(t.TempDir(), "aqt-rig")
	if runtime.GOOS == "windows" {
		current += ".exe"
	}
	if out, err := exec.Command("go", "build", "-o", current, "../../cmd/aqt-rig").CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}

	t.Run("changes nothing and follows a moved skill", func(t *testing.T) {
		m := newMachine(t)
		m.setUp(released)
		before := m.files()
		for range 2 {
			m.run(current, "apply", "--repo", m.repo)
			m.same(before, m.files())
		}
		skills := filepath.Join(m.repo, "common", "agents", "skills")
		if err := os.Mkdir(filepath.Join(skills, "team"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(filepath.Join(skills, "review"), filepath.Join(skills, "team", "review")); err != nil {
			t.Fatal(err)
		}
		m.commit()
		m.run(current, "apply", "--repo", m.repo)
		if _, err := os.Stat(filepath.Join(m.home, ".claude", "skills", "review", "SKILL.md")); err != nil {
			t.Errorf("the link of the moved skill is dead: %v", err)
		}
	})

	t.Run("gives back what the release wrote", func(t *testing.T) {
		m := newMachine(t)
		m.setUp(released)
		rig := filepath.Join(m.repo, "rig.ts")
		source, err := os.ReadFile(rig)
		if err != nil {
			t.Fatal(err)
		}
		empty := strings.ReplaceAll(string(source), ", base, codingAgents)", ", () => {})")
		if empty == string(source) {
			t.Fatalf("the release's rig.ts names other modules:\n%s", source)
		}
		m.write(rig, empty)
		m.commit()
		m.run(current, "apply", "--repo", m.repo)
		left := m.files()
		for path, content := range left {
			if strings.HasPrefix(content, "link to ") {
				t.Errorf("~/%s is still a %s", path, content)
			}
		}
		settings := left[".claude/settings.json"]
		if !strings.Contains(settings, `"MINE": "kept"`) || !strings.Contains(settings, `"theme": "dark"`) {
			t.Errorf("the owner's settings are gone: %q", settings)
		}
		if _, ok := left[".npmrc"]; ok {
			t.Error("~/.npmrc, which only the release wrote, is still there")
		}
	})
}

// setUp makes the machine with the release, and lets an app add a setting of its own.
func (m *machine) setUp(released string) {
	m.t.Helper()
	settings := filepath.Join(m.home, ".claude", "settings.json")
	m.write(settings, `{"theme": "dark"}`)
	m.run(released, "new", m.repo, "--yes", "--skill", "none")
	m.commit()
	m.run(released, "apply", "--repo", m.repo)
	m.write(settings, editedSettings)
	if !strings.HasPrefix(m.files()[".claude/skills/review"], "link to ") {
		m.t.Fatal("the release linked no skill")
	}
}

func newMachine(t *testing.T) *machine {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(base, "gitconfig")
	t.Setenv("GIT_CONFIG_GLOBAL", config)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	m := &machine{t: t, home: filepath.Join(base, "home"), repo: filepath.Join(base, "dotfiles")}
	m.write(config, "[user]\n\tname = Test\n\temail = test@example.com\n[init]\n\tdefaultBranch = main\n")
	return m
}

func (m *machine) write(path, content string) {
	m.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		m.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		m.t.Fatal(err)
	}
}

func (m *machine) run(program string, args ...string) {
	m.t.Helper()
	out, err := exec.Command(program, append(args, "--home", m.home)...).CombinedOutput()
	if err != nil {
		m.t.Fatalf("%s %s: %v\n%s", filepath.Base(program), strings.Join(args, " "), err, out)
	}
}

func (m *machine) commit() {
	m.t.Helper()
	for _, args := range [][]string{{"add", "--all"}, {"commit", "--quiet", "--message", "change"}} {
		if out, err := exec.Command("git", append([]string{"-C", m.repo}, args...)...).CombinedOutput(); err != nil {
			m.t.Fatalf("git %s: %v\n%s", args[0], err, out)
		}
	}
}

// files gives every file and link in the home folder but aqt-rig's own records.
func (m *machine) files() map[string]string {
	m.t.Helper()
	found := map[string]string{}
	err := filepath.WalkDir(m.home, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name, err := filepath.Rel(m.home, path)
		if err != nil {
			return err
		}
		name = filepath.ToSlash(name)
		if name == ".local/state/aqt-rig" {
			return filepath.SkipDir
		}
		if target, err := os.Readlink(path); err == nil {
			found[name] = "link to " + target
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.IsDir() {
			return nil
		}
		content, err := os.ReadFile(path)
		found[name] = string(content)
		return err
	})
	if err != nil {
		m.t.Fatal(err)
	}
	return found
}

func (m *machine) same(before, after map[string]string) {
	m.t.Helper()
	for path, content := range before {
		now, ok := after[path]
		switch {
		case !ok:
			m.t.Errorf("the upgrade removed ~/%s", path)
		case now != content:
			m.t.Errorf("the upgrade changed ~/%s from %q to %q", path, content, now)
		}
	}
	for path := range after {
		if _, ok := before[path]; !ok {
			m.t.Errorf("the upgrade created ~/%s", path)
		}
	}
}
