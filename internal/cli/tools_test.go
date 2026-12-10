package cli_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/cli"
	"github.com/Aquitano/aqt-rig/internal/command"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/rigtest"
	"github.com/Aquitano/aqt-rig/internal/secrets"
)

// setupAnswers says yes to every question and records it.
type setupAnswers struct {
	questions []string
}

func (*setupAnswers) ReadLine(context.Context, string) (string, error) {
	return "", errors.New("unexpected ordinary input prompt")
}

func (p *setupAnswers) Confirm(_ context.Context, question string) (bool, error) {
	p.questions = append(p.questions, question)
	return true, nil
}

func (*setupAnswers) ReadSecret(context.Context, string) (string, error) {
	return "", errors.New("unexpected secret prompt")
}

// serveVarlock builds a fake Varlock that gives GREETING and serves it, packed with tar and gzip
// with the files named in extra, from a test server, with status. The asset carries sum, or the
// archive's own SHA-256 when sum is empty.
// It keeps the fixture independent of any Varlock or mise on the host.
func serveVarlock(f *fixture, status int, sum string, extra ...string) func(*cli.System) {
	t := f.t
	t.Helper()
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	f.env["PATH"] = filepath.Dir(gitPath)
	binary, err := greetingVarlock()
	if err != nil {
		t.Fatalf("build fake Varlock: %v", err)
	}
	var archive bytes.Buffer
	zipped := gzip.NewWriter(&archive)
	packed := tar.NewWriter(zipped)
	if err := packed.WriteHeader(&tar.Header{Name: "./" + filepath.Base(ownVarlock(f)), Mode: 0o755, Size: int64(len(binary)), Typeflag: tar.TypeReg}); err != nil {
		t.Fatal(err)
	}
	if _, err := packed.Write(binary); err != nil {
		t.Fatal(err)
	}
	for _, name := range extra {
		if err := packed.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(name)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := packed.Write([]byte(name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(packed.Close(), zipped.Close()); err != nil {
		t.Fatal(err)
	}
	if sum == "" {
		digest := sha256.Sum256(archive.Bytes())
		sum = hex.EncodeToString(digest[:])
	}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if status == http.StatusFound {
			http.Redirect(w, r, "http://"+r.Host+r.URL.Path, status)
			return
		}
		w.WriteHeader(status)
		_, _ = w.Write(archive.Bytes())
	}))
	t.Cleanup(server.Close)
	return func(sys *cli.System) {
		sys.HTTP = server.Client()
		sys.Downloads = map[secrets.Tool]secrets.Asset{
			secrets.Varlock: {URL: server.URL + "/varlock.tar.gz", SHA256: sum, Size: int64(archive.Len()), Packing: secrets.TarGz},
		}
	}
}

func ownVarlock(f *fixture) string {
	name := "varlock"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return filepath.Join(f.home, ".local", "state", "aqt-rig", "tools", "varlock", secrets.Varlock.Version(), name)
}

const fakeGreeting = `package main
import("fmt"; "os")
func main(){
 if len(os.Args)>1 && os.Args[1]=="--version" { fmt.Println("1.25.0"); return }
 fmt.Println(` + "`" + `{"config":{"GREETING":{"value":"hello","isSensitive":false}}}` + "`" + `)
}
`

func greetingRepo(t *testing.T) *fixture {
	t.Helper()
	f := setup(t)
	f.write(f.repo, secrets.Schema, "# @sensitive=false\nGREETING=\n")
	f.setModule(rigtest.Module{Dir: "base", Files: []rigtest.File{{Target: "~/.greeting", Text: []any{rigtest.Env("GREETING"), "\n"}}}, Link: rigtest.Paths{{"~/.toolrc", "toolrc"}}})
	f.write(f.repo, "base/toolrc", "tool\n")
	f.committed()
	return f
}

