package generated_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/generated"
	"github.com/Aquitano/aqt-rig/internal/links"
	"github.com/Aquitano/aqt-rig/internal/state"
)

const (
	settingsTemplate = `{"model": "opus", "env": {"TIMEOUT": "120000"}, "theme": "dark"}`
	gitconfig        = "[user]\n  name = me\n"
)

// machine is one home folder and checkout with a settings.json and a gitconfig template.
type machine struct {
	t         *testing.T
	repo      string
	home      string
	store     state.Store
	recorded  map[string]bool
	overwrite map[string]bool
	replace   map[string]links.Found
}

func newMachine(t *testing.T) *machine {
	t.Helper()
	m := &machine{t: t, repo: t.TempDir(), home: t.TempDir(), recorded: map[string]bool{}, overwrite: map[string]bool{}, replace: map[string]links.Found{}}
	m.store = state.Open(m.home)
	m.template("settings.json.template", settingsTemplate)
	m.template("gitconfig.template", gitconfig)
	return m
}

func (m *machine) template(name, text string) {
	m.t.Helper()
	if err := os.WriteFile(filepath.Join(m.repo, name), []byte(text), 0o644); err != nil {
		m.t.Fatal(err)
	}
}

func (m *machine) files() []generated.File {
	return []generated.File{
		{Target: "~/.claude/settings.json", Name: "claude-settings.json", Template: filepath.Join(m.repo, "settings.json.template")},
		{Target: "~/.gitconfig", Name: "gitconfig", Template: filepath.Join(m.repo, "gitconfig.template")},
	}
}

func (m *machine) env() generated.Env {
	return generated.Env{Repo: m.repo, Home: m.home, Store: m.store, Variables: map[string]string{"os": "linux"}, Overwrite: m.overwrite, Recorded: m.recorded, Replace: m.replace}
}

// target is where a file by its name is written in the home folder.
func (m *machine) target(name string) string {
	return map[string]string{"claude-settings.json": filepath.Join(m.home, ".claude", "settings.json"), "gitconfig": filepath.Join(m.home, ".gitconfig")}[name]
}

// apply plans and executes, and returns each file's state by name.
func (m *machine) apply() map[string]generated.Outcome {
	m.t.Helper()
	got := map[string]generated.Outcome{}
	for _, o := range generated.Execute(m.env(), generated.Plan(m.env(), m.files())) {
		got[o.Name] = o
	}
	return got
}

func (m *machine) live(name string) string {
	m.t.Helper()
	data, err := os.ReadFile(m.target(name))
	if err != nil {
		m.t.Fatal(err)
	}
	return string(data)
}

func (m *machine) edit(name, text string) {
	m.t.Helper()
	if err := os.MkdirAll(filepath.Dir(m.target(name)), 0o755); err != nil {
		m.t.Fatal(err)
	}
	if err := os.WriteFile(m.target(name), []byte(text), 0o644); err != nil {
		m.t.Fatal(err)
	}
}

func (m *machine) settings() map[string]any {
	m.t.Helper()
	var v map[string]any
	if err := json.Unmarshal([]byte(m.live("claude-settings.json")), &v); err != nil {
		m.t.Fatal(err)
	}
	return v
}

func TestOutputNames(t *testing.T) {
	for target, want := range map[string]string{"~/.gitconfig": "gitconfig", "~/.npmrc": "npmrc", "~/.claude/settings.json": "claude-settings.json"} {
		if got := generated.OutputName(target); got != want {
			t.Errorf("%s: %s, want %s", target, got, want)
		}
	}
}

func TestFirstRunCreatesThenStaysInStep(t *testing.T) {
	m := newMachine(t)
	if got := m.apply(); got["gitconfig"].State != generated.Created || m.live("gitconfig") != gitconfig {
		t.Fatalf("first run: %v, %q", got["gitconfig"].State, m.live("gitconfig"))
	}
	m.edit("claude-settings.json", "{\n    \"theme\": \"dark\",\n    \"model\": \"opus\",\n    \"env\": {\"TIMEOUT\": \"120000\"}\n}\n")
	got := m.apply()
	if got["gitconfig"].State != generated.InStep || got["claude-settings.json"].State != generated.InStep {
		t.Errorf("second run: %v, %v", got["gitconfig"].State, got["claude-settings.json"].State)
	}
	if got["claude-settings.json"].Write {
		t.Error("a JSON file that differs only in formatting was rewritten")
	}
}

