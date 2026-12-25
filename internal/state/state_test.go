package state_test

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Aquitano/aqt-rig/internal/state"
)

func TestUpdatesTakeTurns(t *testing.T) {
	store := state.Open(t.TempDir())
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	if err := store.Save(state.State{Sync: &state.SyncRecord{Last: state.SyncResult{State: state.SyncOK, At: now}}}); err != nil {
		t.Fatal(err)
	}
	loaded, release := make(chan struct{}), make(chan struct{})
	upgrade := make(chan error, 1)
	go func() {
		upgrade <- store.Update(func(st *state.State) {
			close(loaded)
			<-release
			st.Upgrade = &state.UpgradeResult{At: now}
		})
	}()
	<-loaded
	var syncErr error
	marked := make(chan struct{})
	go func() {
		syncErr = store.Update(func(st *state.State) { st.Sync.Start(now) })
		close(marked)
	}()
	select {
	case <-marked:
	case <-time.After(time.Second):
	}
	close(release)
	<-marked
	if err := errors.Join(<-upgrade, syncErr); err != nil {
		t.Fatal(err)
	}
	got, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if got.Sync.Last.State != state.SyncError || got.Upgrade == nil {
		t.Errorf("one update undid the other: sync %s, upgrade %+v", got.Sync.Last.State, got.Upgrade)
	}
}

func TestStoreRoundTripsAndIsPrivate(t *testing.T) {
	home := t.TempDir()
	store := state.Open(home)
	empty, err := store.Load()
	if err != nil || !reflect.DeepEqual(empty, state.State{}) {
		t.Fatalf("fresh machine: %+v, %v", empty, err)
	}
	want := state.State{
		Links: []state.Link{{Path: "/home/a/.x", Source: "/repo/x"}},
		Apply: &state.ApplyResult{At: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), Failed: []string{"mise"}},
	}
	if err := store.Save(want); err != nil {
		t.Fatal(err)
	}
	saved := state.StoreRecords{Target: "~/.npmrc", Format: "ini", Records: []state.Record{
		{Address: []string{"registry"}, Before: []byte(`"https://mine"`), Base: []byte(`"https://r"`), Profile: "lin"},
		{Address: []string{"nothing"}, Base: []byte(`null`), Profile: "lin"},
	}}
	if err := store.SaveRecords(saved); err != nil {
		t.Fatal(err)
	}
	got, err := store.Load()
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("loaded %+v, %v", got, err)
	}
	records, ok, err := store.Records("~/.npmrc")
	if err != nil || !ok || !reflect.DeepEqual(records, saved) {
		t.Errorf("records = %+v, %v, %v", records, ok, err)
	}
	if records.Records[1].Before != nil || string(records.Records[1].Base) != "null" {
		t.Errorf("nothing and null read back as %q and %q", records.Records[1].Before, records.Records[1].Base)
	}
	if all, _ := store.AllRecords(); !reflect.DeepEqual(all, []state.StoreRecords{saved}) {
		t.Errorf("all records = %v", all)
	}
	if _, ok, _ := store.Records("~/.gitconfig"); ok {
		t.Error("records that were never saved exist")
	}
	if runtime.GOOS != "windows" {
		entries, _ := os.ReadDir(filepath.Join(store.Dir(), "records"))
		info, _ := entries[0].Info()
		if info.Mode().Perm() != 0o600 {
			t.Errorf("records mode = %v, want 0600", info.Mode().Perm())
		}
	}
	if err := store.SaveRecords(state.StoreRecords{Target: "~/.npmrc", Format: "ini"}); err != nil {
		t.Fatal(err)
	}
	if all, _ := store.AllRecords(); len(all) != 0 {
		t.Errorf("a store without records keeps its file: %v", all)
	}
	if runtime.GOOS != "windows" {
		info, _ := os.Stat(store.Dir())
		if info.Mode().Perm() != 0o700 {
			t.Errorf("state folder mode = %v, want 0700", info.Mode().Perm())
		}
	}
}

// An earlier version kept a mark per leaf under another key. Records that still hold it read as
// before, and the old marks count for nothing.
func TestRecordsWithTheOldMarksPerLeafStillRead(t *testing.T) {
	store := state.Open(t.TempDir())
	saved := state.StoreRecords{Target: "~/.app.json", Format: "json", Records: []state.Record{
		{Address: []string{"token"}, Base: []byte(`"x"`), Profile: "lin"},
	}}
	if err := store.SaveRecords(saved); err != nil {
		t.Fatal(err)
	}
	files, err := filepath.Glob(filepath.Join(store.Dir(), "records", "*"))
	if err != nil || len(files) != 1 {
		t.Fatalf("record files = %v, %v", files, err)
	}
	data, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(files[0], bytes.Replace(data, []byte("{"), []byte(`{"sensitive":[["token"]],`), 1), 0o600); err != nil {
		t.Fatal(err)
	}
	if records, ok, err := store.Records("~/.app.json"); err != nil || !ok || !reflect.DeepEqual(records, saved) {
		t.Errorf("records = %+v, %v, %v", records, ok, err)
	}
}

