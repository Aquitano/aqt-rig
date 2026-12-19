package links_test

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/links"
	"github.com/Aquitano/aqt-rig/internal/state"
)

type fixture struct {
	home, repo string
}

func setup(t *testing.T) fixture {
	t.Helper()
	f := fixture{home: t.TempDir(), repo: links.Canonical(t.TempDir())}
	for _, name := range []string{"a", "b", "c"} {
		f.file(t, filepath.Join(f.repo, name), name)
	}
	return f
}

func (f fixture) file(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (f fixture) want(target, source string) links.Want {
	return links.Want{Target: "~/" + target, Path: filepath.Join(f.home, filepath.FromSlash(target)), Source: source}
}

func (f fixture) plan(wants []links.Want, clean []string, recorded []state.Link) []links.Entry {
	return links.Plan(links.Input{Home: f.home, Repo: f.repo, Want: wants, Clean: clean, Recorded: recorded})
}

func actions(entries []links.Entry) map[string]links.Action {
	got := map[string]links.Action{}
	for _, e := range entries {
		got[e.Target] = e.Action
	}
	return got
}

func symlink(t *testing.T, target, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
}

func TestPlanClassifiesEveryPath(t *testing.T) {
	f := setup(t)
	outside := t.TempDir()
	f.file(t, filepath.Join(outside, "a"), "old")
	symlink(t, filepath.Join(f.repo, "a"), filepath.Join(f.home, "absolute"))
	symlink(t, filepath.Join(f.repo, "b"), filepath.Join(f.home, "elsewhere"))
	symlink(t, filepath.Join(f.repo, "gone"), filepath.Join(f.home, "dead"))
	symlink(t, filepath.Join(outside, "gone"), filepath.Join(f.home, "dead-outside"))
	symlink(t, filepath.Join(outside, "a"), filepath.Join(f.home, "outside"))
	symlink(t, filepath.Join(outside, "a"), filepath.Join(f.home, "recorded"))
	f.file(t, filepath.Join(f.home, "real"), "mine")
	f.file(t, filepath.Join(f.home, "folder", "file"), "mine")
	wants := []links.Want{
		f.want("new/deep", "a"),
		f.want("absolute", "a"),
		f.want("elsewhere", "a"),
		f.want("dead", "a"),
		f.want("dead-outside", "a"),
		f.want("outside", "a"),
		f.want("recorded", "a"),
		f.want("real", "a"),
		f.want("folder", "a"),
		f.want("missing", "nope"),
	}
	before := snapshot(t, f.home)
	recorded := []state.Link{{Path: filepath.Join(f.home, "recorded"), Source: filepath.Join(f.repo, "a")}}
	got := actions(f.plan(wants, nil, recorded))
	want := map[string]links.Action{
		"~/new/deep": links.Create, "~/absolute": links.InPlace, "~/elsewhere": links.Relink, "~/dead": links.Relink,
		"~/dead-outside": links.Relink, "~/outside": links.InTheWay, "~/recorded": links.Relink,
		"~/real": links.InTheWay, "~/folder": links.InTheWay, "~/missing": links.SourceMissing,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("plan = %v, want %v", got, want)
	}
	if after := snapshot(t, f.home); !reflect.DeepEqual(before, after) {
		t.Error("planning changed the home folder")
	}
}

func TestExecuteMakesRelativeLinksAndKeepsRealFilesWithoutATerminal(t *testing.T) {
	f := setup(t)
	symlink(t, filepath.Join(f.repo, "b"), filepath.Join(f.home, "elsewhere"))
	f.file(t, filepath.Join(f.home, "real"), "mine")
	wants := []links.Want{f.want("new/deep", "a"), f.want("elsewhere", "a"), f.want("real", "a"), f.want("missing", "nope")}
	results := links.Execute(f.plan(wants, nil, nil), false)
	failed := map[string]bool{}
	for _, r := range results {
		failed[r.Target] = r.Failed()
	}
	if !reflect.DeepEqual(failed, map[string]bool{"~/new/deep": false, "~/elsewhere": false, "~/real": false, "~/missing": true}) {
		t.Errorf("failed = %v", failed)
	}
	raw, err := os.Readlink(filepath.Join(f.home, "new", "deep"))
	if err != nil || filepath.IsAbs(raw) {
		t.Errorf("link text = %q, %v; want a relative path", raw, err)
	}
	if text, _ := os.ReadFile(filepath.Join(f.home, "elsewhere")); string(text) != "a" {
		t.Errorf("relinked file reads %q", text)
	}
	if text, _ := os.ReadFile(filepath.Join(f.home, "real")); string(text) != "mine" {
		t.Error("a real file was replaced without a terminal")
	}
	again := actions(f.plan(wants[:2], nil, nil))
	if again["~/new/deep"] != links.InPlace || again["~/elsewhere"] != links.InPlace {
		t.Errorf("second plan = %v, want everything in place", again)
	}
	made := links.Made(results, nil)
	if len(made) != 2 {
		t.Errorf("recorded %v, want the two links made", made)
	}
}

func TestWhatIsInTheWayIsReplacedOnlyWhenSomeoneAgrees(t *testing.T) {
	for _, agree := range []bool{false, true} {
		f := setup(t)
		outside := t.TempDir()
		f.file(t, filepath.Join(outside, "old", "file"), "old repo")
		f.file(t, filepath.Join(f.home, "real"), "mine")
		f.file(t, filepath.Join(f.home, "folder", "file"), "mine")
		symlink(t, filepath.Join(outside, "old"), filepath.Join(f.home, "outside"))
		wants := []links.Want{f.want("real", "a"), f.want("folder", "b"), f.want("outside", "c")}
		entries := f.plan(wants, nil, nil)
		if got := len(links.InTheWayOf(entries)); got != 3 {
			t.Fatalf("%d in the way, want 3", got)
		}
		for _, r := range links.Execute(entries, agree) {
			text, _ := os.ReadFile(r.Path)
			target, isLink := links.Target(r.Path)
			linked := isLink && links.SamePath(target, r.Source)
			if r.Failed() || r.Replaced != agree || linked != agree || agree && string(text) != filepath.Base(r.Source) {
				t.Errorf("agree=%v: %s failed %v, replaced %v, linked %v, reads %q", agree, r.Target, r.Failed(), r.Replaced, linked, text)
			}
		}
		if text, _ := os.ReadFile(filepath.Join(outside, "old", "file")); string(text) != "old repo" {
			t.Errorf("agree=%v: replacing a link changed where it pointed", agree)
		}
	}
}

func TestCleanRemovesOnlyDeadLinksIntoTheRepo(t *testing.T) {
	f := setup(t)
	outside := t.TempDir()
	symlink(t, filepath.Join(f.repo, "gone"), filepath.Join(f.home, "dead-in-repo"))
	symlink(t, filepath.Join(outside, "gone"), filepath.Join(f.home, "dead-elsewhere"))
	symlink(t, filepath.Join(f.repo, "a"), filepath.Join(f.home, "alive"))
	symlink(t, filepath.Join(f.repo, "gone"), filepath.Join(f.home, "sub", "too-deep"))
	links.Execute(f.plan(nil, []string{f.home}, nil), false)
	for name, kept := range map[string]bool{"dead-in-repo": false, "dead-elsewhere": true, "alive": true, "sub/too-deep": true} {
		if links.Exists(filepath.Join(f.home, filepath.FromSlash(name))) != kept {
			t.Errorf("%s: kept = %v, want %v", name, !kept, kept)
		}
	}
}

func TestLinksTheOldProfileMadeAreRemoved(t *testing.T) {
	f := setup(t)
	old := links.Execute(f.plan([]links.Want{f.want("x", "a"), f.want("y", "b"), f.want("z", "c")}, nil, nil), false)
	recorded := links.Made(old, nil)
	// Someone pointed ~/z somewhere else by hand since; it is no longer aqt-rig's link.
	if err := os.Remove(filepath.Join(f.home, "z")); err != nil {
		t.Fatal(err)
	}
	symlink(t, filepath.Join(f.repo, "a"), filepath.Join(f.home, "z"))
	got := actions(f.plan([]links.Want{f.want("x", "a")}, nil, recorded))
	want := map[string]links.Action{"~/x": links.InPlace, "~/y": links.RemoveStale, "~/z": links.Forget}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("plan = %v, want %v", got, want)
	}
}

