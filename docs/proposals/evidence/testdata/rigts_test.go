package rigts

import (
	"encoding/json"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Aquitano/aqt-rig/examples"
)

// Both engines get exactly the modules, TS transform and data parser Rig uses.
// Only the two public samples are evaluated in this test process.
func TestRigDesignPrograms(t *testing.T) {
	previous := time.Local
	time.Local = time.UTC
	defer func() { time.Local = previous }()
	example, err := fs.Sub(examples.ConfigRepo, "config-repo")
	if err != nil {
		t.Fatal(err)
	}
	for _, sample := range []string{"example", "argus"} {
		root := t.TempDir()
		files := example
		if sample == "argus" {
			files = os.DirFS("../../hub/rig")
		}
		if err := os.CopyFS(root, files); err != nil {
			t.Fatal(err)
		}
		if sample == "argus" {
			dir := filepath.Join(root, "lib", "argus")
			if err := os.MkdirAll(dir, 0700); err != nil {
				t.Fatal(err)
			}
			for name, data := range shippedFiles("argus") {
				if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
					t.Fatal(err)
				}
			}
		}
		root, err = filepath.EvalSymlinks(root)
		if err != nil {
			t.Fatal(err)
		}
		built, err := evaluate(root, io.Discard)
		if err != nil {
			t.Fatal(err)
		}
		g := graph{repo: repoURL(root), helper: served, own: map[string]bool{}, loaded: map[string][]byte{}}
		modules := map[string]string{}
		for name := range built.Files {
			source, err := g.source(fileURL(filepath.Join(root, name)), name)
			if err != nil {
				t.Fatal(err)
			}
			modules[name] = source
		}
		modules["aqt-rig"], err = g.source(g.repo+HelperFile, HelperFile)
		if err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(map[string]any{"modules": modules, "plan": built.Config, "prelude": prelude, "describe": describeScript})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(os.Getenv("RIG_PROBE"), sample+".json"), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
}
