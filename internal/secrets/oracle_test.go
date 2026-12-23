package secrets

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

type oracleArchive struct {
	Data    []byte
	Packing Packing
	Program string
}

type oracleUnpacked struct {
	Error string
	Files []string
}

type oracleQuestions struct {
	Home      string
	Platforms []string
	Messages  []string
	Archives  []oracleArchive
}

type oracleTool struct {
	Tool, Version, Own string
	// Assets are those of every platform the tool is pinned for, and the hints those of the asked.
	Assets           map[string]Asset
	Install, Missing []string
}

type oracleAnswers struct {
	Tools    []oracleTool
	Causes   []string
	Unpacked []oracleUnpacked
}

func (a oracleArchive) answer(t *testing.T) oracleUnpacked {
	t.Helper()
	dir := t.TempDir()
	archive, into := filepath.Join(dir, "archive"), filepath.Join(dir, "into")
	if err := os.WriteFile(archive, a.Data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(into, 0o700); err != nil {
		t.Fatal(err)
	}
	out := oracleUnpacked{Files: []string{}}
	if err := unpack(archive, a.Packing, into, a.Program); err != nil {
		out.Error = err.Error()
		return out
	}
	err := filepath.WalkDir(into, func(path string, d fs.DirEntry, err error) error {
		if err != nil || path == into {
			return err
		}
		rel, _ := filepath.Rel(into, path)
		info, err := d.Info()
		if err != nil {
			return err
		}
		var data []byte
		if !d.IsDir() {
			data, err = os.ReadFile(path)
		}
		out.Files = append(out.Files, fmt.Sprintf("%s %o %s", filepath.ToSlash(rel), info.Mode().Perm(), data))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func oracleCause(message string) string {
	v := Value{Problem: message}
	switch {
	case v.Missing():
		return "Missing"
	case v.Misused():
		return "Misused"
	case v.Unresolved():
		return "Unresolved"
	}
	return "Broken"
}

// TestOracleTools answers what the tests of crates/rig-tools ask of the pins, the archives and the
// messages of Varlock.
func TestOracleTools(t *testing.T) {
	dir := os.Getenv("AQT_RIG_ORACLE")
	if dir == "" {
		t.Skip("cargo test runs this")
	}
	in, err := os.ReadFile(filepath.Join(dir, "in"))
	if err != nil {
		t.Fatal(err)
	}
	var q oracleQuestions
	if err := json.Unmarshal(in, &q); err != nil {
		t.Fatal(err)
	}
	var answers oracleAnswers
	for _, tool := range []Tool{Varlock, TypeScript, Node} {
		pin := oracleTool{Tool: string(tool), Version: tool.Version(), Own: Tools{Home: q.Home}.Own(tool), Assets: pinned[tool].assets}
		for platform, asset := range pin.Assets {
			if asset.Program == "" {
				asset.Program = string(tool)
				if filepath.Dir(platform) == "windows" {
					asset.Program += ".exe"
				}
				pin.Assets[platform] = asset
			}
		}
		for _, platform := range q.Platforms {
			downloads := Downloads(filepath.Dir(platform), filepath.Base(platform))
			for _, needed := range []bool{true, false} {
				pin.Install = append(pin.Install, installHint(tool, needed, downloads))
				pin.Missing = append(pin.Missing, missingHint(tool, needed, downloads))
			}
		}
		answers.Tools = append(answers.Tools, pin)
	}
	for _, message := range q.Messages {
		answers.Causes = append(answers.Causes, oracleCause(message))
	}
	for _, archive := range q.Archives {
		answers.Unpacked = append(answers.Unpacked, archive.answer(t))
	}
	out, err := json.Marshal(answers)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "out"), out, 0o600); err != nil {
		t.Fatal(err)
	}
}
