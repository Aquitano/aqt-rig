package apply_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Aquitano/aqt-rig/internal/apply"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/doc"
	"github.com/Aquitano/aqt-rig/internal/engine"
	"github.com/Aquitano/aqt-rig/internal/links"
	"github.com/Aquitano/aqt-rig/internal/rigtest"
	"github.com/Aquitano/aqt-rig/internal/state"
	"github.com/Aquitano/aqt-rig/internal/status"
	"github.com/Aquitano/aqt-rig/internal/values"
)

func TestMain(m *testing.M) {
	os.Exit(rigtest.Run(m, "")) //nolint:forbidigo // A test binary has no main to return the code to.
}

// machine is a home folder and a checkout, both temporary.
type machine struct {
	t     *testing.T
	home  string
	repo  string
	os    config.OS
	lines []string
	// config is what the repo's rig.ts declares.
	config rigtest.Config
}

const (
	settings     = `{"model": "opus", "theme": "dark"}`
	settingsBase = `[{"address": ["model"], "base": "opus", "profile": "main"}, {"address": ["theme"], "base": "dark", "profile": "main"}]`
)

func newMachine(t *testing.T) *machine {
	t.Helper()
	system, err := config.CurrentOS()
	if err != nil {
		t.Fatal(err)
	}
	m := &machine{t: t, home: t.TempDir(), repo: links.Canonical(t.TempDir()), os: system}
	m.write("rig.yaml", "")
	m.write(".gitignore", "out/\n")
	m.config = rigtest.Config{
		Profiles: map[string]rigtest.Profile{
			"main":  {OS: system, Use: []string{"common"}},
			"other": {OS: system, Use: []string{"common", "extra"}},
		},
		Skills: &rigtest.Skills{Agents: map[string]rigtest.Agent{"agents": {}, "claude": {}}},
		Modules: []rigtest.Module{
			{
				Dir:   "common",
				Clean: []string{"~"},
				Link:  rigtest.Paths{{"~/.tool.conf", "tool.conf"}},
				Files: []rigtest.File{gitconfigOf("[user]\n  name = ", rigtest.Fact("user"), "\n"), settingsOf("opus")},
			},
			{Dir: "extra", Link: rigtest.Paths{{"~/.extra.conf", "extra.conf"}}},
		},
	}
	rigtest.Write(t, m.repo, m.config)
	m.write("extra/extra.conf", "extra\n")
	m.write("common/tool.conf", "tool\n")
	m.write("common/agents/skills/alpha/SKILL.md", "# alpha\n")
	return m
}

// withSteps gives the module common a step before its link, early, and one after it, late, which
// both write to ~/log.
func (m *machine) withSteps() *machine {
	m.t.Helper()
	common := m.config.Modules[0]
	common.Install = []rigtest.Step{{Name: "early", Check: "false", Run: `echo install >> "$HOME/log"`}}
	common.AfterLink = []rigtest.Step{{Name: "late", Check: "false", Run: `test -e "$HOME/.tool.conf" && echo after >> "$HOME/log"`}}
	m.setModule(common)
	return m
}

func gitconfigOf(parts ...any) rigtest.File {
	return rigtest.File{Target: "~/.gitconfig", Text: parts}
}

func settingsOf(model string) rigtest.File {
	return rigtest.File{Target: "~/.config/app/settings.json", JSON: map[string]any{"model": model, "theme": "dark"}}
}

// setFile replaces the file of the same target in the module common and writes the config again.
func (m *machine) setFile(file rigtest.File) {
	m.t.Helper()
	modules := slices.Clone(m.config.Modules)
	files := slices.Clone(modules[0].Files)
	for i := range files {
		if files[i].Target == file.Target {
			files[i] = file
		}
	}
	modules[0].Files = files
	m.config.Modules = modules
	rigtest.Write(m.t, m.repo, m.config)
}

// setModule replaces the module of the same folder and writes the config again.
func (m *machine) setModule(module rigtest.Module) {
	m.t.Helper()
	modules := slices.Clone(m.config.Modules)
	for i := range modules {
		if modules[i].Dir == module.Dir {
			modules[i] = module
		}
	}
	m.config.Modules = modules
	rigtest.Write(m.t, m.repo, m.config)
}

// addFiles declares files in the module common, and release takes them out again.
func (m *machine) addFiles(files ...rigtest.File) (release func()) {
	m.t.Helper()
	common := m.config.Modules[0]
	common.Files = append(slices.Clone(common.Files), files...)
	m.setModule(common)
	return func() {
		m.t.Helper()
		common := m.config.Modules[0]
		common.Files = slices.DeleteFunc(slices.Clone(common.Files), func(f rigtest.File) bool {
			return slices.ContainsFunc(files, func(added rigtest.File) bool { return added.Target == f.Target })
		})
		m.setModule(common)
	}
}

// addLink declares the link target to source in the module common, and release takes it out again.
func (m *machine) addLink(target, source string) (release func()) {
	m.t.Helper()
	common := m.config.Modules[0]
	common.Link = append(slices.Clone(common.Link), [2]string{target, source})
	m.setModule(common)
	return func() {
		m.t.Helper()
		common := m.config.Modules[0]
		common.Link = slices.DeleteFunc(slices.Clone(common.Link), func(link [2]string) bool { return link[0] == target })
		m.setModule(common)
	}
}

func (m *machine) write(path, text string) {
	m.t.Helper()
	file := filepath.Join(m.repo, filepath.FromSlash(path))
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		m.t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
		m.t.Fatal(err)
	}
}

func (m *machine) read(path string) string {
	m.t.Helper()
	data, err := os.ReadFile(filepath.Join(m.home, filepath.FromSlash(path)))
	if err != nil {
		return ""
	}
	return string(data)
}

func (m *machine) env(profile string) apply.Env {
	m.lines = nil
	return apply.Env{
		Home: m.home, Repo: m.repo, OS: m.os, Profile: profile,
		Getenv: func(name string) string {
			return map[string]string{"USER": "tester", "PATH": os.Getenv("PATH"), "PATHEXT": os.Getenv("PATHEXT")}[name]
		},
		Environ: os.Environ(), Stdout: io.Discard, Stderr: io.Discard,
		Print: func(_ apply.Level, label, text string) { m.lines = append(m.lines, label+" "+text) },
		Now:   func() time.Time { return time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC) },
	}
}

func (m *machine) apply(opts apply.Options) apply.Report {
	m.t.Helper()
	report, err := apply.Run(context.Background(), m.env("main"), opts)
	if err != nil {
		m.t.Fatalf("apply: %v", err)
	}
	return report
}

// applyOther applies the profile other, which adds the module extra.
func (m *machine) applyOther() {
	m.t.Helper()
	if _, err := apply.Run(context.Background(), m.env("other"), apply.Options{}); err != nil {
		m.t.Fatal(err)
	}
}