// A link into the repo found in place is aqt-rig's, with nothing to give back, so removing its
// line removes it. One someone pointed elsewhere since is no longer aqt-rig's.
func TestALinkIntoTheRepoFoundInPlaceIsAqtRigs(t *testing.T) {
	f := setup(t)
	symlink(t, filepath.Join(f.repo, "a"), filepath.Join(f.home, "by-hand"))
	recorded := links.Made(links.Execute(f.plan([]links.Want{f.want("by-hand", "a"), f.want("made", "b")}, nil, nil), false), nil)
	if got := actions(f.plan(nil, nil, recorded)); !reflect.DeepEqual(got, map[string]links.Action{"~/by-hand": links.RemoveStale, "~/made": links.RemoveStale}) {
		t.Errorf("after the profile drops both links: %v", got)
	}
	if err := os.Remove(filepath.Join(f.home, "made")); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(t.TempDir(), "elsewhere")
	f.file(t, other, "elsewhere")
	symlink(t, other, filepath.Join(f.home, "made"))
	entries := f.plan(nil, nil, recorded)
	if got := actions(entries); got["~/made"] != links.Forget {
		t.Errorf("a link someone pointed elsewhere: %v, want forget", got)
	}
	if made := links.Made(links.Execute(entries, false), recorded); len(made) != 0 || !links.Exists(filepath.Join(f.home, "made")) {
		t.Errorf("recorded %v; a link someone pointed elsewhere is left and forgotten", made)
	}
}