func TestInitDownloadsVarlockIntoTheStateFolder(t *testing.T) {
	t.Parallel()
	f := greetingRepo(t)
	helper := "VarlockEnclave.app/Contents/MacOS/varlock-local-encrypt"
	f.configure = serveVarlock(f, http.StatusOK, "", "./"+helper)
	out := f.expect(0, "--repo", f.repo, "init", "--no-timer", "--install-tools=auto")
	if !strings.Contains(out, "installed varlock 1.25.0") || !exists(ownVarlock(f), "") {
		t.Fatalf("init did not install Varlock into the state folder:\n%s", out)
	}
	if !exists(filepath.Dir(ownVarlock(f)), helper) {
		t.Errorf("init did not unpack Varlock's native helper beside it:\n%s", out)
	}
	if got := mustRead(t, filepath.Join(f.home, ".greeting")); got != "hello\n" {
		t.Errorf("~/.greeting = %q, want the value the downloaded Varlock gave", got)
	}
}

// skipWithInstalledVarlock skips a test that needs Varlock missing when one is in a folder the
// tool path holds whatever PATH says.
func skipWithInstalledVarlock(f *fixture) {
	f.t.Helper()
	getenv := func(name string) string { return f.env[name] }
	if _, found := command.Find("varlock", strings.Join(command.ToolDirs(f.home, getenv), string(os.PathListSeparator)), getenv); found {
		f.t.Skip("varlock is in a folder the tool path always holds")
	}
}

func TestToolsDownloadsVarlockAndAppliesNothing(t *testing.T) {
	t.Parallel()
	f := greetingRepo(t)
	f.configure = serveVarlock(f, http.StatusOK, "")
	skipWithInstalledVarlock(f)
	out := f.expect(0, "--repo", f.repo, "tools", "--install-tools=auto")
	if !strings.Contains(out, "installed varlock 1.25.0") || !exists(ownVarlock(f), "") {
		t.Fatalf("tools did not install Varlock into the state folder:\n%s", out)
	}
	if exists(f.home, ".greeting") || exists(f.home, ".toolrc") {
		t.Errorf("tools applied the profile:\n%s", out)
	}
	if machine, err := config.LoadMachine(f.home); err != nil || machine != (config.Machine{}) {
		t.Errorf("tools wrote machine.yaml: %+v, %v", machine, err)
	}
}

// skipWithInstalledTypeScript skips a test that needs the pinned tsc missing when one is in a
// folder the tool path holds whatever PATH says.
func skipWithInstalledTypeScript(f *fixture) {
	f.t.Helper()
	getenv := func(name string) string { return f.env[name] }
	if _, found := command.Find("tsc", strings.Join(command.ToolDirs(f.home, getenv), string(os.PathListSeparator)), getenv); found {
		f.t.Skip("tsc is in a folder the tool path always holds")
	}
}

// A repo with tsconfig.json needs the tsc that validate checks the types with.
func TestToolsNamesTheMissingTypeScriptOfARepoWithATSConfig(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.write(f.repo, "tsconfig.json", "{}\n")
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	f.env["PATH"] = filepath.Dir(gitPath)
	skipWithInstalledTypeScript(f)
	f.configure = func(sys *cli.System) {
		sys.Downloads = map[secrets.Tool]secrets.Asset{secrets.TypeScript: {URL: "https://example.test/typescript.tgz", Size: 1e7}}
	}
	if out := f.expect(1, "--repo", f.repo, "tools", "--install-tools=never"); !strings.Contains(out, secrets.TypeScript.String()+" not found") {
		t.Errorf("tools did not name the missing TypeScript:\n%s", out)
	}
}

func TestToolsSaysSoWhenTheRepoNeedsNoDownload(t *testing.T) {
	t.Parallel()
	f := setup(t)
	if out := f.expect(0, "--repo", f.repo, "tools", "--install-tools=never"); !strings.Contains(out, "this machine has every tool the repo needs") {
		t.Errorf("tools did not say that nothing is missing:\n%s", out)
	}
}

// never names what is missing and fails, so a script can tell that the tools are not there.
func TestToolsNeverNamesTheMissingToolAndFails(t *testing.T) {
	t.Parallel()
	f := greetingRepo(t)
	f.configure = serveVarlock(f, http.StatusOK, "")
	skipWithInstalledVarlock(f)
	out := f.expect(1, "--repo", f.repo, "tools", "--install-tools=never")
	if !strings.Contains(out, "varlock 1.25.0 not found; run this tools command again with --install-tools=auto to download") || exists(ownVarlock(f), "") {
		t.Errorf("tools --install-tools=never did not just name the missing Varlock:\n%s", out)
	}
}

