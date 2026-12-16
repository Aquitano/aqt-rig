package apply_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/apply"
	"github.com/Aquitano/aqt-rig/internal/engine"
	"github.com/Aquitano/aqt-rig/internal/links"
	"github.com/Aquitano/aqt-rig/internal/rigtest"
	"github.com/Aquitano/aqt-rig/internal/state"
)

func (m *machine) writeHome(path, text string) {
	m.t.Helper()
	file := filepath.Join(m.home, filepath.FromSlash(path))
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		m.t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
		m.t.Fatal(err)
	}
}

func (m *machine) applyAtTerminal(profile string) *transcript {
	m.t.Helper()
	env := m.env(profile)
	yes := &transcript{}
	env.Prompter = yes
	if _, err := apply.Run(context.Background(), env, apply.Options{}); err != nil {
		m.t.Fatal(err)
	}
	return yes
}

// applyCutAt runs an apply at a terminal that answers yes, and ends it at point as if the process
// ended there. A test that calls it cannot run in parallel, since CutAt changes the package.
func (m *machine) applyCutAt(point engine.Point) {
	m.t.Helper()
	env := m.env("main")
	env.Prompter = &transcript{}
	apply.CutAt(m.t, point)
	defer func() {
		if r, _ := recover().(error); !errors.Is(r, apply.ErrCut) {
			m.t.Fatalf("the run was not cut off: %v", r)
		}
	}()
	_, _ = apply.Run(context.Background(), env, apply.Options{})
}

func TestAYesAdoptsTheKeyAndRemovingTheLineLeavesItAlone(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.writeHome(".config/app/settings.json", `{"theme": "light", "app": 1}`)
	report := m.apply(apply.Options{})
	if !strings.Contains(m.read(".config/app/settings.json"), `"light"`) || len(report.Kept) != 1 {
		t.Fatalf("without a terminal, the value in the way was not kept: %s\n%s", m.read(".config/app/settings.json"), strings.Join(m.lines, "\n"))
	}
	yes := m.applyAtTerminal("main")
	if len(yes.asked) != 1 || !strings.Contains(yes.asked[0], "~/.config/app/settings.json theme") || !strings.Contains(yes.asked[0], "leaves its current value in place") || strings.Contains(yes.asked[0], "light") {
		t.Errorf("questions: %q", yes.asked)
	}
	if !strings.Contains(m.read(".config/app/settings.json"), `"dark"`) {
		t.Fatalf("a yes did not replace the value: %s", m.read(".config/app/settings.json"))
	}
	m.setFile(rigtest.File{Target: "~/.config/app/settings.json", JSON: map[string]any{"model": "opus"}})
	m.apply(apply.Options{})
	if got := m.read(".config/app/settings.json"); !strings.Contains(got, `"theme": "dark"`) || !strings.Contains(got, `"app": 1`) || !m.printed("stopped managing theme") {
		t.Errorf("removing the line changed the file: %s\n%s", got, strings.Join(m.lines, "\n"))
	}
	for _, line := range m.lines {
		if strings.Contains(line, "light") {
			t.Errorf("a line shows the old value: %s", line)
		}
	}
}

func TestReleaseBesideAnEnforcedKey(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.apply(apply.Options{})
	m.writeHome(".config/app/settings.json", `{"model": "opus", "theme": "light"}`)
	m.setFile(rigtest.File{Target: "~/.config/app/settings.json", JSON: map[string]any{"theme": "dark"}})
	m.apply(apply.Options{})
	if !m.printed("~/.config/app/settings.json: put back theme, which changed outside aqt-rig; stopped managing model, kept in place") || m.printed("wrote the other keys") {
		t.Errorf("%s", strings.Join(m.lines, "\n"))
	}
}

func TestAnMWhenThatTurnsFalseReleasesTheKeys(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	guarded := func(is string) rigtest.File {
		return rigtest.File{Target: "~/.config/app/settings.json", JSON: map[string]any{"model": "opus", "theme": "dark"}, When: &rigtest.Cond{On: rigtest.Fact("user"), Is: is}}
	}
	m.setFile(guarded("tester"))
	m.apply(apply.Options{})
	if !strings.Contains(m.read(".config/app/settings.json"), "dark") {
		t.Fatalf("a condition that holds is applied: %s", m.read(".config/app/settings.json"))
	}
	m.setFile(guarded("someone else"))
	m.apply(apply.Options{DryRun: true})
	if !m.printed("would stop managing model, theme") {
		t.Errorf("dry run:\n%s", strings.Join(m.lines, "\n"))
	}
	m.apply(apply.Options{})
	if got := m.read(".config/app/settings.json"); !strings.Contains(got, "dark") || !strings.Contains(got, "opus") {
		t.Errorf("a condition that turns false changed the file: %s\n%s", got, strings.Join(m.lines, "\n"))
	}
	if all, _ := state.Open(m.home).AllRecords(); len(all) != 1 || all[0].Target != "~/.gitconfig" {
		t.Errorf("records left: %v, want only the gitconfig's", all)
	}
}

