package git_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Aquitano/aqt-rig/internal/git"
	"github.com/Aquitano/aqt-rig/internal/rigtest"
)

func TestMain(m *testing.M) {
	os.Exit(rigtest.Run(m, "")) //nolint:forbidigo // A test binary has no main to return the code to.
}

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

// gitIn runs git in dir and returns what it printed.
func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
	return string(out)
}

// commitAll commits everything in the working tree of dir.
func commitAll(t *testing.T, dir, message string) {
	t.Helper()
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-q", "--no-gpg-sign", "-m", message)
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

func TestACommitInterruptedDuringItsHookLeavesNothingStaged(t *testing.T) {
	repo := newRepo(t, "unused")
	gitIn(t, repo.Dir, "commit", "-q", "--allow-empty", "-m", "base")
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
	if staged := gitIn(t, repo.Dir, "diff", "--cached", "--name-only"); staged != "" {
		t.Errorf("staged after the interrupted commit: %q", staged)
	}
}

// git commit-tree signs only with -S, whatever commit.gpgSign says, so CommitFiles signs as
// SignsCommits reads the setting, and a signature that fails fails the commit.
func TestCommitFilesSignsAsCommitGpgSignSaysAndNeverFallsBackToUnsigned(t *testing.T) {
	ctx := context.Background()
	files := map[string][]byte{"preferences/a.json": []byte("{}\n")}
	for _, c := range []struct {
		config string
		signs  bool
		format string
	}{
		{"", false, ""},
		{"[commit]\n gpgSign = false\n[gpg]\n format = ssh", false, ""},
		{"[commit]\n gpgSign = yes", true, "openpgp"},
		{"[commit]\n gpgSign = yes\n[gpg]\n format = ssh", true, "ssh"},
	} {
		repo := newRepo(t, "unused", c.config, "[gpg]\n program = false")
		gitIn(t, repo.Dir, "commit", "-q", "--no-gpg-sign", "--allow-empty", "-m", "base")
		head := strings.TrimSpace(gitIn(t, repo.Dir, "rev-parse", "HEAD"))
		if signs, err := repo.SignsCommits(ctx); err != nil || signs != c.signs {
			t.Errorf("%q: SignsCommits = %v, %v", c.config, signs, err)
		}
		if format, err := repo.SigningFormat(ctx); err != nil || format != c.format {
			t.Errorf("%q: SigningFormat = %q, %v", c.config, format, err)
		}
		if _, err := repo.CommitFiles(ctx, head, "share", files, git.Unsigned); err != nil {
			t.Errorf("%q: an unsigned commit: %v", c.config, err)
		}
		if commit, err := repo.CommitFiles(ctx, head, "share", files, git.SignQuietly); !errors.Is(err, git.ErrNotSigned) || commit != "" {
			t.Errorf("%q: a commit whose signature fails: %q, %v", c.config, commit, err)
		}
	}
	repo := newRepo(t, "unused", "[commit]\n gpgSign = maybe")
	if _, err := repo.SignsCommits(ctx); err == nil {
		t.Error("commit.gpgSign = maybe read as a boolean")
	}
	repo = newRepo(t, "unused", "[commit]\n gpgSign = true\n[gpg]\n format =")
	if format, err := repo.SigningFormat(ctx); err == nil {
		t.Errorf("an empty gpg.format read as %q", format)
	}
}

// A sync someone started at a terminal signs as git config says: ssh-keygen may ask for the
// passphrase of the key or use the agent. The timer's quiet signing reaches neither, so a key
// that needs one fails to sign.
func TestOnlySigningAtTheTerminalAsksForThePassphraseOrUsesTheAgent(t *testing.T) {
	keygen, err := exec.LookPath("ssh-keygen")
	if err != nil || runtime.GOOS == "windows" {
		t.Skip("needs ssh-keygen, ssh-agent and a shell script as askpass")
	}
	dir := t.TempDir()
	withPassphrase, inAgent, askpass := filepath.Join(dir, "passphrase"), filepath.Join(dir, "agent"), filepath.Join(dir, "askpass")
	for _, key := range []string{withPassphrase, inAgent} {
		if out, err := exec.Command(keygen, "-q", "-t", "ed25519", "-N", "secret", "-C", "test", "-f", key).CombinedOutput(); err != nil {
			t.Fatalf("ssh-keygen: %v: %s", err, out)
		}
	}
	if err := os.WriteFile(askpass, []byte("#!/bin/sh\necho secret\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SSH_ASKPASS", askpass)
	t.Setenv("SSH_ASKPASS_REQUIRE", "force")
	t.Setenv("SSH_AUTH_SOCK", startAgent(t))
	if out, err := exec.Command("ssh-add", "-q", inAgent).CombinedOutput(); err != nil {
		t.Fatalf("ssh-add: %v: %s", err, out)
	}
	if err := os.Remove(inAgent); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	files := map[string][]byte{"preferences/a.json": []byte("{}\n")}
	for _, key := range []string{withPassphrase, inAgent + ".pub"} {
		repo := newRepo(t, "unused", "[commit]\n gpgSign = true\n[gpg]\n format = ssh\n[user]\n signingKey = "+key)
		gitIn(t, repo.Dir, "commit", "-q", "--no-gpg-sign", "--allow-empty", "-m", "base")
		head := strings.TrimSpace(gitIn(t, repo.Dir, "rev-parse", "HEAD"))
		if commit, err := repo.CommitFiles(ctx, head, "share", files, git.SignQuietly); !errors.Is(err, git.ErrNotSigned) {
			t.Errorf("%s: signing quietly reached the passphrase or the agent: %q, %v", filepath.Base(key), commit, err)
		}
		commit, err := repo.CommitFiles(ctx, head, "share", files, git.SignAtTerminal)
		if err != nil {
			t.Fatalf("%s: signing at the terminal: %v", filepath.Base(key), err)
		}
		if body := gitIn(t, repo.Dir, "cat-file", "commit", commit); !strings.Contains(body, "BEGIN SSH SIGNATURE") {
			t.Errorf("%s: not signed:\n%s", filepath.Base(key), body)
		}
	}
}

// startAgent starts an ssh-agent that the test stops, and returns its socket.
func startAgent(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "agent") //nolint:usetesting // A socket path has a length limit, and t.TempDir puts the test name in it.
	if err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(dir, "s")
	out, err := exec.Command("ssh-agent", "-s", "-a", socket).CombinedOutput()
	if err != nil {
		t.Skipf("ssh-agent: %v: %s", err, out)
	}
	_, rest, _ := strings.Cut(string(out), "SSH_AGENT_PID=")
	pid, _, _ := strings.Cut(rest, ";")
	t.Cleanup(func() {
		stop := exec.Command("ssh-agent", "-k")
		stop.Env = append(os.Environ(), "SSH_AGENT_PID="+pid, "SSH_AUTH_SOCK="+socket)
		_ = stop.Run()
		_ = os.RemoveAll(dir)
	})
	return socket
}

// Only git's own ssh-keygen, with no gpg.ssh.program and no key command, signs where nothing can
// ask for a passphrase: gpg asks through gpg-agent, and a program gpg.ssh.program names, even by
// the name ssh-keygen, may be a wrapper with a window of its own.
func TestOnlySSHKeygenSignsWithoutPrompt(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		format, config string
		quiet          bool
	}{
		{"ssh", "", runtime.GOOS != "windows"},
		{"ssh", "[gpg \"ssh\"]\n program = /usr/bin/ssh-keygen", false},
		{"ssh", "[gpg \"ssh\"]\n program = op-ssh-sign", false},
		{"ssh", "[gpg \"ssh\"]\n defaultKeyCommand = ssh-add -L", false},
		{"openpgp", "", false},
		{"x509", "", false},
	} {
		repo := newRepo(t, "unused", c.config)
		if quiet, err := repo.SignsWithoutPrompt(ctx, c.format); err != nil || quiet != c.quiet {
			t.Errorf("%s %q: SignsWithoutPrompt = %v, %v", c.format, c.config, quiet, err)
		}
	}
}