// A checkout whose commit git cannot read may have extensions, so tools fails instead of saying
// nothing is missing. Each case returns the config folder tools runs on.
func TestToolsFailsWhenGitCannotReadTheCheckout(t *testing.T) {
	t.Parallel()
	for name, breakIt := range map[string]func(*fixture) string{
		"the branch's commit is missing": func(f *fixture) string {
			commit := gitOutput(f, f.repo, "rev-parse", "HEAD")
			if err := os.Remove(filepath.Join(f.repo, ".git", "objects", commit[:2], commit[2:])); err != nil {
				f.t.Fatal(err)
			}
			return f.repo
		},
		"the branch's ref is broken": func(f *fixture) string {
			f.write(filepath.Join(f.repo, ".git", "refs", "heads"), "main", strings.Repeat("0", 40)+"\n")
			return f.repo
		},
		"an empty .git inside a checkout with an extension": func(f *fixture) string {
			inner := filepath.Join(f.repo, "inner")
			f.write(inner, "rig.yaml", "")
			if err := os.Mkdir(filepath.Join(inner, ".git"), 0o755); err != nil {
				f.t.Fatal(err)
			}
			return inner
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := setup(t)
			f.write(f.repo, "extensions/notify/index.ts", "// committed\n")
			f.committed()
			repo := breakIt(f)
			out := f.expect(1, "--repo", repo, "tools", "--install-tools=never")
			if strings.Contains(out, "every tool the repo needs") || !strings.Contains(f.err.String(), "read the commit") {
				t.Errorf("tools did not report the unreadable checkout:\n%s%s", out, f.err.String())
			}
		})
	}
}

// Reading the commit of a treeless partial clone fetches nothing, and fails as the trees are not
// there.
func TestToolsFetchesNothingIntoAPartialClone(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.write(f.repo, "extensions/notify/index.ts", "// committed\n")
	f.committed()
	if version := gitOutput(f, f.repo, "version"); !gitAtLeast(version, 2, 44) {
		t.Skipf("%s has no GIT_NO_LAZY_FETCH", version)
	}
	f.git(f.repo, "config", "uploadpack.allowFilter", "true")
	f.git(f.repo, "config", "uploadpack.allowAnySHA1InWant", "true")
	clone := filepath.Join(t.TempDir(), "clone")
	f.git(f.repo, "clone", "-q", "--no-checkout", "--filter=tree:0", "file://"+filepath.ToSlash(f.repo), clone)
	f.write(clone, "rig.yaml", "")
	packs := func() []string {
		found, err := filepath.Glob(filepath.Join(clone, ".git", "objects", "pack", "*.pack"))
		if err != nil {
			t.Fatal(err)
		}
		return found
	}
	before := packs()
	f.expect(1, "--repo", clone, "tools", "--install-tools=never")
	if after := packs(); len(after) != len(before) || !strings.Contains(f.err.String(), "read the commit") {
		t.Errorf("packs %v became %v; stderr: %s", before, after, f.err.String())
	}
}

// HEAD is read by the exact name of its branch, so a tag named like a branch with no commit yet
// does not stand in for it.
func TestToolsReadsHeadByItsExactBranch(t *testing.T) {
	t.Parallel()
	f := extensionRepo(t, oldNodeSh, oldNodeCmd)
	offerNode(f)
	f.git(f.repo, "update-ref", "refs/tags/refs/heads/future", "HEAD")
	f.git(f.repo, "symbolic-ref", "HEAD", "refs/heads/future")
	if out := f.expect(0, "--repo", f.repo, "tools", "--install-tools=never"); !strings.Contains(out, "every tool the repo needs") {
		t.Errorf("tools read the tag for a branch with no commit:\n%s", out)
	}
}

// The checkout's own git dir wins over GIT_COMMON_DIR in the environment, which would read
// another checkout's branches and objects.
func TestToolsIgnoresAGitCommonDirFromTheEnvironment(t *testing.T) {
	f := extensionRepo(t, oldNodeSh, oldNodeCmd)
	offerNode(f)
	other := t.TempDir()
	f.git(other, "init", "-q", "-b", "main")
	f.git(other, "commit", "-q", "--allow-empty", "-m", "no extension")
	t.Setenv("GIT_COMMON_DIR", filepath.Join(other, ".git"))
	if out := f.expect(1, "--repo", f.repo, "tools", "--install-tools=never"); !strings.Contains(out, secrets.Node.String()+" not found") {
		t.Errorf("tools did not read the checkout's own extension:\n%s%s", out, f.err.String())
	}
}

