package rigts

import (
	"bytes"
	"io/fs"
	"maps"
	"path"
	"slices"
	"strings"
	"testing"

	"github.com/Aquitano/aqt-rig/examples"
)

func TestTheExampleManifestMatchesTheAgentsModule(t *testing.T) {
	t.Parallel()
	shipped := shippedFiles("agents")
	manifest, err := fs.ReadFile(examples.ConfigRepo, "config-repo/"+ModulesManifest)
	if err != nil {
		t.Fatal(err)
	}
	if want := exampleManifest(shipped); !bytes.Equal(manifest, want) {
		t.Errorf("examples/config-repo/%s:\n%s\nwant what aqt-rig module add agents writes:\n%s", ModulesManifest, manifest, want)
	}
}

func exampleManifest(shipped map[string][]byte) []byte {
	copied := CopiedModule{Name: "agents", Path: path.Join(ModulesFolder, "agents"), Version: "dev", Requires: shippedModule("agents").Requires, Hash: hashFiles(shipped)}
	return (Manifest{}).with(copied).bytes()
}

// module list and module add read what a module needs and does from libmeta, so each module of
// the library has a file there with both, and each file there is a module of the library.
func TestEachModuleOfTheLibraryHasItsMeta(t *testing.T) {
	t.Parallel()
	entries, err := fs.ReadDir(libMeta, "libmeta")
	if err != nil {
		t.Fatal(err)
	}
	var files []string
	for _, entry := range entries {
		files = append(files, strings.TrimSuffix(entry.Name(), ".json"))
	}
	if names := slices.Sorted(maps.Keys(library)); !slices.Equal(files, names) {
		t.Errorf("libmeta has files for %v, and the library has %v", files, names)
	}
	for _, m := range Library() {
		if m.Purpose == "" || m.Requires == "" {
			t.Errorf("libmeta/%s.json gives %+v, without a purpose or a requires", m.Name, m)
		}
	}
}
