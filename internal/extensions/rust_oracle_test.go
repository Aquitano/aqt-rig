package extensions_test

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Aquitano/aqt-rig/internal/command"
	"github.com/Aquitano/aqt-rig/internal/extensions"
	"github.com/Aquitano/aqt-rig/internal/report"
	"github.com/Aquitano/aqt-rig/internal/state"
)

// TestOracleInstalls moves a checkout from commit to commit and says what each install left.
func TestOracleInstalls(t *testing.T) {
	var question struct {
		Repo, Home string
		Commits    []string
	}
	oracle(t, &question, func() any {
		type answer struct {
			Error          string
			Has            bool
			Commit, Folder string
			Helper         string
			Files          map[string]string
		}
		store := state.Open(question.Home)
		answers := make([]answer, 0, len(question.Commits))
		for _, commit := range question.Commits {
			git(t, question.Repo, "update-ref", "refs/heads/main", commit)
			got := answer{Files: map[string]string{}}
			if err := extensions.Install(context.Background(), store, question.Repo); err != nil {
				got.Error = err.Error()
			}
			has, err := extensions.HasExtension(context.Background(), question.Repo)
			if err != nil {
				t.Fatal(err)
			}
			st, err := store.Load()
			if err != nil {
				t.Fatal(err)
			}
			got.Has = has
			if st.Extensions != nil {
				got.Commit, got.Folder = st.Extensions.Commit, st.Extensions.Folder
				dir := filepath.Join(extensions.Dir(store), got.Folder)
				got.Helper = read(t, filepath.Join(dir, ".rig", "aqt-rig.ts"))
				err := filepath.WalkDir(filepath.Join(dir, "extensions"), func(path string, entry fs.DirEntry, err error) error {
					if err != nil || entry.IsDir() {
						return err
					}
					info, err := entry.Info()
					if err != nil {
						return err
					}
					name, err := filepath.Rel(dir, path)
					got.Files[name] = info.Mode().String() + " " + read(t, path)
					return err
				})
				if err != nil {
					t.Fatal(err)
				}
			}
			answers = append(answers, got)
		}
		return answers
	})
}

// TestOracleRuns runs what is installed in each home and says what failed.
func TestOracleRuns(t *testing.T) {
	var homes []struct{ Home, Own string }
	oracle(t, &homes, func() any {
		answers := make([]string, 0, len(homes))
		for _, h := range homes {
			getenv := func(name string) string { return map[string]string{"PATH": "/usr/bin:/bin"}[name] }
			env := extensions.Env{
				Store: state.Open(h.Home), Home: h.Home, Repo: "/the/repo", Path: strings.Replace(command.ToolPath(h.Home, getenv), "/opt/homebrew/bin:", "", 1), OwnNode: h.Own, Getenv: getenv,
				Environ: []string{"PATH=/usr/bin:/bin", "KEPT=1", "OP_TOKEN=s3cret"}, Stdout: &strings.Builder{}, Stderr: &strings.Builder{},
				Events: []report.Event{report.Sync, report.Upgrade}, Status: []byte("{\"status\": 1}\n"),
				Now: func() time.Time { return time.Unix(1_790_000_000, 0).UTC() },
			}
			failed, err := extensions.Run(context.Background(), env)
			if err != nil {
				t.Fatal(err)
			}
			out, err := json.Marshal(failed)
			if err != nil {
				t.Fatal(err)
			}
			answers = append(answers, strings.ReplaceAll(string(out), h.Home, "$HOME"))
		}
		return answers
	})
}

func oracle(t *testing.T, question any, answer func() any) {
	t.Helper()
	dir := os.Getenv("AQT_RIG_ORACLE")
	if dir == "" {
		t.Skip("cargo test runs this")
	}
	if err := json.Unmarshal([]byte(read(t, filepath.Join(dir, "in"))), question); err != nil {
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