// Scenario 11 of sim/sim.py.
func TestGeneratedFiles(t *testing.T) {
	dev, other := newMachine(t), newMachine(t)
	dev.apply()
	other.apply()
	dev.edit("claude-settings.json", `{"model": "sonnet", "env": {"TIMEOUT": "120000"}, "theme": "light"}`)
	dev.edit("gitconfig", "[user]\n  name = me\n[credential]\n  helper = gh\n")
	got := dev.apply()
	if got["claude-settings.json"].State != generated.AppEdited || dev.settings()["model"] != "sonnet" {
		t.Errorf("an app edit with an unchanged template: %v, model %v", got["claude-settings.json"].State, dev.settings()["model"])
	}

	for _, m := range []*machine{dev, other} {
		m.template("settings.json.template", `{"model": "opus", "env": {"TIMEOUT": "600000", "NEW": "1"}, "theme": "dim"}`)
		m.template("gitconfig.template", "[user]\n  name = me\n[pull]\n  rebase = true\n")
	}
	got = dev.apply()
	merged := dev.settings()
	if !reflect.DeepEqual(merged["env"], map[string]any{"TIMEOUT": "600000", "NEW": "1"}) || merged["model"] != "sonnet" {
		t.Errorf("the template change did not arrive beside the app edit: %v", merged)
	}
	if merged["theme"] != "light" || !reflect.DeepEqual(got["claude-settings.json"].Conflicts, []string{"theme"}) {
		t.Errorf("a key both changed: theme %v, conflicts %v", merged["theme"], got["claude-settings.json"].Conflicts)
	}
	if got["gitconfig"].State != generated.Waiting || dev.live("gitconfig") != "[user]\n  name = me\n[credential]\n  helper = gh\n" {
		t.Errorf("a non-JSON file both changed: %v, %q", got["gitconfig"].State, dev.live("gitconfig"))
	}

	again := dev.apply()
	if !reflect.DeepEqual(dev.settings(), merged) || again["gitconfig"].State != generated.Waiting || again["claude-settings.json"].State != generated.AppEdited {
		t.Errorf("a second run changed something: %v, %v", again["claude-settings.json"].State, again["gitconfig"].State)
	}

	got = other.apply()
	if got["claude-settings.json"].State != generated.Updated || other.settings()["theme"] != "dim" || got["gitconfig"].State != generated.Updated {
		t.Errorf("an untouched machine: %v, %v", got["claude-settings.json"].State, got["gitconfig"].State)
	}
}

// Scenario 25 of sim/sim.py.
func TestBrokenLiveJSON(t *testing.T) {
	m := newMachine(t)
	m.apply()
	m.edit("claude-settings.json", `{"model":`)
	m.template("settings.json.template", `{"model": "updated"}`)
	got := m.apply()["claude-settings.json"]
	if got.State != generated.BrokenLive || m.live("claude-settings.json") != `{"model":` {
		t.Errorf("a half-written file: %v, %q", got.State, m.live("claude-settings.json"))
	}
	m.edit("claude-settings.json", settingsTemplate)
	if got := m.apply()["claude-settings.json"]; got.State != generated.Updated || m.settings()["model"] != "updated" {
		t.Errorf("once valid again: %v, %v", got.State, m.settings())
	}
}