// Git's trace output on standard error does not make a healthy branch look broken.
func TestToolsReadsAHealthyCheckoutUnderGitTrace(t *testing.T) {
	f := extensionRepo(t, oldNodeSh, oldNodeCmd)
	offerNode(f)
	t.Setenv("GIT_TRACE", "1")
	if out := f.expect(1, "--repo", f.repo, "tools", "--install-tools=never"); !strings.Contains(out, secrets.Node.String()+" not found") {
		t.Errorf("tools did not read the checkout's extension under GIT_TRACE:\n%s%s", out, f.err.String())
	}
}

// A git before 2.43, which has no show-ref --exists, still tells a broken branch ref from a branch
// with no commit yet.
func TestToolsTellsABrokenRefFromAnUnbornBranchWithoutShowRefExists(t *testing.T) {
	for name, tt := range map[string]struct {
		breakIt func(*fixture)
		code    int
		want    string
	}{
		"a broken ref": {func(f *fixture) {
			f.write(filepath.Join(f.repo, ".git", "refs", "heads"), "main", strings.Repeat("0", 40)+"\n")
		}, 1, "read the commit"},
		"a branch with no commit yet": {func(f *fixture) {
			f.git(f.repo, "symbolic-ref", "HEAD", "refs/heads/future")
		}, 0, "every tool the repo needs"},
	} {
		t.Run(name, func(t *testing.T) {
			f := extensionRepo(t, oldNodeSh, oldNodeCmd)
			offerNode(f)
			tt.breakIt(f)
			withoutShowRefExists(t)
			out := f.expect(tt.code, "--repo", f.repo, "tools", "--install-tools=never")
			if !strings.Contains(out+f.err.String(), tt.want) {
				t.Errorf("no %q in:\n%s%s", tt.want, out, f.err.String())
			}
		})
	}
}