func Test_s48_profile_switch(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.config.Modules[1].Files = []rigtest.File{{Target: "~/work.json", JSON: map[string]any{"proxy": "http://proxy"}}}
	rigtest.Write(t, m.repo, m.config)
	m.writeHome("work.json", `{"app": true}`)
	m.applyAtTerminal("other")
	if got := m.read("work.json"); !strings.Contains(got, "proxy") || !strings.Contains(got, `"app": true`) {
		t.Fatalf("the work profile writes its key beside the app's: %s", got)
	}
	m.apply(apply.Options{})
	if got := m.read("work.json"); !strings.Contains(got, "proxy") || !strings.Contains(got, `"app": true`) || !m.printed("work.json: up to date; stopped managing proxy") {
		t.Errorf("a machine that takes another profile keeps what only the old one declared: %s\n%s", got, strings.Join(m.lines, "\n"))
	}
	if _, ok, _ := state.Open(m.home).Records("~/work.json"); ok {
		t.Error("the records of the old profile's file are left")
	}
}

func TestRemovingALinkLineBringsBackTheRealFileItReplaced(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.writeHome(".tool.conf", "mine\n")
	m.applyAtTerminal("main")
	if m.read(".tool.conf") != "tool\n" {
		t.Fatalf("a yes did not replace the real file with the link: %q", m.read(".tool.conf"))
	}
	common := m.config.Modules[0]
	common.Link = nil
	m.setModule(common)
	m.apply(apply.Options{DryRun: true})
	if !m.printed("~/.tool.conf: no longer in the profile, would be removed; what it replaced would move back from ~/.tool.conf.pre-aqt-rig") {
		t.Errorf("dry run:\n%s", strings.Join(m.lines, "\n"))
	}
	m.apply(apply.Options{})
	if m.read(".tool.conf") != "mine\n" || !m.printed("what it replaced moved back from ~/.tool.conf.pre-aqt-rig") {
		t.Errorf("the real file is not back: %q\n%s", m.read(".tool.conf"), strings.Join(m.lines, "\n"))
	}
	if st, _ := state.Open(m.home).Load(); len(st.Links) != 0 {
		t.Errorf("records left: %v", st.Links)
	}
}

// An app saves a real file in place of the link: the record stays while the file is in the way,
// so once the link is back, removing its line still brings back the owner's file.
func TestALinkInTheWayOfAnAppsFileKeepsWhereTheRealFileWent(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.writeHome(".tool.conf", "mine\n")
	m.applyAtTerminal("main")
	path := filepath.Join(m.home, ".tool.conf")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	m.writeHome(".tool.conf", "app\n")
	m.apply(apply.Options{})
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	m.apply(apply.Options{})
	common := m.config.Modules[0]
	common.Link = nil
	m.setModule(common)
	m.apply(apply.Options{})
	if m.read(".tool.conf") != "mine\n" {
		t.Errorf("the real file is not back: %q, ~/.tool.conf.pre-aqt-rig %q\n%s", m.read(".tool.conf"), m.read(".tool.conf.pre-aqt-rig"), strings.Join(m.lines, "\n"))
	}
}

// The link's source changes while an app's file is in its way: nothing was replaced, so the record
// keeps the old source, and the old link, once back, is still aqt-rig's to remove.
func TestALinkInTheWayKeepsItsRecordedSourceWhenTheSourceChanges(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.writeHome(".tool.conf", "mine\n")
	m.applyAtTerminal("main")
	path := filepath.Join(m.home, ".tool.conf")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	m.writeHome(".tool.conf", "app\n")
	m.write("common/tool2.conf", "tool2\n")
	common := m.config.Modules[0]
	common.Link = rigtest.Paths{{"~/.tool.conf", "tool2.conf"}}
	m.setModule(common)
	m.apply(apply.Options{})
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	symlink(t, filepath.Join(m.repo, "common", "tool.conf"), path, t.Fatal)
	common.Link = nil
	m.setModule(common)
	m.apply(apply.Options{})
	if m.read(".tool.conf") != "mine\n" {
		t.Errorf("the real file is not back: %q, ~/.tool.conf.pre-aqt-rig %q\n%s", m.read(".tool.conf"), m.read(".tool.conf.pre-aqt-rig"), strings.Join(m.lines, "\n"))
	}
}

// A second yes moves the app's file to -2, and the record keeps the first copy, the owner's file
// from before the link.
func TestASecondYesKeepsWhereTheFirstRealFileWent(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.writeHome(".tool.conf", "mine\n")
	m.applyAtTerminal("main")
	if err := os.Remove(filepath.Join(m.home, ".tool.conf")); err != nil {
		t.Fatal(err)
	}
	m.writeHome(".tool.conf", "app\n")
	m.applyAtTerminal("main")
	common := m.config.Modules[0]
	common.Link = nil
	m.setModule(common)
	m.apply(apply.Options{})
	if m.read(".tool.conf") != "mine\n" || m.read(".tool.conf.pre-aqt-rig-2") != "app\n" {
		t.Errorf("~/.tool.conf %q, ~/.tool.conf.pre-aqt-rig-2 %q\n%s", m.read(".tool.conf"), m.read(".tool.conf.pre-aqt-rig-2"), strings.Join(m.lines, "\n"))
	}
}