// A real file a yes moved aside comes back when the link goes; when the copy is gone, the link
// goes and the result says so.
func TestARemovedLinkGivesBackWhatItReplaced(t *testing.T) {
	f := setup(t)
	for _, name := range []string{"x", "y"} {
		f.file(t, filepath.Join(f.home, name), "mine "+name)
	}
	recorded := links.Made(links.Execute(f.plan([]links.Want{f.want("x", "a"), f.want("y", "b")}, nil, nil), true), nil)
	if len(recorded) != 2 || recorded[0].MovedTo == "" {
		t.Fatalf("recorded %v, want both with where the real file went", recorded)
	}
	if err := os.Remove(filepath.Join(f.home, "y.pre-aqt-rig")); err != nil {
		t.Fatal(err)
	}
	results := links.Execute(f.plan(nil, nil, recorded), false)
	byPath := map[string]links.Result{}
	for _, r := range results {
		byPath[r.Target] = r
	}
	if data, _ := os.ReadFile(filepath.Join(f.home, "x")); string(data) != "mine x" || !byPath["~/x"].Restored {
		t.Errorf("x reads %q after the link went, result %+v", data, byPath["~/x"])
	}
	if links.Exists(filepath.Join(f.home, "y")) || !byPath["~/y"].CopyGone || !byPath["~/y"].Removed {
		t.Errorf("y: the link with its copy gone: %+v", byPath["~/y"])
	}
}

func TestAGoneLinkKeepsItsRecordWhileItsCopyCannotBeLookedAt(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("a folder nobody can read needs file modes that hold for the user")
	}
	f := setup(t)
	aside := filepath.Join(f.home, "aside")
	f.file(t, filepath.Join(aside, "x"), "mine x")
	recorded := []state.Link{{Path: filepath.Join(f.home, "x"), Source: filepath.Join(f.repo, "a"), MovedTo: filepath.Join(aside, "x")}}
	if err := os.Chmod(aside, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(aside, 0o755) })
	if made := links.Made(links.Execute(f.plan(nil, nil, recorded), false), recorded); !reflect.DeepEqual(made, recorded) {
		t.Fatalf("recorded %v while the copy's folder could not be read", made)
	}
	if err := os.Chmod(aside, 0o755); err != nil {
		t.Fatal(err)
	}
	links.Execute(f.plan(nil, nil, recorded), false)
	if data, _ := os.ReadFile(filepath.Join(f.home, "x")); string(data) != "mine x" {
		t.Errorf("x reads %q once the copy's folder could be read", data)
	}
}

