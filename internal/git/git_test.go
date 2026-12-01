package git_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/git"
)

// newRepo makes an empty checkout with a git config of its own and the given remote.
func newRepo(t *testing.T, remote string, config ...string) git.Repo {
	t.Helper()
	dir := t.TempDir()
	global := filepath.Join(dir, "gitconfig")
	text := "[user]\n name = test\n email = test@example.test\n[credential]\n helper =\n" + strings.Join(config, "\n") + "\n"
	if err := os.WriteFile(global, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", global)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_SSH_COMMAND", "")
	t.Setenv("GIT_SSH", "")
	repo := filepath.Join(dir, "repo")
	for _, args := range [][]string{{"init", "-q", repo}, {"-C", repo, "remote", "add", "origin", remote}} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	return git.Repo{Dir: repo}
}

// script writes a shell script that appends its arguments to log and exits with code.
func script(t *testing.T, name, log, output string, code int) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	text := "#!/bin/sh\necho \"$@\" >> '" + filepath.ToSlash(log) + "'\nprintf '" + output + "'\nexit " + string(rune('0'+code)) + "\n"
	if err := os.WriteFile(path, []byte(text), 0o755); err != nil {
		t.Fatal(err)
	}
	return filepath.ToSlash(path)
}

func read(path string) string {
	data, _ := os.ReadFile(path)
	return string(data)
}

func TestFetchNeverAsksButUsesTheOwnersCredentialHelper(t *testing.T) {
	var authorized atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			authorized.Store(true)
			http.NotFound(w, r)
			return
		}
		w.Header().Set("WWW-Authenticate", `Basic realm="test"`)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer server.Close()
	asked := filepath.Join(t.TempDir(), "asked")
	askpass := script(t, "askpass", asked, "secret\\n", 0)

	repo := newRepo(t, server.URL+"/repo.git", "[core]\n askPass = "+askpass)
	if err := repo.Fetch(context.Background(), "origin"); err == nil {
		t.Error("a fetch that needs a password succeeded")
	}
	if read(asked) != "" || authorized.Load() {
		t.Errorf("git asked for a password: askpass ran %q, sent credentials %v", read(asked), authorized.Load())
	}

	helped := filepath.Join(t.TempDir(), "helped")
	helper := script(t, "helper", helped, "username=me\\npassword=token\\n", 0)
	repo = newRepo(t, server.URL+"/repo.git", "[core]\n askPass = "+askpass, "[credential]\n helper = "+helper)
	_ = repo.Fetch(context.Background(), "origin")
	if !strings.Contains(read(helped), "get") || !authorized.Load() || read(asked) != "" {
		t.Errorf("the owner's credential helper: called %q, credentials sent %v, askpass %q", read(helped), authorized.Load(), read(asked))
	}
}

func TestSSHRunsInBatchModeWithTheOwnersCommand(t *testing.T) {
	tests := []struct {
		name   string
		config []string
		env    func(program string) string
		batch  bool
	}{
		{name: "ssh", env: func(p string) string { return "'" + p + "' -i owner-key" }, batch: true},
		{name: "ssh", config: []string{"[core]\n sshCommand = '%s' -i owner-key"}, batch: true},
		{name: "plink", env: func(p string) string { return "'" + p + "' -i owner-key" }, batch: false},
	}
	for _, test := range tests {
		log := filepath.Join(t.TempDir(), "args")
		program := script(t, test.name, log, "", 1)
		var config []string
		for _, c := range test.config {
			config = append(config, strings.ReplaceAll(c, "%s", program))
		}
		repo := newRepo(t, "ssh://example.invalid/repo.git", config...)
		if test.env != nil {
			t.Setenv("GIT_SSH_COMMAND", test.env(program))
		}
		if err := repo.Fetch(context.Background(), "origin"); err == nil {
			t.Errorf("%s: the fetch succeeded", test.name)
		}
		args := read(log)
		if !strings.Contains(args, "-i owner-key") || strings.Contains(args, "BatchMode=yes") != test.batch {
			t.Errorf("%s %v: the program got %q", test.name, test.config, args)
		}
	}
}