func TestATargetThatDiffersOnlyInDotsAndSlashesKeepsAFileAndItsRecords(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	common := m.config.Modules[0]
	ab := rigtest.File{Target: "~/.a/b", Text: []any{"first\n"}}
	common.Files = []rigtest.File{ab}
	m.setModule(common)
	m.apply(apply.Options{})
	if m.read(".a/b") != "first\n" {
		t.Fatalf("~/.a/b not written: %q\n%s", m.read(".a/b"), strings.Join(m.lines, "\n"))
	}
	common.Files = []rigtest.File{ab, {Target: "~/a-b", Text: []any{"second\n"}}}
	m.setModule(common)
	m.apply(apply.Options{})
	if m.read(".a/b") != "first\n" || m.read("a-b") != "second\n" || m.printed("gave back") || m.printed("removed") {
		t.Fatalf("adding ~/a-b changed ~/.a/b: %q\n%s", m.read(".a/b"), strings.Join(m.lines, "\n"))
	}
	common.Files = []rigtest.File{{Target: "~/a-b", Text: []any{"second\n"}}}
	m.setModule(common)
	m.apply(apply.Options{})
	if _, err := os.Lstat(filepath.Join(m.home, ".a", "b")); err == nil || m.read("a-b") != "second\n" || !m.printed("~/.a/b: gave back its content") {
		t.Errorf("removing the line of ~/.a/b did not give back: %q\n%s", m.read(".a/b"), strings.Join(m.lines, "\n"))
	}
}

func TestALinkUpdateThatFailsKeepsWhereTheRealFileWent(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.writeHome(".tool.conf", "mine\n")
	m.applyAtTerminal("main")
	common := m.config.Modules[0]
	common.Link = rigtest.Paths{{"~/.tool.conf", "missing.conf"}}
	m.setModule(common)
	if report := m.apply(apply.Options{}); len(report.Failed) == 0 {
		t.Fatalf("a link to a missing source did not fail:\n%s", strings.Join(m.lines, "\n"))
	}
	common.Link = nil
	m.setModule(common)
	m.apply(apply.Options{})
	if m.read(".tool.conf") != "mine\n" {
		t.Errorf("after a failed update, removing the line did not bring the real file back: %q\n%s", m.read(".tool.conf"), strings.Join(m.lines, "\n"))
	}
}

func TestReleasingTOMLLeavesEveryByteAlone(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	before := "when = 1979-05-27T07:32:00Z\nday = 1979-05-27\nbig = 9007199254740993\nratio = 1.0\nlimit = inf\n"
	m.writeHome(".tool.toml", before)
	release := m.addFiles(rigtest.File{Target: "~/.tool.toml", Format: "toml", JSON: map[string]any{"when": "later", "day": "today", "big": 1, "ratio": 2, "limit": 3}})
	m.applyAtTerminal("main")
	if got := m.read(".tool.toml"); strings.Contains(got, "1979") || strings.Contains(got, "inf") {
		t.Fatalf("a yes did not replace the values: %s\n%s", got, strings.Join(m.lines, "\n"))
	}
	before = m.read(".tool.toml")
	release()
	m.apply(apply.Options{})
	if got := m.read(".tool.toml"); got != before {
		t.Errorf("released as\n%s\nwant\n%s\n%s", got, before, strings.Join(m.lines, "\n"))
	}
}

// A run cut off after each of its three saves, while a link replaces a real file on a yes: the
// next run converges, the real file is kept where the record says, and removing the line then
// brings it back.
func TestARunCutOffWhileALinkReplacesARealFileConverges(t *testing.T) {
	for name, point := range map[string]engine.Point{"after the record is saved": engine.Claimed, "after the move": engine.Written, "after the state is saved": engine.Based} {
		t.Run(name, func(t *testing.T) {
			m := newMachine(t)
			m.writeHome(".tool.conf", "mine\n")
			m.applyCutAt(point)
			m.apply(apply.Options{})
			moved := m.read(".tool.conf.pre-aqt-rig")
			if _, isLink := links.Target(filepath.Join(m.home, ".tool.conf")); isLink != (moved == "mine\n") || !isLink && m.read(".tool.conf") != "mine\n" {
				t.Fatalf("the next run did not converge: link %v, file %q, copy %q\n%s", isLink, m.read(".tool.conf"), moved, strings.Join(m.lines, "\n"))
			}
			common := m.config.Modules[0]
			common.Link = nil
			m.setModule(common)
			m.apply(apply.Options{})
			if m.read(".tool.conf") != "mine\n" {
				t.Errorf("removing the line did not bring the real file back: %q\n%s", m.read(".tool.conf"), strings.Join(m.lines, "\n"))
			}
		})
	}
}

