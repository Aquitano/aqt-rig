package git_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Aquitano/aqt-rig/internal/git"
)

func TestMain(m *testing.M) {
	os.Exit(runMain(m)) //nolint:forbidigo // A test binary has no main to return the code to.
}

func runMain(m *testing.M) int {
	dir, err := os.MkdirTemp("", "aqt-rig-git-test-")
	if err != nil {
		panic(err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	global := filepath.Join(dir, "gitconfig")
	text := "[user]\n name = test\n email = test@example.test\n[credential]\n helper =\n[core]\n fsmonitor = false\n fscache = true\n preloadIndex = true\n[gc]\n auto = 0\n[maintenance]\n auto = false\n"
	if err := os.WriteFile(global, []byte(text), 0o644); err != nil {
		panic(err)
	}
	for name, value := range map[string]string{
		"GIT_CONFIG_GLOBAL":   global,
		"GIT_CONFIG_NOSYSTEM": "1",
		"GIT_SSH_COMMAND":     "",
		"GIT_SSH":             "",
	} {
		if err := os.Setenv(name, value); err != nil {
			panic(err)
		}
	}
	return m.Run()
}

// newRepo makes an empty checkout with a git config of its own and the given remote.
func newRepo(t *testing.T, remote string, config ...string) git.Repo {
	t.Helper()
	dir := t.TempDir()
	repo := filepath.Join(dir, "repo")
	for _, args := range [][]string{{"init", "-q", repo}, {"-C", repo, "remote", "add", "origin", remote}} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	if len(config) > 0 {
		cfgPath := filepath.Join(repo, ".git", "config")
		existing, err := os.ReadFile(cfgPath)
		if err != nil {
			t.Fatal(err)
		}
		extra := "\n" + strings.Join(config, "\n") + "\n"
		if err := os.WriteFile(cfgPath, append(existing, extra...), 0o644); err != nil {
			t.Fatal(err)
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
	t.Parallel()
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

func TestACommitInterruptedDuringItsHookLeavesNothingStaged(t *testing.T) {
	t.Parallel()
	repo := newRepo(t, "unused")
	git := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", repo.Dir}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return string(out)
	}
	git("commit", "-q", "--allow-empty", "-m", "base")
	hook := filepath.Join(repo.Dir, ".git", "hooks", "pre-commit")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\nsleep 1\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo.Dir, "SKILL.md"), []byte("edited\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if _, err := repo.Commit(ctx, "sync", "SKILL.md"); err == nil {
		t.Fatal("a commit whose hook failed succeeded")
	}
	if staged := git("diff", "--cached", "--name-only"); staged != "" {
		t.Errorf("staged after the interrupted commit: %q", staged)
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
		} else {
			t.Setenv("GIT_SSH_COMMAND", "")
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

// InProgress names each operation by the file git leaves in its folder while it is under way.
func TestInProgressNamesEachOperationByItsMarker(t *testing.T) {
	t.Parallel()
	r := newRepo(t, "https://example.test/repo.git")
	ctx := context.Background()
	if op, err := r.InProgress(ctx); err != nil || op != git.NoOperation {
		t.Fatalf("a clean repo: %q, %v", op, err)
	}
	for marker, want := range map[string]git.Operation{
		"MERGE_HEAD": git.Merge, "rebase-merge": git.Rebase, "rebase-apply": git.Rebase,
		"CHERRY_PICK_HEAD": git.CherryPick, "REVERT_HEAD": git.Revert,
	} {
		path := filepath.Join(r.Dir, ".git", marker)
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if op, err := r.InProgress(ctx); err != nil || op != want {
			t.Errorf("with %s: %q, %v; want %q", marker, op, err, want)
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
}

func TestReadAtSkipsAMissingPathWithASpaceAndReadsTheRest(t *testing.T) {
	t.Parallel()
	repo := newRepo(t, "unused")
	if err := os.WriteFile(filepath.Join(repo.Dir, "rig.ts"), []byte("export {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "-A"}, {"commit", "-q", "--no-gpg-sign", "-m", "base"}} {
		if out, err := exec.Command("git", append([]string{"-C", repo.Dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	files, err := repo.ReadAt(context.Background(), "HEAD", []string{"my module.ts", "a\nb", "rig.ts"})
	if err != nil || len(files) != 1 || string(files["rig.ts"]) != "export {}\n" {
		t.Errorf("ReadAt = %q, %v; want rig.ts alone", files, err)
	}
}

func TestInIndexReportsAnIndexItCannotRead(t *testing.T) {
	t.Parallel()
	repo := newRepo(t, "unused")
	if in, err := repo.InIndex(context.Background(), "a"); in || err != nil {
		t.Errorf("InIndex of a path the index lacks = %v, %v; want false, nil", in, err)
	}
	if err := os.WriteFile(filepath.Join(repo.Dir, ".git", "index"), []byte("garbage\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if in, err := repo.InIndex(context.Background(), "a"); err == nil {
		t.Errorf("InIndex of a broken index = %v, nil; want an error", in)
	}
}

// Git reads a path from standard input differently when it starts with a quote, ends in a
// carriage return or holds a line break: each must still name its own file.
func TestDeparturesComparesAFileWhoseNameGitWouldReadDifferently(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("Windows allows none of these names")
	}
	names := []string{"plain", `"plain"`, "plain\r", "pla\nin", ` plain `, `pl\ain`, "plä-in"}
	repo := newRepo(t, "")
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(repo.Dir, name), []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"add", "-A"}, {"commit", "-q", "--no-gpg-sign", "-m", "odd names"}} {
		if out, err := exec.Command("git", append([]string{"-C", repo.Dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	if departed, err := repo.Departures(context.Background(), names); err != nil || len(departed) != 0 {
		t.Fatalf("a clean checkout: %v, %v", departed, err)
	}
	for _, name := range names[1:] {
		path := filepath.Join(repo.Dir, name)
		if err := os.WriteFile(path, []byte("changed\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		departed, err := repo.Departures(context.Background(), names)
		if err != nil || len(departed) != 1 || departed[0].File != name {
			t.Errorf("with %q changed: %v, %v", name, departed, err)
		}
		if err := os.WriteFile(path, []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// A file HEAD holds whose folder is now a file is not on disk, like one that was deleted.
func TestDeparturesNamesAFileWhoseFolderIsNowAFile(t *testing.T) {
	t.Parallel()
	repo := newRepo(t, "")
	if err := os.MkdirAll(filepath.Join(repo.Dir, "opt"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo.Dir, "opt", "optional.ts"), []byte("export {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "-A"}, {"commit", "-q", "--no-gpg-sign", "-m", "optional"}} {
		if out, err := exec.Command("git", append([]string{"-C", repo.Dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	if err := os.RemoveAll(filepath.Join(repo.Dir, "opt")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo.Dir, "opt"), []byte("a file now\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	departed, err := repo.Departures(context.Background(), []string{"opt/optional.ts"})
	if err != nil || len(departed) != 1 || departed[0].File != "opt/optional.ts" || departed[0].How != git.NotAsHead {
		t.Errorf("departed = %v, %v; want opt/optional.ts as not as HEAD", departed, err)
	}
}

// A folder input may hold more files than one command line takes.
func TestDeparturesComparesAFolderOfManyFiles(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("the long paths that fill a command line here are longer than Windows allows a path to be")
	}
	repo := newRepo(t, "")
	folder := filepath.Join(repo.Dir, "conf", strings.Repeat("d", 120))
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := range 9000 {
		name := filepath.Join(folder, strings.Repeat("f", 120)+"-"+strconv.Itoa(i))
		if err := os.WriteFile(name, []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"add", "-A"}, {"commit", "-q", "-m", "many files"}} {
		if out, err := exec.Command("git", append([]string{"-C", repo.Dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	departed, err := repo.Departures(context.Background(), []string{"conf"})
	if err != nil || len(departed) != 0 {
		t.Fatalf("a clean folder of 9,000 files: %d departed, %v", len(departed), err)
	}
}

// git check-ignore refuses a path inside a submodule, so a folder input that holds a populated
// one must still hold back, and still name the rule of a file beside it that git ignores.
func TestDeparturesNamesAFileInASubmoduleAndTheRuleOfAnIgnoredOne(t *testing.T) {
	t.Parallel()
	sub := newRepo(t, "")
	repo := newRepo(t, "")
	gitIn := func(dir string, args ...string) {
		t.Helper()
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	if err := os.WriteFile(filepath.Join(sub.Dir, "tool"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(sub.Dir, "add", "-A")
	gitIn(sub.Dir, "commit", "-q", "--no-gpg-sign", "-m", "tool")
	if err := os.WriteFile(filepath.Join(repo.Dir, ".gitignore"), []byte("*.log\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(repo.Dir, "-c", "protocol.file.allow=always", "submodule", "add", "-q", sub.Dir, "vendor/sub")
	gitIn(repo.Dir, "add", "-A")
	gitIn(repo.Dir, "commit", "-q", "--no-gpg-sign", "-m", "vendor")
	if err := os.WriteFile(filepath.Join(repo.Dir, "vendor", "build.log"), []byte("built\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	departed, err := repo.Departures(context.Background(), []string{"vendor"})
	if err != nil {
		t.Fatal(err)
	}
	var log, tool *git.Departed
	for i, d := range departed {
		switch d.File {
		case "vendor/build.log":
			log = &departed[i]
		case "vendor/sub/tool":
			tool = &departed[i]
		}
	}
	if log == nil || log.IgnoredBy == nil || log.IgnoredBy.String() != ".gitignore:1 (*.log)" {
		t.Errorf("departed = %+v; want vendor/build.log ignored by .gitignore:1 (*.log)", departed)
	}
	if tool == nil || tool.How != git.NotInHead || tool.IgnoredBy != nil {
		t.Errorf("departed = %+v; want vendor/sub/tool not in HEAD, with no rule", departed)
	}
}

func TestReadFilesAtAndResolveAndReadFileHandleRegularLinksAndMissing(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := newRepo(t, "")
	gitIn := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", repo.Dir}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	if err := os.WriteFile(filepath.Join(repo.Dir, "rig.yaml"), []byte("pin: v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	targetBlob := gitIn("hash-object", "-w", "--stdin")
	gitIn("add", "rig.yaml")
	gitIn("update-index", "--add", "--cacheinfo", "120000,"+targetBlob+",link.yaml")
	gitIn("commit", "-q", "--no-gpg-sign", "-m", "files")
	head, err := repo.Resolve(ctx, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	tree := gitIn("rev-parse", "HEAD^{tree}")

	for _, rev := range []string{head, tree} {
		files, err := repo.ReadFilesAt(ctx, rev, []string{"rig.yaml", "link.yaml", "missing.yaml"})
		if err != nil {
			t.Fatalf("ReadFilesAt(%s): %v", rev, err)
		}
		if string(files["rig.yaml"]) != "pin: v1\n" {
			t.Errorf("rig.yaml at %s = %q, want %q", rev, files["rig.yaml"], "pin: v1\n")
		}
		if _, ok := files["link.yaml"]; ok {
			t.Errorf("link.yaml at %s was read as a regular file", rev)
		}
		if _, ok := files["missing.yaml"]; ok {
			t.Errorf("missing.yaml at %s was returned", rev)
		}
	}

	oid, data, checked, err := repo.ResolveAndReadFile(ctx, "HEAD", head, "rig.yaml")
	if err != nil || oid != head || !checked || string(data) != "pin: v1\n" {
		t.Errorf("ResolveAndReadFile(rig.yaml) = (%q, %q, %v, %v), want (%q, %q, true, nil)", oid, data, checked, err, head, "pin: v1\n")
	}
	oid, data, checked, err = repo.ResolveAndReadFile(ctx, "HEAD", head, "link.yaml")
	if err != nil || oid != head || !checked || len(data) != 0 {
		t.Errorf("ResolveAndReadFile(link.yaml) = (%q, %q, %v, %v), want (%q, empty, true, nil)", oid, data, checked, err, head)
	}
	if ahead, behind, err := repo.AheadBehind(ctx, head, head); err != nil || ahead != 0 || behind != 0 {
		t.Errorf("AheadBehind(head, head) = (%d, %d, %v), want (0, 0, nil)", ahead, behind, err)
	}
}

func TestSyncReadyCoversNormalDetachedInProgressAndLocalOnly(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	base := t.TempDir()
	remote := filepath.Join(base, "remote.git")
	clone := filepath.Join(base, "clone")
	gitRun := func(dir string, args ...string) {
		t.Helper()
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	gitRun(base, "init", "-q", "--bare", "--initial-branch=main", remote)
	gitRun(base, "clone", "-q", remote, clone)
	gitRun(clone, "config", "user.name", "t")
	gitRun(clone, "config", "user.email", "t@example.test")
	if err := os.WriteFile(filepath.Join(clone, "rig.yaml"), []byte("sync:\n  branch: main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(clone, "add", "-A")
	gitRun(clone, "commit", "-q", "--no-gpg-sign", "-m", "init")
	gitRun(clone, "push", "-q", "-u", "origin", "main")

	repo := git.Repo{Dir: clone}
	st, err := repo.SyncReady(ctx, "main")
	if err != nil {
		t.Fatal(err)
	}
	if st.Operation != git.NoOperation || st.Branch != "main" || st.Head == "" || !st.HasUpstream ||
		st.Upstream.Remote != "origin" || st.Upstream.Tracking != "refs/remotes/origin/main" || st.HooksDir == "" || st.CommonDir == "" {
		t.Errorf("SyncReady(main) = %+v", st)
	}

	mergeHead := filepath.Join(clone, ".git", "MERGE_HEAD")
	if err := os.WriteFile(mergeHead, []byte(st.Head+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if opSt, err := repo.SyncReady(ctx, "main"); err != nil || opSt.Operation != git.Merge {
		t.Errorf("SyncReady with MERGE_HEAD = (%+v, %v), want merge", opSt, err)
	}
	if err := os.Remove(mergeHead); err != nil {
		t.Fatal(err)
	}

	gitRun(clone, "checkout", "-q", "--detach", "HEAD")
	if detSt, err := repo.SyncReady(ctx, "main"); err != nil || detSt.Branch != "" {
		t.Errorf("SyncReady(detached) = (%+v, %v), want empty branch", detSt, err)
	}

	localDir := filepath.Join(t.TempDir(), "local")
	if err := git.Init(ctx, localDir, "main"); err != nil {
		t.Fatal(err)
	}
	local := git.Repo{Dir: localDir}
	if locSt, err := local.SyncReady(ctx, "main"); err != nil || locSt.Branch != "main" || locSt.HasUpstream {
		t.Errorf("SyncReady(local) = (%+v, %v), want main without upstream", locSt, err)
	}
}
