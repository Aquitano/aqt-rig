package sync_test

import (
	"bytes"
	"cmp"
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/state"
	"github.com/Aquitano/aqt-rig/internal/sync"
)

// rustSync names the Rust program that runs each sync of these tests once more, on a copy of the
// checkout and its remote. cargo test sets it, and a plain go test compares nothing.
var rustSync = os.Getenv("AQT_RIG_RUST_SYNC")

type rustChange struct {
	File     string `json:"file"`
	Key      string `json:"key"`
	Path     string `json:"path"`
	Content  string `json:"content"`
	Conflict bool   `json:"conflict"`
	Allowed  bool   `json:"allowed"`
}

type rustRun struct {
	Root      string       `json:"root"`
	Machine   string       `json:"machine"`
	Version   string       `json:"version"`
	Signers   string       `json:"signers"`
	Now       int64        `json:"now"`
	NoPush    bool         `json:"no_push"`
	Scheduled bool         `json:"scheduled"`
	DryRun    bool         `json:"dry_run"`
	Folders   []string     `json:"folders"`
	Marks     []string     `json:"marks"`
	Changes   []rustChange `json:"changes"`
	Keygen    string       `json:"keygen"`
}

// twin copies the machine's checkout and the remote as they are, and returns what runs the Rust
// sync there after the Go one and compares both.
func (m *machine) twin(opts sync.Options) func(sync.Result) {
	t := m.w.t
	t.Helper()
	if rustSync == "" || m.buildFails {
		return func(sync.Result) {}
	}
	dir := t.TempDir()
	remote, repo := filepath.Join(dir, "remote.git"), filepath.Join(dir, "repo")
	copyTree(t, m.w.remote, remote)
	copyTree(t, m.repo, repo)
	if url, err := tryGitIn(repo, "config", "remote.origin.url"); err == nil && filepath.Base(url) == "remote.git" {
		gitIn(t, repo, "config", "remote.origin.url", remote)
	}
	copied := *m
	copied.repo = repo
	m.w.build(&copied)
	scope, err := config.NewScope(repo)
	if err != nil {
		return func(sync.Result) {}
	}
	now := m.applyEnv().Now()
	return func(want sync.Result) {
		if failed := want.Reason; failed != nil && slices.Contains([]state.ReasonCode{state.ReasonConfigInvalid, state.ReasonProfileUnknown, state.ReasonUnexpected}, failed.Code) {
			return
		}
		in := rustRun{Root: repo, Machine: m.name, Version: m.version, Signers: m.signers, Now: now.UnixNano(), NoPush: opts.NoPush, Scheduled: opts.Scheduled, DryRun: opts.DryRun, Folders: scope.Dirs}
		in.Keygen, _ = exec.LookPath("ssh-keygen")
		for _, mark := range scope.Marks {
			in.Marks = append(in.Marks, mark.Path)
		}
		if report := cmp.Or(want.Report, want.Settings); report != nil {
			for _, c := range report.AppChanged {
				change := rustChange{File: c.Target, Key: c.Path.String(), Path: config.PreferenceFile(c.Target, c.Path), Conflict: c.Conflict, Allowed: c.Allowed}
				value, err := json.Marshal(c.Value)
				if err != nil {
					t.Fatal(err)
				}
				data, err := config.Preference{Target: c.Target, Key: c.Path, Value: value}.Encode()
				change.Content, change.Allowed = string(data), c.Allowed && err == nil
				in.Changes = append(in.Changes, change)
			}
		}
		got := runRust(t, in)
		if w := withoutRun(t, want.SyncResult); !reflect.DeepEqual(got, w) {
			t.Errorf("Rust sync on %s gave\n%v\nand Go\n%v", m.name, got, w)
		}
		for what, dirs := range map[string][2]string{"checkout": {repo, m.repo}, "remote": {remote, m.w.remote}} {
			if rust, goes := historyOf(dirs[0]), historyOf(dirs[1]); rust != goes {
				t.Errorf("the %s of %s after Rust sync holds\n%s\nand after Go\n%s", what, m.name, rust, goes)
			}
		}
		if rust, goes := gitIn(t, repo, "status", "--porcelain", "-uall"), m.git("status", "--porcelain", "-uall"); rust != goes {
			t.Errorf("the status on %s after Rust sync is\n%s\nand after Go\n%s", m.name, rust, goes)
		}
	}
}

func runRust(t *testing.T, in rustRun) map[string]any {
	t.Helper()
	data, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(rustSync)
	cmd.Env = append(os.Environ(), "AQT_RIG_SYNC_ONCE=1")
	cmd.Stdin = bytes.NewReader(data)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("the Rust sync: %v: %s", err, stderr.String())
	}
	return withoutWording(t, out)
}

func withoutRun(t *testing.T, result state.SyncResult) map[string]any {
	t.Helper()
	result.Apply, result.WantedRelease, result.WantedRepo = nil, "", ""
	data, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	return withoutWording(t, data)
}

// withoutWording leaves out what differs between two equal runs: times, commit ids and messages.
func withoutWording(t *testing.T, data []byte) map[string]any {
	t.Helper()
	var report map[string]any
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatalf("%v: %s", err, data)
	}
	delete(report, "at")
	if reason, ok := report["reason"].(map[string]any); ok {
		delete(reason, "message")
	}
	committed, _ := report["committed"].([]any)
	for _, commit := range committed {
		if commit, ok := commit.(map[string]any); ok {
			delete(commit, "hash")
		}
	}
	return report
}

// historyOf is every commit of main by its tree, the number of its parents and its message.
func historyOf(repo string) string {
	log, err := tryGitIn(repo, "log", "--topo-order", "--format=%T %s [%an]", "main")
	if err != nil {
		return "no commit"
	}
	lines := strings.Split(log, "\n")
	slices.Sort(lines)
	return strings.Join(lines, "\n")
}

// copyTree copies a folder with its links, modes and times, since sync reads how old a file is.
func copyTree(t *testing.T, from, to string) {
	t.Helper()
	type dated struct {
		path string
		at   time.Time
	}
	var folders []dated
	err := filepath.WalkDir(from, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(from, path)
		if err != nil {
			return err
		}
		target := filepath.Join(to, rel)
		// On Windows a listing can give a folder the time it had before its last change.
		info, err := os.Lstat(path)
		switch {
		case err != nil:
			return err
		case d.IsDir():
			folders = append(folders, dated{target, info.ModTime()})
			return os.MkdirAll(target, 0o755)
		case d.Type()&fs.ModeSymlink != 0:
			link, err := os.Readlink(path)
			if err != nil {
				return err
			}
			return os.Symlink(link, target)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if err := os.WriteFile(target, data, info.Mode().Perm()|0o200); err != nil {
			return err
		}
		return os.Chtimes(target, info.ModTime(), info.ModTime())
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, folder := range slices.Backward(folders) {
		if err := os.Chtimes(folder.path, folder.at, folder.at); err != nil {
			t.Fatal(err)
		}
	}
}
