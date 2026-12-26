package git_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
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
