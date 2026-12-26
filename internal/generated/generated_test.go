package generated_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/doc"
	"github.com/Aquitano/aqt-rig/internal/engine"
	"github.com/Aquitano/aqt-rig/internal/generated"
	"github.com/Aquitano/aqt-rig/internal/links"
	"github.com/Aquitano/aqt-rig/internal/state"
)

const (
	settingsTemplate = `{"model": "opus", "env": {"TIMEOUT": "120000"}, "theme": "dark"}`
	gitconfig        = "[user]\n  name = me\n"
)

// machine is one home folder and checkout whose plan writes a settings.json and a gitconfig, each
// from one part.
type machine struct {
	t         *testing.T
	repo      string
	home      string
	parts     map[string]string
	known     config.Known
	store     state.Store
	recorded  map[string]bool
	overwrite map[string]bool
	replace   map[string]links.Entry
}

func newMachine(t *testing.T) *machine {
	t.Helper()
	m := &machine{
		t: t, repo: t.TempDir(), home: t.TempDir(), parts: map[string]string{}, recorded: map[string]bool{}, overwrite: map[string]bool{}, replace: map[string]links.Entry{},
		known: config.Known{Values: map[string]string{}},
	}
	m.store = state.Open(m.home)
	m.template("settings.json.template", settingsTemplate)
	m.template("gitconfig.template", gitconfig)
	return m
}

// template sets what the part of a file declares: JSON for settings.json, text for gitconfig.
func (m *machine) template(name, text string) {
	m.parts[name] = text
}

func (m *machine) files() []generated.File {
	m.t.Helper()
	settings, err := config.ParseValue([]byte(m.parts["settings.json.template"]))
	if err != nil {
		m.t.Fatal(err)
	}
	for i := range settings.Members {
		if settings.Members[i].Value.Kind == config.Literal {
			settings.Members[i].Value.Mode = config.Local
		}
	}
	return []generated.File{
		jsonFile("~/.claude/settings.json", settings),
		textFile("~/.gitconfig", config.Text(m.parts["gitconfig.template"])),
	}
}

func (m *machine) env() generated.Env {
	return generated.Env{Repo: m.repo, Home: m.home, Store: m.store, Profile: "main", Known: m.known, Overwrite: m.overwrite, Recorded: m.recorded, Replace: m.replace}
}

func jsonFile(target string, parts ...config.Value) generated.File {
	return fileOf(target, config.JSONFile, parts)
}

func textFile(target string, parts ...config.Value) generated.File {
	return fileOf(target, config.TextFile, parts)
}

func fileOf(target string, format config.FileFormat, parts []config.Value) generated.File {
	plan := config.Plan{}
	for _, doc := range parts {
		plan.Calls = append(plan.Calls, config.Call{ID: "file:" + target, Kind: config.FileCall, Target: target, Format: format, Doc: doc})
	}
	return generated.Files(plan)[0]
}

func envRef(name string) config.Value {
	return config.Value{Kind: config.Reference, Ref: &config.Ref{Kind: config.RefEnv, Name: name}}
}

func fmtOf(parts ...config.Value) config.Value {
	return config.Value{Kind: config.Reference, Ref: &config.Ref{Kind: config.RefFmt, Parts: parts}}
}

// target is where a file by its name is written in the home folder.
func (m *machine) target(name string) string {
	return map[string]string{"~/.claude/settings.json": filepath.Join(m.home, ".claude", "settings.json"), "~/.gitconfig": filepath.Join(m.home, ".gitconfig")}[name]
}