func TestHeldSinceCountsFromTheFirstHeldRunUntilAPushStepHoldsNothing(t *testing.T) {
	start := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	at := func(hours int) time.Time { return start.Add(time.Duration(hours) * time.Hour) }
	var record state.SyncRecord
	steps := []struct {
		result state.SyncResult
		want   time.Time
	}{
		{state.SyncResult{State: state.SyncOK, At: at(0), Held: 1}, at(0)},
		{state.SyncResult{State: state.SyncOK, At: at(1), Held: 2}, at(0)},
		{state.SyncResult{State: state.SyncOffline, At: at(2)}, at(0)},
		{state.SyncResult{State: state.SyncError, At: at(3)}, at(0)},
		{state.SyncResult{State: state.SyncOK, At: at(4)}, time.Time{}},
	}
	for i, step := range steps {
		record.Record(step.result)
		if !record.HeldSince.Equal(step.want) {
			t.Errorf("run %d (%s, held %d): held since %v, want %v", i, step.result.State, step.result.Held, record.HeldSince, step.want)
		}
	}
}

func TestHeldBackSinceCountsFromTheFirstApplyThatHeldBack(t *testing.T) {
	start := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	at := func(hours int) time.Time { return start.Add(time.Duration(hours) * time.Hour) }
	var st state.State
	steps := []struct {
		result state.ApplyResult
		want   time.Time
	}{
		{state.ApplyResult{At: at(0), HeldBack: []string{"rig.ts"}}, at(0)},
		{state.ApplyResult{At: at(1), HeldBack: []string{".env.schema"}}, at(0)},
		{state.ApplyResult{At: at(2)}, time.Time{}},
		{state.ApplyResult{At: at(3), HeldBack: []string{"rig.ts"}}, at(3)},
	}
	for i, step := range steps {
		st.SaveApply(&step.result)
		if !st.Apply.HeldBackSince.Equal(step.want) {
			t.Errorf("run %d (held back %v): held back since %v, want %v", i, step.result.HeldBack, st.Apply.HeldBackSince, step.want)
		}
	}
}

// A file that replaces a link gets mode 0600, so a token never takes the mode of a readable repo
// file, and keeps the owner's execute bit of the file the link reached, so a script still runs.
func TestAFileThatReplacesALinkGetsMode600OrForAScript700(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no file modes")
	}
	for reached, want := range map[os.FileMode]os.FileMode{0o644: 0o600, 0o755: 0o700} {
		dir := t.TempDir()
		dest := filepath.Join(dir, "in-repo")
		if err := os.WriteFile(dest, []byte("registry\n"), reached); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, "target")
		if err := os.Symlink(dest, path); err != nil {
			t.Fatal(err)
		}
		if err := state.ReplaceFile(path, []byte("token\n"), nil); err != nil {
			t.Fatal(err)
		}
		info, err := os.Lstat(path)
		if err != nil {
			t.Fatal(err)
		}
		if !info.Mode().IsRegular() || info.Mode().Perm() != want {
			t.Errorf("after replacing a link to a %v file: %v, want a regular file with mode %v", reached, info.Mode(), want)
		}
	}
}

// A run cut off before a rename leaves its temporary file, which may hold a secret. A later run
// removes it from the folders it writes in, but not one another run may still be writing, and in
// the owner's folders only what is named after aqt-rig.
func TestSweepRemovesWhatACutOffRunLeft(t *testing.T) {
	home := t.TempDir()
	store := state.Open(home)
	if err := store.SaveRecords(state.StoreRecords{Target: "~/app/x.json", Format: "json", Records: []state.Record{{Address: []string{"a"}}}}); err != nil {
		t.Fatal(err)
	}
	app := filepath.Join(home, "app")
	now := time.Now()
	left := map[string]bool{}
	for path, keep := range map[string]bool{
		filepath.Join(store.Dir(), ".tmp-1"):              false,
		filepath.Join(store.Dir(), "records", ".tmp-1"):   false,
		filepath.Join(app, ".aqt-rig-tmp-1"):              false,
		filepath.Join(app, ".aqt-rig-tmp-2.old.x.json"):   true,
		filepath.Join(app, ".tmp-1"):                      true,
		filepath.Join(app, "x.json"):                      true,
		filepath.Join(home, "other", ".aqt-rig-tmp-1"):    true,
		filepath.Join(app, ".aqt-rig-tmp-of-another-run"): true,
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("secret"), 0o600); err != nil {
			t.Fatal(err)
		}
		if at := now.Add(-time.Hour); !strings.HasSuffix(path, "another-run") {
			if err := os.Chtimes(path, at, at); err != nil {
				t.Fatal(err)
			}
		}
		left[path] = keep
	}
	if err := store.Sweep(now, func(target string) (string, bool) { return filepath.Join(home, target[2:]), true }); err != nil {
		t.Fatal(err)
	}
	for path, keep := range left {
		if _, err := os.Stat(path); (err == nil) != keep {
			t.Errorf("%s: %v, want it kept: %v", path, err, keep)
		}
	}
}

func TestAStateThatDoesNotParseIsNamed(t *testing.T) {
	store := state.Open(t.TempDir())
	if err := os.MkdirAll(store.Dir(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(store.Dir(), "state.json"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Load(); err == nil || !strings.Contains(err.Error(), filepath.Join(store.Dir(), "state.json")) {
		t.Errorf("Load = %v", err)
	}
}
