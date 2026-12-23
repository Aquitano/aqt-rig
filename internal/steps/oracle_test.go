package steps_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/steps"
)

type oracleFile struct {
	Text   string
	Mode   fs.FileMode
	Link   string
	Folder bool
}

type oracleStep struct {
	// Files are by their path in a folder that holds home and repo. In a path, % stands for a byte
	// that is not UTF-8.
	Files      map[string]oracleFile
	Environ    []string
	Check, Run steps.Action
	Env        map[string]string
	// Hashed says the step last succeeded with the files as they are.
	Hashed, DryRun, NotChosen bool
}

type oracleResult struct {
	Outcome, Why, Error, Hash, Stdout, Stderr string
	Started                                   bool
	// Present is what Check says after the run: yes, no, or an error.
	Present string
	Undone  bool
	Files   []string
}

func (f oracleFile) write(t *testing.T, path string) {
	t.Helper()
	err := os.MkdirAll(filepath.Dir(path), 0o755)
	switch {
	case err != nil:
	case f.Folder:
		err = os.MkdirAll(path, 0o755)
	case f.Link != "":
		err = os.Symlink(f.Link, path)
	default:
		if err = os.WriteFile(path, []byte(f.Text), 0o600); err == nil {
			err = os.Chmod(path, f.Mode)
		}
	}
	if err != nil {
		t.Fatal(err)
	}
}

func (q oracleStep) answer(t *testing.T) oracleResult {
	t.Helper()
	root := t.TempDir()
	shown := func(text string) string { return strings.ReplaceAll(text, root, "ROOT") }
	home, repo := filepath.Join(root, "home"), filepath.Join(root, "repo")
	for _, dir := range []string{home, repo} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for path, file := range q.Files {
		file.write(t, filepath.Join(root, strings.ReplaceAll(path, "%", "\xe9")))
	}
	getenv := func(name string) string {
		for _, entry := range q.Environ {
			if value, ok := strings.CutPrefix(entry, name+"="); ok {
				return value
			}
		}
		return ""
	}
	var stdout, stderr bytes.Buffer
	r := steps.Runner{Home: home, Repo: repo, Getenv: getenv, Environ: q.Environ, Stdout: &stdout, Stderr: &stderr, NotChosen: q.NotChosen}
	q.Check.Env, q.Run.Env = q.Env, q.Env
	step := steps.Step{Name: "x", Check: q.Check, Run: q.Run}
	if q.Hashed {
		step.Unchanged, _ = steps.Hash(filepath.Join(repo, q.Check.Arg))
	}
	result := r.Run(context.Background(), step, q.DryRun)
	names := map[steps.Outcome]string{steps.Present: "present", steps.Installed: "installed", steps.Failed: "failed", steps.WouldRun: "would run", steps.Unchecked: "unchecked"}
	out := oracleResult{Outcome: names[result.Outcome], Why: result.Why, Started: result.Started}
	if result.Outcome == steps.Installed {
		out.Hash = result.Hash
	}
	if result.Err != nil {
		out.Error = shown(result.Err.Error())
	}
	out.Stdout, out.Stderr = shown(stdout.String()), shown(stderr.String())
	out.Files = oracleListing(t, root)
	present, err := r.Check(context.Background(), q.Check)
	if out.Present = strconv.FormatBool(present); err != nil {
		out.Present = "error"
	}
	if q.Run.Kind == config.Shell || q.Run.Kind == config.Pwsh {
		_, _, err := r.Undo(context.Background(), q.Run)
		out.Undone = err == nil
	}
	return out
}

func oracleListing(t *testing.T, root string) []string {
	t.Helper()
	files := []string{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || path == root {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		info, err := d.Info()
		switch {
		case err != nil:
			return err
		case d.IsDir():
			files = append(files, fmt.Sprintf("%s/ %o", rel, info.Mode().Perm()))
			return nil
		case d.Type()&fs.ModeSymlink != 0:
			target, err := os.Readlink(path)
			files = append(files, rel+" -> "+target)
			return err
		}
		data, err := os.ReadFile(path)
		files = append(files, fmt.Sprintf("%s %o %s", rel, info.Mode().Perm(), strings.ReplaceAll(string(data), root, "ROOT")))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// TestOracleSteps runs the steps the tests of crates/rig-tools made.
func TestOracleSteps(t *testing.T) {
	dir := os.Getenv("AQT_RIG_ORACLE")
	if dir == "" {
		t.Skip("cargo test runs this")
	}
	in, err := os.ReadFile(filepath.Join(dir, "in"))
	if err != nil {
		t.Fatal(err)
	}
	var questions []oracleStep
	if err := json.Unmarshal(in, &questions); err != nil {
		t.Fatal(err)
	}
	answers := make([]oracleResult, 0, len(questions))
	for _, q := range questions {
		answers = append(answers, q.answer(t))
	}
	out, err := json.Marshal(answers)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "out"), out, 0o600); err != nil {
		t.Fatal(err)
	}
}
