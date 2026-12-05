package links_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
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
	want := map[string]links.Action{"~/x": links.InPlace, "~/y": links.RemoveStale}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("plan = %v, want %v", got, want)
	}
}

func TestOnlyLinksApplyMadeAreItsOwn(t *testing.T) {
	f := setup(t)
	symlink(t, filepath.Join(f.repo, "a"), filepath.Join(f.home, "by-hand"))
	recorded := links.Made(links.Execute(f.plan([]links.Want{f.want("by-hand", "a"), f.want("made", "b")}, nil, nil), false), nil)
	if got := actions(f.plan(nil, nil, recorded)); !reflect.DeepEqual(got, map[string]links.Action{"~/made": links.RemoveStale}) {
		t.Errorf("after the profile drops both links: %v; a link found in place is not apply's to remove", got)
	}
	if err := os.Remove(filepath.Join(f.home, "made")); err != nil {
		t.Fatal(err)
	}
	symlink(t, filepath.Join(f.repo, "c"), filepath.Join(f.home, "made"))
	recorded = links.Made(links.Execute(f.plan([]links.Want{f.want("made", "c")}, nil, recorded), false), recorded)
	if len(recorded) != 0 {
		t.Errorf("recorded %v; a link someone pointed elsewhere by hand is no longer apply's", recorded)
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

// copyRun plans and executes as apply does, with the copies' bases in store, and returns the
// records apply would save.
func (f fixture) copyRun(t *testing.T, store state.Store, wants []links.Want, recorded []state.Link) ([]links.Result, []state.Link) {
	t.Helper()
	results := links.Execute(links.Plan(links.Input{Home: f.home, Repo: f.repo, Want: wants, Recorded: recorded, Store: store}), false)
	for _, r := range results {
		if r.Failed() {
			t.Fatalf("%s: %v", r.Target, r.Err)
		}
	}
	return results, links.Made(results, recorded)
}

func TestAFileLinkWindowsRefusesBecomesACopy(t *testing.T) {
	links.RefuseFileLinks(t)
	f := setup(t)
	f.file(t, filepath.Join(f.repo, "nvim", "init.lua"), "source")
	results, made := f.copyRun(t, state.Open(t.TempDir()), []links.Want{f.want("a", "a"), f.want("nvim", "nvim")}, nil)
	if !results[0].Copied || results[1].Copied {
		t.Errorf("copied = %v, %v; want the file copied and the folder linked", results[0].Copied, results[1].Copied)
	}
	if info, err := os.Lstat(filepath.Join(f.home, "a")); err != nil || !info.Mode().IsRegular() {
		t.Fatalf("~/a is no regular file: %v", err)
	}
	if text, _ := os.ReadFile(filepath.Join(f.home, "a")); string(text) != "a" {
		t.Errorf("the copy reads %q", text)
	}
	want := []state.Link{{Path: filepath.Join(f.home, "a"), Source: filepath.Join(f.repo, "a"), Copy: true}, {Path: filepath.Join(f.home, "nvim"), Source: filepath.Join(f.repo, "nvim")}}
	if !reflect.DeepEqual(made, want) {
		t.Errorf("recorded %v, want %v", made, want)
	}
}

func TestACopyFollowsWhicheverSideChanged(t *testing.T) {
	for _, tc := range []struct {
		name               string
		home, repo         string
		wantHome, wantRepo string
		change             links.CopyChange
	}{
		{name: "neither", wantHome: "a", wantRepo: "a", change: links.CopyInStep},
		{name: "the repo", repo: "from the repo", wantHome: "from the repo", wantRepo: "from the repo", change: links.FromRepo},
		{name: "the copy", home: "edited here", wantHome: "edited here", wantRepo: "edited here", change: links.ToRepo},
		{name: "both", home: "edited here", repo: "from the repo", wantHome: "edited here", wantRepo: "from the repo", change: links.BothChanged},
	} {
		t.Run(tc.name, func(t *testing.T) {
			links.RefuseFileLinks(t)
			f := setup(t)
			store := state.Open(t.TempDir())
			wants := []links.Want{f.want("a", "a")}
			_, recorded := f.copyRun(t, store, wants, nil)
			if tc.home != "" {
				f.file(t, filepath.Join(f.home, "a"), tc.home)
			}
			if tc.repo != "" {
				f.file(t, filepath.Join(f.repo, "a"), tc.repo)
			}
			planned := links.Plan(links.Input{Home: f.home, Repo: f.repo, Want: wants, Recorded: recorded, Store: store})
			if planned[0].Change != tc.change {
				t.Errorf("a dry run would say %v, want %v", planned[0].Change, tc.change)
			}
			results, made := f.copyRun(t, store, wants, recorded)
			if results[0].Action != links.KeepCopy || results[0].Change != tc.change {
				t.Errorf("action %v, change %v; want KeepCopy, %v", results[0].Action, results[0].Change, tc.change)
			}
			home, _ := os.ReadFile(filepath.Join(f.home, "a"))
			repo, _ := os.ReadFile(filepath.Join(f.repo, "a"))
			if string(home) != tc.wantHome || string(repo) != tc.wantRepo {
				t.Errorf("copy %q, repo %q; want %q, %q", home, repo, tc.wantHome, tc.wantRepo)
			}
			if !reflect.DeepEqual(made, recorded) {
				t.Errorf("recorded %v, want %v", made, recorded)
			}
			again, _ := f.copyRun(t, store, wants, made)
			if tc.change != links.BothChanged && again[0].Change != links.CopyInStep {
				t.Errorf("the next run found %v, want CopyInStep", again[0].Change)
			}
		})
	}
}

func TestACopyTheProfileDropsIsRemovedUnlessItChanged(t *testing.T) {
	links.RefuseFileLinks(t)
	f := setup(t)
	store := state.Open(t.TempDir())
	_, recorded := f.copyRun(t, store, []links.Want{f.want("a", "a"), f.want("b", "b")}, nil)
	f.file(t, filepath.Join(f.home, "b"), "edited here")
	results, made := f.copyRun(t, store, nil, recorded)
	kept := map[string]bool{}
	for _, r := range results {
		kept[r.Target] = r.Kept
	}
	if !reflect.DeepEqual(kept, map[string]bool{"~/a": false, "~/b": true}) {
		t.Errorf("kept = %v", kept)
	}
	if links.Exists(filepath.Join(f.home, "a")) || !links.Exists(filepath.Join(f.home, "b")) {
		t.Error("the unchanged copy stayed, or the edited one was removed")
	}
	if len(made) != 0 {
		t.Errorf("recorded %v, want nothing", made)
	}
}

func TestADroppedCopyNeverDeletesAFileInTheRepo(t *testing.T) {
	links.RefuseFileLinks(t)
	f := setup(t)
	store := state.Open(t.TempDir())
	source := filepath.Join(f.repo, "cfg", "a")
	f.file(t, source, "a")
	_, recorded := f.copyRun(t, store, []links.Want{f.want("cfg/a", "cfg/a")}, nil)
	folder := filepath.Join(f.home, "cfg")
	if err := os.RemoveAll(folder); err != nil {
		t.Fatal(err)
	}
	if err := links.Make(folder, filepath.Join(f.repo, "cfg")); err != nil {
		t.Fatal(err)
	}
	f.copyRun(t, store, nil, recorded)
	if !links.Exists(source) {
		t.Error("removing the dropped copy deleted the repo's file through the linked folder")
	}
}

func TestACopyIsInTheWayOfANewSourceThatWasMissing(t *testing.T) {
	links.RefuseFileLinks(t)
	f := setup(t)
	store := state.Open(t.TempDir())
	_, recorded := f.copyRun(t, store, []links.Want{f.want("a", "a")}, nil)
	moved := []links.Want{f.want("a", "later")}
	made := links.Made(links.Execute(links.Plan(links.Input{Home: f.home, Repo: f.repo, Want: moved, Recorded: recorded, Store: store}), false), recorded)
	f.file(t, filepath.Join(f.repo, "later"), "later")
	planned := links.Plan(links.Input{Home: f.home, Repo: f.repo, Want: moved, Recorded: made, Store: store})
	if planned[0].Action != links.InTheWay {
		t.Errorf("the copy of a is %v for its new source, want InTheWay", planned[0].Action)
	}
}

func TestACopyStaysRecordedWhileItsSourceIsGone(t *testing.T) {
	links.RefuseFileLinks(t)
	f := setup(t)
	store := state.Open(t.TempDir())
	wants := []links.Want{f.want("a", "a")}
	_, recorded := f.copyRun(t, store, wants, nil)
	source := filepath.Join(f.repo, "a")
	if err := os.Remove(source); err != nil {
		t.Fatal(err)
	}
	gone := links.Made(links.Execute(links.Plan(links.Input{Home: f.home, Repo: f.repo, Want: wants, Recorded: recorded, Store: store}), false), recorded)
	if !reflect.DeepEqual(gone, recorded) {
		t.Errorf("recorded %v while the source was gone, want %v", gone, recorded)
	}
	f.file(t, source, "back")
	results, _ := f.copyRun(t, store, wants, gone)
	if results[0].Action != links.KeepCopy || results[0].Change != links.FromRepo {
		t.Errorf("action %v, change %v; want the copy updated from the repo", results[0].Action, results[0].Change)
	}
}