func TestAGoneLinkKeepsItsRecordWhileAFolderOnItsWayIsALink(t *testing.T) {
	f := setup(t)
	cfg := filepath.Join(f.home, "cfg")
	f.file(t, filepath.Join(cfg, "x"), "mine x")
	recorded := links.Made(links.Execute(f.plan([]links.Want{f.want("cfg/x", "a")}, nil, nil), true), nil)
	if err := os.Rename(cfg, cfg+"-real"); err != nil {
		t.Fatal(err)
	}
	symlink(t, t.TempDir(), cfg)
	if made := links.Made(links.Execute(f.plan(nil, nil, recorded), false), recorded); !reflect.DeepEqual(made, recorded) {
		t.Fatalf("recorded %v while ~/cfg led to an empty folder", made)
	}
	if err := os.Remove(cfg); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(cfg+"-real", cfg); err != nil {
		t.Fatal(err)
	}
	links.Execute(f.plan(nil, nil, recorded), false)
	if data, _ := os.ReadFile(filepath.Join(cfg, "x")); string(data) != "mine x" {
		t.Errorf("~/cfg/x reads %q once ~/cfg was back", data)
	}
}

// linkedDir returns a path that is a link to a new temporary folder, as macOS's /var is.
func linkedDir(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "linked")
	symlink(t, t.TempDir(), path)
	return path
}

func TestHomeAndRepoReachedThroughLinks(t *testing.T) {
	f := fixture{home: linkedDir(t), repo: linkedDir(t)}
	for _, name := range []string{"a", "b"} {
		f.file(t, filepath.Join(f.repo, name), name)
	}
	recorded := links.Made(links.Execute(f.plan([]links.Want{f.want("x", "a"), f.want("y", "b")}, nil, nil), false), nil)
	symlink(t, filepath.Join(f.repo, "gone"), filepath.Join(f.home, "dead"))
	got := actions(f.plan([]links.Want{f.want("x", "a")}, []string{f.home}, recorded))
	want := map[string]links.Action{"~/x": links.InPlace, "~/y": links.RemoveStale, "~/dead": links.RemoveDead}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("plan = %v, want %v", got, want)
	}
}

// An older version recorded sources spelled through a junction to the checkout, which it did
// not follow.
func TestLinksRecordedThroughALinkedCheckoutStayAqtRigs(t *testing.T) {
	checked := links.Canonical(t.TempDir())
	f := fixture{home: t.TempDir(), repo: filepath.Join(t.TempDir(), "checkout")}
	if err := links.Make(f.repo, checked); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a", "b", "c"} {
		f.file(t, filepath.Join(checked, name), name)
	}
	var recorded []state.Link
	for name, source := range map[string]string{"x": "a", "y": "b", "z": "c"} {
		path := filepath.Join(f.home, name)
		symlink(t, filepath.Join(f.repo, source), path)
		recorded = append(recorded, state.Link{Path: path, Source: filepath.Join(f.repo, source)})
	}
	// Someone pointed ~/z elsewhere by hand; it is no longer aqt-rig's link.
	if err := os.Remove(filepath.Join(f.home, "z")); err != nil {
		t.Fatal(err)
	}
	symlink(t, filepath.Join(f.repo, "a"), filepath.Join(f.home, "z"))
	entries := f.plan([]links.Want{f.want("x", "a")}, nil, recorded)
	want := map[string]links.Action{"~/x": links.InPlace, "~/y": links.RemoveStale, "~/z": links.Forget}
	if got := actions(entries); !reflect.DeepEqual(got, want) {
		t.Errorf("plan = %v, want %v", got, want)
	}
	made := links.Made(links.Execute(entries, false), recorded)
	if len(made) != 1 || made[0].Path != filepath.Join(f.home, "x") {
		t.Errorf("made = %v, want only ~/x", made)
	}
}

func TestALinkWhoseSourceFolderBecameAFileIsDead(t *testing.T) {
	f := setup(t)
	f.file(t, filepath.Join(f.repo, "dir", "file"), "source")
	symlink(t, filepath.Join(f.repo, "dir", "file"), filepath.Join(f.home, "file"))
	if err := os.RemoveAll(filepath.Join(f.repo, "dir")); err != nil {
		t.Fatal(err)
	}
	f.file(t, filepath.Join(f.repo, "dir"), "now a file")
	if got := actions(f.plan(nil, []string{f.home}, nil)); got["~/file"] != links.RemoveDead {
		t.Errorf("plan = %v, want RemoveDead", got)
	}
}