func TestALiveFileThatCannotBeReadIsKeptAndNotCalledBrokenJSON(t *testing.T) {
	m := newMachine(t)
	m.apply()
	live := m.target("claude-settings.json")
	if err := os.Remove(live); err != nil {
		t.Fatal(err)
	}
	// A link into the repo holds the live version, and this one points at a folder.
	if err := os.Mkdir(filepath.Join(m.repo, "folder"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(m.repo, "folder"), live); err != nil {
		t.Fatal(err)
	}
	got := m.apply()["claude-settings.json"]
	if info, err := os.Stat(live); got.State != generated.Unreadable || got.Err == nil || err != nil || !info.IsDir() {
		t.Errorf("a live file that cannot be read: %v, %v; still in place: %v", got.State, got.Err, err)
	}
	if c := generated.Compare(m.env(), m.files()[:1], nil)[0]; c.Difference != generated.CannotRead || c.Err == nil {
		t.Errorf("compared, a live file that cannot be read: %v, %v", c.Difference, c.Err)
	}
}

// Scenario 26 of sim/sim.py.
func TestJSONTypes(t *testing.T) {
	m := newMachine(t)
	m.template("settings.json.template", `{"value": 1}`)
	m.apply()
	m.edit("claude-settings.json", `{"value": true}`)
	m.template("settings.json.template", `{"value": 2}`)
	m.apply()
	if m.settings()["value"] != true {
		t.Errorf("value = %v, want the app's true", m.settings()["value"])
	}
}

func TestLargeIntegersCompareExactly(t *testing.T) {
	m := newMachine(t)
	m.template("settings.json.template", `{"id": 9007199254740992}`)
	m.apply()
	m.edit("claude-settings.json", `{"id": 9007199254740993}`)
	m.template("settings.json.template", `{"id": 42}`)
	m.apply()
	if live := m.live("claude-settings.json"); !strings.Contains(live, "9007199254740993") {
		t.Errorf("the app's 9007199254740993 was taken for the base and replaced: %s", live)
	}
}

func TestAnUpdateReplacesTheFileInsteadOfTruncatingIt(t *testing.T) {
	m := newMachine(t)
	m.apply()
	// A second name for the old file shows whether its bytes were ever cut short.
	second := filepath.Join(t.TempDir(), "old")
	if err := os.Link(m.target("gitconfig"), second); err != nil {
		t.Fatal(err)
	}
	m.template("gitconfig.template", "[user]\n  name = updated\n")
	m.apply()
	if old, _ := os.ReadFile(second); string(old) != gitconfig || m.live("gitconfig") != "[user]\n  name = updated\n" {
		t.Errorf("the old file reads %q, the new one %q", old, m.live("gitconfig"))
	}
}

func TestOverwrite(t *testing.T) {
	m := newMachine(t)
	m.apply()
	m.edit("gitconfig", "edited by an app\n")
	m.overwrite["gitconfig"] = true
	if got := m.apply()["gitconfig"]; got.State != generated.Overwritten || m.live("gitconfig") != gitconfig {
		t.Errorf("overwrite: %v, %q", got.State, m.live("gitconfig"))
	}
	if got := m.apply()["gitconfig"]; got.State != generated.InStep {
		t.Errorf("overwrite of a file in step: %v", got.State)
	}
}

func TestWithoutABaseADifferentFileIsKept(t *testing.T) {
	m := newMachine(t)
	m.edit("gitconfig", "written by hand\n")
	m.edit("claude-settings.json", settingsTemplate)
	got := m.apply()
	if got["gitconfig"].State != generated.Waiting || m.live("gitconfig") != "written by hand\n" {
		t.Errorf("a different file: %v, %q", got["gitconfig"].State, m.live("gitconfig"))
	}
	if got["claude-settings.json"].State != generated.InStep {
		t.Errorf("a file that matches the rendering: %v", got["claude-settings.json"].State)
	}
	if _, ok, _ := m.store.Base("claude-settings.json"); !ok {
		t.Error("a file that matches the rendering was not adopted as the base")
	}
}

func TestTemplatesThatCannotRender(t *testing.T) {
	m := newMachine(t)
	m.template("gitconfig.template", "[user]\n  email = {{ git_email }}\n")
	m.template("settings.json.template", `{"model": {{ model|"opus" }},}`)
	got := m.apply()
	if got["gitconfig"].State != generated.NeedsValues || !reflect.DeepEqual(got["gitconfig"].Missing, []string{"git_email"}) {
		t.Errorf("missing value: %v, %v", got["gitconfig"].State, got["gitconfig"].Missing)
	}
	if got["claude-settings.json"].State != generated.BrokenTemplate {
		t.Errorf("invalid JSON rendering: %v", got["claude-settings.json"].State)
	}
	m.template("gitconfig.template", "{{ if os == \"mac\" }}\n")
	if got := m.apply()["gitconfig"]; got.State != generated.BrokenTemplate {
		t.Errorf("unclosed block: %v", got.State)
	}
	if _, err := os.Lstat(m.target("gitconfig")); err == nil {
		t.Error("a template that could not render wrote something")
	}
	if missing := generated.MissingValues(m.files(), map[string]string{}); !reflect.DeepEqual(missing, []string(nil)) {
		t.Errorf("MissingValues on broken templates = %v", missing)
	}
}

func TestALinkIntoTheRepoBecomesTheFileWithItsContent(t *testing.T) {
	m := newMachine(t)
	m.apply()
	edited := "[user]\n  name = me\n[core]\n  editor = vim\n"
	old := filepath.Join(m.repo, "out", "gitconfig")
	if err := os.MkdirAll(filepath.Dir(old), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(old, []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}
	home := m.target("gitconfig")
	if err := os.Remove(home); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(old, home); err != nil {
		t.Fatal(err)
	}
	m.recorded[home] = true
	if got := m.apply()["gitconfig"]; got.State != generated.AppEdited || got.Found.Kind != links.Replaceable {
		t.Errorf("state %v, found %v", got.State, got.Found)
	}
	if _, isLink := links.Target(home); isLink || m.live("gitconfig") != edited {
		t.Errorf("link kept %v, file %q", isLink, m.live("gitconfig"))
	}
	if data, _ := os.ReadFile(old); string(data) != edited {
		t.Error("the file in out/ changed")
	}
}

func TestALinkElsewhereOrAFolderIsInTheWayUntilSomeoneAgrees(t *testing.T) {
	m := newMachine(t)
	outside := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(outside, []byte(gitconfig), 0o644); err != nil {
		t.Fatal(err)
	}
	home := m.target("gitconfig")
	if err := os.Symlink(outside, home); err != nil {
		t.Fatal(err)
	}
	settings := m.target("claude-settings.json")
	if err := os.MkdirAll(filepath.Join(settings, "inside"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := generated.InTheWayOf(m.env(), m.files()); len(got) != 2 {
		t.Errorf("in the way: %v", got)
	}
	got := m.apply()
	if got["gitconfig"].State != generated.InTheWay || got["claude-settings.json"].State != generated.InTheWay {
		t.Errorf("states %v, %v", got["gitconfig"].State, got["claude-settings.json"].State)
	}
	if _, ok, _ := m.store.Base("gitconfig"); ok {
		t.Error("a link elsewhere with the same content set a base")
	}
	if _, isLink := links.Target(home); !isLink || !links.Exists(filepath.Join(settings, "inside")) {
		t.Error("what was in the way was replaced without a yes")
	}
	for _, e := range generated.InTheWayOf(m.env(), m.files()) {
		m.replace[e.Path] = e.Found
	}
	got = m.apply()
	if got["gitconfig"].State != generated.InStep || got["claude-settings.json"].State != generated.Created {
		t.Errorf("after a yes: %v, %v", got["gitconfig"].State, got["claude-settings.json"].State)
	}
	if _, isLink := links.Target(home); isLink || m.live("gitconfig") != gitconfig || m.settings()["model"] != "opus" {
		t.Error("the files did not replace what was in the way")
	}
	if data, _ := os.ReadFile(outside); string(data) != gitconfig {
		t.Error("the file the link pointed to changed")
	}
}

func TestAFailedWriteLeavesTheLinkItWouldReplace(t *testing.T) {
	m := newMachine(t)
	const edited = "[user]\n  name = tester\n  editor = vim\n"
	outside := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(outside, []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}
	home := m.target("gitconfig")
	if err := os.Symlink(outside, home); err != nil {
		t.Fatal(err)
	}
	for _, e := range generated.InTheWayOf(m.env(), m.files()) {
		m.replace[e.Path] = e.Found
	}
	generated.FailWrites(t, errors.New("disk full"))
	if got := m.apply(); got["gitconfig"].Err == nil {
		t.Errorf("the write did not fail: %+v", got["gitconfig"])
	}
	if _, isLink := links.Target(home); !isLink || m.live("gitconfig") != edited {
		t.Errorf("the link is gone after a failed write: %v", isLink)
	}
}

func TestAYesCoversOnlyWhatWasThereWhenItWasGiven(t *testing.T) {
	m := newMachine(t)
	home := m.target("gitconfig")
	if err := os.Symlink(filepath.Join(t.TempDir(), "gitconfig"), home); err != nil {
		t.Fatal(err)
	}
	for _, e := range generated.InTheWayOf(m.env(), m.files()) {
		m.replace[e.Path] = e.Found
	}
	if err := os.Remove(home); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, "inside"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := m.apply(); got["gitconfig"].State != generated.InTheWay || !links.Exists(filepath.Join(home, "inside")) {
		t.Errorf("a folder that replaced the approved link: %v", got["gitconfig"].State)
	}
}

func TestATargetInTheWayIsReportedBeforeMissingValues(t *testing.T) {
	m := newMachine(t)
	m.template("gitconfig.template", "[user]\n\temail = {{ GIT_EMAIL }}\n")
	if err := os.MkdirAll(m.target("gitconfig"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := m.apply(); got["gitconfig"].State != generated.InTheWay || !slices.Equal(got["gitconfig"].Missing, []string{"GIT_EMAIL"}) {
		t.Errorf("state %v, missing %v; want in the way, waiting for GIT_EMAIL", got["gitconfig"].State, got["gitconfig"].Missing)
	}
}

func TestAnApprovedFolderAtATargetMovesAside(t *testing.T) {
	m := newMachine(t)
	m.template("gitconfig.template", "[user]\n\tname = me\n")
	home := m.target("gitconfig")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "mine"), []byte("kept\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, e := range generated.InTheWayOf(m.env(), m.files()) {
		m.replace[e.Path] = e.Found
	}
	got := m.apply()["gitconfig"]
	kept, err := os.ReadFile(filepath.Join(home+".pre-aqt-rig", "mine"))
	if got.Moved != home+".pre-aqt-rig" || err != nil || string(kept) != "kept\n" || m.live("gitconfig") != "[user]\n\tname = me\n" {
		t.Errorf("moved to %q, kept %q (%v), gitconfig %q", got.Moved, kept, err, m.live("gitconfig"))
	}
}

func TestAFolderMovedAsideForAWriteThatFailsIsAChange(t *testing.T) {
	m := newMachine(t)
	home := m.target("gitconfig")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, e := range generated.InTheWayOf(m.env(), m.files()) {
		m.replace[e.Path] = e.Found
	}
	generated.FailWrites(t, errors.New("disk full"))
	got := m.apply()["gitconfig"]
	change, ok := got.Change(m.home)
	want := state.FileChange{Action: state.FileSetAside, Name: "gitconfig", Path: home, MovedTo: home + ".pre-aqt-rig"}
	if got.Err == nil || !ok || change != want || !links.Exists(home+".pre-aqt-rig") {
		t.Errorf("error %v, change %+v (%v); want %+v", got.Err, change, ok, want)
	}
}

func TestAMergeThatKeepsTheAppsFileAndReplacesALinkIsALinkReplaced(t *testing.T) {
	m := newMachine(t)
	m.apply()
	live := `{"model": "sonnet", "env": {"TIMEOUT": "120000"}, "theme": "light"}`
	inRepo := filepath.Join(m.repo, "out", "settings.json")
	if err := os.MkdirAll(filepath.Dir(inRepo), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(inRepo, []byte(live), 0o644); err != nil {
		t.Fatal(err)
	}
	home := m.target("claude-settings.json")
	if err := os.Remove(home); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(inRepo, home); err != nil {
		t.Fatal(err)
	}
	m.recorded[home] = true
	m.template("settings.json.template", `{"model": "sonnet", "env": {"TIMEOUT": "120000"}, "theme": "dark"}`)
	got := m.apply()["claude-settings.json"]
	change, ok := got.Change(m.home)
	if got.State != generated.Merged || !ok || change.Action != state.FileLinkReplaced {
		t.Errorf("state %v, change %+v (%v); want a merge recorded as link-replaced", got.State, change, ok)
	}
	if _, isLink := links.Target(home); isLink || m.live("claude-settings.json") != live {
		t.Errorf("link kept %v, file %q", isLink, m.live("claude-settings.json"))
	}
}

func TestFilesComeFromThePlan(t *testing.T) {
	plan := config.Plan{Templates: []config.Template{{Target: "~/.npmrc", Path: "/repo/npmrc.template"}}}
	want := []generated.File{{Target: "~/.npmrc", Name: "npmrc", Template: "/repo/npmrc.template"}}
	if got := generated.Files(plan); !reflect.DeepEqual(got, want) {
		t.Errorf("files = %v", got)
	}
}