// withoutShowRefExists puts a git first on PATH that refuses show-ref --exists as git before 2.43
// does, and passes everything else to the real git.
func withoutShowRefExists(t *testing.T) {
	t.Helper()
	binary, err := gitWithoutShowRefExists()
	if err != nil {
		t.Fatalf("build the git shim: %v", err)
	}
	shim := filepath.Join(t.TempDir(), "git")
	if runtime.GOOS == "windows" {
		shim += ".exe"
	}
	if err := os.WriteFile(shim, binary, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", filepath.Dir(shim)+string(os.PathListSeparator)+os.Getenv("PATH"))
}

var (
	greetingVarlock         = sync.OnceValues(func() ([]byte, error) { return goBuild(fakeGreeting) })
	gitWithoutShowRefExists = sync.OnceValues(func() ([]byte, error) {
		realGit, err := exec.LookPath("git")
		if err != nil {
			return nil, err
		}
		return goBuild(`package main
import ("errors"; "os"; "os/exec"; "slices")
func main() {
	if slices.Contains(os.Args[1:], "--exists") {
		os.Stderr.WriteString("error: unknown option ` + "`exists'" + `\n")
		os.Exit(129)
	}
	cmd := exec.Command(` + strconv.Quote(realGit) + `, os.Args[1:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	var exit *exec.ExitError
	if err := cmd.Run(); errors.As(err, &exit) {
		os.Exit(exit.ExitCode())
	} else if err != nil {
		os.Exit(1)
	}
}
`)
	})
)

// goBuild compiles source once for the tests that share the program, and gives the program.
func goBuild(source string) ([]byte, error) {
	dir, err := os.MkdirTemp("", "aqt-rig-test-program-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	main := filepath.Join(dir, "main.go")
	if err := os.WriteFile(main, []byte(source), 0o600); err != nil {
		return nil, err
	}
	program := filepath.Join(dir, "program")
	if out, err := exec.Command("go", "build", "-o", program, main).CombinedOutput(); err != nil {
		return nil, fmt.Errorf("go build: %w\n%s", err, out)
	}
	return os.ReadFile(program)
}

// What keeps tools from looking for a node, such as a file where the extensions folder goes, is an
// error, not a missing Node.
func TestToolsReportsWhatKeptItFromLookingForNode(t *testing.T) {
	t.Parallel()
	f := extensionRepo(t, oldNodeSh, oldNodeCmd)
	offerNode(f)
	f.write(filepath.Join(f.home, ".local", "state", "aqt-rig"), "extensions", "a file\n")
	out := f.expect(1, "--repo", f.repo, "tools", "--install-tools=never")
	if strings.Contains(out, secrets.Node.String()+" not found") || !strings.Contains(f.err.String(), "extensions") {
		t.Errorf("tools took the folder error for a missing Node:\n%s%s", out, f.err.String())
	}
}

// git takes a gitdir that starts at the drive's root, as Windows tools write it, and so does tools.
func TestToolsFollowsAGitfileWithADriveRootedGitdir(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "windows" {
		t.Skip("a path rooted at the drive is a Windows path")
	}
	f := extensionRepo(t, oldNodeSh, oldNodeCmd)
	offerNode(f)
	worktree := filepath.Join(t.TempDir(), "worktree")
	f.git(f.repo, "worktree", "add", "-q", worktree)
	gitdir := gitOutput(f, worktree, "rev-parse", "--absolute-git-dir")
	if filepath.VolumeName(gitdir) != filepath.VolumeName(worktree) {
		t.Skip("the worktree and its git dir are on different drives")
	}
	f.write(worktree, ".git", "gitdir: "+filepath.ToSlash(strings.TrimPrefix(gitdir, filepath.VolumeName(gitdir)))+"\n")
	if out := f.expect(1, "--repo", worktree, "tools", "--install-tools=never"); !strings.Contains(out, secrets.Node.String()+" not found") {
		t.Errorf("tools did not read the worktree's extension:\n%s%s", out, f.err.String())
	}
}

// offerNode gives Node a download for this machine, so tools names it when the repo needs it.
func offerNode(f *fixture) {
	f.configure = func(sys *cli.System) {
		sys.Downloads = map[secrets.Tool]secrets.Asset{secrets.Node: {URL: "https://example.test/node.tar.gz", Size: 6e7}}
	}
}

func gitOutput(f *fixture, dir string, args ...string) string {
	f.t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).Output()
	if err != nil {
		f.t.Fatalf("git %v: %v", args, err)
	}
	return strings.TrimSpace(string(out))
}

// gitAtLeast says git version, as git version prints it, is major.minor or later.
func gitAtLeast(version string, major, minor int) bool {
	fields := strings.SplitN(strings.TrimPrefix(version, "git version "), ".", 3)
	if len(fields) < 2 {
		return false
	}
	gotMajor, errMajor := strconv.Atoi(fields[0])
	gotMinor, errMinor := strconv.Atoi(fields[1])
	return errMajor == nil && errMinor == nil && (gotMajor > major || gotMajor == major && gotMinor >= minor)
}

// A config folder without its own .git has no extensions, even inside a checkout that has some.
func TestToolsTakesNoExtensionsFromAParentCheckout(t *testing.T) {
	t.Parallel()
	f := extensionRepo(t, oldNodeSh, oldNodeCmd)
	offerNode(f)
	inner := filepath.Join(f.repo, "inner")
	f.write(inner, "rig.yaml", "")
	if out := f.expect(0, "--repo", inner, "tools", "--install-tools=never"); !strings.Contains(out, "every tool the repo needs") {
		t.Errorf("tools took the parent checkout's extension:\n%s", out)
	}
}

// extensionRepo is a repo with an extension whose tool path has a node in the home folder that
// runs sh, or cmd on Windows, before any node of the machine's.
func extensionRepo(t *testing.T, sh, cmd string) *fixture {
	t.Helper()
	f := setup(t)
	f.write(f.repo, "extensions/notify/index.ts", "// committed\n")
	f.write(f.repo, "mise.toml", "[tools]\nnode = \"26\"\n")
	f.committed()
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	f.env["PATH"] = filepath.Dir(gitPath)
	node, text := filepath.Join(f.home, ".local", "bin", "node"), sh
	if runtime.GOOS == "windows" {
		node, text = node+".cmd", cmd
	}
	f.write(filepath.Dir(node), filepath.Base(node), text)
	if err := os.Chmod(node, 0o755); err != nil {
		t.Fatal(err)
	}
	getenv := func(name string) string { return f.env[name] }
	if first, _ := command.Find("node", command.ToolPath(f.home, getenv), getenv); first != node {
		t.Skipf("the tool path finds %s before the node in the home folder", first)
	}
	return f
}

// serveNode serves program as Node's archive does: in one folder, with links such as bin/npm.
func serveNode(t *testing.T, program string, binary []byte) func(*cli.System) {
	t.Helper()
	top, _, _ := strings.Cut(program, "/")
	var archive bytes.Buffer
	zipped := gzip.NewWriter(&archive)
	packed := tar.NewWriter(zipped)
	for _, header := range []*tar.Header{
		{Name: top + "/", Mode: 0o755, Typeflag: tar.TypeDir},
		{Name: program, Mode: 0o755, Size: int64(len(binary)), Typeflag: tar.TypeReg},
		{Name: top + "/bin/npm", Linkname: "../lib/node_modules/npm/bin/npm-cli.js", Typeflag: tar.TypeSymlink},
	} {
		if err := packed.WriteHeader(header); err != nil {
			t.Fatal(err)
		}
		if header.Typeflag == tar.TypeReg {
			if _, err := packed.Write(binary); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := errors.Join(packed.Close(), zipped.Close()); err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(archive.Bytes())
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(archive.Bytes()) }))
	t.Cleanup(server.Close)
	return func(sys *cli.System) {
		sys.HTTP = server.Client()
		sys.Downloads = map[secrets.Tool]secrets.Asset{
			secrets.Node: {URL: server.URL + "/node.tar.gz", SHA256: hex.EncodeToString(digest[:]), Size: int64(archive.Len()), Packing: secrets.TarGz, Program: program},
		}
	}
}