func TestCanonicalAppliesDotDotAfterTheLinkBeforeIt(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows applies .. to the name before it")
	}
	outside := links.Canonical(t.TempDir())
	if err := os.Mkdir(filepath.Join(outside, "child"), 0o755); err != nil {
		t.Fatal(err)
	}
	repo := t.TempDir()
	symlink(t, filepath.Join(outside, "child"), filepath.Join(repo, "alias"))
	sep := string(filepath.Separator)
	if got, want := links.Canonical(repo+sep+"alias"+sep+".."+sep+"file"), filepath.Join(outside, "file"); got != want {
		t.Errorf("Canonical = %s, want %s", got, want)
	}
}

func TestALinkOfAnotherHomeIsOutsideThisHomeWhereverItPoints(t *testing.T) {
	root := links.Canonical(t.TempDir())
	old, home := filepath.Join(root, "old"), filepath.Join(root, "home")
	for _, dir := range []string{old, home} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(home, "file"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	symlink(t, filepath.Join(home, "file"), filepath.Join(old, "link"))
	if links.InHome(filepath.Join(old, "link"), home) {
		t.Error("a link in another home that points into this one counts as in this home")
	}
	if !links.InHome(filepath.Join(home, "file"), home) {
		t.Error("a file in the home does not count as in it")
	}
}

func TestALinkWhoseTargetCannotBeReadIsNotDead(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a folder this user cannot search")
	}
	f := setup(t)
	locked := filepath.Join(f.repo, "locked")
	f.file(t, filepath.Join(locked, "file"), "kept")
	symlink(t, filepath.Join(locked, "file"), filepath.Join(f.home, "file"))
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
	if got := actions(f.plan(nil, []string{f.home}, nil)); len(got) != 0 {
		t.Errorf("plan = %v, want nothing for a link whose target exists", got)
	}
}

func TestAPathThatIsTheSourceThroughALinkedFolderIsNeverRemoved(t *testing.T) {
	f := setup(t)
	f.file(t, filepath.Join(f.repo, "dir", "file"), "repo copy")
	symlink(t, filepath.Join(f.repo, "dir"), filepath.Join(f.home, "dir"))
	results := links.Execute(f.plan([]links.Want{f.want("dir/file", "dir/file")}, nil, nil), false)
	if results[0].Action != links.InPlace {
		t.Errorf("action = %v, want InPlace", results[0].Action)
	}
	if text, _ := os.ReadFile(filepath.Join(f.repo, "dir", "file")); string(text) != "repo copy" {
		t.Error("the source in the repo was removed")
	}
}

func TestAJunctionIsALink(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("junctions exist only on Windows")
	}
	f := setup(t)
	if err := os.MkdirAll(filepath.Join(f.repo, "folder"), 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(f.home, "folder")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", path, filepath.Join(f.repo, "folder")).CombinedOutput(); err != nil {
		t.Fatalf("mklink: %v %s", err, out)
	}
	if got := actions(f.plan([]links.Want{f.want("folder", "folder")}, nil, nil)); got["~/folder"] != links.InPlace {
		t.Errorf("a junction to the source planned %v", got["~/folder"])
	}
	if got := actions(f.plan([]links.Want{f.want("folder", "a")}, nil, nil)); got["~/folder"] != links.Relink {
		t.Errorf("a junction into the repo planned %v, want Relink", got["~/folder"])
	}
	outside := t.TempDir()
	f.file(t, filepath.Join(outside, "file"), "old repo")
	other := filepath.Join(f.home, "other")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", other, outside).CombinedOutput(); err != nil {
		t.Fatalf("mklink: %v %s", err, out)
	}
	entries := f.plan([]links.Want{f.want("other", "folder")}, nil, nil)
	if got := actions(entries); got["~/other"] != links.InTheWay {
		t.Errorf("a junction elsewhere planned %v, want InTheWay", got["~/other"])
	}
	links.Execute(entries, true)
	if text, _ := os.ReadFile(filepath.Join(outside, "file")); string(text) != "old repo" {
		t.Error("replacing a junction emptied the folder it pointed to")
	}
}

