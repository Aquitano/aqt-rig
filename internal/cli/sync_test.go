package cli_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/lock"
	"github.com/Aquitano/aqt-rig/internal/state"
	"github.com/Aquitano/aqt-rig/internal/sync"
)

// withRemote makes the fixture's repo a checkout of a bare remote, with signing required but
// impossible, and returns the remote.
func (f *fixture) withRemote() string {
	f.t.Helper()
	config := filepath.Join(f.t.TempDir(), "gitconfig")
	f.write(filepath.Dir(config), "gitconfig", "[user]\n name = t\n email = t@example.test\n[core]\n autocrlf = false\n[commit]\n gpgsign = true\n[gpg]\n program = false\n")
	f.t.Setenv("GIT_CONFIG_GLOBAL", config)
	f.t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	f.write(f.repo, ".gitignore", "out/\n")
	remote := filepath.Join(f.t.TempDir(), "remote.git")
	f.git(f.repo, "init", "-q", "--bare", "-b", "main", remote)
	for _, args := range [][]string{
		{"init", "-q", "-b", "main"},
		{"add", "-A"},
		{"-c", "commit.gpgsign=false", "commit", "-qm", "base"},
		{"remote", "add", "origin", remote},
		{"push", "-q", "-u", "origin", "main"},
	} {
		f.git(f.repo, args...)
	}
	return remote
}

func (f *fixture) git(dir string, args ...string) {
	f.t.Helper()
	if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
		f.t.Fatalf("git %v: %v %s", args, err, out)
	}
}

func TestSyncAndStatusFromTheCommandLine(t *testing.T) {
	f := setup(t)
	f.withRemote()
	repo := []string{"--repo", f.repo}
	run := func(want int, args ...string) string {
		t.Helper()
		if code := f.run(append(repo, args...)...); code != want {
			t.Errorf("aqt-rig %s: exit %d, want %d\n%s%s", strings.Join(args, " "), code, want, f.out.String(), f.err.String())
		}
		return f.out.String()
	}

	if out := run(0, "status"); !strings.Contains(out, "sync      never ran here") {
		t.Errorf("status on a new machine:\n%s", out)
	}
	if _, err := os.Stat(state.Open(f.home).Dir()); err == nil {
		t.Error("status wrote the state folder")
	}
	if out := run(0, "status", "--brief"); out != "" {
		t.Errorf("--brief with nothing to say printed %q", out)
	}
	run(2, "status", "--brief", "--json")

	run(0, "sync")
	if out := run(0, "status"); !strings.Contains(out, "sync      ok, just now") {
		t.Errorf("status after a sync:\n%s", out)
	}
	var s struct {
		SchemaVersion int `json:"schema_version"`
		Repo          struct {
			Path string `json:"path"`
			Head string `json:"head"`
		} `json:"repo"`
		Sync struct {
			State string `json:"state"`
		} `json:"sync"`
	}
	if err := json.Unmarshal([]byte(run(0, "status", "--json")), &s); err != nil {
		t.Fatal(err)
	}
	if s.SchemaVersion != 1 || s.Sync.State != "ok" || s.Repo.Path != f.repo || len(s.Repo.Head) != 40 {
		t.Errorf("status --json: %+v", s)
	}

	held, err := lock.Take(sync.LockFile(state.Open(f.home)))
	if err != nil {
		t.Fatal(err)
	}
	if out := run(0, "sync"); !strings.Contains(out, "another aqt-rig run is in progress") {
		t.Errorf("a second sync:\n%s", out)
	}
	run(1, "apply")
	if !strings.Contains(f.err.String(), "another aqt-rig run is in progress") {
		t.Errorf("apply while a sync runs:\n%s", f.err.String())
	}
	run(0, "apply", "--dry-run")
	machineFile := filepath.Join(f.home, ".config", "aqt-rig", "machine.yaml")
	before, _ := os.ReadFile(machineFile)
	run(1, "init", "--profile", "work", "--no-timer")
	if after, _ := os.ReadFile(machineFile); string(after) != string(before) {
		t.Errorf("init while a sync runs changed machine.yaml from %q to %q", before, after)
	}
	if err := held.Release(); err != nil {
		t.Fatal(err)
	}

	f.git(f.repo, "checkout", "-q", "-b", "wip")
	run(3, "sync")
	if out := run(0, "status", "--brief"); !strings.HasPrefix(out, "aqt-rig: sync stopped, blocked: the checkout is on wip") {
		t.Errorf("--brief after a blocked sync: %q", out)
	}
	if out := run(0, "status", "--json"); !strings.Contains(out, `"state": "blocked"`) || strings.Contains(out, "aqt-rig ") {
		t.Errorf("status --json after a blocked sync holds a command or the wrong state:\n%s", out)
	}
	log, _ := os.ReadFile(filepath.Join(state.Open(f.home).Dir(), "sync.log"))
	if !strings.Contains(string(log), "another aqt-rig run is in progress") || !strings.Contains(string(log), "blocked") {
		t.Errorf("sync.log:\n%s", log)
	}
}