// A target that changes its kind: the outgoing record is settled against what is there before
// anything of the new kind is made, and no record of the old kind is left behind.
func Test_s50_target_changes_kind(t *testing.T) {
	t.Parallel()
	type kind struct {
		declare func(*machine)
		matches func(*machine) bool
	}
	text := kind{
		func(m *machine) { m.declareX(nil, &rigtest.File{Target: "~/.x", Text: []any{"text\n"}}) },
		func(m *machine) bool { return m.read(".x") == "text\n" && !m.isX() },
	}
	json := kind{
		func(m *machine) { m.declareX(nil, &rigtest.File{Target: "~/.x", JSON: map[string]any{"key": "json"}}) },
		func(m *machine) bool { return strings.Contains(m.read(".x"), `"json"`) && !m.isX() },
	}
	link := kind{
		func(m *machine) { m.declareX(rigtest.Paths{{"~/.x", "x.conf"}}, nil) },
		func(m *machine) bool { return m.isX() && m.read(".x") == "repo\n" },
	}
	for name, c := range map[string]struct{ from, to kind }{
		"text to link": {text, link},
		"link to text": {link, text},
		"text to json": {text, json},
		"json to text": {json, text},
		"link to json": {link, json},
		"json to link": {json, link},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newMachine(t)
			m.write("common/x.conf", "repo\n")
			c.from.declare(m)
			m.apply(apply.Options{})
			if !c.from.matches(m) {
				t.Fatalf("the first apply did not create the original target:\n%s", strings.Join(m.lines, "\n"))
			}
			c.to.declare(m)
			m.apply(apply.Options{DryRun: true})
			if strings.HasPrefix(name, "json to ") {
				m.apply(apply.Options{})
				if !json.matches(m) {
					t.Error("replacing a released JSON file needs consent")
				}
				m.applyAtTerminal("main")
			} else if !m.printed("~/.x: would be created") {
				t.Errorf("a dry run should create the new target after releasing the old one:\n%s", strings.Join(m.lines, "\n"))
			}
			if given := slices.DeleteFunc(slices.Clone(m.lines), func(l string) bool { return !strings.Contains(l, "would give back") }); len(given) > 1 {
				t.Errorf("a dry run names the give-back more than once:\n%s", strings.Join(m.lines, "\n"))
			}
			m.apply(apply.Options{})
			if !c.to.matches(m) {
				t.Fatalf("~/.x is %q, link %v\n%s", m.read(".x"), m.isX(), strings.Join(m.lines, "\n"))
			}
			if m.isX() {
				if _, ok, err := state.Open(m.home).Records("~/.x"); err != nil {
					t.Fatal(err)
				} else if ok {
					t.Error("the link still has the old file's records")
				}
			}
			m.apply(apply.Options{})
			if !c.to.matches(m) || m.printed("gave back") || m.printed("in the way") {
				t.Fatalf("a second run changed ~/.x to %q, link %v\n%s", m.read(".x"), m.isX(), strings.Join(m.lines, "\n"))
			}
			m.declareX(nil, nil)
			m.apply(apply.Options{})
			if strings.Contains(name, "json") {
				if !json.matches(m) {
					t.Error("expected the released JSON file")
				}
			} else if _, err := os.Lstat(filepath.Join(m.home, ".x")); err == nil {
				t.Errorf("removing the line left ~/.x: %q\n%s", m.read(".x"), strings.Join(m.lines, "\n"))
			}
		})
	}
}

func TestDryRunChecksTheFileThePreviousDeclarationWouldGiveBack(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"link", "text"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			m := newMachine(t)
			m.writeHome(".x", `{"key":"mine"}`)
			const content = "this is not JSON\n"
			if kind == "link" {
				m.write("common/x.conf", content)
				m.declareX(rigtest.Paths{{"~/.x", "x.conf"}}, nil)
			} else {
				m.declareX(nil, &rigtest.File{Target: "~/.x", Text: []any{content}})
			}
			m.applyAtTerminal("main")
			m.declareX(nil, &rigtest.File{Target: "~/.x", JSON: map[string]any{"key": "profile"}})
			preview := m.apply(apply.Options{DryRun: true})
			if m.read(".x") != content || m.isX() != (kind == "link") || len(preview.Failed) > 0 || !slices.Contains(preview.Kept, "~/.x") {
				t.Fatalf("the dry run should leave the target alone and keep the original file's key:\n%s", strings.Join(m.lines, "\n"))
			}
			m.apply(apply.Options{})
			if m.isX() || m.read(".x") != `{"key":"mine"}` {
				t.Errorf("apply disagreed with the dry run:\n%s", strings.Join(m.lines, "\n"))
			}
		})
	}
}

func TestDryRunKeepsAnOwnersLinkInFrontOfASavedFolder(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.writeHome(".x/inside", "mine\n")
	m.declareX(nil, &rigtest.File{Target: "~/.x", Text: []any{"managed\n"}})
	m.applyAtTerminal("main")
	m.declareX(nil, &rigtest.File{Target: "~/.x", JSON: map[string]any{"key": "profile"}})
	m.apply(apply.Options{DryRun: true})
	if !m.printed("would move back from ~/.x.pre-aqt-rig") || !m.printed("~/.x: a real folder is in the way") {
		t.Fatalf("the dry run missed the folder the release would restore:\n%s", strings.Join(m.lines, "\n"))
	}
	m.writeHome("other", "not JSON\n")
	path := filepath.Join(m.home, ".x")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	symlink(t, filepath.Join(m.home, "other"), path, t.Skip)
	for _, preview := range []bool{true, false} {
		m.apply(apply.Options{DryRun: preview})
		if !m.printed("~/.x: a link to ") || !m.printed("a yes leaves it for now: does not parse") ||
			m.printed("would replace the link") || m.printed("would move back") || !m.isX() || m.read(".x.pre-aqt-rig/inside") != "mine\n" {
			t.Errorf("dry run %t: the owner's link should stay in the way:\n%s", preview, strings.Join(m.lines, "\n"))
		}
	}
}

// declareX declares ~/.x in the module common as the links and the file given, or not at all.
func (m *machine) declareX(link rigtest.Paths, file *rigtest.File) {
	m.t.Helper()
	common := m.config.Modules[0]
	common.Link = slices.Concat(rigtest.Paths{{"~/.tool.conf", "tool.conf"}}, link)
	common.Files = slices.DeleteFunc(slices.Clone(common.Files), func(f rigtest.File) bool { return f.Target == "~/.x" })
	if file != nil {
		common.Files = append(common.Files, *file)
	}
	m.setModule(common)
}

