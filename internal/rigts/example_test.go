package rigts

import (
	"bytes"
	"io/fs"
	"path"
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
	copied := CopiedModule{Name: "agents", Path: path.Join(ModulesFolder, "agents"), Version: "dev", Requires: moduleRequires("agents"), Hash: hashFiles(shipped)}
	if want := (Manifest{}).with(copied).bytes(); !bytes.Equal(manifest, want) {
		t.Errorf("examples/config-repo/%s:\n%s\nwant what aqt-rig module add agents writes:\n%s", ModulesManifest, manifest, want)
	}
}