func TestIncomingCountsNoOpenPGPSignatureBesideAnSSHHeader(t *testing.T) {
	gpg := script(t, "gpg", filepath.Join(t.TempDir(), "gpg.log"), "[GNUPG:] GOODSIG 0123456789ABCDEF someone\\n[GNUPG:] TRUST_ULTIMATE\\n", 0)
	repo := newRepo(t, "unused", "[gpg]\n program = "+gpg)
	commitFile := filepath.Join(repo.Dir, "commit")
	if err := os.WriteFile(filepath.Join(repo.Dir, "file"), []byte("text\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	commitAll(t, repo.Dir, "base")
	base := strings.TrimSpace(gitIn(t, repo.Dir, "rev-parse", "HEAD"))
	tree := strings.TrimSpace(gitIn(t, repo.Dir, "rev-parse", "HEAD^{tree}"))
	const (
		openPGP = "gpgsig -----BEGIN PGP SIGNATURE-----\n \n AAAA\n -----END PGP SIGNATURE-----\n"
		fakeSSH = "gpgsig-sha256 -----BEGIN SSH SIGNATURE-----\n AAAA\n -----END SSH SIGNATURE-----\n"
	)
	for _, headers := range []string{openPGP, fakeSSH + openPGP, openPGP + fakeSSH} {
		object := "tree " + tree + "\nparent " + base + "\nauthor a <a@example.test> 1700000000 +0000\ncommitter a <a@example.test> 1700000000 +0000\n" + headers + "\nforged\n"
		if err := os.WriteFile(commitFile, []byte(object), 0o644); err != nil {
			t.Fatal(err)
		}
		forged := strings.TrimSpace(gitIn(t, repo.Dir, "hash-object", "-t", "commit", "-w", "--no-filters", commitFile))
		if verdict := strings.TrimSpace(gitIn(t, repo.Dir, "log", "-1", "--format=%G?", forged)); verdict != "G" {
			t.Fatalf("git calls the signature %q, and the test needs one it calls good", verdict)
		}
		incoming, err := repo.Incoming(context.Background(), base, forged, commitFile, "ssh-keygen")
		if err != nil || len(incoming) != 1 || incoming[0].Signed {
			t.Errorf("with the headers %q: %+v %v", headers, incoming, err)
		}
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

// Checkout names each operation by the file git leaves in its folder while it is under way, and
// the branch before its first commit, which has no HEAD commit yet.
func TestCheckoutNamesEachOperationByItsMarker(t *testing.T) {
	r := newRepo(t, "https://example.test/repo.git")
	ctx := context.Background()
	if c, err := r.Checkout(ctx); err != nil || c.Operation != git.NoOperation || c.Branch == "" || c.Head != "" {
		t.Fatalf("a repo before its first commit: %+v, %v", c, err)
	}
	gitIn(t, r.Dir, "commit", "-q", "--allow-empty", "-m", "base")
	if c, err := r.Checkout(ctx); err != nil || c.Head != git.Head(ctx, r.Dir) || c.Head == "" {
		t.Fatalf("after the first commit: %+v, %v", c, err)
	}
	for marker, want := range map[string]git.Operation{
		"MERGE_HEAD": git.Merge, "rebase-merge": git.Rebase, "rebase-apply": git.Rebase,
		"CHERRY_PICK_HEAD": git.CherryPick, "REVERT_HEAD": git.Revert,
	} {
		path := filepath.Join(r.Dir, ".git", marker)
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if c, err := r.Checkout(ctx); err != nil || c.Operation != want {
			t.Errorf("with %s: %q, %v; want %q", marker, c.Operation, err, want)
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
}

// A checkout whose folder ends in a space or a carriage return, or holds a line break, is still the
// top of its own working tree; a folder inside a checkout with an empty .git, and a bare repo, are not.
func TestCheckoutTellsItsOwnWorkingTreeFromOneAroundIt(t *testing.T) {
	parent := filepath.Dir(newRepo(t, "unused").Dir)
	names := []string{"plain", " leading"}
	if runtime.GOOS != "windows" {
		names = append(names, "trailing ", "trailing\r", "line\nbreak", "ends\n")
	}
	for _, name := range names {
		dir := filepath.Join(parent, name)
		gitIn(t, parent, "init", "-q", dir)
		if c, err := (git.Repo{Dir: dir}).Checkout(context.Background()); err != nil || !c.Own {
			t.Errorf("checkout %q: %+v, %v", name, c, err)
		}
	}
	nested := filepath.Join(parent, "repo", "nested")
	if err := os.MkdirAll(filepath.Join(nested, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	bare := filepath.Join(parent, "bare.git")
	gitIn(t, parent, "init", "-q", "--bare", bare)
	for _, dir := range []string{nested, bare} {
		if c, err := (git.Repo{Dir: dir}).Checkout(context.Background()); err != nil || c.Own {
			t.Errorf("%s: %+v, %v", dir, c, err)
		}
	}
}

func TestReadAtSkipsAMissingPathWithASpaceAndReadsTheRest(t *testing.T) {
	repo := newRepo(t, "unused")
	if err := os.WriteFile(filepath.Join(repo.Dir, "rig.ts"), []byte("export {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	commitAll(t, repo.Dir, "base")
	files, err := git.ReadAt(repo, context.Background(), "HEAD", []string{"my module.ts", "a\nb", "rig.ts"})
	if err != nil || len(files) != 1 || string(files["rig.ts"]) != "export {}\n" {
		t.Errorf("ReadAt = %q, %v; want rig.ts alone", files, err)
	}
}

func TestInIndexReportsAnIndexItCannotRead(t *testing.T) {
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
	commitAll(t, repo.Dir, "odd names")
	if departed, err := repo.Departures(context.Background(), names, nil); err != nil || len(departed) != 0 {
		t.Fatalf("a clean checkout: %v, %v", departed, err)
	}
	for _, name := range names[1:] {
		path := filepath.Join(repo.Dir, name)
		if err := os.WriteFile(path, []byte("changed\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		departed, err := repo.Departures(context.Background(), names, nil)
		if err != nil || len(departed) != 1 || departed[0].File != name {
			t.Errorf("with %q changed: %v, %v", name, departed, err)
		}
		if err := os.WriteFile(path, []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestWhatWasReadDepartsFromHeadWhateverTheDiskHoldsNow(t *testing.T) {
	t.Parallel()
	for _, format := range []string{"sha1", "sha256"} {
		t.Run(format, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			gitIn(t, root, "init", "-q", "--object-format="+format)
			// The config is a folder of the repository, and a file of that name is above it too.
			for file, contents := range map[string]string{
				".gitattributes": "config/*.ts text eol=lf\n", "rig.ts": "above\n",
				"config/rig.ts": "two\n", "config/empty": "", "config/lib/a.ts": "a\n",
			} {
				path := filepath.Join(root, filepath.FromSlash(file))
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(contents), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			commitAll(t, root, "config")
			for _, c := range []struct {
				file string
				read []byte
				how  git.Departure
			}{
				{"rig.ts", []byte("two\n"), ""},
				{"rig.ts", []byte("two\r\n"), ""},
				{"rig.ts", []byte("one\n"), git.NotAsHead},
				{"rig.ts", nil, git.NotAsHead},
				{"empty", []byte{}, ""},
				{"empty", nil, git.NotAsHead},
				{"lib", nil, git.NotAsHead},
				{"gone.ts", nil, ""},
				{"gone.ts", []byte("draft"), git.NotInHead},
			} {
				var want []git.Departed
				if c.how != "" {
					want = []git.Departed{{File: c.file, How: c.how}}
				}
				got, err := git.Repo{Dir: filepath.Join(root, "config")}.Departures(t.Context(), []string{c.file}, map[string][]byte{c.file: c.read})
				if err != nil || !slices.Equal(got, want) {
					t.Errorf("%s read as %q departs as %v, %v; want %v", c.file, c.read, got, err, want)
				}
			}
		})
	}
}

func TestDeparturesReadsTheConfigFolderInsideACheckout(t *testing.T) {
	repo := newRepo(t, "")
	dir := filepath.Join(repo.Dir, "example")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for file, contents := range map[string]string{
		"rig.ts": "outer\n", "example/rig.ts": "inner\r\n", ".gitattributes": "example/*.ts text eol=lf\n",
	} {
		if err := os.WriteFile(filepath.Join(repo.Dir, file), []byte(contents), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	commitAll(t, repo.Dir, "nested config")
	config := git.Repo{Dir: dir}
	if departed, err := config.Departures(t.Context(), []string{"rig.ts"}, nil); err != nil || len(departed) != 0 {
		t.Fatalf("clean config: %v, %v", departed, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "rig.ts"), []byte("edited\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if departed, err := config.Departures(t.Context(), []string{"rig.ts"}, nil); err != nil || len(departed) != 1 || departed[0].How != git.NotAsHead {
		t.Errorf("edited config: %v, %v", departed, err)
	}
}

// A file HEAD holds whose folder is now a file is not on disk, like one that was deleted.
func TestDeparturesNamesAFileWhoseFolderIsNowAFile(t *testing.T) {
	repo := newRepo(t, "")
	if err := os.MkdirAll(filepath.Join(repo.Dir, "opt"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo.Dir, "opt", "optional.ts"), []byte("export {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	commitAll(t, repo.Dir, "optional")
	if err := os.RemoveAll(filepath.Join(repo.Dir, "opt")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo.Dir, "opt"), []byte("a file now\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	departed, err := repo.Departures(context.Background(), []string{"opt/optional.ts"}, nil)
	if err != nil || len(departed) != 1 || departed[0].File != "opt/optional.ts" || departed[0].How != git.NotAsHead {
		t.Errorf("departed = %v, %v; want opt/optional.ts as not as HEAD", departed, err)
	}
}

// A folder input may hold more files than one command line takes.
func TestDeparturesComparesAFolderOfManyFiles(t *testing.T) {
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
	commitAll(t, repo.Dir, "many files")
	departed, err := repo.Departures(context.Background(), []string{"conf"}, nil)
	if err != nil || len(departed) != 0 {
		t.Fatalf("a clean folder of 9,000 files: %d departed, %v", len(departed), err)
	}
}

// git check-ignore refuses a path inside a submodule, so a folder input that holds a populated
// one must still hold back, and still name the rule of a file beside it that git ignores.
func TestDeparturesNamesAFileInASubmoduleAndTheRuleOfAnIgnoredOne(t *testing.T) {
	sub := newRepo(t, "")
	repo := newRepo(t, "")
	if err := os.WriteFile(filepath.Join(sub.Dir, "tool"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	commitAll(t, sub.Dir, "tool")
	if err := os.WriteFile(filepath.Join(repo.Dir, ".gitignore"), []byte("*.log\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, repo.Dir, "-c", "protocol.file.allow=always", "submodule", "add", "-q", sub.Dir, "vendor/sub")
	commitAll(t, repo.Dir, "vendor")
	if err := os.WriteFile(filepath.Join(repo.Dir, "vendor", "build.log"), []byte("built\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	departed, err := repo.Departures(context.Background(), []string{"vendor"}, nil)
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

func TestARepositoryTheEnvironmentNamesIsLeftAlone(t *testing.T) {
	repo := newRepo(t, "unused")
	other := newRepo(t, "unused")
	if err := os.WriteFile(filepath.Join(repo.Dir, "SKILL.md"), []byte("own\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_DIR", filepath.Join(other.Dir, ".git"))
	t.Setenv("GIT_WORK_TREE", other.Dir)
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "user.name")
	t.Setenv("GIT_CONFIG_VALUE_0", "from the environment")
	ctx := context.Background()
	_, commitErr := repo.Commit(ctx, "sync", "SKILL.md")
	clone := filepath.Join(t.TempDir(), "clone")
	cloneErr := git.Clone(ctx, repo.Dir, clone, nil, io.Discard)
	for _, name := range []string{"GIT_DIR", "GIT_WORK_TREE"} {
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
	}
	if commitErr != nil || cloneErr != nil {
		t.Fatalf("commit: %v, clone: %v", commitErr, cloneErr)
	}
	if got := gitIn(t, clone, "log", "--format=%s by %an", "--", "SKILL.md"); got != "sync by from the environment\n" {
		t.Errorf("the clone of the named repo holds %q, want its commit sync, made with the settings the environment gives", got)
	}
	if refs, files := gitIn(t, other.Dir, "rev-list", "--all"), gitIn(t, other.Dir, "ls-files"); refs != "" || files != "" {
		t.Errorf("git wrote into the repository GIT_DIR named: commits %q, index %q", refs, files)
	}
}

// git reads :(literal,icase).env.local as a file of that name while GIT_LITERAL_PATHSPECS is set.
func TestUnignoredFindsAFileWhileTheEnvironmentMakesPathspecsLiteral(t *testing.T) {
	repo := newRepo(t, "")
	if err := os.WriteFile(filepath.Join(repo.Dir, ".ENV.local"), []byte("A=1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_LITERAL_PATHSPECS", "1")
	found, err := repo.Unignored(context.Background(), []string{".env.local"})
	if err != nil || len(found) != 1 || found[0].Path != ".ENV.local" || found[0].Tracked {
		t.Errorf("Unignored = %+v, %v; want .ENV.local untracked", found, err)
	}
}

func TestAFailedCloneShowsNoLogin(t *testing.T) {
	refuses := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("WWW-Authenticate", `Basic realm="x"`)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer refuses.Close()
	for from, shown := range map[string]string{
		"https://me:s3cret@127.0.0.1:1/x.git":    "https://127.0.0.1:1/x.git",
		"https://s3cret@127.0.0.1:1/x.git":       "https://127.0.0.1:1/x.git",
		"https://me:s3/cret@127.0.0.1:1/x.git":   "https://127.0.0.1:1/x.git",
		"https://me:12/s3cret@127.0.0.1:1/x.git": "https://127.0.0.1:1/x.git",
		"ssh://git:s3cret@127.0.0.1:1/x.git":     "ssh://git@127.0.0.1:1/x.git",
		// git names the login of one the server refuses in a message of its own.
		strings.Replace(refuses.URL, "//", "//s3cret@", 1) + "/x.git": refuses.URL + "/x.git",
	} {
		var progress strings.Builder
		err := git.Clone(t.Context(), from, filepath.Join(t.TempDir(), "x"), nil, &progress)
		if err == nil || strings.Contains(err.Error()+progress.String(), "s3") || !strings.Contains(err.Error(), shown) {
			t.Errorf("%s: %v\nshown while it ran: %s", from, err, progress.String())
		}
	}
	for _, plain := range []string{"git@github.com:me/x.git", "https://github.com/@me/x.git", "/srv/x@y"} {
		if got := git.ShownURL(plain); got != plain {
			t.Errorf("%s is shown as %s", plain, got)
		}
	}
}

// A clone that is cut off leaves nothing where the repo goes, so the next one starts over.
func TestACloneCutOffLeavesNoRepoAndTheNextOneIsWhole(t *testing.T) {
	origin, parent := t.TempDir(), t.TempDir()
	gitIn(t, origin, "init", "-q")
	if err := os.WriteFile(filepath.Join(origin, "rig.yaml"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	commitAll(t, origin, "a")
	dir := filepath.Join(parent, "repo")
	ctx, cancel := context.WithCancel(t.Context())
	var seen error
	err := git.Clone(ctx, origin, dir, nil, onWrite(func() {
		_, seen = os.Lstat(dir)
		cancel()
	}))
	if _, after := os.Lstat(dir); err == nil || !errors.Is(seen, fs.ErrNotExist) || !errors.Is(after, fs.ErrNotExist) {
		t.Fatalf("clone: %v; the repo was there during it: %v, after it: %v", err, seen, after)
	}
	if left, _ := os.ReadDir(parent); len(left) != 0 {
		t.Errorf("the clone left %v", left)
	}
	if err := git.Clone(t.Context(), origin, dir, nil, io.Discard); err != nil {
		t.Fatal(err)
	}
	left, _ := os.ReadDir(parent)
	if _, err := os.Stat(filepath.Join(dir, "rig.yaml")); err != nil || len(left) != 1 {
		t.Errorf("the second clone: %v, and %v beside it", err, left)
	}
}

// A clone removes only what it made itself, whatever is beside the repo under the names it uses. An
// earlier release cloned in .repo.aqt-rig-clone/clone and removed what was there.
func TestACloneRemovesNothingItDidNotMake(t *testing.T) {
	for i := range 4 {
		fails, alone := i%2 == 1, i < 2
		parent, elsewhere := t.TempDir(), t.TempDir()
		source := filepath.Join(parent, ".repo.aqt-rig-clone", "clone")
		link := filepath.Join(parent, ".repo.aqt-rig-clone-1")
		if err := errors.Join(os.MkdirAll(source, 0o700), os.WriteFile(filepath.Join(source, "rig.yaml"), nil, 0o600)); err != nil {
			t.Fatal(err)
		}
		gitIn(t, source, "init", "-q")
		commitAll(t, source, "a")
		mine := []string{filepath.Join(source, "untracked"), filepath.Join(elsewhere, "linked")}
		if !alone {
			mine = append(mine, filepath.Join(parent, ".repo.aqt-rig-clone", "beside"))
		}
		for _, file := range mine {
			if err := os.WriteFile(file, []byte("mine"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Symlink(elsewhere, link); err != nil && runtime.GOOS != "windows" {
			t.Fatal(err)
		}
		from := source
		if fails {
			from = filepath.Join(parent, "missing")
		}
		before, _ := os.ReadDir(parent)
		dir := filepath.Join(parent, "repo")
		if err := git.Clone(t.Context(), from, dir, nil, io.Discard); (err != nil) != fails {
			t.Errorf("clone of %s: %v", from, err)
		}
		if _, err := os.Stat(filepath.Join(dir, "rig.yaml")); (err != nil) != fails {
			t.Errorf("the clone of %s: %v", from, err)
		}
		for _, file := range mine {
			if data, err := os.ReadFile(file); string(data) != "mine" {
				t.Errorf("%s holds %q, %v", file, data, err)
			}
		}
		want := len(before)
		if !fails {
			want++
		}
		if after, _ := os.ReadDir(parent); len(after) != want {
			t.Errorf("the clone left %v, and before there was %v", after, before)
		}
	}
}

// A filter of the owner's runs in the unfinished clone and may write beside it.
func TestAFailedCloneKeepsWhatAFilterWroteBesideIt(t *testing.T) {
	origin, parent := t.TempDir(), t.TempDir()
	gitIn(t, origin, "init", "-q")
	for file, text := range map[string]string{".gitattributes": "rig.yaml filter=x\n", "rig.yaml": "a\n"} {
		if err := os.WriteFile(filepath.Join(origin, file), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	commitAll(t, origin, "a")
	t.Setenv("GIT_CONFIG_COUNT", "2")
	for i, setting := range [][2]string{{"filter.x.required", "true"}, {"filter.x.smudge", "echo mine > ../retained; exit 1"}} {
		t.Setenv(fmt.Sprintf("GIT_CONFIG_KEY_%d", i), setting[0])
		t.Setenv(fmt.Sprintf("GIT_CONFIG_VALUE_%d", i), setting[1])
	}
	if err := git.Clone(t.Context(), origin, filepath.Join(parent, "repo"), nil, io.Discard); err == nil {
		t.Fatal("the clone did not fail")
	}
	kept, _ := filepath.Glob(filepath.Join(parent, ".repo.aqt-rig-clone*", "*"))
	if len(kept) != 1 || filepath.Base(kept[0]) != "retained" {
		t.Errorf("beside the clone is %v, want only retained", kept)
	}
}

// onWrite runs once git prints something.
type onWrite func()

func (f onWrite) Write(p []byte) (int, error) {
	f()
	return len(p), nil
}

// The remote of a repo may hold a login, which sync would put into its reason and the report.
func TestAFailedFetchShowsNoLogin(t *testing.T) {
	refuses := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("WWW-Authenticate", `Basic realm="x"`)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer refuses.Close()
	dir := t.TempDir()
	gitIn(t, dir, "init", "-q")
	gitIn(t, dir, "remote", "add", "origin", strings.Replace(refuses.URL, "//", "//s3cret@", 1)+"/x.git")
	if err := (git.Repo{Dir: dir}).Fetch(t.Context(), "origin"); err == nil || strings.Contains(err.Error(), "s3cret") {
		t.Errorf("Fetch = %v", err)
	}
}

// A hook of the owner's may leave a program running that holds git's output. The clone is whole.
func TestACloneWhoseHookLeavesAProgramRunningIsKept(t *testing.T) {
	origin, hooks := t.TempDir(), t.TempDir()
	gitIn(t, origin, "init", "-q")
	if err := os.WriteFile(filepath.Join(origin, "rig.yaml"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	commitAll(t, origin, "a")
	if err := os.WriteFile(filepath.Join(hooks, "post-checkout"), []byte("#!/bin/sh\ncd /\nsleep 12 &\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "core.hooksPath")
	t.Setenv("GIT_CONFIG_VALUE_0", filepath.ToSlash(hooks))
	dir := filepath.Join(t.TempDir(), "repo")
	if err := git.Clone(t.Context(), origin, dir, nil, io.Discard); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "rig.yaml")); err != nil {
		t.Error(err)
	}
}

// A hook may write down where the clone is, and tells a clone by the first commit it gets. Git 2.54 and
// later also run hooks that a setting names.
func TestTheHookOfACloneSeesTheFolderThatStays(t *testing.T) {
	t.Run("the installed git", func(t *testing.T) { compareCloneHooks(t, false) })
	t.Run("a git without a hook command", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("a shell script cannot stand in for git there")
		}
		compareCloneHooks(t, true)
	})
}

func compareCloneHooks(t *testing.T, isOld bool) {
	t.Helper()
	origin, hooks := t.TempDir(), t.TempDir()
	gitIn(t, origin, "init", "-q")
	if err := os.WriteFile(filepath.Join(origin, "rig.yaml"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	commitAll(t, origin, "a")
	line := `echo "$1 $2 $3 $(git rev-parse HEAD) $(pwd) $GIT_DIR" >> "$GIT_DIR/seen"`
	hook := "#!/bin/sh\n" + line + "\n"
	if err := os.WriteFile(filepath.Join(hooks, "post-checkout"), []byte(hook), 0o755); err != nil {
		t.Fatal(err)
	}
	// A clone itself never writes ORIG_HEAD.
	refuse := "#!/bin/sh\n! grep -q ORIG_HEAD\n"
	if err := os.WriteFile(filepath.Join(hooks, "reference-transaction"), []byte(refuse), 0o755); err != nil {
		t.Fatal(err)
	}
	settings := [][2]string{{"core.hooksPath", filepath.ToSlash(hooks)}, {"hook.named.event", "post-checkout"}, {"hook.named.command", filepath.ToSlash(filepath.Join(hooks, "post-checkout"))}}
	if isOld {
		settings = settings[:1]
		installed, err := exec.LookPath("git")
		if err != nil {
			t.Fatal(err)
		}
		old := "#!/bin/sh\ncase \" $* \" in *' hook '*) exit 1;; esac\nexec '" + installed + "' \"$@\"\n"
		programs := t.TempDir()
		if err := os.WriteFile(filepath.Join(programs, "git"), []byte(old), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", programs+string(os.PathListSeparator)+os.Getenv("PATH"))
	}
	t.Setenv("GIT_CONFIG_COUNT", strconv.Itoa(len(settings)))
	for i, setting := range settings {
		t.Setenv(fmt.Sprintf("GIT_CONFIG_KEY_%d", i), setting[0])
		t.Setenv(fmt.Sprintf("GIT_CONFIG_VALUE_%d", i), setting[1])
	}
	parent := t.TempDir()
	plain, dir := filepath.Join(parent, "one", "repo"), filepath.Join(parent, "two", "repo")
	gitIn(t, parent, "clone", "-q", origin, plain)
	if err := git.Clone(t.Context(), origin, dir, nil, io.Discard); err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile(filepath.Join(plain, ".git", "seen"))
	if err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(filepath.Join(dir, ".git", "seen"))
	if !strings.Contains(string(got), "/two/repo/.git") || strings.Contains(string(got), "/one/repo") {
		t.Errorf("the hook saw %q, not the folder that stays", got)
	}
	// Windows has several ways to write the folder above.
	folder := regexp.MustCompile(`\S*/(?:one|two)/repo`)
	saw := func(seen []byte) string { return folder.ReplaceAllString(string(seen), "REPO") }
	if saw(got) != saw(want) {
		t.Errorf("the hook saw %q, and in a clone by git %q", got, want)
	}
}

// git exits with the code of a post-checkout hook that fails, such as the one of git-lfs where it is
// not installed. The clone is whole, so the next init finds it. One that could not check out is not.
func TestACloneStaysWhenOnlyItsHookFails(t *testing.T) {
	origin, hooks := t.TempDir(), t.TempDir()
	gitIn(t, origin, "init", "-q")
	if err := os.WriteFile(filepath.Join(origin, ".gitattributes"), []byte("rig.yaml filter=x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(origin, "rig.yaml"), []byte("a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	commitAll(t, origin, "a")
	if err := os.WriteFile(filepath.Join(hooks, "post-checkout"), []byte("#!/bin/sh\nexit 2\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		settings [][2]string
		kept     bool
	}{
		"the hook fails":     {[][2]string{{"core.hooksPath", filepath.ToSlash(hooks)}}, true},
		"the checkout fails": {[][2]string{{"filter.x.required", "true"}, {"filter.x.smudge", "exit 1"}}, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("GIT_CONFIG_COUNT", strconv.Itoa(len(c.settings)))
			for i, setting := range c.settings {
				t.Setenv(fmt.Sprintf("GIT_CONFIG_KEY_%d", i), setting[0])
				t.Setenv(fmt.Sprintf("GIT_CONFIG_VALUE_%d", i), setting[1])
			}
			parent := t.TempDir()
			dir := filepath.Join(parent, "repo")
			err := git.Clone(t.Context(), origin, dir, nil, io.Discard)
			_, there := os.Stat(filepath.Join(dir, "rig.yaml"))
			left, _ := os.ReadDir(parent)
			if err == nil || (there == nil) != c.kept || (len(left) == 1) != c.kept {
				t.Errorf("Clone = %v; rig.yaml: %v; left: %v", err, there, left)
			}
		})
	}
}

// A hook may ask a question and wait for the answer while git still runs.
func TestAQuestionAHookAsksIsShownWhileItWaits(t *testing.T) {
	origin, hooks := t.TempDir(), t.TempDir()
	gitIn(t, origin, "init", "-q")
	if err := os.WriteFile(filepath.Join(origin, "rig.yaml"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	commitAll(t, origin, "a")
	answer := filepath.Join(hooks, "answer")
	hook := "#!/bin/sh\nprintf 'Trust this repo?[y/N]'\ni=0\nwhile [ ! -e '" + filepath.ToSlash(answer) + "' ] && [ $i -lt 100 ]; do sleep 0.1; i=$((i+1)); done\n[ -e '" + filepath.ToSlash(answer) + "' ]\n"
	if err := os.WriteFile(filepath.Join(hooks, "post-checkout"), []byte(hook), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "core.hooksPath")
	t.Setenv("GIT_CONFIG_VALUE_0", filepath.ToSlash(hooks))
	var shown strings.Builder
	err := git.Clone(t.Context(), origin, filepath.Join(t.TempDir(), "repo"), nil, writes(func(p []byte) {
		shown.Write(p)
		if strings.Contains(shown.String(), "[y/N]") {
			_ = os.WriteFile(answer, nil, 0o600)
		}
	}))
	if err != nil {
		t.Errorf("%v; shown: %q", err, shown.String())
	}
}

type writes func([]byte)

func (f writes) Write(p []byte) (int, error) {
	f(p)
	return len(p), nil
}
