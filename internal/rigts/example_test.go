package rigts

import (
	"bytes"
	"io/fs"
	"maps"
	"path"
	"slices"
	"testing"

	"github.com/Aquitano/aqt-rig/examples"
)

// The example holds lib/agents and lib/modules.json as aqt-rig module add agents writes them, so aqt-rig
// new gives a repo whose copy is current.
func TestTheExampleHoldsTheCopyAddWrites(t *testing.T) {
	t.Parallel()
	example, err := fs.Sub(examples.ConfigRepo, "config-repo")
	if err != nil {
		t.Fatal(err)
	}
	shipped := shippedFiles("agents")
	held := map[string][]byte{}
	err = fs.WalkDir(example, "lib/agents", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		held[name[len("lib/agents/"):]], err = fs.ReadFile(example, name)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := slices.Sorted(maps.Keys(held)), slices.Sorted(maps.Keys(shipped)); !slices.Equal(got, want) {
		t.Fatalf("examples/config-repo/lib/agents holds %v, the library %v", got, want)
	}
	for name, data := range shipped {
		if !bytes.Equal(held[name], data) {
			t.Errorf("examples/config-repo/lib/agents/%s differs from internal/rigts/lib/agents/%s", name, name)
		}
	}
	manifest, err := fs.ReadFile(example, ModulesManifest)
	if err != nil {
		t.Fatal(err)
	}
	copied := CopiedModule{Name: "agents", Path: path.Join(ModulesFolder, "agents"), Version: "dev", Requires: moduleRequires("agents"), Hash: hashFiles(shipped)}
	if want := (Manifest{}).with(copied).bytes(); !bytes.Equal(manifest, want) {
		t.Errorf("examples/config-repo/%s:\n%s\nwant what aqt-rig module add agents writes:\n%s", ModulesManifest, manifest, want)
	}
}