// Windows reads a relative link's text from its folder as reached, through symbolic links but not
// through junctions. The junction is the home folder itself: aqt-rig acts on no target behind a
// link between the home folder and the target.
func TestAFileLinkBelowAJunctionIsReadFromTheJunction(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("junctions exist only on Windows")
	}
	f := setup(t)
	f.home = filepath.Join(t.TempDir(), "home")
	elsewhere := filepath.Join(t.TempDir(), "deeper", "home")
	if err := os.MkdirAll(elsewhere, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := links.Make(f.home, elsewhere); err != nil {
		t.Fatal(err)
	}
	old := state.Link{Path: filepath.Join(f.home, "old"), Source: filepath.Join(f.repo, "b")}
	rel, err := filepath.Rel(f.home, old.Source)
	if err != nil {
		t.Fatal(err)
	}
	symlink(t, rel, old.Path)
	made := links.Made(links.Execute(f.plan([]links.Want{f.want("new", "a")}, nil, nil), false), nil)
	for path, want := range map[string]string{filepath.Join(f.home, "new"): "a", old.Path: "b"} {
		if text, err := os.ReadFile(path); err != nil || string(text) != want {
			t.Errorf("%s reads %q, %v; want %q", path, text, err, want)
		}
	}
	got := actions(f.plan(nil, nil, append(made, old)))
	want := map[string]links.Action{"~/new": links.RemoveStale, "~/old": links.RemoveStale}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("plan = %v, want %v", got, want)
	}
}

func TestAFolderLinkOnWindowsIsAJunction(t *testing.T) {
	f := setup(t)
	f.file(t, filepath.Join(f.repo, "nvim", "init.lua"), "source")
	wants := []links.Want{f.want("config/nvim", "nvim")}
	for _, r := range links.Execute(f.plan(wants, nil, nil), false) {
		if r.Failed() {
			t.Fatalf("%s: %v", r.Target, r.Err)
		}
	}
	path := filepath.Join(f.home, "config", "nvim")
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" && info.Mode()&os.ModeSymlink != 0 {
		t.Error("a folder link on Windows is a symbolic link, which needs Developer Mode or admin rights")
	}
	f.file(t, filepath.Join(path, "after.lua"), "edited through the link")
	if text, _ := os.ReadFile(filepath.Join(f.repo, "nvim", "after.lua")); string(text) != "edited through the link" {
		t.Error("a file made through the folder link is not in the repo")
	}
	if got := actions(f.plan(wants, nil, nil)); got["~/config/nvim"] != links.InPlace {
		t.Errorf("second plan = %v, want InPlace", got)
	}
}

