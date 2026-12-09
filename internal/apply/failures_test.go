package apply_test

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/apply"
	"github.com/Aquitano/aqt-rig/internal/links"
	"github.com/Aquitano/aqt-rig/internal/rigtest"
	"github.com/Aquitano/aqt-rig/internal/state"
)

func TestAFolderSavedOverAReleasedFileIsKeptAndItsRecordDropped(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	common := m.config.Modules[0]
	common.Files = append(common.Files, rigtest.File{Target: "~/notes.txt", Text: []any{"mine\n"}})
	m.setModule(common)
	m.apply(apply.Options{})
	path := filepath.Join(m.home, "notes.txt")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	m.writeHome("notes.txt/inside", "the owner's\n")
	common.Files = common.Files[:len(common.Files)-1]
	m.setModule(common)
	m.apply(apply.Options{})
	if _, recorded, _ := state.Open(m.home).Records("~/notes.txt"); recorded || m.printed("asks to replace") {
		t.Errorf("a released file whose target is now a folder keeps its record or asks to replace the folder:\n%s", strings.Join(m.lines, "\n"))
	}
	m.applyAtTerminal("main")
	if m.read("notes.txt/inside") != "the owner's\n" {
		t.Errorf("a yes moved the owner's folder to give back a file the profile no longer declares:\n%s", strings.Join(m.lines, "\n"))
	}
}

func TestRemovingAFileLineMovesBackTheFolderAYesMovedAside(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	common := m.config.Modules[0]
	common.Files = append(common.Files, rigtest.File{Target: "~/notes.txt", Text: []any{"wanted\n"}})
	m.setModule(common)
	m.writeHome("notes.txt/inside", "the owner's\n")
	m.applyAtTerminal("main")
	if m.read("notes.txt") != "wanted\n" {
		t.Fatalf("a yes did not write the file: %q\n%s", m.read("notes.txt"), strings.Join(m.lines, "\n"))
	}
	common.Files = common.Files[:len(common.Files)-1]
	m.setModule(common)
	m.apply(apply.Options{})
	if m.read("notes.txt/inside") != "the owner's\n" {
		t.Errorf("removing the line left the owner's folder at ~/notes.txt.pre-aqt-rig:\n%s", strings.Join(m.lines, "\n"))
	}
	if _, recorded, _ := state.Open(m.home).Records("~/notes.txt"); recorded {
		t.Errorf("the record stays once the folder is back:\n%s", strings.Join(m.lines, "\n"))
	}
}

func TestAReleasedFileWhoseTargetIsTheOwnersLeavesItsCopyAndDropsTheRecord(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	common := m.config.Modules[0]
	common.Files = append(common.Files, rigtest.File{Target: "~/notes.txt", Text: []any{"wanted\n"}})
	m.setModule(common)
	m.writeHome("notes.txt/inside", "the owner's\n")
	m.applyAtTerminal("main")
	copied := filepath.Join(m.home, "notes.txt.pre-aqt-rig")
	for _, path := range []string{copied, filepath.Join(m.home, "notes.txt")} {
		if err := os.RemoveAll(path); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(m.home, "elsewhere"), path); err != nil {
			t.Skip(err)
		}
	}
	common.Files = common.Files[:len(common.Files)-1]
	m.setModule(common)
	report := m.apply(apply.Options{})
	if len(report.Failed) > 0 || !m.printed("stays at ~/notes.txt.pre-aqt-rig") {
		t.Errorf("failed %v\n%s", report.Failed, strings.Join(m.lines, "\n"))
	}
	if _, recorded, _ := state.Open(m.home).Records("~/notes.txt"); recorded {
		t.Errorf("the record stays though nothing needs moving back:\n%s", strings.Join(m.lines, "\n"))
	}
	if _, isLink := links.Target(copied); !isLink {
		t.Errorf("the copy moved")
	}
}