func (m *machine) isX() bool {
	_, isLink := links.Target(filepath.Join(m.home, ".x"))
	return isLink
}

// A target spelled another way is the same target: its file stays and nothing is given back.
func TestATargetSpelledAnotherWayIsTheSameTarget(t *testing.T) {
	t.Parallel()
	for _, spelling := range []string{"~/./d/y", "~/d//y", "~/d/./y", "~/d/y/"} {
		t.Run(spelling, func(t *testing.T) {
			t.Parallel()
			m := newMachine(t)
			m.declareFile(rigtest.File{Target: "~/d/y", Text: []any{"mine\n"}})
			m.apply(apply.Options{})
			m.declareFile(rigtest.File{Target: spelling, Text: []any{"mine\n"}})
			m.apply(apply.Options{})
			if m.read("d/y") != "mine\n" || m.printed("gave back") {
				t.Fatalf("~/d/y is %q after it was spelled %s\n%s", m.read("d/y"), spelling, strings.Join(m.lines, "\n"))
			}
			m.declareFile(rigtest.File{Target: "~/d/y", Text: []any{"mine\n"}})
			m.apply(apply.Options{})
			if m.read("d/y") != "mine\n" || m.printed("gave back") {
				t.Fatalf("~/d/y is %q after it was spelled ~/d/y again\n%s", m.read("d/y"), strings.Join(m.lines, "\n"))
			}
		})
	}
}

// declareFile declares file in the module common in place of the files it added before.
func (m *machine) declareFile(file rigtest.File) {
	m.t.Helper()
	common := m.config.Modules[0]
	common.Files = append(slices.Clone(common.Files[:2]), file)
	m.setModule(common)
}

// A target that reaches the file of another one, as ~/.foo reaches ~/.Foo where names ignore
// case, is the same target: its file stays and nothing is given back.
func TestATargetThatIsTheSameFileAsAnotherIsTheSameTarget(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.declareFile(rigtest.File{Target: "~/e/y", Text: []any{"mine\n"}})
	m.apply(apply.Options{})
	symlink(t, filepath.Join(m.home, "e"), filepath.Join(m.home, "d"), t.Skip)
	m.declareFile(rigtest.File{Target: "~/d/y", Text: []any{"mine\n"}})
	m.apply(apply.Options{})
	if m.read("e/y") != "mine\n" || m.printed("gave back") {
		t.Fatalf("~/e/y is %q after it was named ~/d/y\n%s", m.read("e/y"), strings.Join(m.lines, "\n"))
	}
	m.declareFile(rigtest.File{Target: "~/x", Text: []any{"x\n"}})
	m.apply(apply.Options{})
	if _, err := os.Lstat(filepath.Join(m.home, "e", "y")); err == nil || !m.printed("gave back its content") {
		t.Errorf("removing the line left ~/e/y: %q\n%s", m.read("e/y"), strings.Join(m.lines, "\n"))
	}
}

// A link line removed while the link points elsewhere: the link stays, and so does a link made
// there later, since the record is gone.
func TestALinkThatPointsElsewhereLosesItsRecordWhenItsLineGoes(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.apply(apply.Options{})
	path := filepath.Join(m.home, ".tool.conf")
	relink := func(to string) {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		symlink(t, to, path, t.Fatal)
	}
	relink(filepath.Join(m.repo, "extra", "extra.conf"))
	common := m.config.Modules[0]
	common.Link = nil
	m.setModule(common)
	m.apply(apply.Options{})
	if st, _ := state.Open(m.home).Load(); len(st.Links) != 0 {
		t.Fatalf("the record of a link left alone stays: %v\n%s", st.Links, strings.Join(m.lines, "\n"))
	}
	relink(filepath.Join(m.repo, "common", "tool.conf"))
	m.apply(apply.Options{})
	if m.read(".tool.conf") != "tool\n" {
		t.Errorf("a link the owner made is gone:\n%s", strings.Join(m.lines, "\n"))
	}
}

// A file a yes replaced comes back byte for byte, with its line endings and bytes that are not
// UTF-8.
func TestAFileGivenBackComesBackByteForByte(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	text, ini := "one\r\ntwo \xff\r\n", "key = caf\xe9\r\nother = 1\r\n"
	m.writeHome(".x", text)
	m.writeHome(".y.ini", ini)
	release := m.addFiles(rigtest.File{Target: "~/.x", Text: []any{"aqt-rig\n"}}, rigtest.File{Target: "~/.y.ini", Format: "ini", JSON: map[string]any{"key": "new"}})
	m.applyAtTerminal("main")
	if m.read(".x") != "aqt-rig\n" || strings.Contains(m.read(".y.ini"), "caf") {
		t.Fatalf("a yes did not replace the content: %q %q\n%s", m.read(".x"), m.read(".y.ini"), strings.Join(m.lines, "\n"))
	}
	release()
	m.apply(apply.Options{})
	if m.read(".x") != text || m.read(".y.ini") != ini {
		t.Errorf("given back as %q and %q, want %q and %q\n%s", m.read(".x"), m.read(".y.ini"), text, ini, strings.Join(m.lines, "\n"))
	}
}

