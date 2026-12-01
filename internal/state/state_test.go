package state_test

import (
	"os"
	"reflect"
	"runtime"
	"testing"
	"time"

	"github.com/Aquitano/aqt-rig/internal/state"
)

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
	if err := store.SetBase("gitconfig", "rendered\n"); err != nil {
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