// apply plans and executes, and returns each file's state by name.
func (m *machine) apply() map[string]generated.Outcome {
	m.t.Helper()
	got := map[string]generated.Outcome{}
	for _, o := range generated.Apply(m.env(), m.files()) {
		got[o.Target] = o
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

// agreeToReplace says yes to replacing what is in the way of the files.
func (m *machine) agreeToReplace(files []generated.File) {
	for _, e := range generated.InTheWayOf(m.env(), files) {
		m.replace[e.Path] = e
	}
}

func mkdir(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
}

func symlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

func (m *machine) settings() map[string]any {
	m.t.Helper()
	var v map[string]any
	if err := json.Unmarshal([]byte(m.live("~/.claude/settings.json")), &v); err != nil {
		m.t.Fatal(err)
	}
	return v
}

func TestGeneratedFiles(t *testing.T) {
	dev, other := newMachine(t), newMachine(t)
	dev.apply()
	other.apply()
	dev.edit("~/.claude/settings.json", `{"model": "sonnet", "env": {"TIMEOUT": "120000"}, "theme": "light"}`)
	dev.edit("~/.gitconfig", "[user]\n  name = me\n[credential]\n  helper = gh\n")
	got := dev.apply()
	if got["~/.claude/settings.json"].State != generated.KeptLeaves || dev.settings()["model"] != "sonnet" {
		t.Errorf("an app edit with an unchanged template: %v, model %v", got["~/.claude/settings.json"].State, dev.settings()["model"])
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
	wantKept := []generated.Address{{Path: doc.Path{"model"}, Outcome: engine.ChangedOutside}, {Path: doc.Path{"theme"}, Outcome: engine.Conflict}}
	if merged["theme"] != "light" || !reflect.DeepEqual(got["~/.claude/settings.json"].Kept(), wantKept) {
		t.Errorf("a key both changed: theme %v, kept %v", merged["theme"], got["~/.claude/settings.json"].Kept())
	}
	if got["~/.gitconfig"].State != generated.Waiting || dev.live("~/.gitconfig") != "[user]\n  name = me\n[credential]\n  helper = gh\n" {
		t.Errorf("a non-JSON file both changed: %v, %q", got["~/.gitconfig"].State, dev.live("~/.gitconfig"))
	}

	again := dev.apply()
	if !reflect.DeepEqual(dev.settings(), merged) || again["~/.gitconfig"].State != generated.Waiting || again["~/.claude/settings.json"].State != generated.KeptLeaves {
		t.Errorf("a second run changed something: %v, %v", again["~/.claude/settings.json"].State, again["~/.gitconfig"].State)
	}

	got = other.apply()
	if got["~/.claude/settings.json"].State != generated.Updated || other.settings()["theme"] != "dim" || got["~/.gitconfig"].State != generated.Updated {
		t.Errorf("an untouched machine: %v, %v", got["~/.claude/settings.json"].State, got["~/.gitconfig"].State)
	}
}

func TestBrokenLiveJSON(t *testing.T) {
	m := newMachine(t)
	m.apply()
	m.edit("~/.claude/settings.json", `{"model":`)
	m.template("settings.json.template", `{"model": "updated"}`)
	got := m.apply()["~/.claude/settings.json"]
	if got.State != generated.BrokenLive || m.live("~/.claude/settings.json") != `{"model":` {
		t.Errorf("a half-written file: %v, %q", got.State, m.live("~/.claude/settings.json"))
	}
	m.edit("~/.claude/settings.json", settingsTemplate)
	if got := m.apply()["~/.claude/settings.json"]; got.State != generated.Updated || m.settings()["model"] != "updated" {
		t.Errorf("once valid again: %v, %v", got.State, m.settings())
	}
}

func TestALiveFileThatCannotBeReadIsKeptAndNotCalledBrokenJSON(t *testing.T) {
	m := newMachine(t)
	m.apply()
	live := m.target("~/.claude/settings.json")
	if err := os.Remove(live); err != nil {
		t.Fatal(err)
	}
	// A link into the repo holds the live version, and this one points at a folder.
	if err := os.Mkdir(filepath.Join(m.repo, "folder"), 0o755); err != nil {
		t.Fatal(err)
	}
	symlink(t, filepath.Join(m.repo, "folder"), live)
	got := m.apply()["~/.claude/settings.json"]
	if info, err := os.Stat(live); got.State != generated.Unreadable || got.Err == nil || err != nil || !info.IsDir() {
		t.Errorf("a live file that cannot be read: %v, %v; still in place: %v", got.State, got.Err, err)
	}
	if c := generated.Compare(m.env(), m.files()[:1], nil)[0]; c.Difference != generated.CannotRead || c.Err == nil {
		t.Errorf("compared, a live file that cannot be read: %v, %v", c.Difference, c.Err)
	}
}

func TestAnAppsValueIsNotTheBaseWhenOnlyItsTypeOrItsLastDigitDiffers(t *testing.T) {
	for base, app := range map[string]string{"1": "true", "9007199254740992": "9007199254740993"} {
		m := newMachine(t)
		m.template("settings.json.template", `{"value": `+base+`}`)
		m.apply()
		m.edit("~/.claude/settings.json", `{"value": `+app+`}`)
		m.template("settings.json.template", `{"value": 42}`)
		m.apply()
		if live := m.live("~/.claude/settings.json"); !strings.Contains(live, app) {
			t.Errorf("the app's %s was taken for the base %s and replaced: %s", app, base, live)
		}
	}
}

func TestAnUpdateReplacesTheFileInsteadOfTruncatingIt(t *testing.T) {
	m := newMachine(t)
	m.apply()
	// A second name for the old file shows whether its bytes were ever cut short.
	second := filepath.Join(t.TempDir(), "old")
	if err := os.Link(m.target("~/.gitconfig"), second); err != nil {
		t.Fatal(err)
	}
	m.template("gitconfig.template", "[user]\n  name = updated\n")
	m.apply()
	if old, _ := os.ReadFile(second); string(old) != gitconfig || m.live("~/.gitconfig") != "[user]\n  name = updated\n" {
		t.Errorf("the old file reads %q, the new one %q", old, m.live("~/.gitconfig"))
	}
}

func TestOverwrite(t *testing.T) {
	m := newMachine(t)
	m.apply()
	m.edit("~/.gitconfig", "edited by an app\n")
	m.overwrite["~/.gitconfig"] = true
	if got := m.apply()["~/.gitconfig"]; got.State != generated.Overwritten || m.live("~/.gitconfig") != gitconfig {
		t.Errorf("overwrite: %v, %q", got.State, m.live("~/.gitconfig"))
	}
	if got := m.apply()["~/.gitconfig"]; got.State != generated.InStep {
		t.Errorf("overwrite of a file in step: %v", got.State)
	}
}

func TestWithoutABaseADifferentFileIsKept(t *testing.T) {
	m := newMachine(t)
	m.edit("~/.gitconfig", "written by hand\n")
	m.edit("~/.claude/settings.json", settingsTemplate)
	got := m.apply()
	if got["~/.gitconfig"].State != generated.Waiting || m.live("~/.gitconfig") != "written by hand\n" {
		t.Errorf("a different file: %v, %q", got["~/.gitconfig"].State, m.live("~/.gitconfig"))
	}
	if got["~/.claude/settings.json"].State != generated.InStep {
		t.Errorf("a file that matches the rendering: %v", got["~/.claude/settings.json"].State)
	}
	if _, ok, _ := m.store.Records("~/.claude/settings.json"); !ok {
		t.Error("a file that matches the rendering was not taken into the records")
	}
}

// A JSON file's parts merge key by key, and a part whose m.when does not hold adds nothing.
func TestTheParts(t *testing.T) {
	m := newMachine(t)
	part := func(text string, when ...config.Condition) config.Call {
		doc, err := config.ParseValue([]byte(text))
		if err != nil {
			t.Fatal(err)
		}
		return config.Call{ID: "file:~/.x.json", Kind: config.FileCall, Target: "~/.x.json", Format: config.JSONFile, Doc: doc, When: when}
	}
	work := config.Condition{Ref: config.Ref{Kind: config.RefEnv, Name: "MODE"}, Is: config.Text("work")}
	file := generated.Files(config.Plan{Calls: []config.Call{
		part(`{"env": {"A": "1", "B": "1"}, "list": [1]}`), part(`{"env": {"B": "2"}, "list": [2]}`), part(`{"work": "yes"}`, work),
	}})[0]
	m.known.Values["MODE"] = "home"
	rendered := func() string {
		var leaves []string
		for _, l := range generated.Render(m.known, file).Leaves {
			data, err := l.Value.MarshalJSON()
			if err != nil {
				t.Fatal(err)
			}
			leaves = append(leaves, l.Path.String()+"="+string(data))
		}
		return strings.Join(leaves, " ")
	}
	if got := rendered(); got != `env.A="1" env.B="2" list=[2]` {
		t.Errorf("rendering %s", got)
	}
	m.known.Values["MODE"] = "work"
	if got := rendered(); !strings.Contains(got, `work="yes"`) {
		t.Errorf("a part whose condition holds: %s", got)
	}
	delete(m.known.Values, "MODE")
	if got := generated.Render(m.known, file); !slices.Equal(got.Missing, []string{"MODE"}) {
		t.Errorf("a part whose condition cannot be decided: missing %v", got.Missing)
	}
}

func TestALinkIntoTheRepoBecomesTheFileWithItsContent(t *testing.T) {
	m := newMachine(t)
	m.apply()
	edited := "[user]\n  name = me\n[core]\n  editor = vim\n"
	old := filepath.Join(m.repo, "out", "gitconfig")
	mkdir(t, filepath.Dir(old))
	writeLive(t, old, edited)
	home := m.target("~/.gitconfig")
	if err := os.Remove(home); err != nil {
		t.Fatal(err)
	}
	symlink(t, old, home)
	m.recorded[home] = true
	if got := m.apply()["~/.gitconfig"]; got.State != generated.AppEdited || got.Found.Kind != links.Replaceable {
		t.Errorf("state %v, found %v", got.State, got.Found)
	}
	if _, isLink := links.Target(home); isLink || m.live("~/.gitconfig") != edited {
		t.Errorf("link kept %v, file %q", isLink, m.live("~/.gitconfig"))
	}
	if data, _ := os.ReadFile(old); string(data) != edited {
		t.Error("the file in out/ changed")
	}
}

func TestALinkElsewhereOrAFolderIsInTheWayUntilSomeoneAgrees(t *testing.T) {
	m := newMachine(t)
	outside := filepath.Join(t.TempDir(), "gitconfig")
	writeLive(t, outside, gitconfig)
	home := m.target("~/.gitconfig")
	symlink(t, outside, home)
	settings := m.target("~/.claude/settings.json")
	mkdir(t, filepath.Join(settings, "inside"))
	if got := generated.InTheWayOf(m.env(), m.files()); len(got) != 2 {
		t.Errorf("in the way: %v", got)
	}
	got := m.apply()
	if got["~/.gitconfig"].State != generated.InTheWay || got["~/.claude/settings.json"].State != generated.InTheWay {
		t.Errorf("states %v, %v", got["~/.gitconfig"].State, got["~/.claude/settings.json"].State)
	}
	if _, ok, _ := m.store.Records("~/.gitconfig"); ok {
		t.Error("a link elsewhere with the same content set a base")
	}
	if _, isLink := links.Target(home); !isLink || !links.Exists(filepath.Join(settings, "inside")) {
		t.Error("what was in the way was replaced without a yes")
	}
	m.agreeToReplace(m.files())
	got = m.apply()
	if got["~/.gitconfig"].State != generated.InStep || got["~/.claude/settings.json"].State != generated.Created {
		t.Errorf("after a yes: %v, %v", got["~/.gitconfig"].State, got["~/.claude/settings.json"].State)
	}
	if _, isLink := links.Target(home); isLink || m.live("~/.gitconfig") != gitconfig || m.settings()["model"] != "opus" {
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
	writeLive(t, outside, edited)
	home := m.target("~/.gitconfig")
	symlink(t, outside, home)
	m.agreeToReplace(m.files())
	generated.FailWrites(t, errors.New("disk full"))
	if got := m.apply(); got["~/.gitconfig"].Err == nil {
		t.Errorf("the write did not fail: %+v", got["~/.gitconfig"])
	}
	if _, isLink := links.Target(home); !isLink || m.live("~/.gitconfig") != edited {
		t.Errorf("the link is gone after a failed write: %v", isLink)
	}
}

func TestAYesCoversOnlyWhatWasThereWhenItWasGiven(t *testing.T) {
	m := newMachine(t)
	home := m.target("~/.gitconfig")
	symlink(t, filepath.Join(t.TempDir(), "gitconfig"), home)
	m.agreeToReplace(m.files())
	if err := os.Remove(home); err != nil {
		t.Fatal(err)
	}
	mkdir(t, filepath.Join(home, "inside"))
	if got := m.apply(); got["~/.gitconfig"].State != generated.InTheWay || !links.Exists(filepath.Join(home, "inside")) {
		t.Errorf("a folder that replaced the approved link: %v", got["~/.gitconfig"].State)
	}
}

func TestATargetInTheWayIsReportedBeforeMissingValues(t *testing.T) {
	m := newMachine(t)
	mkdir(t, m.target("~/.gitconfig"))
	file := textFile("~/.gitconfig", fmtOf(config.Text("[user]\n\temail = "), envRef("GIT_EMAIL")))
	got := map[string]generated.Outcome{}
	for _, o := range generated.Apply(m.env(), []generated.File{file}) {
		got[o.Target] = o
	}
	if got["~/.gitconfig"].State != generated.InTheWay || !slices.Equal(got["~/.gitconfig"].Missing, []string{"GIT_EMAIL"}) {
		t.Errorf("state %v, missing %v; want in the way, waiting for GIT_EMAIL", got["~/.gitconfig"].State, got["~/.gitconfig"].Missing)
	}
}

func TestAnApprovedFolderAtATargetMovesAside(t *testing.T) {
	m := newMachine(t)
	m.template("gitconfig.template", "[user]\n\tname = me\n")
	home := m.target("~/.gitconfig")
	mkdir(t, home)
	writeLive(t, filepath.Join(home, "mine"), "kept\n")
	m.agreeToReplace(m.files())
	got := m.apply()["~/.gitconfig"]
	kept, err := os.ReadFile(filepath.Join(home+".pre-aqt-rig", "mine"))
	if got.Moved != home+".pre-aqt-rig" || err != nil || string(kept) != "kept\n" || m.live("~/.gitconfig") != "[user]\n\tname = me\n" {
		t.Errorf("moved to %q, kept %q (%v), gitconfig %q", got.Moved, kept, err, m.live("~/.gitconfig"))
	}
}

func TestAFolderMovedAsideForAWriteThatFailsIsAChange(t *testing.T) {
	m := newMachine(t)
	home := m.target("~/.gitconfig")
	mkdir(t, home)
	m.agreeToReplace(m.files())
	generated.FailWrites(t, errors.New("disk full"))
	got := m.apply()["~/.gitconfig"]
	change, ok := got.Change(m.home)
	want := state.FileChange{Action: state.FileSetAside, Name: "~/.gitconfig", Path: home, MovedTo: home + ".pre-aqt-rig"}
	if got.Err == nil || !ok || change != want || !links.Exists(home+".pre-aqt-rig") {
		t.Errorf("error %v, change %+v (%v); want %+v", got.Err, change, ok, want)
	}
}

// The records name where the folder goes before it moves, so after a run cut off after the write
// and the run that converges, removing the line still moves the folder back.
func TestAFolderMovedAsideByARunCutOffMovesBackWhenTheLineGoes(t *testing.T) {
	m := newMachine(t)
	home := m.target("~/.gitconfig")
	mkdir(t, home)
	writeLive(t, filepath.Join(home, "mine"), "kept\n")
	files := m.files()[1:]
	m.agreeToReplace(files)
	cutApply(t, m.env(), files, engine.Written)
	generated.Apply(m.env(), files)
	applyReleased(t, m.env())
	if kept, err := os.ReadFile(filepath.Join(home, "mine")); err != nil || string(kept) != "kept\n" {
		t.Errorf("the folder did not move back: %q, %v", kept, err)
	}
}

// A second yes for a folder someone put in place of the file keeps the first folder as what was
// there before: the second one moves aside and stays where it went.
func TestASecondFolderMovedAsideKeepsWhereTheFirstWent(t *testing.T) {
	m := newMachine(t)
	home := m.target("~/.gitconfig")
	files := m.files()[1:]
	for _, name := range []string{"first", "second"} {
		if err := os.RemoveAll(home); err != nil {
			t.Fatal(err)
		}
		mkdir(t, home)
		writeLive(t, filepath.Join(home, name), "kept\n")
		m.agreeToReplace(files)
		generated.Apply(m.env(), files)
	}
	applyReleased(t, m.env())
	if kept, err := os.ReadFile(filepath.Join(home, "first")); err != nil || string(kept) != "kept\n" {
		t.Errorf("the first folder did not move back: %q, %v", kept, err)
	}
	if kept, err := os.ReadFile(filepath.Join(home+".pre-aqt-rig-2", "second")); err != nil || string(kept) != "kept\n" {
		t.Errorf("the second folder is not where it was moved: %q, %v", kept, err)
	}
}

// The records name where the folder goes before it moves. When something takes that path before
// the move, the folder stays and nothing is written, so the records never name another's folder.
func TestAFolderInTheWayStaysWhenItsSavedPathIsTakenBeforeTheMove(t *testing.T) {
	m := newMachine(t)
	home := m.target("~/.gitconfig")
	mkdir(t, home)
	files := m.files()[1:]
	m.agreeToReplace(files)
	generated.BeforeWrite(t, func() {
		mkdir(t, filepath.Join(home+".pre-aqt-rig", "unrelated"))
	})
	o := generated.Apply(m.env(), files)[0]
	if info, err := os.Stat(home); o.Err == nil || err != nil || !info.IsDir() {
		t.Errorf("the folder did not stay: %+v, %v", o, err)
	}
	if links, err := filepath.Glob(home + ".pre-aqt-rig-*"); err != nil || len(links) > 0 {
		t.Errorf("the folder moved elsewhere: %v, %v", links, err)
	}
}

// The folder moves to exactly the path its records name. When something takes that path after
// the last look at it, the move fails: no other free path is searched for, which no record names.
func TestAFolderInTheWayMovesOnlyToItsSavedPath(t *testing.T) {
	m := newMachine(t)
	home := m.target("~/.gitconfig")
	mkdir(t, home)
	files := m.files()[1:]
	m.agreeToReplace(files)
	generated.BeforeMove(t, func() {
		mkdir(t, filepath.Join(home+".pre-aqt-rig", "unrelated"))
	})
	o := generated.Apply(m.env(), files)[0]
	if info, err := os.Stat(home); o.Err == nil || o.Written || o.Moved != "" || err != nil || !info.IsDir() {
		t.Errorf("the folder did not stay: written %v, moved %q, %v, %v", o.Written, o.Moved, o.Err, err)
	}
	if moved, err := filepath.Glob(home + ".pre-aqt-rig-*"); err != nil || len(moved) > 0 {
		t.Errorf("the folder moved elsewhere: %v, %v", moved, err)
	}
	if !links.Exists(filepath.Join(home+".pre-aqt-rig", "unrelated")) {
		t.Error("what took the saved path is gone")
	}
}

func TestAFileThatKeepsTheAppsVersionAndReplacesALinkIsALinkReplaced(t *testing.T) {
	m := newMachine(t)
	m.apply()
	live := `{"model": "sonnet", "env": {"TIMEOUT": "120000"}, "theme": "light"}`
	inRepo := filepath.Join(m.repo, "out", "settings.json")
	mkdir(t, filepath.Dir(inRepo))
	writeLive(t, inRepo, live)
	home := m.target("~/.claude/settings.json")
	if err := os.Remove(home); err != nil {
		t.Fatal(err)
	}
	symlink(t, inRepo, home)
	m.recorded[home] = true
	m.template("settings.json.template", `{"model": "sonnet", "env": {"TIMEOUT": "120000"}, "theme": "dark"}`)
	got := m.apply()["~/.claude/settings.json"]
	change, ok := got.Change(m.home)
	if got.State != generated.KeptLeaves || !ok || change.Action != state.FileLinkReplaced {
		t.Errorf("state %v, change %+v (%v); want kept leaves recorded as link-replaced", got.State, change, ok)
	}
	if _, isLink := links.Target(home); isLink || m.live("~/.claude/settings.json") != live {
		t.Errorf("link kept %v, file %q", isLink, m.live("~/.claude/settings.json"))
	}
}

// The calls of one target are one file, with its parts in the order made.
func TestFilesComeFromThePlan(t *testing.T) {
	plan := config.Plan{Calls: []config.Call{
		{ID: "file:~/.npmrc", Kind: config.FileCall, Target: "~/.npmrc", Format: config.TextFile, Doc: config.Text("a")},
		{ID: "link:~/.x", Kind: config.LinkCall, Target: "~/.x"},
		{ID: "file:~/.npmrc", Kind: config.FileCall, Target: "~/.npmrc", Format: config.TextFile, Doc: config.Text("b")},
	}}
	files := generated.Files(plan)
	if len(files) != 1 || files[0].Target != "~/.npmrc" || len(files[0].Parts) != 2 || files[0].Parts[1].Doc.String() != `"b"` {
		t.Errorf("files = %+v", files)
	}
}

// The first apply on a file an app already wrote adds the profile's keys and keeps every other
// byte, and the next apply finds it in step.
func TestAFileWrittenKeyByKeyKeepsEveryOtherByte(t *testing.T) {
	for _, test := range []struct {
		target          string
		format          config.FileFormat
		doc, live, want string
	}{
		{"~/.x.toml", config.TOMLFile, `{"editor": {"tab": 2}}`, "# mine\n[editor]\nfont = \"mono\" # hers\n", "# mine\n[editor]\nfont = \"mono\" # hers\ntab = 2\n"},
	} {
		t.Run(string(test.format), func(t *testing.T) {
			m := newMachine(t)
			part, err := config.ParseValue([]byte(test.doc))
			if err != nil {
				t.Fatal(err)
			}
			path := config.ExpandHome(test.target, m.home)
			writeLive(t, path, test.live)
			files := []generated.File{fileOf(test.target, test.format, []config.Value{part})}
			first := generated.Apply(m.env(), files)[0]
			if data, _ := os.ReadFile(path); first.State != generated.Updated || string(data) != test.want {
				t.Errorf("first apply: %v %v, file %q", first.State, first.Err, data)
			}
			if again := generated.Plan(m.env(), files)[0]; again.State != generated.InStep || len(again.Addresses) > 0 {
				t.Errorf("second apply: %v, addresses %v", again.State, again.Addresses)
			}
		})
	}
}

// A base is keyed by its target: ~/.a and ~/a share a name across two versions of a plan, and
// the base of one says nothing about who wrote the other.
func TestABaseRecordedForAnotherTargetIsNone(t *testing.T) {
	m := newMachine(t)
	one, _ := config.ParseValue([]byte(`{"k": 1}`))
	two, _ := config.ParseValue([]byte(`{"k": 2}`))
	generated.Apply(m.env(), []generated.File{jsonFile("~/.a", one)})
	writeLive(t, filepath.Join(m.home, "a"), `{"k": 1}`)
	got := generated.Apply(m.env(), []generated.File{jsonFile("~/a", two)})[0]
	if data, _ := os.ReadFile(filepath.Join(m.home, "a")); got.State != generated.KeptLeaves || string(data) != `{"k": 1}` {
		t.Errorf("state %v, file %q; want the file's own k kept", got.State, data)
	}
}

// A profile sets the git variable color.diff in one part and color.diff.old in another. Both are
// written, and once the part that set color.diff is gone, apply removes that variable and keeps
// the other: the base holds both leaves.
func TestAGitVariableAndASubsectionOfOneNameAreTwoLeaves(t *testing.T) {
	m := newMachine(t)
	variable, _ := config.ParseValue([]byte(`{"color": {"diff": "auto"}}`))
	subsection, _ := config.ParseValue([]byte(`{"color": {"diff": {"old": "red"}}}`))
	apply := func(parts ...config.Value) string {
		t.Helper()
		o := generated.Apply(m.env(), []generated.File{fileOf("~/.gitconfig.local", config.GitconfigFile, parts)})[0]
		if o.Err != nil || o.State == generated.KeptLeaves {
			t.Fatalf("outcome = %+v", o)
		}
		data, err := os.ReadFile(filepath.Join(m.home, ".gitconfig.local"))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	if got, want := apply(variable, subsection), "[color]\n\tdiff = auto\n[color \"diff\"]\n\told = red\n"; got != want {
		t.Errorf("both parts wrote %q, want %q", got, want)
	}
	if got, want := apply(subsection), "[color \"diff\"]\n\told = red\n"; got != want {
		t.Errorf("without the part that set color.diff: %q, want %q", got, want)
	}
}

// The second compare: a file that changed at a key the run writes, between the decision and the
// write, is not written at all, and its records stay. A change to another key does not stop it.
func TestAFileThatChangesDuringTheRunIsNotWritten(t *testing.T) {
	m := newMachine(t)
	m.apply()
	recordsBefore, _, _ := m.store.Records("~/.claude/settings.json")
	m.template("settings.json.template", `{"model": "sonnet", "env": {"TIMEOUT": "120000"}, "theme": "light"}`)
	raced := `{"model": "app", "env": {"TIMEOUT": "120000"}, "theme": "dark"}`
	generated.BeforeWrite(t, func() { m.edit("~/.claude/settings.json", raced) })
	got := m.apply()["~/.claude/settings.json"]
	recordsAfter, _, _ := m.store.Records("~/.claude/settings.json")
	if got.State != generated.Raced || got.Written || m.live("~/.claude/settings.json") != raced || !reflect.DeepEqual(recordsBefore, recordsAfter) {
		t.Errorf("raced: %v, written %v, file %s, records changed %v", got.State, got.Written, m.live("~/.claude/settings.json"), !reflect.DeepEqual(recordsBefore, recordsAfter))
	}
	other := `{"model": "app", "env": {"TIMEOUT": "120000"}, "theme": "dark", "own": 1}`
	generated.BeforeWrite(t, func() { m.edit("~/.claude/settings.json", other) })
	m.template("settings.json.template", `{"model": "opus", "env": {"TIMEOUT": "120000"}, "theme": "light"}`)
	got = m.apply()["~/.claude/settings.json"]
	if settings := m.settings(); !got.Written || settings["theme"] != "light" || settings["own"] != 1.0 {
		t.Errorf("an app's change to another key stopped the write: %v, %v", got.State, settings)
	}
}

// A file aqt-rig found as wanted, which the owner then deleted and apply wrote again, keeps its
// before: removing the line leaves the owner's file.
func TestADeletedFileWrittenAgainKeepsWhatWasThereBefore(t *testing.T) {
	m := newMachine(t)
	m.edit("~/.gitconfig", gitconfig)
	files := m.files()[1:]
	generated.Apply(m.env(), files)
	if err := os.Remove(m.target("~/.gitconfig")); err != nil {
		t.Fatal(err)
	}
	generated.Apply(m.env(), files)
	if o := applyReleased(t, m.env())[0]; o.Removed || m.live("~/.gitconfig") != gitconfig {
		t.Errorf("removing the line removed the owner's file: %v", o.State)
	}
}

// A link into the repo that only becomes a real file, with nothing of its content to change,
// stays a link when an app changes its file during the run.
func TestALinkWithNothingToWriteThatChangesDuringTheRunStaysALink(t *testing.T) {
	m := newMachine(t)
	m.apply()
	old := filepath.Join(m.repo, "out", "settings.json")
	mkdir(t, filepath.Dir(old))
	writeLive(t, old, m.live("~/.claude/settings.json"))
	home := m.target("~/.claude/settings.json")
	if err := os.Remove(home); err != nil {
		t.Fatal(err)
	}
	symlink(t, old, home)
	m.recorded[home] = true
	raced := `{"model": "app", "env": {"TIMEOUT": "120000"}, "theme": "dark"}`
	generated.BeforeWrite(t, func() {
		writeLive(t, old, raced)
	})
	got := m.apply()["~/.claude/settings.json"]
	if _, isLink := links.Target(home); got.State != generated.Raced || got.Written || !isLink || m.live("~/.claude/settings.json") != raced {
		t.Errorf("state %v, written %v, link kept %v, file %s", got.State, got.Written, isLink, m.live("~/.claude/settings.json"))
	}
}

// A link into the repo whose file an app changes during the run stays a link: the content read
// before the change is not written in its place.
func TestALinkIntoTheRepoThatChangesDuringTheRunStaysALink(t *testing.T) {
	m := newMachine(t)
	m.apply()
	old := filepath.Join(m.repo, "out", "settings.json")
	mkdir(t, filepath.Dir(old))
	writeLive(t, old, `{"model": "opus", "env": {"TIMEOUT": "120000"}, "theme": "dark", "app": "old"}`)
	home := m.target("~/.claude/settings.json")
	if err := os.Remove(home); err != nil {
		t.Fatal(err)
	}
	symlink(t, old, home)
	m.recorded[home] = true
	m.template("settings.json.template", `{"model": "sonnet", "env": {"TIMEOUT": "120000"}, "theme": "dark"}`)
	raced := `{"model": "app", "env": {"TIMEOUT": "120000"}, "theme": "dark", "app": "new"}`
	generated.BeforeWrite(t, func() {
		writeLive(t, old, raced)
	})
	got := m.apply()["~/.claude/settings.json"]
	if _, isLink := links.Target(home); got.State != generated.Raced || got.Written || !isLink || m.live("~/.claude/settings.json") != raced {
		t.Errorf("state %v, written %v, link kept %v, file %s", got.State, got.Written, isLink, m.live("~/.claude/settings.json"))
	}
}

// A link becomes a real file only while it is the link the run read. One that was replaced during
// the run, by another link to the same file or by a link to another file, stays as it is.
func TestALinkReplacedByAnotherLinkDuringTheRunStays(t *testing.T) {
	for name, test := range map[string]struct {
		template string
		other    bool
	}{
		"by a link to the same file, with nothing to write": {settingsTemplate, false},
		"by a link to another file, with a value to write":  {`{"model": "opus", "env": {"TIMEOUT": "120000"}, "theme": "light"}`, true},
	} {
		t.Run(name, func(t *testing.T) {
			m := newMachine(t)
			m.apply()
			first, second := filepath.Join(m.repo, "out", "settings.json"), filepath.Join(m.repo, "out", "other.json")
			mkdir(t, filepath.Dir(first))
			for path, content := range map[string]string{first: settingsTemplate, second: `{"model": "opus", "env": {"TIMEOUT": "120000"}, "theme": "dark", "app": "second"}`} {
				writeLive(t, path, content)
			}
			home := m.target("~/.claude/settings.json")
			if err := os.Remove(home); err != nil {
				t.Fatal(err)
			}
			symlink(t, first, home)
			m.recorded[home] = true
			m.template("settings.json.template", test.template)
			pointee := first
			if test.other {
				pointee = second
			}
			generated.BeforeWrite(t, func() {
				symlink(t, pointee, home+".next")
				if err := os.Rename(home+".next", home); err != nil {
					t.Fatal(err)
				}
			})
			got := m.apply()["~/.claude/settings.json"]
			if now, err := os.Readlink(home); got.State != generated.Raced || got.Written || now != pointee {
				t.Errorf("state %v, written %v, link to %q (%v), want the link to %s kept", got.State, got.Written, now, err, pointee)
			}
		})
	}
}

// A run cut off after each of its three saves, on a real file that held another value where the
// owner said yes: the next run converges, before stays what the file held, and removing the line
// then keeps the current value.
func TestARunCutOffOnARealFileConverges(t *testing.T) {
	for name, point := range map[string]engine.Point{"after before is saved": engine.Claimed, "after the write": engine.Written, "after base is saved": engine.Based} {
		t.Run(name, func(t *testing.T) {
			m := newMachine(t)
			m.edit("~/.claude/settings.json", `{"model": "sonnet", "app": 1}`)
			files := m.files()[:1]
			env := m.env().Agree(generated.ValuesInTheWay(m.env(), files))
			cutApply(t, env, files, point)
			generated.Apply(m.env(), files)
			if again := generated.Apply(m.env(), files)[0]; again.State != generated.InStep || m.settings()["model"] != "opus" {
				t.Errorf("the next run did not converge: %v, %v", again.State, m.settings())
			}
			stored, _, _ := m.store.Records("~/.claude/settings.json")
			i := slices.IndexFunc(stored.Records, func(r state.Record) bool { return slices.Equal(r.Address, []string{"model"}) })
			if before, err := doc.UnmarshalTyped(stored.Records[i].Before); err != nil || !doc.Equal(before, &doc.Value{Kind: doc.String, Text: "sonnet"}) {
				t.Errorf("before = %s, %v", stored.Records[i].Before, err)
			}
			beforeRelease := m.settings()
			applyReleased(t, m.env())
			if got := m.settings(); !reflect.DeepEqual(got, beforeRelease) {
				t.Errorf("removing the line changed settings to %v", got)
			}
		})
	}
}

// A write a run made but could not record as its base is aqt-rig's own once the key is adopted, so
// a new value of the profile replaces it without a yes.
func TestAWriteCutOffBeforeItsBaseIsAdoptedWithoutAQuestion(t *testing.T) {
	m := newMachine(t)
	settings := func(model string) []generated.File {
		return []generated.File{jsonFile("~/.claude/settings.json", config.Value{Kind: config.Object, Members: []config.Member{{Key: "model", Value: config.Text(model)}}})}
	}
	cutApply(t, m.env(), settings("opus"), engine.Written)
	if o := generated.Apply(m.env(), settings("sonnet"))[0]; o.State != generated.Updated || m.settings()["model"] != "sonnet" {
		t.Errorf("the new value was not written: %v, %v", o.State, m.settings())
	}
}

// A run cut off after it recorded that it puts a key back leaves the key enforced, so the next
// run puts it back although the app changed it again, without a yes.
func TestAResetCutOffStaysEnforced(t *testing.T) {
	m := newMachine(t)
	files := []generated.File{jsonFile("~/.claude/settings.json", config.Value{Kind: config.Object, Members: []config.Member{{Key: "model", Value: config.Text("opus")}}})}
	m.edit("~/.claude/settings.json", `{"model": "opus"}`)
	generated.Apply(m.env(), files)
	m.edit("~/.claude/settings.json", `{"model": "sonnet"}`)
	cutApply(t, m.env(), files, engine.Claimed)
	m.edit("~/.claude/settings.json", `{"model": "haiku"}`)
	o := generated.Apply(m.env(), files)[0]
	if m.settings()["model"] != "opus" || len(o.Addresses) != 1 || !o.Addresses[0].Reset {
		t.Errorf("the key was not put back: %+v, %v", o.Addresses, m.settings())
	}
}

// A run that was cut off before it ever enforced a key does not make it enforced. What an app then
// writes there is in the way until a yes, also when the run wrote its value first, since both leave
// the same records and the same file.
func TestARunCutOffDoesNotEnforceAKeyForTheFirstTime(t *testing.T) {
	model := func(text string, mode config.SettingMode) []generated.File {
		value := config.Text(text)
		value.Mode = mode
		return []generated.File{jsonFile("~/.claude/settings.json", config.Value{Kind: config.Object, Members: []config.Member{{Key: "model", Value: value}}})}
	}
	for name, start := range map[string]func(m *machine){
		"a new key": func(m *machine) { m.edit("~/.claude/settings.json", `{"other": 1}`) },
		"a key that was local": func(m *machine) {
			m.edit("~/.claude/settings.json", `{"other": 1}`)
			generated.Apply(m.env(), model("opus", config.Local))
		},
		"a new file": func(*machine) {},
	} {
		for _, point := range []engine.Point{engine.Claimed, engine.Written} {
			t.Run(fmt.Sprintf("%s, point %d", name, point), func(t *testing.T) {
				m := newMachine(t)
				start(m)
				files := model("managed", config.Enforce)
				cutApply(t, m.env(), files, point)
				m.edit("~/.claude/settings.json", `{"other": 1, "model": "app"}`)
				for range 2 {
					o := generated.Apply(m.env(), files)[0]
					if m.settings()["model"] != "app" || len(o.Addresses) != 1 || o.Addresses[0].Outcome != engine.InTheWay {
						t.Fatalf("the app's value is not in the way: %+v, %v", o.Addresses, m.settings())
					}
				}
				generated.Apply(m.env().Agree(generated.ValuesInTheWay(m.env(), files)), files)
				m.edit("~/.claude/settings.json", `{"other": 1, "model": "again"}`)
				if o := generated.Apply(m.env(), files)[0]; m.settings()["model"] != "managed" || !o.Addresses[0].Reset {
					t.Errorf("a yes did not enforce the key: %+v, %v", o.Addresses, m.settings())
				}
			})
		}
	}
}

// Without an edit in between, the next run ends what was cut off, and only then is the key enforced.
func TestARunThatEndsAFirstWriteEnforcesTheKey(t *testing.T) {
	files := []generated.File{jsonFile("~/.claude/settings.json", config.Value{Kind: config.Object, Members: []config.Member{{Key: "model", Value: config.Text("managed")}}})}
	for _, point := range []engine.Point{engine.Claimed, engine.Written, engine.Based} {
		m := newMachine(t)
		m.edit("~/.claude/settings.json", `{"other": 1}`)
		cutApply(t, m.env(), files, point)
		generated.Apply(m.env(), files)
		if got := m.settings()["model"]; got != "managed" {
			t.Fatalf("point %d: the next run left %v", point, got)
		}
		m.edit("~/.claude/settings.json", `{"other": 1, "model": "app"}`)
		if o := generated.Apply(m.env(), files)[0]; m.settings()["model"] != "managed" || !o.Addresses[0].Reset {
			t.Errorf("point %d: the key was not put back: %+v, %v", point, o.Addresses, m.settings())
		}
	}
}

// A yes that adopts a key and is cut off after its write still adopts it, so the app's next change
// is put back.
func TestAnAdoptionCutOffAfterItsWriteStaysEnforced(t *testing.T) {
	m := newMachine(t)
	settings := func(model config.Value) []generated.File {
		return []generated.File{jsonFile("~/.claude/settings.json", config.Value{Kind: config.Object, Members: []config.Member{{Key: "model", Value: model}}})}
	}
	kept := config.Text("opus")
	kept.Mode = config.Local
	files := settings(config.Text("opus"))
	m.edit("~/.claude/settings.json", `{"model": "opus"}`)
	generated.Apply(m.env(), settings(kept))
	m.edit("~/.claude/settings.json", `{"model": "sonnet"}`)
	cutApply(t, m.env().Agree(generated.ValuesInTheWay(m.env(), files)), files, engine.Written)
	m.edit("~/.claude/settings.json", `{"model": "haiku"}`)
	o := generated.Apply(m.env(), files)[0]
	if m.settings()["model"] != "opus" || len(o.Addresses) != 1 || !o.Addresses[0].Reset {
		t.Errorf("the key was not put back: %+v, %v", o.Addresses, m.settings())
	}
}

// A run cut off after the first write into an owner's file leaves the value it wrote pending. The
// next write reads that value as aqt-rig's own, so it makes no second copy.
func TestARunCutOffAfterTheFirstWriteMakesNoSecondCopy(t *testing.T) {
	m := newMachine(t)
	home := m.target("~/.claude/settings.json")
	m.edit("~/.claude/settings.json", `{"app": 1}`)
	cutApply(t, m.env(), m.files()[:1], engine.Written)
	m.template("settings.json.template", `{"model": "sonnet"}`)
	got := generated.Apply(m.env(), m.files()[:1])[0]
	copied, err := os.ReadFile(home + ".pre-aqt-rig")
	if got.Err != nil || got.Copy != "" || links.Exists(home+".pre-aqt-rig-2") || err != nil || string(copied) != `{"app": 1}` {
		t.Errorf("error %v, copy %q, first copy %q (%v)", got.Err, got.Copy, copied, err)
	}
}

// A first write that fails removes the copy it made, also the read-only copy of a read-only file.
func TestAFailedFirstWriteRemovesItsCopy(t *testing.T) {
	m := newMachine(t)
	home := m.target("~/.claude/settings.json")
	m.edit("~/.claude/settings.json", `{"app": 1}`)
	if err := os.Chmod(home, 0o400); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(home, 0o600) })
	generated.FailWrites(t, errors.New("disk full"))
	got := generated.Apply(m.env(), m.files()[:1])[0]
	if got.Err == nil || got.Copy != "" || links.Exists(home+".pre-aqt-rig") {
		t.Errorf("error %v, copy %q, a copy left: %v", got.Err, got.Copy, links.Exists(home+".pre-aqt-rig"))
	}
}

// A real file that becomes a link before the first write is not the file the run decided: nothing
// is copied or written in this run.
func TestAFileThatBecomesALinkBeforeTheFirstWriteGetsNoCopy(t *testing.T) {
	m := newMachine(t)
	home := m.target("~/.claude/settings.json")
	m.edit("~/.claude/settings.json", `{"app": 1}`)
	inRepo := filepath.Join(m.repo, "settings.json")
	writeLive(t, inRepo, `{"app": 1}`)
	generated.BeforeWrite(t, func() {
		if _, isLink := links.Target(home); !isLink {
			if err := os.Remove(home); err != nil {
				t.Fatal(err)
			}
			symlink(t, inRepo, home)
		}
	})
	got := generated.Apply(m.env(), m.files()[:1])[0]
	if _, isLink := links.Target(home); !isLink || got.Written || got.Copy != "" || links.Exists(home+".pre-aqt-rig") {
		t.Errorf("still a link %v, written %v, copy %q, a copy made: %v", isLink, got.Written, got.Copy, links.Exists(home+".pre-aqt-rig"))
	}
}

// A dry run of a file that takes the place of a link names the copy where the real run makes it:
// the real file the link replaced moves back first, so its .pre-aqt-rig path is free then.
func TestADryRunNamesTheCopyAfterTheFileALinkReplacedMovesBack(t *testing.T) {
	m := newMachine(t)
	home := m.target("~/.claude/settings.json")
	mkdir(t, filepath.Dir(home))
	writeLive(t, home+".pre-aqt-rig", `{"app": 1}`)
	env := m.env()
	env.AfterRelease = map[string]generated.Restoration{home: {Copy: home + ".pre-aqt-rig"}}
	if got := generated.Plan(env, m.files()[:1])[0]; got.Copy != home+".pre-aqt-rig" {
		t.Errorf("the dry run names the copy %q, want %q", got.Copy, home+".pre-aqt-rig")
	}
}

// An app that saves the file while aqt-rig copies it or flushes the new content keeps what it
// saved: the run is a race, and the next one starts from the app's file.
func TestAChangeWhileTheNewContentIsFlushedIsKept(t *testing.T) {
	const own, saved = `{"app": 1}`, `{"app": 1, "new": true}`
	for name, start := range map[string]func(m *machine, home string){
		"a file before its first write": func(m *machine, _ string) { m.edit("~/.claude/settings.json", own) },
		"nothing there":                 func(*machine, string) {},
		"a folder a yes replaces": func(m *machine, home string) {
			mkdir(m.t, home)
			m.agreeToReplace(m.files()[:1])
		},
		"a link to a folder a yes replaces": func(m *machine, home string) {
			mkdir(m.t, filepath.Dir(home))
			symlink(m.t, m.t.TempDir(), home)
			m.agreeToReplace(m.files()[:1])
		},
		"a link into the repo": func(m *machine, home string) {
			writeLive(m.t, filepath.Join(m.repo, "settings.json"), own)
			mkdir(m.t, filepath.Dir(home))
			symlink(m.t, filepath.Join(m.repo, "settings.json"), home)
		},
	} {
		t.Run(name, func(t *testing.T) {
			m := newMachine(t)
			home := m.target("~/.claude/settings.json")
			start(m, home)
			generated.BeforeReplace(t, func() {
				if err := os.RemoveAll(home); err != nil {
					t.Fatal(err)
				}
				m.edit("~/.claude/settings.json", saved)
			})
			got := generated.Apply(m.env(), m.files()[:1])[0]
			if got.State != generated.Raced || got.Written || got.Copy != "" || m.live("~/.claude/settings.json") != saved {
				t.Fatalf("%v, written %v, copy %q, the file holds %s", got.State, got.Written, got.Copy, m.live("~/.claude/settings.json"))
			}
			generated.BeforeReplace(t, func() {})
			got = generated.Apply(m.env(), m.files()[:1])[0]
			if copied, err := os.ReadFile(got.Copy); err != nil || string(copied) != saved || m.settings()["new"] != true {
				t.Errorf("the next run copied %q (%v) and left %v", copied, err, m.settings())
			}
		})
	}
}