// Before its first write into a real file it did not create, a file written whole or key by key,
// apply copies the file as it is, with its mode, to a free .pre-aqt-rig path and names it. A later
// write makes no second copy, and a give-back comes from the records and leaves the copy.
func TestTheFirstWriteIntoAnOwnersFileKeepsACopyOfIt(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	npmrc, settings := "//registry.npmjs.org/:_authToken=npm_SECRET\n", `{"app": 1}`
	m.writeHome(".npmrc", npmrc)
	if err := os.Chmod(filepath.Join(m.home, ".npmrc"), 0o600); err != nil {
		t.Fatal(err)
	}
	m.writeHome(".npmrc.pre-aqt-rig", "the owner's\n")
	m.writeHome(".config/app/settings.json", settings)
	release := m.addFiles(rigtest.File{Target: "~/.npmrc", Format: "ini", JSON: map[string]any{"fund": false}})

	m.apply(apply.Options{DryRun: true})
	if !m.printed("~/.config/app/settings.json: would be updated; would copy the old file to ~/.config/app/settings.json.pre-aqt-rig first") {
		t.Errorf("the dry run does not name the copy:\n%s", strings.Join(m.lines, "\n"))
	}
	m.applyAtTerminal("main")
	if m.read(".npmrc.pre-aqt-rig-2") != npmrc || m.read(".npmrc.pre-aqt-rig") != "the owner's\n" || !m.printed("~/.npmrc: updated; the old file is copied to ~/.npmrc.pre-aqt-rig-2") {
		t.Errorf("~/.npmrc was not copied to a free path: %q\n%s", m.read(".npmrc.pre-aqt-rig-2"), strings.Join(m.lines, "\n"))
	}
	if m.read(".config/app/settings.json.pre-aqt-rig") != settings || !m.printed("~/.config/app/settings.json: updated; the old file is copied to ~/.config/app/settings.json.pre-aqt-rig") {
		t.Errorf("~/.config/app/settings.json was not copied: %q\n%s", m.read(".config/app/settings.json.pre-aqt-rig"), strings.Join(m.lines, "\n"))
	}
	if info, err := os.Stat(filepath.Join(m.home, ".npmrc.pre-aqt-rig-2")); err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf("the copy of ~/.npmrc: %v, %v", info, err)
	}

	m.setFile(settingsOf("sonnet"))
	m.apply(apply.Options{})
	if _, err := os.Lstat(filepath.Join(m.home, ".config/app/settings.json.pre-aqt-rig-2")); err == nil || m.printed("copied") {
		t.Errorf("a later write copied the file again:\n%s", strings.Join(m.lines, "\n"))
	}
	release()
	m.apply(apply.Options{})
	if m.read(".npmrc") != npmrc || m.read(".npmrc.pre-aqt-rig-2") != npmrc {
		t.Errorf("removing the line gave back %q and left the copy as %q", m.read(".npmrc"), m.read(".npmrc.pre-aqt-rig-2"))
	}
}

func TestAdoptedKeysFollowTheProfileWhenBothChange(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.writeHome(".config/app/settings.json", `{"theme": "dark", "app": 1}`)
	m.apply(apply.Options{})
	m.writeHome(".config/app/settings.json", `{"model": "opus", "theme": "light", "app": 1}`)
	m.setFile(rigtest.File{Target: "~/.config/app/settings.json", JSON: map[string]any{"model": "opus", "theme": "blue"}})
	yes := m.applyAtTerminal("main")
	if len(yes.asked) != 0 {
		t.Fatalf("questions: %q\n%s", yes.asked, strings.Join(m.lines, "\n"))
	}
	if !strings.Contains(m.read(".config/app/settings.json"), `"blue"`) {
		t.Fatalf("the declared value did not win: %s\n%s", m.read(".config/app/settings.json"), strings.Join(m.lines, "\n"))
	}
	m.setFile(rigtest.File{Target: "~/.config/app/settings.json", JSON: map[string]any{"model": "opus"}})
	m.apply(apply.Options{})
	if !strings.Contains(m.read(".config/app/settings.json"), `"blue"`) {
		t.Errorf("removing the line changed the value: %s\n%s", m.read(".config/app/settings.json"), strings.Join(m.lines, "\n"))
	}
}

func TestTheQuestionLeavesOutAFoundKeyOnlyTheAppChanged(t *testing.T) {
	t.Parallel()
	file := rigtest.File{Target: "~/.config/app/settings.json", JSON: map[string]any{"u": rigtest.Fact("user")}}
	first := newMachine(t)
	first.setFile(file)
	first.apply(apply.Options{})
	written := first.read(".config/app/settings.json")

	m := newMachine(t)
	m.writeHome(".config/app/settings.json", written)
	m.setFile(file)
	m.apply(apply.Options{})
	m.writeHome(".config/app/settings.json", `{"u": "someone else"}`)
	if yes := m.applyAtTerminal("main"); len(yes.asked) != 0 {
		t.Errorf("questions: %q\n%s", yes.asked, strings.Join(m.lines, "\n"))
	}
	if m.read(".config/app/settings.json") != written {
		t.Errorf("the app's edit was not reset: %s", m.read(".config/app/settings.json"))
	}
}