func pinnedNodeProgram(t *testing.T) string {
	t.Helper()
	program := secrets.Downloads(secrets.HostOS(), runtime.GOARCH)[secrets.Node].Program
	if program == "" {
		t.Skip("aqt-rig pins no Node for this platform")
	}
	return program
}

const oldNodeSh, oldNodeCmd = "#!/bin/sh\necho v20.11.0\n", "@echo v20.11.0\r\n"

// init downloads Node for an extension that no node on the tool path can run, from an archive
// that holds it in one folder, and makes no link.
func TestInitDownloadsNodeForExtensionsFromItsFolderWrappedArchive(t *testing.T) {
	t.Parallel()
	program := pinnedNodeProgram(t)
	f := extensionRepo(t, oldNodeSh, oldNodeCmd)
	dir := t.TempDir()
	f.write(dir, "main.go", "package main\nimport (\"fmt\"; \"os\")\nfunc main() { if len(os.Args) > 1 && os.Args[1] == \"--version\" { fmt.Println(\"v26.14.0\") } }\n")
	built := filepath.Join(dir, "node")
	if out, err := exec.CommandContext(t.Context(), "go", "build", "-o", built, filepath.Join(dir, "main.go")).CombinedOutput(); err != nil {
		t.Fatalf("build fake Node: %v\n%s", err, out)
	}
	f.configure = serveNode(t, program, []byte(mustRead(t, built)))
	out := f.expect(0, "--repo", f.repo, "init", "--no-timer", "--install-tools=auto")
	installed := filepath.Join(f.home, ".local", "state", "aqt-rig", "tools", "node", secrets.Node.Version())
	if !strings.Contains(out, "installed "+secrets.Node.String()) || !exists(installed, program) {
		t.Fatalf("init did not install Node's program from its folder:\n%s", out)
	}
	top, _, _ := strings.Cut(program, "/")
	if _, err := os.Lstat(filepath.Join(installed, top, "bin", "npm")); err == nil {
		t.Error("init made the archive's link")
	}
}