func TestAFileBehindAFolderLinkIntoTheRepoIsNotAskedAbout(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	common := m.config.Modules[0]
	common.Files = append(common.Files, rigtest.File{Target: "~/cfg/notes.txt", Text: []any{"wanted\n"}})
	m.setModule(common)
	m.write("common/cfg/notes.txt", "the repo's\n")
	if err := os.Symlink(filepath.Join(m.repo, "common/cfg"), filepath.Join(m.home, "cfg")); err != nil {
		t.Skip(err)
	}
	yes := m.applyAtTerminal("main")
	if len(yes.asked) > 0 || m.read("cfg/notes.txt") != "the repo's\n" || !m.printed("~/cfg/notes.txt: it is in the repo") {
		t.Errorf("asked %q, file %q\n%s", yes.asked, m.read("cfg/notes.txt"), strings.Join(m.lines, "\n"))
	}
}

func TestAFolderBehindAnOwnersFolderLinkIsNeitherAskedAboutNorMoved(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	common := m.config.Modules[0]
	common.Files = append(common.Files, rigtest.File{Target: "~/cfg/notes.txt", Text: []any{"wanted\n"}})
	m.setModule(common)
	outside := t.TempDir()
	if err := os.MkdirAll(filepath.Join(outside, "notes.txt"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(m.home, "cfg")); err != nil {
		t.Skip(err)
	}
	yes := m.applyAtTerminal("main")
	if info, err := os.Stat(filepath.Join(outside, "notes.txt")); err != nil || !info.IsDir() || len(yes.asked) > 0 || !m.printed("~/cfg is a link") {
		t.Errorf("asked %q, folder %v\n%s", yes.asked, err, strings.Join(m.lines, "\n"))
	}
}

func TestALinkBehindAnOwnersFolderLinkIsNeitherAskedAboutNorMade(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	common := m.config.Modules[0]
	common.Link = append(common.Link, [2]string{"~/cfg/x", "x"})
	m.setModule(common)
	m.write("common/x", "x\n")
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "x"), []byte("mine x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(m.home, "cfg")); err != nil {
		t.Skip(err)
	}
	yes := m.applyAtTerminal("main")
	if _, isLink := links.Target(filepath.Join(outside, "x")); isLink || len(yes.asked) > 0 || !m.printed("~/cfg is a link") {
		t.Errorf("asked %q\n%s", yes.asked, strings.Join(m.lines, "\n"))
	}
}

func TestCleanRemovesNoLinkBehindAFolderThatIsALink(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	common := m.config.Modules[0]
	common.Clean = append(common.Clean, "~/cfg")
	m.setModule(common)
	outside := t.TempDir()
	dead := filepath.Join(outside, "dead")
	if err := os.Symlink(filepath.Join(m.repo, "gone"), dead); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(m.home, "cfg")); err != nil {
		t.Skip(err)
	}
	for _, opts := range []apply.Options{{DryRun: true}, {}} {
		m.lines = nil
		m.apply(opts)
		if !links.Exists(dead) || m.printed("~/cfg/dead: dead link") || !m.printed("~/cfg is a link") {
			t.Errorf("dry run %v: kept %v\n%s", opts.DryRun, links.Exists(dead), strings.Join(m.lines, "\n"))
		}
	}
}

func TestAFolderMovedAsideIsNotMovedBackThroughALinkIntoTheRepo(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	common := m.config.Modules[0]
	common.Files = append(common.Files, rigtest.File{Target: "~/cfg/notes.txt", Text: []any{"wanted\n"}})
	m.setModule(common)
	m.writeHome("cfg/notes.txt/inside", "the owner's\n")
	m.applyAtTerminal("main")
	if err := os.RemoveAll(filepath.Join(m.home, "cfg")); err != nil {
		t.Fatal(err)
	}
	m.write("common/cfg/notes.txt.pre-aqt-rig/repo", "the repo's\n")
	common.Files = common.Files[:len(common.Files)-1]
	common.Link = append(common.Link, [2]string{"~/cfg", "cfg"})
	m.setModule(common)
	m.apply(apply.Options{})
	if _, err := os.Stat(filepath.Join(m.repo, "common/cfg/notes.txt.pre-aqt-rig/repo")); err != nil || m.printed("moved back") || !m.printed("it is in the repo") {
		t.Errorf("apply moved a folder of the repo back through a link: %v\n%s", err, strings.Join(m.lines, "\n"))
	}
	if stored, _, _ := state.Open(m.home).Records("~/cfg/notes.txt"); stored.MovedTo == "" {
		t.Errorf("the record of the folder moved aside went:\n%s", strings.Join(m.lines, "\n"))
	}
}