func TestEnforceAnAdoptedMachineValue(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.write(".env.schema", "# ---\n\n# @sensitive=false\nGIT_EMAIL=\n# @sensitive=false @optional\nOTHER_EMAIL=\n")
	m.write(".env.local", "GIT_EMAIL=a@example.test\nOTHER_EMAIL=b@example.test\n")
	m.writeHome(".config/app/settings.json", `{"email": "a@example.test"}`)
	m.setFile(rigtest.File{Target: "~/.config/app/settings.json", JSON: map[string]any{"email": rigtest.Env("GIT_EMAIL")}})
	m.apply(apply.Options{})
	m.writeHome(".config/app/settings.json", `{"email": "app@example.test"}`)
	m.setFile(rigtest.File{Target: "~/.config/app/settings.json", JSON: map[string]any{"email": rigtest.Env("OTHER_EMAIL")}})
	yes := m.applyAtTerminal("main")
	if len(yes.asked) != 0 || !strings.Contains(m.read(".config/app/settings.json"), "b@example.test") {
		t.Errorf("questions: %q, settings %s\n%s", yes.asked, m.read(".config/app/settings.json"), strings.Join(m.lines, "\n"))
	}
}

// The nearest track() or enforce() decides whether an app's change to a leaf stays.
func TestTheModeOfALeafDecidesWhetherAnAppsChangeStays(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		declared   any
		edit, line string
		want       map[string]any
	}{
		"track around a value of the machine": {
			declared: map[string]any{"email": rigtest.Track(rigtest.Env("GIT_EMAIL"))},
			edit:     `{"email": "app@example.test"}`, line: "changed by an app, kept: email",
			want: map[string]any{"email": "app@example.test"},
		},
		"enforce inside a tracked object": {
			declared: map[string]any{"ui": rigtest.Track(map[string]any{"theme": "dark", "telemetry": rigtest.Enforce(false)})},
			edit:     `{"ui": {"theme": "light", "telemetry": true}}`, line: "changed by an app, kept: ui.theme; put back ui.telemetry, which changed outside aqt-rig",
			want: map[string]any{"ui": map[string]any{"theme": "light", "telemetry": false}},
		},
		"track around the whole file": {
			declared: rigtest.Track(map[string]any{"model": "opus"}),
			edit:     `{"model": "sonnet"}`, line: "changed by an app, kept: model",
			want: map[string]any{"model": "sonnet"},
		},
		"enforce around a list": {
			declared: map[string]any{"allow": rigtest.Enforce([]any{"read"})},
			edit:     `{"allow": ["read", "write"]}`, line: "put back allow, which changed outside aqt-rig",
			want: map[string]any{"allow": []any{"read"}},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newMachine(t)
			m.write(".env.schema", "# ---\n\n# @sensitive=false\nGIT_EMAIL=\n")
			m.write(".env.local", "GIT_EMAIL=a@example.test\n")
			m.setFile(rigtest.File{Target: "~/.config/app/settings.json", JSON: c.declared})
			m.apply(apply.Options{})
			m.writeHome(".config/app/settings.json", c.edit)
			m.apply(apply.Options{})
			var got map[string]any
			if err := json.Unmarshal([]byte(m.read(".config/app/settings.json")), &got); err != nil || !reflect.DeepEqual(got, c.want) {
				t.Errorf("settings %v, want %v (%v)", got, c.want, err)
			}
			if !m.printed("~/.config/app/settings.json: " + c.line) {
				t.Errorf("output:\n%s", strings.Join(m.lines, "\n"))
			}
		})
	}
}

// A key aqt-rig created gives way, in the run that releases it, to a key the profile now sets in
// its place; a value an app changed there stays in the way.
func TestAReleasedKeyMakesRoomForTheKeyInItsPlace(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		before, after map[string]any
		edit          string
		want          string
	}{
		"a value becomes an object":  {before: map[string]any{"a": 1}, after: map[string]any{"a": map[string]any{"b": 2}}, want: `{"a":{"b":2}}`},
		"an object becomes a value":  {before: map[string]any{"a": map[string]any{"b": 1}}, after: map[string]any{"a": 2}, want: `{"a":2}`},
		"an app changed the old key": {before: map[string]any{"a": 1}, after: map[string]any{"a": map[string]any{"b": 2}}, edit: `{"a": 5}`, want: `{"a":5}`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newMachine(t)
			m.setFile(rigtest.File{Target: "~/.config/app/settings.json", JSON: c.before})
			m.apply(apply.Options{})
			if c.edit != "" {
				m.writeHome(".config/app/settings.json", c.edit)
			}
			m.setFile(rigtest.File{Target: "~/.config/app/settings.json", JSON: c.after})
			m.apply(apply.Options{})
			var got, want any
			_ = json.Unmarshal([]byte(c.want), &want)
			if err := json.Unmarshal([]byte(m.read(".config/app/settings.json")), &got); err != nil || !reflect.DeepEqual(got, want) {
				t.Errorf("settings %v, want %v\n%s", got, want, strings.Join(m.lines, "\n"))
			}
			if blocked := m.printed("clear it by hand"); blocked != (c.edit != "") {
				t.Errorf("reported in the way: %v\n%s", blocked, strings.Join(m.lines, "\n"))
			}
		})
	}
}