// A downloaded Node that does not start, as on Alpine without libstdc++, is a warning that says
// so, and is not kept as aqt-rig's own.
func TestInitWarnsWhenTheDownloadedNodeDoesNotStart(t *testing.T) {
	t.Parallel()
	program := pinnedNodeProgram(t)
	f := extensionRepo(t, oldNodeSh, oldNodeCmd)
	f.configure = serveNode(t, program, []byte("not a program"))
	out := f.expect(0, "--repo", f.repo, "init", "--no-timer", "--install-tools=auto")
	if strings.Contains(out, "installed "+secrets.Node.String()) || !strings.Contains(out, "install "+secrets.Node.String()+": it does not start") {
		t.Fatalf("init did not warn that Node does not start:\n%s", out)
	}
	if runtime.GOOS == "linux" && !strings.Contains(out, "Node needs libstdc++ and libatomic") {
		t.Errorf("the warning does not name what Node needs on Linux:\n%s", out)
	}
	if exists(filepath.Join(f.home, ".local", "state", "aqt-rig", "tools", "node", secrets.Node.Version()), program) {
		t.Error("init kept a Node that does not start")
	}
}

// Extensions run outside the checkout, so a node that a version manager pins only in the checkout,
// as a repo's mise.toml may, does not run them, and init offers aqt-rig's own.
func TestInitOffersNodeWhenTheToolPathNodeAnswersOnlyInTheCheckout(t *testing.T) {
	t.Parallel()
	f := extensionRepo(t,
		"#!/bin/sh\n[ -f mise.toml ] || exit 1\necho v26.14.0\n",
		"@if not exist mise.toml exit /b 1\r\n@echo v26.14.0\r\n")
	f.configure = func(sys *cli.System) {
		sys.Downloads = map[secrets.Tool]secrets.Asset{secrets.Node: {URL: "https://example.test/node.tar.gz", Size: 6e7}}
	}
	if out := f.expect(0, "--repo", f.repo, "init", "--no-timer", "--install-tools=never"); !strings.Contains(out, secrets.Node.String()+" not found") {
		t.Errorf("init did not offer Node for extensions the checkout's node cannot run:\n%s", out)
	}
}

func TestAFailedVarlockDownloadLetsInitLinkTheRest(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		status int
		sum    string
		extra  string
		want   string
	}{
		{"a sum that does not match", http.StatusOK, strings.Repeat("0", 64), "", "not the pinned"},
		{"a server error", http.StatusInternalServerError, "", "", "500"},
		{"a redirect away from HTTPS", http.StatusFound, "", "", "not HTTPS"},
		{"an archive entry outside its folder", http.StatusOK, "", "../escaped", "outside its folder"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := greetingRepo(t)
			var extra []string
			if tt.extra != "" {
				extra = append(extra, tt.extra)
			}
			f.configure = serveVarlock(f, tt.status, tt.sum, extra...)
			out := f.expect(0, "--repo", f.repo, "init", "--no-timer", "--install-tools=auto")
			if !strings.Contains(out, "install varlock 1.25.0") || !strings.Contains(out, tt.want) {
				t.Errorf("init did not warn about the download:\n%s", out)
			}
			if entries, _ := os.ReadDir(filepath.Dir(ownVarlock(f))); len(entries) != 0 {
				t.Errorf("a failed download left %v in the state folder", entries)
			}
			if !exists(f.home, ".toolrc") {
				t.Errorf("init did not link ~/.toolrc after the failed download:\n%s", out)
			}
		})
	}
}

// A tool with no download for this platform is a warning before the question, which offers and
// sizes only the downloads there are.
func TestInitAsksOnlyForTheToolsThisPlatformCanDownload(t *testing.T) {
	t.Parallel()
	f := extensionRepo(t, oldNodeSh, oldNodeCmd)
	f.write(f.repo, secrets.Schema, "# @sensitive=false\nGREETING=\n")
	f.committed()
	skipWithInstalledVarlock(f)
	answers := &setupAnswers{}
	f.configure = func(sys *cli.System) {
		sys.Prompter = answers
		sys.Downloads = map[secrets.Tool]secrets.Asset{secrets.Node: {URL: "https://example.test/node.tar.gz", Size: 6e7}}
	}
	f.terminal = true
	out := f.expect(0, "--repo", f.repo, "init", "--no-timer")
	if len(answers.questions) != 1 || !strings.HasPrefix(answers.questions[0], "Download "+secrets.Node.String()+" (60 MB) ") {
		t.Errorf("questions %q, want one for Node alone", answers.questions)
	}
	if !strings.Contains(out, "varlock 1.25.0 is not available for ") {
		t.Errorf("init did not say Varlock has no download here:\n%s", out)
	}
}