func TestALinksCopyIsNotMovedBackThroughALinkIntoTheRepo(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	common := m.config.Modules[0]
	common.Link = append(common.Link, [2]string{"~/cfg/x", "x"})
	m.setModule(common)
	m.write("common/x", "x\n")
	m.writeHome("cfg/x", "mine x\n")
	m.applyAtTerminal("main")
	if err := os.RemoveAll(filepath.Join(m.home, "cfg")); err != nil {
		t.Fatal(err)
	}
	m.write("common/cfg/x.pre-aqt-rig", "the repo's\n")
	if err := os.Symlink(filepath.Join(m.repo, "common/cfg"), filepath.Join(m.home, "cfg")); err != nil {
		t.Skip(err)
	}
	common.Link = common.Link[:len(common.Link)-1]
	m.setModule(common)
	m.apply(apply.Options{})
	if _, err := os.Stat(filepath.Join(m.repo, "common/cfg/x.pre-aqt-rig")); err != nil || m.printed("moved back") || !m.printed("move it back by hand") {
		t.Errorf("apply moved a file of the repo back through a link: %v\n%s", err, strings.Join(m.lines, "\n"))
	}
}

func TestAReleasedLinkKeepsItsRecordWhileItsFolderCannotBeRead(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("a folder nobody can read needs file modes that hold for the user")
	}
	m := newMachine(t)
	common := m.config.Modules[0]
	common.Link = append(common.Link, [2]string{"~/cfg/x", "x"})
	m.setModule(common)
	m.write("common/x", "x\n")
	m.writeHome("cfg/x", "mine x\n")
	m.applyAtTerminal("main")
	cfg := filepath.Join(m.home, "cfg")
	if err := os.Chmod(cfg, 0); err != nil {
		t.Fatal(err)
	}
	common.Link = common.Link[:len(common.Link)-1]
	m.setModule(common)
	m.apply(apply.Options{})
	if err := os.Chmod(cfg, 0o755); err != nil {
		t.Fatal(err)
	}
	m.apply(apply.Options{})
	if m.read("cfg/x") != "mine x\n" {
		t.Errorf("the file the link replaced did not come back once its folder could be read: %q\n%s", m.read("cfg/x"), strings.Join(m.lines, "\n"))
	}
}

func TestAFileWhoseRecordsCannotBeSavedIsNotWritten(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("a read-only folder needs file modes that hold for the user")
	}
	m := newMachine(t)
	m.apply(apply.Options{})
	records := filepath.Join(state.Open(m.home).Dir(), "records")
	if err := os.Chmod(records, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(records, 0o755) })
	m.setFile(settingsOf("sonnet"))
	report := m.apply(apply.Options{})
	if got := m.read(".config/app/settings.json"); strings.Contains(got, "sonnet") || len(report.Failed) == 0 {
		t.Errorf("a file whose records cannot be saved was written: %s, failed %v\n%s", got, report.Failed, strings.Join(m.lines, "\n"))
	}
	if err := os.Chmod(records, 0o755); err != nil {
		t.Fatal(err)
	}
	m.setFile(settingsOf("haiku"))
	m.apply(apply.Options{})
	if got := m.read(".config/app/settings.json"); !strings.Contains(got, "haiku") {
		t.Errorf("once the records can be saved, the next value is kept as an app's: %s\n%s", got, strings.Join(m.lines, "\n"))
	}
}

func TestRemovingATOMLLineGivesBackTheFileByteForByte(t *testing.T) {
	t.Parallel()
	findingsOnly(t)
	for _, test := range []struct {
		start string
		set   map[string]any
	}{
		{"[t]\n", map[string]any{"t": map[string]any{"c": 2}}},
		{"a = 1", map[string]any{"b": "v"}},
		{"a = 1\n\n# end\n", map[string]any{"q": map[string]any{"r": "s"}}},
	} {
		m := newMachine(t)
		m.writeHome("app.toml", test.start)
		common := m.config.Modules[0]
		common.Files = append(common.Files, rigtest.File{Target: "~/app.toml", Format: "toml", JSON: test.set})
		m.setModule(common)
		m.applyAtTerminal("main")
		common.Files = common.Files[:len(common.Files)-1]
		m.setModule(common)
		m.apply(apply.Options{})
		if got := m.read("app.toml"); got != test.start {
			t.Errorf("removing the line gave back %q, was %q", got, test.start)
		}
	}
}

