package cli_test

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Aquitano/aqt-rig/internal/status"
)

// copyTree copies the files under from into to.
func copyTree(t *testing.T, from, to string) {
	t.Helper()
	err := filepath.WalkDir(from, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(from, path)
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Join(to, filepath.Dir(rel)), 0o755); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(to, rel), data, 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
}

// decoded is what status --json printed, or the body of a report, which a hub reads the same way.
func decoded[T status.Status | status.Uncollected](t *testing.T, data []byte) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(data, &v); err != nil {
		t.Fatalf("not a status: %v\n%s", err, data)
	}
	return v
}

// status is what status --json prints after args.
func (f *fixture) status(args ...string) status.Status {
	f.t.Helper()
	return decoded[status.Status](f.t, []byte(f.expect(0, slices.Concat(args, []string{"status", "--json"})...)))
}

// Two machines set up from the example config repo with init, as a person would: an edit to
// an own skill on one reaches the other through sync, and status on both says so.
func TestAnEditedSkillTravelsBetweenTwoMachines(t *testing.T) {
	t.Parallel()
	needVarlock(t)
	seed := &fixture{t: t, repo: t.TempDir()}
	copyTree(t, filepath.Join("..", "..", "examples", "config-repo"), seed.repo)
	remote := seed.withRemote()
	machine := func() *fixture {
		return &fixture{t: t, home: t.TempDir(), env: map[string]string{"PATH": os.Getenv("PATH"), "PATHEXT": os.Getenv("PATHEXT"), "USER": "tester"}, machine: newFakeMachine(), executable: binary}
	}
	a, b := machine(), machine()
	a.expect(0, "init", remote)
	b.expect(0, "init", remote)

	skill := filepath.Join(a.home, ".dotfiles", "common", "agents", "skills", "review")
	a.write(skill, "SKILL.md", "---\nname: review\ndescription: Review a diff.\n---\n\nAlso check the tests.\n")
	quiet := time.Now().Add(-time.Hour)
	for _, path := range []string{skill, filepath.Join(skill, "SKILL.md")} {
		if err := os.Chtimes(path, quiet, quiet); err != nil {
			t.Fatal(err)
		}
	}
	a.expect(0, "sync")
	b.expect(0, "sync")

	arrived, err := os.ReadFile(filepath.Join(b.home, ".claude", "skills", "review", "SKILL.md"))
	if err != nil || !strings.Contains(string(arrived), "Also check the tests.") {
		t.Errorf("the edit did not reach machine B's claude skills: %q, %v", arrived, err)
	}
	sa, sb := a.status(), b.status()
	if sa.Sync.State != "ok" || len(sa.Sync.Committed) != 1 || sa.Sync.Committed[0].Skill != "review" || sa.Sync.Pushed != 1 {
		t.Errorf("machine A's status does not show the commit and push: %+v", sa)
	}
	if sb.Sync.State != "ok" || sb.Repo.Head != sa.Repo.Head || sa.Repo.Unpushed != 0 || sa.Timer.State != "on" || sb.Timer.State != "on" {
		t.Errorf("the machines' status disagree:\nA %+v\nB %+v", sa, sb)
	}
	if out := b.expect(0, "status"); !strings.Contains(out, "sync      ok, just now\n") || !strings.Contains(out, "nothing to push") {
		t.Errorf("machine B's status:\n%s", out)
	}
}
