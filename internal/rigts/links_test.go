package rigts_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/links"
	"github.com/Aquitano/aqt-rig/internal/rigts"
)

func TestTheLibraryIsNeverWrittenThroughALinkInsideRigLib(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	write(t, root, "rig.yaml", "")
	if err := links.Make(filepath.Join(root, ".rig", "lib", "agents", "adapters"), outside); err != nil {
		t.Skipf("this machine cannot make links: %v", err)
	}
	if err := rigts.WriteLib(root, "1.2.3"); err == nil {
		t.Error("WriteLib wrote through a link that leads out of .rig/lib")
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 0 {
		t.Errorf("the library was written outside the repo: %v", entries)
	}

	clean := t.TempDir()
	write(t, clean, "rig.yaml", "")
	written := filepath.Join(t.TempDir(), "old.ts")
	write(t, filepath.Dir(written), "old.ts", "// Written by aqt-rig 1.0.0 from the library built into it, for an editor and tsc.\n")
	stale := filepath.Join(clean, ".rig", "lib", "agents", "old.ts")
	if err := os.MkdirAll(filepath.Dir(stale), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(written, stale); err != nil {
		t.Logf("this machine cannot make a file link, so the cleanup case is not checked: %v", err)
		return
	}
	if err := rigts.WriteLib(clean, "1.2.3"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(stale); err != nil {
		t.Errorf("the cleanup removed a link aqt-rig never wrote: %v", err)
	}
}