func (m *machine) git(args ...string) {
	m.t.Helper()
	cmd := exec.Command("git", append([]string{"-C", m.repo, "-c", "commit.gpgsign=false"}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		m.t.Fatalf("git %v: %v %s", args, err, out)
	}
}

func (m *machine) commitAll() {
	m.t.Helper()
	m.git("init", "-q", "-b", "main")
	m.git("add", "-A")
	m.git("commit", "-q", "-m", "base")
}

func (m *machine) printed(text string) bool {
	return slices.ContainsFunc(m.lines, func(line string) bool { return strings.Contains(line, text) })
}

func TestPhasesRunInOrder(t *testing.T) {
	t.Parallel()
	m := newMachine(t).withSteps()
	report := m.apply(apply.Options{})
	if len(report.Failed) > 0 {
		t.Fatalf("failed: %v\n%s", report.Failed, strings.Join(m.lines, "\n"))
	}
	if log := m.read("log"); log != "install\nafter\n" {
		t.Errorf("log = %q; the step after the links must see the link", log)
	}
	if m.read(".gitconfig") != "[user]\n  name = tester\n" || m.read(".tool.conf") != "tool\n" {
		t.Errorf("gitconfig %q, tool.conf %q", m.read(".gitconfig"), m.read(".tool.conf"))
	}
	if !m.printed("link ~/.tool.conf: created") {
		t.Errorf("output:\n%s", strings.Join(m.lines, "\n"))
	}
}

func TestAStepRunsWhateverHappenedToTheCallsBeforeIt(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.withSchema()
	m.write(values.Local, "")
	m.setModule(rigtest.Module{
		Dir:       "common",
		Link:      rigtest.Paths{{"~/.tool.conf", "tool.conf"}},
		LinkWhen:  &rigtest.Cond{Env: "GIT_EMAIL", Is: "me@example.test"},
		AfterLink: []rigtest.Step{{Name: "after-link", Run: `echo ran >> "$HOME/log"`}},
	})
	m.apply(apply.Options{})
	if m.read("log") != "ran\n" || !m.printed("~/.tool.conf: waits for GIT_EMAIL") {
		t.Errorf("log %q, printed %v", m.read("log"), m.lines)
	}
}

func TestASkillGetsTheCommandAStepInstallsOnTheSameRun(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.config.Skills.Requires = map[string]string{"alpha": "fake-tool-f15"}
	m.setModule(rigtest.Module{
		Dir: "common",
		Install: []rigtest.Step{{
			Name: "fake-tool", Check: `test -e "$HOME/.local/bin/fake-tool-f15"`,
			Run: `mkdir -p "$HOME/.local/bin" && printf '#!/bin/sh\n' > "$HOME/.local/bin/fake-tool-f15" && chmod +x "$HOME/.local/bin/fake-tool-f15" && cp "$HOME/.local/bin/fake-tool-f15" "$HOME/.local/bin/fake-tool-f15.exe"`,
		}},
	})
	m.apply(apply.Options{})
	if !fileExists(filepath.Join(m.home, ".agents", "skills", "alpha")) {
		t.Errorf("alpha is not linked on the run whose step installed its command: %v", m.lines)
	}
}

func TestADryRunWritesNothing(t *testing.T) {
	t.Parallel()
	m := newMachine(t).withSteps()
	symlink(t, filepath.Join(m.repo, "gone"), filepath.Join(m.home, "dead"), t.Fatal)
	before := snapshot(t, m.home, m.repo)
	report := m.apply(apply.Options{DryRun: true})
	if after := snapshot(t, m.home, m.repo); !reflect.DeepEqual(before, after) {
		t.Errorf("a dry run changed files:\nbefore %v\nafter  %v", before, after)
	}
	m.commitAll()
	before = snapshot(t, m.home)
	m.apply(apply.Options{DryRun: true, Unattended: true})
	if after := snapshot(t, m.home); !reflect.DeepEqual(before, after) {
		t.Error("an unattended dry run changed files")
	}
	for _, want := range []string{"early: would run", "~/.gitconfig: would be created", "~/dead: dead link would be removed", "~/.agents/skills: 0 linked, 1 to link"} {
		if !m.printed(want) {
			t.Errorf("the plan does not say %q:\n%s", want, strings.Join(m.lines, "\n"))
		}
	}
	if len(report.Failed) > 0 {
		t.Errorf("failed: %v", report.Failed)
	}
}

func TestAFailedStepDoesNotStopTheOthersAndIsRecorded(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.setModule(rigtest.Module{Dir: "common", Install: []rigtest.Step{
		{Name: "broken", Check: "false", Run: "exit 1"},
		{Name: "fine", Check: "false", Run: `touch "$HOME/fine"`},
	}})
	report := m.apply(apply.Options{})
	if !reflect.DeepEqual(report.Failed, []string{"broken"}) || !fileExists(filepath.Join(m.home, "fine")) {
		t.Errorf("failed %v, the next step ran: %v", report.Failed, fileExists(filepath.Join(m.home, "fine")))
	}
	st, _ := state.Open(m.home).Load()
	if st.Apply == nil || !reflect.DeepEqual(st.Apply.Failed, []string{"broken"}) {
		t.Errorf("state = %+v", st.Apply)
	}
}

func TestTheCutoverFromAnOldCheckoutAndFromOut(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	old := t.TempDir()
	for file, text := range map[string]string{"tool.conf": "old\n", "out/gitconfig": "[user]\n  name = old\n", "skills/alpha/SKILL.md": "# old alpha\n"} {
		path := filepath.Join(old, filepath.FromSlash(file))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	m.write("out/config-app-settings.json", `{"model": "opus", "theme": "light"}`)
	paths := map[string]string{
		".tool.conf":                filepath.Join(old, "tool.conf"),
		".gitconfig":                filepath.Join(old, "out", "gitconfig"),
		".claude/skills/alpha":      filepath.Join(old, "skills", "alpha"),
		".config/app/settings.json": filepath.Join(m.repo, "out", "config-app-settings.json"),
	}
	for path, target := range paths {
		symlink(t, target, filepath.Join(m.home, filepath.FromSlash(path)), t.Fatal)
	}
	settingsPath := filepath.Join(m.home, ".config", "app", "settings.json")
	store := state.Open(m.home)
	if err := store.SaveRecords(settingsRecords(t, settingsBase)); err != nil {
		t.Fatal(err)
	}
	before := snapshot(t, old)

	report := m.apply(apply.Options{DryRun: true})
	if len(report.Failed) > 0 || !m.printed("file ~/.gitconfig: a link to ") || !m.printed("would replace the link to ") {
		t.Errorf("dry run: failed %v, output:\n%s", report.Failed, strings.Join(m.lines, "\n"))
	}

	env := m.env("main")
	yes := &transcript{}
	env.Prompter = yes
	report, err := apply.Run(context.Background(), env, apply.Options{})
	if err != nil || len(report.Failed) > 0 {
		t.Fatalf("%v, failed %v:\n%s", err, report.Failed, strings.Join(m.lines, "\n"))
	}
	if len(yes.asked) != 1 || !strings.Contains(yes.asked[0], "3 paths are in the way") {
		t.Errorf("questions: %q", yes.asked)
	}
	if m.read(".gitconfig") != "[user]\n  name = old\n" || m.read(".tool.conf") != "tool\n" || m.read(".claude/skills/alpha/SKILL.md") != "# alpha\n" {
		t.Errorf("gitconfig %q, tool.conf %q", m.read(".gitconfig"), m.read(".tool.conf"))
	}
	if _, isLink := links.Target(filepath.Join(m.home, ".gitconfig")); isLink || !m.printed("gitconfig: holds content aqt-rig did not write, kept; apply in a terminal asks to replace it") {
		t.Errorf("the link into the old checkout did not become a real file with its content:\n%s", strings.Join(m.lines, "\n"))
	}
	if _, isLink := links.Target(settingsPath); isLink || m.read(".config/app/settings.json") != `{"model": "opus", "theme": "light"}` {
		t.Errorf("the link into out/ did not become the app's file: %q", m.read(".config/app/settings.json"))
	}
	if !m.printed("~/.config/app/settings.json: changed by an app, kept: theme; replaced the link to ") {
		t.Errorf("output:\n%s", strings.Join(m.lines, "\n"))
	}
	if st, _ := store.Load(); st.LinkPaths()[settingsPath] || !st.LinkPaths()[filepath.Join(m.home, ".tool.conf")] {
		t.Errorf("records after the cutover: %v", st.Links)
	}
	if after := snapshot(t, old); !reflect.DeepEqual(before, after) {
		t.Error("the cutover changed the old checkout")
	}
}

func TestChangingTheProfileRemovesOnlyItsOwnLinks(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.applyOther()
	if m.read(".extra.conf") != "extra\n" {
		t.Fatal("the first profile's link is missing")
	}
	m.apply(apply.Options{})
	if fileExists(filepath.Join(m.home, ".extra.conf")) {
		t.Error("the link only the old profile made is still there")
	}
	if m.read(".tool.conf") != "tool\n" {
		t.Error("a link both profiles make was removed")
	}
}

func TestAHomeCopiedElsewhereForgetsTheRecordsOfTheOldHome(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.applyOther()
	old := m.home
	stateFile := filepath.Join(".local", "state", "aqt-rig", "state.json")
	data, err := os.ReadFile(filepath.Join(old, stateFile))
	if err != nil {
		t.Fatal(err)
	}
	m.home = t.TempDir()
	if err := os.MkdirAll(filepath.Dir(filepath.Join(m.home, stateFile)), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(m.home, stateFile), data, 0o600); err != nil {
		t.Fatal(err)
	}
	report := m.apply(apply.Options{})
	if got, err := os.ReadFile(filepath.Join(old, ".extra.conf")); err != nil || string(got) != "extra\n" {
		t.Errorf("the old home's link changed: %q, %v", got, err)
	}
	if !m.printed(filepath.Join(old, ".extra.conf") + ": recorded outside this home folder, so aqt-rig forgets it") {
		t.Errorf("apply did not say it forgot the old home's record: %q", m.lines)
	}
	if len(report.Failed) > 0 {
		t.Errorf("the old home's records failed the run: %v", report.Failed)
	}
}

func TestAProblemInAModuleNamesItsFileRelativeToTheRepo(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.setModule(rigtest.Module{Dir: "extra", Link: rigtest.Paths{{"~", "extra.conf"}}})
	_, err := apply.Run(context.Background(), m.env("other"), apply.Options{})
	if err == nil || !strings.HasPrefix(err.Error(), "extra/rig.ts:") || !strings.Contains(err.Error(), "link ~: is the home folder") {
		t.Errorf("apply = %v, want the problem on extra/rig.ts", err)
	}
}

func TestAMissingLinkSourceIsNamedAsWrittenWithTheNameValidateSuggests(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.write("extra/nested/ab", "ab\n")
	m.setModule(rigtest.Module{Dir: "extra", Link: rigtest.Paths{{"~/.extra.conf", "nested/xb"}}})
	m.applyOther()
	if want := "link ~/.extra.conf: extra/nested/xb does not exist; did you mean extra/nested/ab?"; !slices.Contains(m.lines, want) {
		t.Errorf("printed:\n%s\nwant %s", strings.Join(m.lines, "\n"), want)
	}
}

func TestARealFileIsNeverReplacedUnattended(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.setFile(gitconfigOf("[user]\n  email = ", rigtest.Env("git_email"), "\n"))
	m.commitAll()
	if err := os.WriteFile(filepath.Join(m.home, ".tool.conf"), []byte("mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	env := m.env("main")
	asked := &transcript{}
	env.Prompter = asked
	report, err := apply.Run(context.Background(), env, apply.Options{Unattended: true})
	if err != nil || len(asked.asked) > 0 {
		t.Fatalf("%v, asked %q", err, asked.asked)
	}
	if !slices.Contains(report.Waiting, "~/.gitconfig") {
		t.Errorf("a file waiting for a value does not wait: %v", report.Waiting)
	}
	if m.read(".tool.conf") != "mine\n" || slices.Contains(report.Failed, "~/.tool.conf") {
		t.Errorf("file %q, failed %v", m.read(".tool.conf"), report.Failed)
	}
	if !m.printed("~/.tool.conf: a real file is in the way, kept") {
		t.Errorf("output:\n%s", strings.Join(m.lines, "\n"))
	}
}

func TestAYesMovesRealFilesAndFoldersAsideAndDeletesNothing(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.write("common/agents/skills/alpha/SKILL.md", "# alpha\n")
	m.commitAll()
	for path, text := range map[string]string{
		".tool.conf":                    "mine\n",
		".tool.conf.pre-aqt-rig":        "older\n",
		".claude/skills/alpha/notes.md": "my notes\n",
	} {
		path = filepath.Join(m.home, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	env := m.env("main")
	yes := &transcript{}
	env.Prompter = yes
	if _, err := apply.Run(context.Background(), env, apply.Options{}); err != nil {
		t.Fatal(err)
	}
	if len(yes.asked) != 1 || !strings.Contains(yes.asked[0], "Replacing moves 2 real files and folders aside to a .pre-aqt-rig path: ~/.tool.conf (a real file), ~/.claude/skills/alpha (a real folder).") {
		t.Errorf("questions: %q", yes.asked)
	}
	for path, want := range map[string]string{
		".tool.conf":                                "tool\n",
		".tool.conf.pre-aqt-rig":                    "older\n",
		".tool.conf.pre-aqt-rig-2":                  "mine\n",
		".claude/skills/alpha/SKILL.md":             "# alpha\n",
		".claude/skills.pre-aqt-rig/alpha/notes.md": "my notes\n",
	} {
		if got := m.read(path); got != want {
			t.Errorf("~/%s reads %q, want %q", path, got, want)
		}
	}
	if !m.printed("~/.tool.conf: a real file was in the way, replaced with a link; it moved to ~/.tool.conf.pre-aqt-rig-2") || !m.printed("~/.claude/skills: 1 in the way moved to ~/.claude/skills.pre-aqt-rig") {
		t.Errorf("output:\n%s", strings.Join(m.lines, "\n"))
	}
}

func TestLinksIntoAnotherFolderAreInTheWayAndReplacedAfterOneQuestion(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	skillNames := []string{"alpha", "beta", "gamma", "delta"}
	for _, name := range skillNames[1:] {
		m.write("common/agents/skills/"+name+"/SKILL.md", "# "+name+"\n")
	}
	m.commitAll()
	old := t.TempDir()
	files := []string{"tool.conf"}
	paths := map[string]string{".tool.conf": "tool.conf"}
	for _, name := range skillNames {
		files = append(files, "skills/"+name+"/SKILL.md")
		paths[".claude/skills/"+name] = "skills/" + name
		if name != "delta" {
			paths[".agents/skills/"+name] = "skills/" + name
		}
	}
	for _, file := range files {
		path := filepath.Join(old, filepath.FromSlash(file))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("old\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for path, target := range paths {
		symlink(t, filepath.Join(old, filepath.FromSlash(target)), filepath.Join(m.home, filepath.FromSlash(path)), t.Fatal)
	}
	if err := os.MkdirAll(filepath.Join(m.home, ".agents", "skills", "delta"), 0o755); err != nil {
		t.Fatal(err)
	}
	before := snapshot(t, old)

	report := m.apply(apply.Options{DryRun: true})
	if len(report.Failed) > 0 || !m.printed("~/.tool.conf: a link to ") || !m.printed("~/.claude/skills: in the way, kept: alpha (a link to ") || !m.printed("~/.agents/skills: in the way, kept: delta (a real folder), alpha (a link to ") {
		t.Errorf("failed %v, output:\n%s", report.Failed, strings.Join(m.lines, "\n"))
	}
	report = m.apply(apply.Options{Unattended: true})
	if len(report.Failed) > 0 || m.read(".tool.conf") != "old\n" {
		t.Errorf("unattended: failed %v, tool.conf %q", report.Failed, m.read(".tool.conf"))
	}

	env := m.env("main")
	yes := &transcript{}
	env.Prompter = yes
	if _, err := apply.Run(context.Background(), env, apply.Options{}); err != nil {
		t.Fatal(err)
	}
	if len(yes.asked) != 1 || !strings.HasPrefix(yes.asked[0], "9 paths are in the way: ~/.agents/skills/delta (a real folder), ") || !strings.Contains(yes.asked[0], "Replacing moves 1 real file or folder aside to a .pre-aqt-rig path: ~/.agents/skills/delta (a real folder).") {
		t.Errorf("questions: %q", yes.asked)
	}
	if m.read(".tool.conf") != "tool\n" || m.read(".claude/skills/alpha/SKILL.md") != "# alpha\n" || m.read(".agents/skills/delta/SKILL.md") != "# delta\n" {
		t.Error("what was in the way was not replaced")
	}
	if info, err := os.Stat(filepath.Join(m.home, ".agents", "skills.pre-aqt-rig", "delta")); err != nil || !info.IsDir() {
		t.Errorf("the real folder delta did not move aside: %v", err)
	}
	if after := snapshot(t, old); !reflect.DeepEqual(before, after) {
		t.Error("replacing the links changed the folder they pointed into")
	}
}

func TestTheLinkCountIncludesTheLinksTheRunMade(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.apply(apply.Options{DryRun: true})
	if !m.printed("links 0 in place") {
		t.Errorf("a dry run counts a link it would make:\n%s", strings.Join(m.lines, "\n"))
	}
	m.lines = nil
	m.apply(apply.Options{})
	if !m.printed("link ~/.tool.conf: created") || !m.printed("links 1 in place") {
		t.Errorf("the first apply:\n%s", strings.Join(m.lines, "\n"))
	}
}

func TestDraftTemplate(t *testing.T) {
	t.Parallel()
	m := newMachine(t).withSteps()
	m.commitAll()
	m.apply(apply.Options{})
	m.setFile(settingsOf("draft"))
	if err := os.RemoveAll(filepath.Join(m.home, ".agents", "skills", "alpha")); err != nil {
		t.Fatal(err)
	}
	report := m.apply(apply.Options{Unattended: true})
	if !strings.Contains(m.read(".config/app/settings.json"), `"opus"`) {
		t.Errorf("an unattended run wrote a file with uncommitted changes: %s", m.read(".config/app/settings.json"))
	}
	if !reflect.DeepEqual(report.HeldBack, []string{"common/rig.ts"}) {
		t.Errorf("held back = %v", report.HeldBack)
	}
	if strings.Count(m.read("log"), "install") != 1 {
		t.Error("an unattended run ran a step while holding back")
	}
	if !fileExists(filepath.Join(m.home, ".agents", "skills", "alpha", "SKILL.md")) {
		t.Error("an unattended run that held back did not link skills")
	}
	st, _ := state.Open(m.home).Load()
	if st.Apply == nil || len(st.Apply.HeldBack) == 0 {
		t.Errorf("the hold-back is not recorded: %+v", st.Apply)
	}
	if m.read(".tool.conf") != "tool\n" || !st.LinkPaths()[filepath.Join(m.home, ".tool.conf")] {
		t.Errorf("a held run lost a link or its record: tool.conf %q, records %v", m.read(".tool.conf"), st.Links)
	}
	m.apply(apply.Options{})
	if !strings.Contains(m.read(".config/app/settings.json"), `"draft"`) {
		t.Error("a run from the terminal did not render the draft")
	}
}

func TestApplyRecordsTheCommitItRead(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.commitAll()
	head := func() string {
		out, err := exec.Command("git", "-C", m.repo, "rev-parse", "HEAD").Output()
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(out))
	}
	read := head()
	m.write("extra/extra.conf", "later\n")
	m.git("commit", "-q", "-am", "a commit that arrives while apply runs")
	m.git("switch", "-q", "--detach", "HEAD^")
	env := m.env("main")
	env.Print = func(_ apply.Level, label, _ string) {
		if label == "profile" {
			m.git("switch", "-q", "main")
		}
	}
	if _, err := apply.Run(context.Background(), env, apply.Options{}); err != nil {
		t.Fatal(err)
	}
	if st, _ := state.Open(m.home).Load(); st.Apply == nil || st.Apply.Head != read {
		t.Errorf("recorded %+v, want the commit apply read, %s; the newer %s never ran", st.Apply, read, head())
	}
}

func TestAnApplyThatStopsReplacesTheLastResult(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.apply(apply.Options{})
	m.config.Profiles = map[string]rigtest.Profile{"main": {OS: "bsd", Use: []string{"common"}}}
	rigtest.Write(t, m.repo, m.config)
	if _, err := apply.Run(context.Background(), m.env("main"), apply.Options{}); err == nil {
		t.Fatal("a broken profile applied")
	}
	st, _ := state.Open(m.home).Load()
	if st.Apply == nil || st.Apply.Error == "" || len(st.Links) == 0 {
		t.Errorf("the state after an apply that stopped: %+v", st)
	}
}

func TestAnInterruptedApplyStopsBeforeTheNextCallAndKeepsTheLinksItMade(t *testing.T) {
	t.Parallel()
	m := newMachine(t).withSteps()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	env := m.env("main")
	env.Print = func(_ apply.Level, label, _ string) {
		if label == "link" {
			cancel()
		}
	}
	if _, err := apply.Run(ctx, env, apply.Options{}); err == nil {
		t.Error("an interrupted apply succeeded")
	}
	st, _ := state.Open(m.home).Load()
	if st.Apply == nil || st.Apply.Error == "" || len(st.Links) == 0 {
		t.Errorf("the state after an interrupted apply: %+v", st)
	}
	if fileExists(filepath.Join(m.home, ".gitconfig")) || fileExists(filepath.Join(m.home, ".agents", "skills", "alpha")) {
		t.Error("an interrupted apply went on to the calls after the link, or to the skill links")
	}
	if log := m.read("log"); log != "install\n" {
		t.Errorf("log = %q; the step before the link runs, the one after it does not", log)
	}
	m.apply(apply.Options{})
	if st, _ := state.Open(m.home).Load(); st.Apply.Error != "" || !strings.Contains(m.read("log"), "after") {
		t.Errorf("the next apply did not finish: %+v", st.Apply)
	}
}

func TestAnUnattendedRunInterruptedBeforeItHoldsBackLinksNoSkill(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.commitAll()
	m.setFile(settingsOf("draft"))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	env := m.env("main")
	env.Print = func(_ apply.Level, label, _ string) {
		if label == "held" {
			cancel()
		}
	}
	report, err := apply.Run(ctx, env, apply.Options{Unattended: true})
	if err == nil || len(report.HeldBack) == 0 {
		t.Errorf("held back %v, error %v", report.HeldBack, err)
	}
	if fileExists(filepath.Join(m.home, ".agents", "skills", "alpha")) {
		t.Error("a cancelled run linked a skill")
	}
}

func TestAnApplyThatStopsBeforeLinkingKeepsTheLinkRecordsOfAnotherApply(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	env := m.env("main")
	other := env
	env.Print = func(_ apply.Level, label, _ string) {
		if label == "profile" {
			if _, err := apply.Run(context.Background(), other, apply.Options{}); err != nil {
				t.Fatal(err)
			}
			cancel()
		}
	}
	if _, err := apply.Run(ctx, env, apply.Options{}); err == nil {
		t.Fatal("an interrupted apply succeeded")
	}
	if st, _ := state.Open(m.home).Load(); len(st.Links) == 0 {
		t.Error("the failed apply erased the link records the other apply saved")
	}
}

func TestMissingValuesWithoutATerminalMakeOnlyThatFileWaitAndFailNothing(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.setFile(gitconfigOf("[user]\n  email = ", rigtest.Env("git_email"), "\n"))
	report := m.apply(apply.Options{})
	if len(report.Failed) > 0 || fileExists(filepath.Join(m.home, ".gitconfig")) || !m.printed("file ~/.gitconfig: waits for git_email") {
		t.Errorf("failed %v, output:\n%s", report.Failed, strings.Join(m.lines, "\n"))
	}
	if st, _ := state.Open(m.home).Load(); st.Apply == nil || !slices.Equal(st.Apply.Waiting, []string{"~/.gitconfig"}) || len(st.Apply.Failed) > 0 {
		t.Errorf("saved %+v", st.Apply)
	}
	if !strings.Contains(m.read(".config/app/settings.json"), "opus") {
		t.Error("one file waiting for values stopped the others")
	}
}

func TestOverwriteNeedsAGeneratedFile(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	_, err := apply.Run(context.Background(), m.env("main"), apply.Options{Overwrite: []string{"nope"}})
	if !errors.Is(err, apply.ErrUnknownFile) {
		t.Errorf("error = %v", err)
	}
	if fileExists(filepath.Join(m.home, ".gitconfig")) {
		t.Error("a run with a bad --overwrite changed something")
	}
	m.apply(apply.Options{})
	m.setFile(gitconfigOf("new\n"))
	if err := os.WriteFile(filepath.Join(m.home, ".gitconfig"), []byte("app\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	m.apply(apply.Options{Overwrite: []string{"~/.gitconfig"}})
	if m.read(".gitconfig") != "new\n" {
		t.Errorf("gitconfig = %q", m.read(".gitconfig"))
	}
}

func TestRemindsOfOwnSkillsNotCommitted(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.write("common/agents/upstream-skills.json", `{"sources": [{"skills": {"copied": "skills/copied"}}]}`)
	m.write("common/agents/skills/copied/SKILL.md", "# copied\n")
	m.commitAll()
	m.write("common/agents/skills/alpha/SKILL.md", "# alpha, edited\n")
	m.write("common/agents/skills/beta/SKILL.md", "# beta\n")
	m.write("common/agents/skills/copied/SKILL.md", "# copied, edited\n")
	m.apply(apply.Options{})
	if !m.printed("2 own skills not committed; aqt-rig sync commits them") {
		t.Errorf("output:\n%s", strings.Join(m.lines, "\n"))
	}
}

func fileExists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// symlink makes a link at path to target, and the folders above it. Where the link cannot be
// made, it calls fail: t.Fatal, or t.Skip in a test that needs a link only where the system can
// make one.
func symlink(t *testing.T, target, path string, fail func(...any)) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		fail(err)
	}
}

func snapshot(t *testing.T, roots ...string) map[string]string {
	t.Helper()
	found := map[string]string{}
	for _, root := range roots {
		err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			info, err := os.Lstat(path)
			if err != nil {
				return err
			}
			if d.IsDir() {
				found[path] = "folder"
				return nil
			}
			target, _ := os.Readlink(path)
			found[path] = fmt.Sprintf("%v %d %v %s", info.Mode(), info.Size(), info.ModTime().UnixNano(), target)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return found
}

func TestALinkIntoAnotherCheckoutKeepsTheAppsKeys(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, base, foreign, want, dryRun string
	}{
		{
			name:    "no base, as at a cutover",
			foreign: `{"model": "opus", "theme": "light", "appKey": 1}`,
			want:    `{"model": "opus", "theme": "light", "appKey": 1}`,
			dryRun:  "a yes makes it a real file with the content it points to, unchanged: keeps the file's own theme",
		},
		{
			name:    "a base from an earlier rendering",
			base:    `[{"address": ["model"], "base": "opus", "profile": "main"}, {"address": ["theme"], "base": "light", "profile": "main"}]`,
			foreign: `{"model": "opus", "theme": "light", "appKey": 1}`,
			want:    `{"model": "opus", "theme": "dark", "appKey": 1}`,
			dryRun:  "a yes makes it a real file and changes its content: would be updated",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			m := newMachine(t)
			foreign := filepath.Join(t.TempDir(), "out", "config-app-settings.json")
			if err := os.MkdirAll(filepath.Dir(foreign), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(foreign, []byte(test.foreign), 0o644); err != nil {
				t.Fatal(err)
			}
			target := filepath.Join(m.home, ".config", "app", "settings.json")
			symlink(t, foreign, target, t.Fatal)
			if test.base != "" {
				if err := state.Open(m.home).SaveRecords(settingsRecords(t, test.base)); err != nil {
					t.Fatal(err)
				}
			}

			m.apply(apply.Options{DryRun: true})
			if !m.printed("~/.config/app/settings.json: a link to ") || !m.printed(test.dryRun) {
				t.Errorf("dry run:\n%s", strings.Join(m.lines, "\n"))
			}
			env := m.env("main")
			env.Prompter = &transcript{}
			if _, err := apply.Run(context.Background(), env, apply.Options{}); err != nil {
				t.Fatal(err)
			}
			var got, want any
			if err := json.Unmarshal([]byte(m.read(".config/app/settings.json")), &got); err != nil {
				t.Fatalf("settings %q: %v", m.read(".config/app/settings.json"), err)
			}
			if err := json.Unmarshal([]byte(test.want), &want); err != nil {
				t.Fatal(err)
			}
			if _, isLink := links.Target(target); isLink || !reflect.DeepEqual(got, want) {
				t.Errorf("settings %q, still a link: %v", m.read(".config/app/settings.json"), isLink)
			}
			if data, err := os.ReadFile(foreign); err != nil || string(data) != test.foreign {
				t.Errorf("the file the link pointed to changed: %q %v", data, err)
			}
		})
	}
}

func TestAFileInTheWayThatWaitsForValuesIsInTheWayEverywhere(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.setFile(gitconfigOf("[user]\n  email = ", rigtest.Env("git_email"), "\n"))
	m.commitAll()
	foreign := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(foreign, []byte("[user]\n  name = old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(m.home, ".gitconfig")
	symlink(t, foreign, target, t.Fatal)
	yes := m.env("main")
	yes.Prompter = &transcript{}
	unattended := m.env("main")
	asked := &transcript{}
	unattended.Prompter = asked
	for _, run := range []struct {
		name string
		env  apply.Env
		opts apply.Options
	}{{"after a yes", yes, apply.Options{}}, {"unattended", unattended, apply.Options{Unattended: true}}} {
		m.lines = nil
		report, err := apply.Run(context.Background(), run.env, run.opts)
		if err != nil {
			t.Fatal(err)
		}
		st, err := state.Open(m.home).Load()
		if err != nil {
			t.Fatal(err)
		}
		if len(report.Waiting) > 0 || st.Apply == nil || len(st.Apply.Waiting) > 0 || len(report.Failed) > 0 {
			t.Errorf("%s: waiting %v, saved %+v", run.name, report.Waiting, st.Apply)
		}
		if !m.printed("~/.gitconfig: a link to ") || !m.printed("is in the way, kept") || !m.printed("waits for git_email") {
			t.Errorf("%s:\n%s", run.name, strings.Join(m.lines, "\n"))
		}
		if _, isLink := links.Target(target); !isLink || m.read(".gitconfig") != "[user]\n  name = old\n" {
			t.Errorf("%s: the link was replaced", run.name)
		}
	}
	if len(asked.asked) > 0 {
		t.Errorf("the unattended run asked %q", asked.asked)
	}
	s, err := status.Collect(context.Background(), status.Env{Home: m.home, Repo: m.repo, OS: m.os, Profile: "main", Getenv: unattended.Getenv, Now: time.Now})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(s.Files.Differ, func(d status.FileDifference) bool {
		return d.Name == "~/.gitconfig" && d.Difference == status.Obstructed
	}) {
		t.Errorf("status files %+v", s.Files)
	}
}

// apply names a file of this machine's own values that git does not ignore, also for a profile
// whose calls read no value, so it never loads Varlock.
func TestApplyNamesAValuesFileThatGitDoesNotIgnore(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.commitAll()
	m.write(".env.main.local", "EDITOR=nano\n")
	m.apply(apply.Options{DryRun: true})
	if !m.printed(".env.main.local holds this machine's values and git does not ignore it") {
		t.Errorf("no warning:\n%s", strings.Join(m.lines, "\n"))
	}
}

// The committed values of the profile it applies are an input; another profile's are not, and
// neither is this machine's own .env.main.local.
func TestAnUnattendedRunHoldsBackOnAnUncommittedEditOfTheProfilesValues(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.write(".env.main", "EDITOR=vi\n")
	m.commitAll()

	m.write(".env.other", "EDITOR=nano\n")
	m.write(".env.main.local", "EDITOR=nano\n")
	if report := m.apply(apply.Options{Unattended: true}); len(report.HeldBack) > 0 {
		t.Errorf("held back %v for files the profile does not commit", report.HeldBack)
	}
	m.write(".env.main", "EDITOR=code\n")
	report := m.apply(apply.Options{Unattended: true})
	if !reflect.DeepEqual(report.HeldBack, []string{".env.main"}) {
		t.Errorf("held back %v", report.HeldBack)
	}
}

func TestAnUnattendedRunHoldsBackOnAnInputThatIsALink(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.write("schema", "# @defaultRequired=false\n")
	symlink(t, "schema", filepath.Join(m.repo, ".env.schema"), t.Skip)
	m.commitAll()
	report := m.apply(apply.Options{Unattended: true})
	if !reflect.DeepEqual(report.HeldBack, []string{".env.schema"}) || !m.printed(".env.schema is not a regular file") || m.read(".tool.conf") != "" {
		t.Errorf("held back %v, link %q\n%s", report.HeldBack, m.read(".tool.conf"), strings.Join(m.lines, "\n"))
	}
}

func TestAnUnattendedRunAppliesAnImportOnlyWhenItEqualsHead(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, file, held string
		prepare          func(m *machine, file string)
	}{
		{"untracked", "common/local.ts", "common/local.ts is not in HEAD", func(m *machine, file string) {
			m.commitAll()
			m.write(file, "export {};\n")
		}},
		{"ignored", "common/local.ts", "common/local.ts is not in HEAD and ignored by .gitignore:2 (local.ts); skills only until each file matches HEAD", func(m *machine, file string) {
			m.write(".gitignore", ".rig/\nlocal.ts\n")
			m.write(file, "export {};\n")
			m.commitAll()
		}},
		{"changed", "common/local.ts", "common/local.ts differs from HEAD; skills only until each file matches HEAD", func(m *machine, file string) {
			m.write(file, "export {};\n")
			m.commitAll()
			m.write(file, "export const x = 1;\n")
		}},
		{"marked assume-unchanged", "common/local.ts", "common/local.ts differs from HEAD", func(m *machine, file string) {
			m.write(file, "export {};\n")
			m.commitAll()
			m.git("update-index", "--assume-unchanged", file)
			m.write(file, "export const x = 1;\n")
		}},
		{"in a nested repo", "common/nested/local.ts", "common/nested/local.ts is not in HEAD", func(m *machine, file string) {
			m.commitAll()
			m.write(file, "export {};\n")
			nested := filepath.Join(m.repo, "common", "nested")
			for _, args := range [][]string{{"init", "-q"}, {"add", "-A"}, {"-c", "commit.gpgsign=false", "commit", "-q", "-m", "nested"}} {
				if out, err := exec.Command("git", append([]string{"-C", nested}, args...)...).CombinedOutput(); err != nil {
					t.Fatalf("git %v: %v %s", args, err, out)
				}
			}
		}},
		{"tracked, unchanged and ignored", "common/local.ts", "", func(m *machine, file string) {
			m.write(file, "export {};\n")
			m.commitAll()
			m.write(".gitignore", ".rig/\nout/\nlocal.ts\n")
			m.git("commit", "-q", "-am", "ignore local.ts")
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			m := newMachine(t)
			_, built, err := rigtest.Files(m.config)
			if err != nil {
				t.Fatal(err)
			}
			built.Files = append(built.Files, c.file)
			t.Cleanup(config.UsePlan(m.repo, built))
			c.prepare(m, c.file)
			report := m.apply(apply.Options{Unattended: true})
			if c.held == "" {
				if len(report.HeldBack) > 0 || m.read(".tool.conf") != "tool\n" {
					t.Errorf("held back %v, link %q\n%s", report.HeldBack, m.read(".tool.conf"), strings.Join(m.lines, "\n"))
				}
				return
			}
			if !reflect.DeepEqual(report.HeldBack, []string{c.file}) || !m.printed(c.held) || m.read(".tool.conf") != "" {
				t.Errorf("held back %v, link %q\n%s", report.HeldBack, m.read(".tool.conf"), strings.Join(m.lines, "\n"))
			}
		})
	}
}

func TestAnUnattendedRunComparesAFolderInputWithHeadFileByFile(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, held, file string
		change           func(m *machine)
	}{
		{"clean", "", "", func(*machine) {}},
		{"untracked", "common/conf/new is not in HEAD", "common/conf/new", func(m *machine) { m.write("common/conf/new", "new\n") }},
		{"changed", "common/conf/a differs from HEAD", "common/conf/a", func(m *machine) { m.write("common/conf/a", "changed\n") }},
		{"an ignored build output", "common/conf/out is not in HEAD and ignored by common/conf/.gitignore:1 (/out); skills only until each file matches HEAD", "common/conf/out", func(m *machine) {
			m.write("common/conf/out", "built\n")
		}},
		{"deleted", "common/conf/deep/b differs from HEAD", "common/conf/deep/b", func(m *machine) {
			if err := os.Remove(filepath.Join(m.repo, "common/conf/deep/b")); err != nil {
				t.Fatal(err)
			}
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			m := newMachine(t).withSteps()
			_, built, err := rigtest.Files(m.config)
			if err != nil {
				t.Fatal(err)
			}
			built.Plan = bytes.Replace(built.Plan, []byte(`"check":{"shell":"false"}`), []byte(`"check":{"unchanged":"common/conf"}`), 1)
			t.Cleanup(config.UsePlan(m.repo, built))
			m.write("common/conf/a", "a\n")
			m.write("common/conf/deep/b", "b\n")
			m.write("common/conf/.gitignore", "/out\n")
			m.commitAll()
			c.change(m)
			report := m.apply(apply.Options{Unattended: true})
			if c.held == "" {
				if len(report.HeldBack) > 0 || m.read(".tool.conf") != "tool\n" {
					t.Errorf("held back %v, link %q\n%s", report.HeldBack, m.read(".tool.conf"), strings.Join(m.lines, "\n"))
				}
				return
			}
			if !reflect.DeepEqual(report.HeldBack, []string{c.file}) || !m.printed(c.held) || m.read(".tool.conf") != "" {
				t.Errorf("held back %v, link %q\n%s", report.HeldBack, m.read(".tool.conf"), strings.Join(m.lines, "\n"))
			}
		})
	}
}

func TestAnAgentTheConfigNoLongerNamesLosesItsSkillLinksAndNothingElse(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.apply(apply.Options{})
	if _, err := os.Lstat(filepath.Join(m.home, ".agents", "skills", "alpha")); err != nil {
		t.Fatalf("the first apply linked no skill for agents: %v", err)
	}
	if err := os.WriteFile(filepath.Join(m.home, ".agents", "skills", "notes.md"), []byte("mine\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	m.config.Skills = &rigtest.Skills{Agents: map[string]rigtest.Agent{"claude": {}}}
	rigtest.Write(t, m.repo, m.config)
	m.apply(apply.Options{})
	if _, err := os.Lstat(filepath.Join(m.home, ".agents", "skills", "alpha")); err == nil {
		t.Error("the link of an agent the config no longer names stayed")
	}
	if m.read(".agents/skills/notes.md") != "mine\n" {
		t.Error("the retired folder lost a file aqt-rig did not make")
	}
	if _, err := os.Lstat(filepath.Join(m.home, ".claude", "skills", "alpha")); err != nil {
		t.Errorf("claude lost its link: %v", err)
	}
}

func TestNothingIsRetiredWhenTheSkillsAreRefused(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.apply(apply.Options{})
	m.config.Skills = &rigtest.Skills{From: "elsewhere", Agents: map[string]rigtest.Agent{"claude": {}}}
	rigtest.Write(t, m.repo, m.config)
	_, _ = apply.Run(context.Background(), m.env("main"), apply.Options{})
	if _, err := os.Lstat(filepath.Join(m.home, ".agents", "skills", "alpha")); err != nil {
		t.Errorf("a refused skills phase retired a folder: %v", err)
	}
}

// A target typed without quotes reaches aqt-rig with ~ expanded by the shell.
func TestOverwriteTakesTheTargetAsTheShellExpandsIt(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	file := func(a string) rigtest.File {
		return rigtest.File{Target: "~/.config/app/settings.json", JSON: map[string]any{"file": a}}
	}
	m.setModule(rigtest.Module{Dir: "common", Files: []rigtest.File{file("a")}})
	m.apply(apply.Options{})
	m.writeHome(".config/app/settings.json", `{"file": "by an app"}`)
	m.setModule(rigtest.Module{Dir: "common", Files: []rigtest.File{file("a2")}})
	m.apply(apply.Options{Overwrite: []string{filepath.Join(m.home, ".config", "app", "settings.json")}})
	if got := m.read(".config/app/settings.json"); got != "{\n  \"file\": \"a2\"\n}\n" {
		t.Errorf("~/.config/app/settings.json = %s, want what the profile wants\n%s", got, strings.Join(m.lines, "\n"))
	}
}

func TestOverwriteRefusesAPathWithDotDot(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.apply(apply.Options{})
	m.setFile(gitconfigOf("new\n"))
	m.writeHome(".gitconfig", "app\n")
	_, err := apply.Run(context.Background(), m.env("main"), apply.Options{Overwrite: []string{m.home + "/jump/../.gitconfig"}})
	if !errors.Is(err, apply.ErrUnknownFile) || !strings.Contains(err.Error(), "name the file by its target") || m.read(".gitconfig") != "app\n" {
		t.Errorf("--overwrite with .. took the file: %v, %q", err, m.read(".gitconfig"))
	}
}

func TestAGeneratedFileKeepsItsModeWhenItsPartsChange(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no executable bit")
	}
	m := newMachine(t)
	m.setModule(rigtest.Module{Dir: "common", Files: []rigtest.File{{Target: "~/bin/tool.sh", Text: []any{"#!/bin/sh\necho one\n"}}}})
	m.apply(apply.Options{})
	path := filepath.Join(m.home, "bin", "tool.sh")
	if err := os.Chmod(path, 0o755); err != nil {
		t.Fatal(err)
	}
	m.setModule(rigtest.Module{Dir: "common", Files: []rigtest.File{{Target: "~/bin/tool.sh", Text: []any{"#!/bin/sh\necho two\n"}}}})
	m.apply(apply.Options{})
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o755 || m.read("bin/tool.sh") != "#!/bin/sh\necho two\n" {
		t.Errorf("mode = %v, content = %q; want 0755 and the new rendering", info.Mode().Perm(), m.read("bin/tool.sh"))
	}
}

// applied is the last apply as status --json shows it for this machine's repo.
func (m *machine) applied() status.Apply {
	m.t.Helper()
	return m.appliedIn(m.repo)
}

// appliedIn is the last apply as status --json shows it for repo.
func (m *machine) appliedIn(repo string) status.Apply {
	m.t.Helper()
	s, err := status.Collect(context.Background(), status.Env{Home: m.home, Repo: repo, OS: m.os, Profile: "main", Getenv: m.env("main").Getenv, Now: time.Now})
	if err != nil {
		m.t.Fatal(err)
	}
	return s.Apply
}

// describe lists changes as sorted lines, with paths under the home folder relative to it.
func (m *machine) describe(c state.Changes) []string {
	rel := func(path string) string {
		if path == "" {
			return ""
		}
		r, err := filepath.Rel(m.home, path)
		if err != nil {
			return path
		}
		return filepath.ToSlash(r)
	}
	var lines []string
	for _, s := range c.Steps {
		lines = append(lines, fmt.Sprintf("step %s %s", s.Name, s.Outcome))
	}
	for _, l := range c.Links {
		lines = append(lines, strings.TrimSpace(fmt.Sprintf("link %s %s %s %s", l.Action, rel(l.Path), l.Source, rel(l.MovedTo))))
	}
	for _, s := range c.Skills {
		lines = append(lines, fmt.Sprintf("skill %s %s/%s %s", s.Action, s.Agent, s.Skill, rel(s.Path)))
	}
	for _, f := range c.Files {
		lines = append(lines, fmt.Sprintf("file %s %s %s", f.Action, f.Name, rel(f.Path)))
	}
	slices.Sort(lines)
	return lines
}

func TestAnApplyRecordsWhatItChangedAndNoContent(t *testing.T) {
	t.Parallel()
	m := newMachine(t).withSteps()
	if err := os.WriteFile(filepath.Join(m.home, ".tool.conf"), []byte("mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	m.apply(apply.Options{ReplaceInTheWay: true})
	got := m.applied()
	want := []string{
		"file created ~/.config/app/settings.json .config/app/settings.json",
		"file created ~/.gitconfig .gitconfig",
		"link made .tool.conf " + filepath.Join(m.repo, "common", "tool.conf") + " .tool.conf.pre-aqt-rig",
		"skill linked ~/.agents/skills/alpha .agents/skills/alpha",
		"skill linked ~/.claude/skills/alpha .claude/skills/alpha",
		"step early installed",
		"step late installed",
	}
	if lines := m.describe(got.Changes); !slices.Equal(lines, want) {
		t.Errorf("changes:\n%s\nwant:\n%s", strings.Join(lines, "\n"), strings.Join(want, "\n"))
	}
	if got.StartedAt == nil || got.At == nil || got.StartedAt.After(*got.At) {
		t.Errorf("started %v, ended %v", got.StartedAt, got.At)
	}
	out, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	for _, content := range []string{"tester", "opus", "echo"} {
		if strings.Contains(string(out), content) {
			t.Errorf("the apply status holds %q from a file or a step: %s", content, out)
		}
	}
}

func TestAQuietApplyRecordsNothingAndAHeldBackOneOnlyWhatItDid(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	quiet := rigtest.Module{
		Dir:     "common",
		Link:    rigtest.Paths{{"~/.tool.conf", "tool.conf"}},
		Files:   []rigtest.File{gitconfigOf("[user]\n  name = ", rigtest.Fact("user"), "\n")},
		Install: []rigtest.Step{{Name: "early", Check: "true", Run: "false"}},
	}
	m.setModule(quiet)
	m.commitAll()
	m.apply(apply.Options{})
	m.apply(apply.Options{})
	if got := m.applied(); !reflect.DeepEqual(got.Changes, state.Changes{}) {
		t.Errorf("a second apply of the same commit changed %v", m.describe(got.Changes))
	}
	quiet.Files = []rigtest.File{gitconfigOf("[user]\n  name = ", rigtest.Fact("user"), ", edited\n")}
	m.setModule(quiet)
	m.git("commit", "-q", "-am", "edit the file")
	quiet.Install = []rigtest.Step{{Name: "early", Check: "true", Run: "exit 1"}}
	m.setModule(quiet)
	m.apply(apply.Options{Unattended: true})
	if got := m.applied(); got.State != status.ApplyHeldBack || !reflect.DeepEqual(got.Changes, state.Changes{}) {
		t.Fatalf("a run that held back: state %s, changes %v", got.State, m.describe(got.Changes))
	}
	m.git("commit", "-q", "-am", "commit the module edit")
	m.apply(apply.Options{})
	if lines := m.describe(m.applied().Changes); !slices.Equal(lines, []string{"file updated ~/.gitconfig .gitconfig"}) {
		t.Errorf("changes %v", lines)
	}
}

func TestAnInterruptedApplyRecordsOnlyWhatRanBeforeIt(t *testing.T) {
	t.Parallel()
	m := newMachine(t).withSteps()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	env := m.env("main")
	env.Print = func(_ apply.Level, label, _ string) {
		if label == "link" {
			cancel()
		}
	}
	if _, err := apply.Run(ctx, env, apply.Options{}); err == nil {
		t.Fatal("an interrupted apply succeeded")
	}
	want := []string{
		"link made .tool.conf " + filepath.Join(m.repo, "common", "tool.conf"),
		"step early installed",
	}
	if lines := m.describe(m.applied().Changes); !slices.Equal(lines, want) {
		t.Errorf("changes:\n%s\nwant:\n%s", strings.Join(lines, "\n"), strings.Join(want, "\n"))
	}
}

func TestTheStatusOfACheckoutLeavesOutTheChangesOfAnApplyOfAnotherEvenThroughAnAlias(t *testing.T) {
	t.Parallel()
	m := newMachine(t).withSteps()
	m.apply(apply.Options{})
	if m.applied().Changes.Steps == nil {
		t.Fatal("the first apply recorded no step")
	}
	other := newMachine(t)
	other.home = m.home
	other.config.Skills = nil
	other.config.Profiles = map[string]rigtest.Profile{"main": {OS: other.os, Use: []string{"common"}}}
	other.config.Modules = []rigtest.Module{{Dir: "common", Install: []rigtest.Step{{Name: "elsewhere", Check: "false", Run: "true"}}}}
	rigtest.Write(t, other.repo, other.config)
	alias := filepath.Join(t.TempDir(), "alias")
	symlink(t, other.repo, alias, t.Fatal)
	env := other.env("main")
	env.Repo = alias
	if _, err := apply.Run(context.Background(), env, apply.Options{}); err != nil {
		t.Fatal(err)
	}
	if lines := m.describe(other.applied().Changes); !slices.Contains(lines, "step elsewhere installed") {
		t.Errorf("the status of the checkout that applied lost its changes: %v", lines)
	}
	if err := os.Remove(alias); err != nil {
		t.Fatal(err)
	}
	symlink(t, m.repo, alias, t.Fatal)
	for _, repo := range []string{m.repo, alias} {
		if got := m.appliedIn(repo); !reflect.DeepEqual(got.Changes, state.Changes{}) {
			t.Errorf("the status of %s shows what an apply of %s changed: %v", repo, other.repo, m.describe(got.Changes))
		}
	}
}

func TestChangesSavedUnderAPathThatDoesNotResolveAreNeverShown(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.apply(apply.Options{})
	alias := filepath.Join(t.TempDir(), "alias")
	symlink(t, filepath.Join(t.TempDir(), "gone"), alias, t.Fatal)
	if err := state.Open(m.home).Update(func(st *state.State) { st.Apply.Repo = alias }); err != nil {
		t.Fatal(err)
	}
	if got := m.appliedIn(alias); !reflect.DeepEqual(got.Changes, state.Changes{}) {
		t.Errorf("the status of %s, which does not resolve, shows %v", alias, m.describe(got.Changes))
	}
	if err := state.Open(m.home).Update(func(st *state.State) { st.Apply.Repo = "" }); err != nil {
		t.Fatal(err)
	}
	if got := m.applied(); !reflect.DeepEqual(got.Changes, state.Changes{}) {
		t.Errorf("a result without a checkout shows %v", m.describe(got.Changes))
	}
}

func TestASkillLinkRemovedFromAFolderThatIsNoAgentsNamesNoAgent(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.apply(apply.Options{})
	m.config.Skills = &rigtest.Skills{Agents: map[string]rigtest.Agent{"claude": {}}}
	rigtest.Write(t, m.repo, m.config)
	m.apply(apply.Options{})
	if !m.printed("skills ~/.agents/skills: 1 unlinked") {
		t.Errorf("apply did not report the unlinked skills:\n%s", strings.Join(m.lines, "\n"))
	}
	skills := m.applied().Changes.Skills
	if lines := m.describe(state.Changes{Skills: skills}); !slices.Equal(lines, []string{"skill unlinked /alpha .agents/skills/alpha"}) {
		t.Fatalf("skill changes %v", lines)
	}
	out, err := json.Marshal(skills[0])
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), `"agent"`) {
		t.Errorf("the change names an agent: %s", out)
	}
}

func TestApplyReportsUnlinkedSkillsPerDroppedAgent(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.write("common/agents/skills/beta/SKILL.md", "# beta\n")
	m.apply(apply.Options{})
	m.config.Skills = &rigtest.Skills{Agents: map[string]rigtest.Agent{"claude": {}}}
	rigtest.Write(t, m.repo, m.config)
	m.apply(apply.Options{})
	if !m.printed("skills ~/.agents/skills: 2 unlinked") {
		t.Errorf("apply did not report 2 unlinked skills:\n%s", strings.Join(m.lines, "\n"))
	}
}

func TestALaterApplyRecordsWhatItRemovedMergedAndRanInVain(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.applyOther()
	if err := os.WriteFile(filepath.Join(m.home, ".config", "app", "settings.json"), []byte(`{"model": "opus", "theme": "light"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	m.setFile(settingsOf("sonnet"))
	m.config.Skills = &rigtest.Skills{Agents: map[string]rigtest.Agent{"agents": {}, "claude": {Exclude: []string{"alpha"}}}}
	m.setModule(rigtest.Module{
		Dir:     "common",
		Clean:   []string{"~"},
		Link:    rigtest.Paths{{"~/.tool.conf", "tool.conf"}},
		Files:   []rigtest.File{gitconfigOf("[user]\n  name = ", rigtest.Fact("user"), "\n"), settingsOf("sonnet")},
		Install: []rigtest.Step{{Name: "broken", Check: "false", Run: "exit 1"}},
	})
	m.apply(apply.Options{})
	want := []string{
		"file merged ~/.config/app/settings.json .config/app/settings.json",
		"link removed .extra.conf",
		"skill unlinked ~/.claude/skills/alpha .claude/skills/alpha",
		"step broken failed",
	}
	if lines := m.describe(m.applied().Changes); !slices.Equal(lines, want) {
		t.Errorf("changes:\n%s\nwant:\n%s", strings.Join(lines, "\n"), strings.Join(want, "\n"))
	}
}

// settingsRecords are records of ~/.config/app/settings.json that say aqt-rig wrote each leaf
// where nothing was, from records whose values are written as plain JSON.
func settingsRecords(t *testing.T, records string) state.StoreRecords {
	t.Helper()
	out := state.StoreRecords{Target: "~/.config/app/settings.json", Format: "json"}
	if err := json.Unmarshal([]byte(records), &out.Records); err != nil {
		t.Fatal(err)
	}
	for i, r := range out.Records {
		for _, raw := range []*json.RawMessage{&r.Before, &r.Base} {
			if len(*raw) == 0 {
				continue
			}
			v, err := doc.FromJSON(*raw)
			if err != nil {
				t.Fatal(err)
			}
			if *raw, err = doc.MarshalTyped(v); err != nil {
				t.Fatal(err)
			}
		}
		out.Records[i] = r
	}
	return out
}

// A held run applies nothing uncommitted: a draft that moves the skills to another folder neither
// removes the links of the committed folder nor links into the draft one.
func TestAHeldBackRunKeepsTheSkillsOfTheCommittedFolders(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.config.Skills = &rigtest.Skills{Agents: map[string]rigtest.Agent{"claude": {}}}
	rigtest.Write(t, m.repo, m.config)
	m.commitAll()
	m.apply(apply.Options{})
	m.config.Skills = &rigtest.Skills{Agents: map[string]rigtest.Agent{"agents": {}}}
	rigtest.Write(t, m.repo, m.config)
	if report := m.apply(apply.Options{Unattended: true}); len(report.HeldBack) == 0 {
		t.Fatal("the run did not hold back")
	}
	if _, err := os.Lstat(filepath.Join(m.home, ".claude", "skills", "alpha")); err != nil {
		t.Errorf("a held run removed a link of the committed folder: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(m.home, ".agents", "skills", "alpha")); err == nil {
		t.Error("a held run linked into a folder only the draft declares")
	}
	st, _ := state.Open(m.home).Load()
	if len(st.SkillLinks) != 1 || filepath.Base(filepath.Dir(filepath.Dir(st.SkillLinks[0].Path))) != ".claude" {
		t.Errorf("a held run changed the skill records: %+v", st.SkillLinks)
	}
}

// A held run keeps to the skill links the last apply made: a draft that widens a folder's
// selection links nothing more.
func TestAHeldBackRunKeepsTheSelectionOfTheLastApply(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.write("common/agents/skills/beta/SKILL.md", "# beta\n")
	m.config.Skills = &rigtest.Skills{Agents: map[string]rigtest.Agent{"claude": {Only: []string{"alpha"}}}}
	rigtest.Write(t, m.repo, m.config)
	m.commitAll()
	m.apply(apply.Options{})
	m.config.Skills = &rigtest.Skills{Agents: map[string]rigtest.Agent{"claude": {}}}
	rigtest.Write(t, m.repo, m.config)
	if report := m.apply(apply.Options{Unattended: true}); len(report.HeldBack) == 0 {
		t.Fatal("the run did not hold back")
	}
	if _, err := os.Lstat(filepath.Join(m.home, ".claude", "skills", "beta")); err == nil {
		t.Error("a held run linked a skill only the draft selects")
	}
	if _, err := os.Lstat(filepath.Join(m.home, ".claude", "skills", "alpha")); err != nil {
		t.Errorf("a held run lost a skill the last apply linked: %v", err)
	}
}

// A held run makes the links the last apply made also where the draft excludes the skill.
func TestAHeldBackRunKeepsASkillTheDraftExcludes(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.config.Skills = &rigtest.Skills{Agents: map[string]rigtest.Agent{"claude": {}}}
	rigtest.Write(t, m.repo, m.config)
	m.commitAll()
	m.apply(apply.Options{})
	alpha := filepath.Join(m.home, ".claude", "skills", "alpha")
	if err := os.Remove(alpha); err != nil {
		t.Fatal(err)
	}
	m.config.Skills = &rigtest.Skills{Agents: map[string]rigtest.Agent{"claude": {Exclude: []string{"alpha"}}}}
	rigtest.Write(t, m.repo, m.config)
	if report := m.apply(apply.Options{Unattended: true}); len(report.HeldBack) == 0 {
		t.Fatal("the run did not hold back")
	}
	if _, err := os.Lstat(alpha); err != nil {
		t.Errorf("a held run did not link a skill the last apply selected: %v", err)
	}
	if !m.printed("1 newly linked") {
		t.Errorf("a held run did not count the skill:\n%s", strings.Join(m.lines, "\n"))
	}

	// A skill the last apply left out, as its command is missing, stays unlinked.
	m.config.Skills = &rigtest.Skills{Agents: map[string]rigtest.Agent{"claude": {}}, Requires: map[string]string{"alpha": "no-such-command"}}
	rigtest.Write(t, m.repo, m.config)
	m.commitAll()
	m.apply(apply.Options{})
	m.config.Skills = &rigtest.Skills{Agents: map[string]rigtest.Agent{"claude": {Exclude: []string{"alpha"}}}, Requires: map[string]string{"alpha": "no-such-command"}}
	rigtest.Write(t, m.repo, m.config)
	if report := m.apply(apply.Options{Unattended: true}); len(report.HeldBack) == 0 {
		t.Fatal("the second run did not hold back")
	}
	if _, err := os.Lstat(alpha); err == nil {
		t.Error("a held run linked a skill whose command is missing")
	}
}

// A held run takes no skill from a draft source, and does not report a removal it skipped.
func TestAHeldBackRunTakesNoDraftSourceAndReportsNoSkippedRemoval(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.write("other/skills/alpha/SKILL.md", "# alpha, the draft\n")
	m.config.Skills = &rigtest.Skills{Agents: map[string]rigtest.Agent{"claude": {}}}
	rigtest.Write(t, m.repo, m.config)
	m.commitAll()
	m.apply(apply.Options{})

	m.write("rig.yaml", "sync: {commit: [common/agents/skills, other/skills]}\n")
	m.config.Skills = &rigtest.Skills{From: "other/skills", Agents: map[string]rigtest.Agent{"claude": {}}}
	rigtest.Write(t, m.repo, m.config)
	if report := m.apply(apply.Options{Unattended: true}); len(report.HeldBack) == 0 {
		t.Fatal("the run did not hold back")
	}
	if target, _ := links.Target(filepath.Join(m.home, ".claude", "skills", "alpha")); !strings.Contains(filepath.ToSlash(target), "common/agents/skills") {
		t.Errorf("a held run linked alpha from a draft source: %s", target)
	}

	m.write("rig.yaml", "")
	m.config.Skills = &rigtest.Skills{Agents: map[string]rigtest.Agent{"claude": {Exclude: []string{"alpha"}}}}
	rigtest.Write(t, m.repo, m.config)
	m.apply(apply.Options{Unattended: true})
	if m.printed("unlinked") {
		t.Error("a held run reported a removal it did not make")
	}
	if _, err := os.Lstat(filepath.Join(m.home, ".claude", "skills", "alpha")); err != nil {
		t.Errorf("a held run removed a link: %v", err)
	}
}

// pointsAt says whether the link at path points at target.
func pointsAt(path, target string) bool {
	got, ok := links.Target(path)
	return ok && links.SamePath(got, links.Canonical(target))
}

// folderLink makes a link at path to the folder target, as an installer makes one, and the folders
// above it.
func folderLink(t *testing.T, path, target string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := links.Make(path, target); err != nil {
		t.Fatal(err)
	}
}

// Firecrawl links each of its skills from ~/.agents/skills into ~/.claude/skills, and a reinstall
// takes the folders away for a moment. Its links point nowhere then, and stay.
func TestAnotherToolsDeadLinksInAnAgentFolderStay(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	tool := filepath.Join(m.home, ".agents", "skills", "firecrawl")
	link := filepath.Join(m.home, ".claude", "skills", "firecrawl")
	folderLink(t, link, tool)
	if err := os.RemoveAll(tool); err != nil {
		t.Fatal(err)
	}
	m.apply(apply.Options{})
	if !pointsAt(link, tool) {
		t.Errorf("another tool's dead link was removed:\n%s", strings.Join(m.lines, "\n"))
	}
}

// A link at a skill's path that aqt-rig did not make is in the way, also when it points nowhere or
// into the repo, and only a yes replaces it.
func TestALinkAqtRigDidNotMakeAtASkillsPathIsInTheWay(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	dead := filepath.Join(m.home, ".tool", "alpha")
	intoRepo := filepath.Join(m.repo, "old", "alpha")
	folderLink(t, filepath.Join(m.home, ".claude", "skills", "alpha"), dead)
	folderLink(t, filepath.Join(m.home, ".agents", "skills", "alpha"), intoRepo)
	if err := os.RemoveAll(dead); err != nil {
		t.Fatal(err)
	}
	report := m.apply(apply.Options{})
	if !pointsAt(filepath.Join(m.home, ".claude", "skills", "alpha"), dead) || !pointsAt(filepath.Join(m.home, ".agents", "skills", "alpha"), intoRepo) {
		t.Errorf("a link aqt-rig did not make was replaced without a yes:\n%s", strings.Join(m.lines, "\n"))
	}
	if len(report.InTheWay) != 2 {
		t.Errorf("in the way %v, want both links", report.InTheWay)
	}
	m.applyAtTerminal("main")
	source := filepath.Join(m.repo, "common", "agents", "skills", "alpha")
	if !pointsAt(filepath.Join(m.home, ".claude", "skills", "alpha"), source) || !pointsAt(filepath.Join(m.home, ".agents", "skills", "alpha"), source) {
		t.Errorf("a yes did not replace the links:\n%s", strings.Join(m.lines, "\n"))
	}
}

// A link the owner made to a skill stays: one to a skill the agent does not get, and one to a skill
// it gets, which counts as linked, once the skill is left out later.
func TestALinkTheOwnerMadeToASkillStays(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	source := filepath.Join(m.repo, "common", "agents", "skills", "alpha")
	excluded := filepath.Join(m.home, ".claude", "skills", "alpha")
	linked := filepath.Join(m.home, ".agents", "skills", "alpha")
	folderLink(t, excluded, source)
	folderLink(t, linked, source)
	m.config.Skills = &rigtest.Skills{Agents: map[string]rigtest.Agent{"agents": {}, "claude": {Exclude: []string{"alpha"}}}}
	rigtest.Write(t, m.repo, m.config)
	m.apply(apply.Options{})
	if !pointsAt(excluded, source) {
		t.Errorf("the owner's link to an excluded skill was removed:\n%s", strings.Join(m.lines, "\n"))
	}
	if !m.printed("~/.agents/skills: 1 linked") {
		t.Errorf("the owner's link in place does not count as linked:\n%s", strings.Join(m.lines, "\n"))
	}
	m.config.Skills = &rigtest.Skills{Agents: map[string]rigtest.Agent{"agents": {Exclude: []string{"alpha"}}, "claude": {Exclude: []string{"alpha"}}}}
	rigtest.Write(t, m.repo, m.config)
	m.apply(apply.Options{})
	if !pointsAt(linked, source) {
		t.Errorf("the owner's link was removed once the skill was left out:\n%s", strings.Join(m.lines, "\n"))
	}
}

// A skill folder a yes moved aside comes back once aqt-rig stops linking the skill there.
func TestASkillFolderMovedAsideComesBackWhenTheSkillIsLeftOut(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.writeHome(".claude/skills/alpha/SKILL.md", "# mine\n")
	m.applyAtTerminal("main")
	if !pointsAt(filepath.Join(m.home, ".claude", "skills", "alpha"), filepath.Join(m.repo, "common", "agents", "skills", "alpha")) {
		t.Fatalf("a yes did not link alpha:\n%s", strings.Join(m.lines, "\n"))
	}
	m.config.Skills = &rigtest.Skills{Agents: map[string]rigtest.Agent{"agents": {}, "claude": {Exclude: []string{"alpha"}}}}
	rigtest.Write(t, m.repo, m.config)
	m.apply(apply.Options{})
	if _, isLink := links.Target(filepath.Join(m.home, ".claude", "skills", "alpha")); isLink || m.read(".claude/skills/alpha/SKILL.md") != "# mine\n" {
		t.Errorf("the folder moved aside did not come back:\n%s", strings.Join(m.lines, "\n"))
	}
	if fileExists(filepath.Join(m.home, ".claude", "skills.pre-aqt-rig", "alpha")) {
		t.Error("the copy stayed beside the skills folder")
	}
}

// A release before 0.8 recorded no single skill link, only where it linked skills from and into.
// The first apply adopts the links there that point at the skill of their own name in that source,
// and drops the layout, so from then on only records count.
func TestTheFirstApplyAfterAnUpgradeAdoptsTheSkillLinksAnEarlierReleaseMade(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.write("common/agents/skills/beta/SKILL.md", "# beta\n")
	source := filepath.Join(m.repo, "common", "agents", "skills")
	claude := filepath.Join(m.home, ".claude", "skills")
	folderLink(t, filepath.Join(claude, "alpha"), filepath.Join(source, "alpha"))
	folderLink(t, filepath.Join(claude, "beta"), filepath.Join(source, "beta"))
	tool := filepath.Join(m.home, ".agents", "skills", "firecrawl")
	folderLink(t, filepath.Join(claude, "firecrawl"), tool)
	if err := os.RemoveAll(tool); err != nil {
		t.Fatal(err)
	}
	if err := state.Open(m.home).Update(func(st *state.State) { st.Skills = &state.SkillLayout{Source: source, Dirs: []string{claude}} }); err != nil {
		t.Fatal(err)
	}
	m.config.Skills = &rigtest.Skills{Agents: map[string]rigtest.Agent{"agents": {}, "claude": {Exclude: []string{"beta"}}}}
	rigtest.Write(t, m.repo, m.config)
	m.apply(apply.Options{})
	if !pointsAt(filepath.Join(claude, "alpha"), filepath.Join(source, "alpha")) || fileExists(filepath.Join(claude, "beta")) || !pointsAt(filepath.Join(claude, "firecrawl"), tool) {
		t.Errorf("the adopted links are not aqt-rig's, or another tool's link is:\n%s", strings.Join(m.lines, "\n"))
	}
	if st, _ := state.Open(m.home).Load(); st.Skills != nil || len(st.SkillLinks) != 3 {
		t.Errorf("after the adoption the layout is %+v and the records %+v", st.Skills, st.SkillLinks)
	}
	folderLink(t, filepath.Join(claude, "beta"), filepath.Join(source, "beta"))
	m.apply(apply.Options{})
	if !pointsAt(filepath.Join(claude, "beta"), filepath.Join(source, "beta")) {
		t.Errorf("a link the owner made after the adoption was removed:\n%s", strings.Join(m.lines, "\n"))
	}
}

// A run cut off after it made the skill links and before it saved the state already recorded them,
// so leaving the skill out later removes the link.
func TestASkillLinkMadeByARunCutOffBeforeTheSaveIsStillAqtRigs(t *testing.T) {
	m := newMachine(t)
	m.applyCutAt(engine.Written)
	alpha := filepath.Join(m.home, ".claude", "skills", "alpha")
	if !pointsAt(alpha, filepath.Join(m.repo, "common", "agents", "skills", "alpha")) {
		t.Fatalf("the run was cut off before it linked alpha:\n%s", strings.Join(m.lines, "\n"))
	}
	m.config.Skills = &rigtest.Skills{Agents: map[string]rigtest.Agent{"agents": {}, "claude": {Exclude: []string{"alpha"}}}}
	rigtest.Write(t, m.repo, m.config)
	m.apply(apply.Options{})
	if fileExists(alpha) {
		t.Errorf("the link the cut-off run made is not aqt-rig's:\n%s", strings.Join(m.lines, "\n"))
	}
}
