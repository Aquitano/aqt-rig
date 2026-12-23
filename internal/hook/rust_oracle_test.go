package hook_test

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/hook"
)

type oracleBuild struct {
	Inputs  map[string]string
	Files   []config.CommitFile
	Changed []string
}

type oraclePush struct {
	Remote, Refs string
	Problems     []string
	Fails        bool
}

// TestOraclePushes says which commits each push builds, from what, and why it is refused.
func TestOraclePushes(t *testing.T) {
	var question struct {
		Repo   string
		Pushes []oraclePush
	}
	oracle(t, &question, func() any {
		type answer struct {
			Error  string
			Builds []oracleBuild
		}
		answers := make([]answer, 0, len(question.Pushes))
		for _, push := range question.Pushes {
			var builds []oracleBuild
			err := hook.PrePush(context.Background(), question.Repo, push.Remote, strings.NewReader(push.Refs),
				func(_ context.Context, dir string, files []config.CommitFile, changed []string) ([]string, error) {
					builds = append(builds, oracleBuild{Inputs: contents(t, dir), Files: files, Changed: changed})
					if push.Fails {
						return nil, errors.New(filepath.Join(dir, "lib", "a.ts") + ":3: boom in " + dir)
					}
					return push.Problems, nil
				})
			text := ""
			if err != nil {
				text = err.Error()
			}
			answers = append(answers, answer{text, builds})
		}
		return answers
	})
}

// TestOracleEnsure puts the hook into each clone and says what became of it.
func TestOracleEnsure(t *testing.T) {
	var clones []string
	oracle(t, &clones, func() any {
		answers := make([][]string, 0, len(clones))
		for _, clone := range clones {
			result, err := hook.Ensure(context.Background(), clone)
			if err != nil {
				t.Fatal(err)
			}
			answers = append(answers, []string{string(result.Outcome), result.Path, result.Message()})
		}
		return answers
	})
}

func contents(t *testing.T, dir string) map[string]string {
	t.Helper()
	found := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		name, err := filepath.Rel(dir, path)
		found[name] = string(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func oracle(t *testing.T, question any, answer func() any) {
	t.Helper()
	dir := os.Getenv("AQT_RIG_ORACLE")
	if dir == "" {
		t.Skip("cargo test runs this")
	}
	in, err := os.ReadFile(filepath.Join(dir, "in"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(in, question); err != nil {
		t.Fatal(err)
	}
	out, err := json.Marshal(answer())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "out"), out, 0o600); err != nil {
		t.Fatal(err)
	}
}
