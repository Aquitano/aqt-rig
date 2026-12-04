package state_test

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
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
	if err := store.SetBase("gitconfig", "rendered\n", false); err != nil {
		t.Fatal(err)
	}
	got, err := store.Load()
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("loaded %+v, %v", got, err)
	}
	base, ok, err := store.Base("gitconfig")
	if err != nil || !ok || base != "rendered\n" {
		t.Errorf("base = %q, %v, %v", base, ok, err)
	}
	if _, ok, _ := store.Base("npmrc"); ok {
		t.Error("a base that was never saved exists")
	}
	if runtime.GOOS != "windows" {
		info, _ := os.Stat(store.Dir())
		if info.Mode().Perm() != 0o700 {
			t.Errorf("state folder mode = %v, want 0700", info.Mode().Perm())
		}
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

func TestAFileThatReplacesALinkGetsMode600(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no file modes")
	}
	dir := t.TempDir()
	dest := filepath.Join(dir, "npmrc-in-repo")
	if err := os.WriteFile(dest, []byte("registry\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, ".npmrc")
	if err := os.Symlink(dest, path); err != nil {
		t.Fatal(err)
	}
	if err := state.ReplaceFile(path, []byte("token\n")); err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 {
		t.Errorf("%s after replacing a link: %v, want a regular file with mode 0600", path, info.Mode())
	}
}