// findingsOnly keeps the tests of open findings out of the normal run.
func findingsOnly(t *testing.T) {
	t.Helper()
	if os.Getenv("AQT_FINDINGS") == "" {
		t.Skip("an open finding; set AQT_FINDINGS=1 to run it")
	}
}

func TestALinkTheOwnerPutAtAReleasedFileStays(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	common := m.config.Modules[0]
	common.Files = append(common.Files, rigtest.File{Target: "~/notes.txt", Text: []any{"wanted\n"}})
	m.setModule(common)
	m.writeHome("notes.txt", "mine\n")
	m.applyAtTerminal("main")
	path := filepath.Join(m.home, "notes.txt")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	m.write("common/notes.txt", "the repo's\n")
	if err := os.Symlink(filepath.Join(m.repo, "common/notes.txt"), path); err != nil {
		t.Skip(err)
	}
	common.Files = common.Files[:len(common.Files)-1]
	m.setModule(common)
	m.apply(apply.Options{})
	if target, isLink := links.Target(path); !isLink || target != filepath.Join(m.repo, "common/notes.txt") || m.read("notes.txt") != "the repo's\n" {
		t.Errorf("a released file replaced the owner's link: %q\n%s", m.read("notes.txt"), strings.Join(m.lines, "\n"))
	}
	if _, recorded, _ := state.Open(m.home).Records("~/notes.txt"); recorded {
		t.Errorf("the records of the released file stay:\n%s", strings.Join(m.lines, "\n"))
	}
}

func TestAFolderMovedAsideKeepsItsRecordWhileItsFolderCannotBeRead(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("an unreadable folder needs file modes that hold for the user")
	}
	m := newMachine(t)
	common := m.config.Modules[0]
	common.Files = append(common.Files, rigtest.File{Target: "~/cfg/notes.txt", Text: []any{"wanted\n"}})
	m.setModule(common)
	m.writeHome("cfg/notes.txt/inside", "the owner's\n")
	m.applyAtTerminal("main")
	common.Files = common.Files[:len(common.Files)-1]
	m.setModule(common)
	cfg := filepath.Join(m.home, "cfg")
	if err := os.Chmod(cfg, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(cfg, 0o755) })
	report := m.apply(apply.Options{})
	if err := os.Chmod(cfg, 0o755); err != nil {
		t.Fatal(err)
	}
	if stored, _, _ := state.Open(m.home).Records("~/cfg/notes.txt"); stored.MovedTo == "" || len(report.Failed) == 0 {
		t.Fatalf("an unreadable folder dropped the record of the folder moved aside, failed %v:\n%s", report.Failed, strings.Join(m.lines, "\n"))
	}
	m.apply(apply.Options{})
	if m.read("cfg/notes.txt/inside") != "the owner's\n" {
		t.Errorf("the folder did not move back once it could be read:\n%s", strings.Join(m.lines, "\n"))
	}
}

func TestAYesMovesAsideOnlyTheFolderTheQuestionSaw(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("the step is a shell command")
	}
	m := newMachine(t)
	common := m.config.Modules[0]
	common.AfterLink = []rigtest.Step{{Name: "swap", Run: `rm -rf "$HOME/notes.txt" && mkdir "$HOME/notes.txt" && echo new > "$HOME/notes.txt/inside"`}}
	common.Files = append(common.Files, rigtest.File{Target: "~/notes.txt", Text: []any{"wanted\n"}})
	m.setModule(common)
	m.writeHome("notes.txt/inside", "the owner's\n")
	m.applyAtTerminal("main")
	if m.read("notes.txt/inside") != "new\n" {
		t.Errorf("a yes moved aside a folder a step put there after the question: %q\n%s", m.read("notes.txt"), strings.Join(m.lines, "\n"))
	}
}