// A release is done once the records without the key are saved, so a save that fails reports
// the key as failed and says nothing of having stopped managing it.
func TestAReleaseWhoseRecordsCannotBeSavedIsNotReportedDone(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		t.Skip("needs a folder this user cannot write")
	}
	m := newMachine(t)
	m.apply(apply.Options{})
	m.setFile(rigtest.File{Target: "~/.config/app/settings.json", JSON: map[string]any{"model": "opus"}})
	records := filepath.Join(state.Open(m.home).Dir(), "records")
	if err := os.Chmod(records, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(records, 0o700) })
	report := m.apply(apply.Options{})
	i := slices.IndexFunc(report.Items, func(item apply.Item) bool { return item.Target == "~/.config/app/settings.json" })
	if i < 0 || len(report.Items[i].Keys) != 1 || report.Items[i].Keys[0].Outcome != apply.KeyFailed || m.printed("stopped managing") {
		t.Errorf("items %+v\n%s", report.Items, strings.Join(m.lines, "\n"))
	}
}

// A record file that cannot be read fails its own file only: every other file is still given back.
func TestARecordThatCannotBeReadDoesNotStopTheOthers(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		t.Skip("needs a file this user cannot read")
	}
	m := newMachine(t)
	release := m.addFiles(rigtest.File{Target: "~/.p", Text: []any{"p\n"}}, rigtest.File{Target: "~/.q", Text: []any{"q\n"}})
	m.apply(apply.Options{})
	dir := filepath.Join(state.Open(m.home).Dir(), "records")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if data, _ := os.ReadFile(filepath.Join(dir, e.Name())); strings.Contains(string(data), `"~/.p"`) {
			if err := os.Chmod(filepath.Join(dir, e.Name()), 0); err != nil {
				t.Fatal(err)
			}
		}
	}
	release()
	report := m.apply(apply.Options{})
	if _, err := os.Lstat(filepath.Join(m.home, ".q")); err == nil || m.read(".p") != "p\n" || len(report.Failed) == 0 {
		t.Errorf("~/.q is %q and ~/.p %q, failed %v\n%s", m.read(".q"), m.read(".p"), report.Failed, strings.Join(m.lines, "\n"))
	}
}

// A released link whose path holds nothing, as after an update or a move back that failed, still
// moves back the real file it replaced, and keeps its record until it did.
func TestACopyThatWasNotMovedBackIsMovedBackLater(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.writeHome(".tool.conf", "mine\n")
	m.applyAtTerminal("main")
	if err := os.Remove(filepath.Join(m.home, ".tool.conf")); err != nil {
		t.Fatal(err)
	}
	common := m.config.Modules[0]
	common.Link = nil
	m.setModule(common)
	m.apply(apply.Options{DryRun: true})
	if !m.printed("would move back from ~/.tool.conf.pre-aqt-rig") {
		t.Errorf("dry run:\n%s", strings.Join(m.lines, "\n"))
	}
	m.apply(apply.Options{})
	if m.read(".tool.conf") != "mine\n" || !m.printed("moved back from ~/.tool.conf.pre-aqt-rig") {
		t.Errorf("the real file is not back: %q\n%s", m.read(".tool.conf"), strings.Join(m.lines, "\n"))
	}
	if st, _ := state.Open(m.home).Load(); len(st.Links) != 0 {
		t.Errorf("records left: %v", st.Links)
	}
}

// A file whose records cannot be saved says what failed, not that it is up to date.
func TestAFileWhoseRecordsCannotBeSavedSaysSo(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		t.Skip("needs a folder this user cannot write")
	}
	m := newMachine(t)
	m.apply(apply.Options{})
	dir := filepath.Join(state.Open(m.home).Dir(), "records")
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	m.declareFile(rigtest.File{Target: "~/.p", Text: []any{"p\n"}})
	report := m.apply(apply.Options{})
	if !slices.Contains(report.Failed, "~/.p") || m.printed("~/.p: up to date") || !m.printed("~/.p: not applied") || !m.printed("save the records") {
		t.Errorf("failed %v\n%s", report.Failed, strings.Join(m.lines, "\n"))
	}
}

func TestAnUnchangedGeneratedFileSaysUpToDate(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.apply(apply.Options{})
	m.apply(apply.Options{})
	if !m.printed("file ~/.gitconfig: up to date") {
		t.Errorf("unchanged file did not say up to date:\n%s", strings.Join(m.lines, "\n"))
	}
}

func TestTheQuestionNamesOnlyWhatAYesDecides(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.addFiles(rigtest.File{Target: "~/notes.txt", Text: []any{"wanted\n"}})
	m.writeHome("notes.txt", "mine\n")
	broken := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(broken, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	symlink(t, broken, filepath.Join(m.home, ".config/app/settings.json"), t.Skip)
	env := m.env("main")
	yes := &transcript{}
	env.Prompter = yes
	if _, err := apply.Run(context.Background(), env, apply.Options{Overwrite: []string{"~/notes.txt"}}); err != nil {
		t.Fatal(err)
	}
	if len(yes.asked) > 0 {
		t.Errorf("asked about what a yes does not decide: %q", yes.asked)
	}
	said := slices.DeleteFunc(slices.Clone(m.lines), func(line string) bool { return !strings.Contains(line, "~/notes.txt") })
	if m.read("notes.txt") != "wanted\n" || len(said) != 1 {
		t.Errorf("--overwrite did not take ~/notes.txt, or said so more than once: %q\n%s", m.read("notes.txt"), strings.Join(m.lines, "\n"))
	}
}