func snapshot(t *testing.T, root string) map[string]string {
	t.Helper()
	found := map[string]string{}
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		target, _ := os.Readlink(path)
		found[path] = d.Type().String() + target
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func TestALinkInsideAFolderThatBecomesALinkLeavesTheRepoFile(t *testing.T) {
	f := setup(t)
	f.file(t, filepath.Join(f.repo, "nvim", "init.lua"), "source")
	symlink(t, filepath.Join(f.repo, "old-init.lua"), filepath.Join(f.home, "nvim", "init.lua"))
	entries := f.plan([]links.Want{f.want("nvim", "nvim"), f.want("nvim/init.lua", "nvim/init.lua")}, nil, nil)
	for _, r := range links.Execute(entries, true) {
		if r.Failed() {
			t.Errorf("%s: %v", r.Target, r.Err)
		}
	}
	if data, err := os.ReadFile(filepath.Join(f.repo, "nvim", "init.lua")); err != nil || string(data) != "source" {
		t.Errorf("the repo's nvim/init.lua = %q, %v; replacing the folder above the link must not reach it", data, err)
	}
}

func TestALinkOfTheSameTextInTheRepoFolderIsNotTheLinkThePlanSaw(t *testing.T) {
	f := setup(t)
	symlink(t, "gone", filepath.Join(f.repo, "dir", "x"))
	symlink(t, "gone", filepath.Join(f.home, "dir", "x"))
	recorded := []state.Link{{Path: filepath.Join(f.home, "dir", "x"), Source: filepath.Join(f.repo, "a")}}
	links.Execute(f.plan([]links.Want{f.want("dir", "dir"), f.want("dir/x", "a")}, nil, recorded), true)
	if _, err := os.Lstat(filepath.Join(f.repo, "dir", "x")); err != nil {
		t.Errorf("the repo's dir/x is gone: %v", err)
	}
}

func TestAYesDoesNotCoverWhatAppearedAfterThePlan(t *testing.T) {
	f := setup(t)
	elsewhere := filepath.Join(t.TempDir(), "old")
	f.file(t, elsewhere, "old")
	path := filepath.Join(f.home, "x")
	symlink(t, elsewhere, path)
	entries := f.plan([]links.Want{f.want("x", "a")}, nil, nil)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	f.file(t, path, "saved while the question waited")
	results := links.Execute(entries, true)
	if data, _ := os.ReadFile(path); string(data) != "saved while the question waited" {
		t.Errorf("~/x = %q; a file that appeared after the question stays in the way", data)
	}
	if r := results[0]; r.Action != links.InTheWay || r.Replaced || r.Found.Kind != links.RealFile {
		t.Errorf("result = %+v, want a real file in the way, kept", r)
	}
}

// InRepo follows links as the system does: through a folder link, with .. after the link, for a
// relative path, and below folders that do not exist yet.
func TestInRepoFollowsLinksAsTheSystemDoes(t *testing.T) {
	f := setup(t)
	f.file(t, filepath.Join(f.repo, "nvim", "init.lua"), "init")
	symlink(t, filepath.Join(f.repo, "nvim"), filepath.Join(f.home, "nvim"))
	f.file(t, filepath.Join(f.repo, "nvim", "sub", "x"), "x")
	symlink(t, filepath.Join(f.repo, "nvim", "sub"), filepath.Join(f.home, "hop"))
	symlink(t, "hop"+string(filepath.Separator)+"..", filepath.Join(f.home, "alias"))
	sep := string(filepath.Separator)
	t.Chdir(f.home)
	for path, want := range map[string]bool{
		filepath.Join(f.home, "nvim", "local.lua"):          true,
		filepath.Join(f.home, "nvim", "new", "deep", "x"):   true,
		f.home + sep + "nvim" + sep + ".." + sep + "x.conf": true,
		"nvim" + sep + "local.lua":                          true,
		filepath.Join(f.home, "alias", "x.conf"):            true,
		filepath.Join(f.home, "x.conf"):                     false,
		filepath.Join(f.home, "other", "x.conf"):            false,
		"x.conf":                                            false,
		f.repo:                                              true,
		filepath.Dir(f.repo):                                true,
		filepath.Join(f.home, "nvim"):                       false,
	} {
		if got := links.InRepo(path, f.repo); got != want {
			t.Errorf("InRepo(%s) = %v, want %v", path, got, want)
		}
	}
}

func TestARelinkWhoseNewLinkFailsKeepsTheOldLink(t *testing.T) {
	f := setup(t)
	path := filepath.Join(f.home, "elsewhere")
	old := filepath.Join(f.repo, "b")
	symlink(t, old, path)
	links.FailLinks(t, errors.New("no symlink privilege"))
	results := links.Execute(f.plan([]links.Want{f.want("elsewhere", "a")}, nil, nil), false)
	change, ok := results[0].Change()
	if target, _ := links.Target(path); results[0].Err == nil || !links.SamePath(target, old) || ok {
		t.Errorf("error %v, link points at %s, change %+v (%v); want the old link kept and no change", results[0].Err, target, change, ok)
	}
	if names, _ := os.ReadDir(f.home); slices.ContainsFunc(names, func(e os.DirEntry) bool { return strings.Contains(e.Name(), ".aqt-rig-") }) {
		t.Errorf("home holds %v", names)
	}
}

func TestARelinkWhoseOldLinkStaysAsideRecordsTheNewLink(t *testing.T) {
	f := setup(t)
	path := filepath.Join(f.home, "elsewhere")
	symlink(t, filepath.Join(f.repo, "b"), path)
	links.FailCleanup(t, errors.New("no permission"))
	results := links.Execute(f.plan([]links.Want{f.want("elsewhere", "a")}, nil, nil), false)
	change, ok := results[0].Change()
	if target, _ := links.Target(path); results[0].Err != nil || results[0].Cleanup == nil || !links.SamePath(target, filepath.Join(f.repo, "a")) || !ok || change.Action != state.LinkMade {
		t.Errorf("error %v, cleanup %v, link points at %s, change %+v (%v); want the new link made and recorded, and the cleanup failure apart", results[0].Err, results[0].Cleanup, target, change, ok)
	}
}

func TestARelinkWhoseSourceWentMissingAfterThePlanRemovesNothing(t *testing.T) {
	f := setup(t)
	path := filepath.Join(f.home, "elsewhere")
	symlink(t, filepath.Join(f.repo, "b"), path)
	entries := f.plan([]links.Want{f.want("elsewhere", "a")}, nil, nil)
	if err := os.Remove(filepath.Join(f.repo, "a")); err != nil {
		t.Fatal(err)
	}
	results := links.Execute(entries, false)
	target, isLink := links.Target(path)
	if len(results) != 1 || results[0].Action != links.SourceMissing || !results[0].Failed() || !isLink || target != filepath.Join(f.repo, "b") {
		t.Errorf("results %+v, link to %q (%v); want the source reported missing and the link to b kept", results, target, isLink)
	}
}

func TestRealResolvesAnAliasAndNeverFallsBackToTheSpelling(t *testing.T) {
	f := setup(t)
	alias := filepath.Join(f.home, "alias")
	symlink(t, f.repo, alias)
	viaAlias, err := links.Real(alias)
	direct, directErr := links.Real(f.repo)
	if err != nil || directErr != nil || !links.SamePath(viaAlias, direct) {
		t.Errorf("Real(alias) = %q (%v), Real(repo) = %q (%v)", viaAlias, err, direct, directErr)
	}
	if got, err := links.Real(filepath.Join(f.home, "missing")); err == nil {
		t.Errorf("Real of a missing path = %q, want an error", got)
	}
}

// A skill link aqt-rig did not record, to the skill of its own name in the shared skills folder,
// is repointed and recorded after the skill moved into, out of or between groups. One of the same
// name to a folder outside the skills folder, or deeper in it, stays in the way.
func TestAnUnrecordedLinkToASkillThatMovedIsRepointed(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "why")
	for _, c := range []struct {
		old, moved string
		want       links.Action
	}{
		{"skills/why", "skills/pstack/why", links.Relink},
		{"skills/pstack/why", "skills/why", links.Relink},
		{"skills/a/why", "skills/b/why", links.Relink},
		{outside, "skills/why", links.InTheWay},
		{"skills/a/b/why", "skills/why", links.InTheWay},
	} {
		f := setup(t)
		f.file(t, filepath.Join(f.repo, filepath.FromSlash(c.moved), "SKILL.md"), "# why")
		old := c.old
		if !filepath.IsAbs(old) {
			old = filepath.Join(f.repo, filepath.FromSlash(old))
		}
		path := filepath.Join(f.home, ".claude", "skills", "why")
		symlink(t, old, path)
		want := f.want(".claude/skills/why", c.moved)
		want.Skills = filepath.Join(f.repo, "skills")
		entries := links.Plan(links.Input{Home: f.home, Repo: f.repo, Want: []links.Want{want}, Skills: true})
		if got := entries[0].Action; got != c.want {
			t.Errorf("%s to %s: action %v, want %v", c.old, c.moved, got, c.want)
			continue
		}
		made := links.Made(links.Execute(entries, false), nil)
		repointed := c.want == links.Relink
		if target, _ := links.Target(path); links.SamePath(target, filepath.Join(f.repo, filepath.FromSlash(c.moved))) != repointed || (len(made) == 1) != repointed {
			t.Errorf("%s to %s: points at %s with records %+v", c.old, c.moved, target, made)
		}
		if names, _ := os.ReadDir(filepath.Dir(path)); len(names) != 1 {
			t.Errorf("%s to %s: the skills folder holds %v", c.old, c.moved, names)
		}
	}
}
