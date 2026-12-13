package extensions_test

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Aquitano/aqt-rig/internal/extensions"
	"github.com/Aquitano/aqt-rig/internal/report"
	"github.com/Aquitano/aqt-rig/internal/rigtest"
	"github.com/Aquitano/aqt-rig/internal/state"
)

func TestMain(m *testing.M) {
	os.Exit(rigtest.Run(m, "")) //nolint:forbidigo // A test binary has no main to return the code to.
}

func write(t *testing.T, root, path, text string) {
	t.Helper()
	file := filepath.Join(root, filepath.FromSlash(path))
	if err := os.MkdirAll(filepath.Dir(file), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.test", "-c", "commit.gpgsign=false", "-c", "core.autocrlf=false"}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// installedFolder is the folder of the install the state names.
func installedFolder(t *testing.T, store state.Store) string {
	t.Helper()
	st, err := store.Load()
	if err != nil || st.Extensions == nil {
		t.Fatalf("no install in the state: %+v, %v", st.Extensions, err)
	}
	return filepath.Join(extensions.Dir(store), st.Extensions.Folder)
}

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// The install is the extensions of the commit HEAD is on, never the working tree's, and a commit
// without extensions removes it.
func TestInstallTakesTheCommittedExtensionsAndIgnoresTheWorkingTree(t *testing.T) {
	repo, store := t.TempDir(), state.Open(t.TempDir())
	write(t, repo, "rig.yaml", "")
	write(t, repo, "extensions/changelog/index.ts", "// committed\n")
	write(t, repo, "extensions/lib/format.ts", "export const format = 1;\n")
	git(t, repo, "init", "-q", "-b", "main")
	git(t, repo, "add", "-A")
	git(t, repo, "commit", "-qm", "extensions")
	head := git(t, repo, "rev-parse", "HEAD")
	write(t, repo, "extensions/changelog/index.ts", "// edited, not committed\n")
	write(t, repo, "extensions/notify/index.ts", "// not committed\n")

	if err := extensions.Install(context.Background(), store, repo); err != nil {
		t.Fatal(err)
	}
	installed := installedFolder(t, store)
	if got := read(t, filepath.Join(installed, "extensions", "changelog", "index.ts")); got != "// committed\n" {
		t.Errorf("installed index.ts = %q, want the committed one", got)
	}
	if read(t, filepath.Join(installed, "extensions", "lib", "format.ts")) == "" {
		t.Error("the helpers folder lib was not installed")
	}
	if _, err := os.Stat(filepath.Join(installed, "extensions", "notify")); err == nil {
		t.Error("an extension that is not committed was installed")
	}
	if !strings.Contains(read(t, filepath.Join(installed, ".rig", "aqt-rig.ts")), "export async function readEvent()") {
		t.Error("the install has no helper with readEvent")
	}
	st, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if st.Extensions == nil || st.Extensions.Commit != head {
		t.Errorf("state: %+v, want commit %s", st.Extensions, head)
	}

	git(t, repo, "rm", "-rqf", "extensions")
	git(t, repo, "commit", "-qm", "no extensions")
	if err := extensions.Install(context.Background(), store, repo); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(extensions.Dir(store)); err == nil {
		t.Error("a commit without extensions left the install")
	}
	if st, _ := store.Load(); st.Extensions != nil {
		t.Errorf("state after the extensions went: %+v", st.Extensions)
	}
}

// A file git records as executable, such as a script an extension starts, stays executable.
// A config folder without its own .git takes nothing from the checkout around it, as tools says.
func TestAFolderInsideAnotherCheckoutInstallsNoExtensions(t *testing.T) {
	parent, _ := installedExtension(t)
	inner := filepath.Join(parent, "inner")
	write(t, inner, "rig.yaml", "")
	other := state.Open(t.TempDir())
	if err := extensions.Install(context.Background(), other, inner); err != nil {
		t.Fatal(err)
	}
	if st, err := other.Load(); err != nil || st.Extensions != nil {
		t.Errorf("installed %+v from the parent checkout, %v", st.Extensions, err)
	}
	if _, err := os.Stat(extensions.Dir(other)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("made %s: %v", extensions.Dir(other), err)
	}
}

// The checkout's own git dir wins over GIT_COMMON_DIR in the environment, as it does for tools,
// so the install reads the files from the checkout's objects, not from another checkout's.
func TestInstallIgnoresAGitCommonDirFromTheEnvironment(t *testing.T) {
	repo, _ := installedExtension(t)
	other := t.TempDir()
	git(t, other, "init", "-q", "-b", "main")
	git(t, other, "commit", "-q", "--allow-empty", "-m", "no extension")
	t.Setenv("GIT_COMMON_DIR", filepath.Join(other, ".git"))
	store := state.Open(t.TempDir())
	if err := extensions.Install(context.Background(), store, repo); err != nil {
		t.Fatal(err)
	}
	if got := read(t, filepath.Join(installedFolder(t, store), "extensions", "changelog", "index.ts")); got != "// committed\n" {
		t.Errorf("installed index.ts = %q, want the checkout's committed one", got)
	}
}

// A branch whose commit is not in the repo fails the install, whether that commit is installed
// already or not, and the previous install stays.
func TestABranchWhoseCommitIsMissingFailsTheInstall(t *testing.T) {
	for name, installed := range map[string]bool{"installed already": true, "not installed yet": false} {
		t.Run(name, func(t *testing.T) {
			repo, store := installedExtension(t)
			if !installed {
				store = state.Open(t.TempDir())
			}
			before, err := store.Load()
			if err != nil {
				t.Fatal(err)
			}
			commit := git(t, repo, "rev-parse", "HEAD")
			if err := os.Remove(filepath.Join(repo, ".git", "objects", commit[:2], commit[2:])); err != nil {
				t.Fatal(err)
			}
			if err := extensions.Install(context.Background(), store, repo); err == nil || !strings.Contains(err.Error(), commit) {
				t.Errorf("Install = %v, want an error that names %s", err, commit)
			}
			if after, err := store.Load(); err != nil || !reflect.DeepEqual(after.Extensions, before.Extensions) {
				t.Errorf("the install changed from %+v to %+v, %v", before.Extensions, after.Extensions, err)
			}
		})
	}
}

func TestAnInstalledFileKeepsTheExecutableBitGitRecords(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no file modes")
	}
	repo, store := t.TempDir(), state.Open(t.TempDir())
	write(t, repo, "rig.yaml", "")
	write(t, repo, "extensions/notify/index.ts", "// starts send.sh\n")
	write(t, repo, "extensions/notify/send.sh", "#!/bin/sh\n")
	git(t, repo, "init", "-q", "-b", "main")
	git(t, repo, "add", "-A")
	git(t, repo, "update-index", "--chmod=+x", "extensions/notify/send.sh")
	git(t, repo, "commit", "-qm", "extensions")

	if err := extensions.Install(context.Background(), store, repo); err != nil {
		t.Fatal(err)
	}
	installed := filepath.Join(installedFolder(t, store), "extensions", "notify")
	for name, want := range map[string]os.FileMode{"send.sh": 0o700, "index.ts": 0o600} {
		info, err := os.Stat(filepath.Join(installed, name))
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != want {
			t.Errorf("installed %s has mode %v, want %v", name, info.Mode().Perm(), want)
		}
	}
}

// Installing the same commit again, as a new aqt-rig does for its own helper, puts the new install
// in place before the state names it and only then removes the old one.
func TestAReinstallReplacesTheInstallOnlyOnceTheNewOneIsInPlace(t *testing.T) {
	repo, store := t.TempDir(), state.Open(t.TempDir())
	write(t, repo, "rig.yaml", "")
	write(t, repo, "extensions/changelog/index.ts", "// committed\n")
	git(t, repo, "init", "-q", "-b", "main")
	git(t, repo, "add", "-A")
	git(t, repo, "commit", "-qm", "extensions")
	if err := extensions.Install(context.Background(), store, repo); err != nil {
		t.Fatal(err)
	}
	old := installedFolder(t, store)
	write(t, old, ".rig/aqt-rig.ts", "// another aqt-rig's helper\n")

	if err := extensions.Install(context.Background(), store, repo); err != nil {
		t.Fatal(err)
	}
	if fresh := installedFolder(t, store); fresh == old || read(t, filepath.Join(fresh, "extensions", "changelog", "index.ts")) != "// committed\n" {
		t.Errorf("the reinstall is %s, the old one %s", fresh, old)
	}
	if _, err := os.Stat(old); err == nil {
		t.Error("the old install was left behind")
	}
}

// A file whose name holds a line break fails the install, and the previous install stays.
func TestAFileNameWithALineBreakFailsTheInstall(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows file names cannot hold a line break")
	}
	repo, store := t.TempDir(), state.Open(t.TempDir())
	write(t, repo, "rig.yaml", "")
	write(t, repo, "extensions/changelog/index.ts", "// committed\n")
	git(t, repo, "init", "-q", "-b", "main")
	git(t, repo, "add", "-A")
	git(t, repo, "commit", "-qm", "extensions")
	if err := extensions.Install(context.Background(), store, repo); err != nil {
		t.Fatal(err)
	}
	before := installedFolder(t, store)
	write(t, repo, "extensions/changelog/odd\nname.ts", "export {};\n")
	git(t, repo, "add", "-A")
	git(t, repo, "commit", "-qm", "odd name")

	if err := extensions.Install(context.Background(), store, repo); err == nil || !strings.Contains(err.Error(), "line break") {
		t.Errorf("Install = %v, want a refusal of the name", err)
	}
	if after := installedFolder(t, store); after != before {
		t.Errorf("the install moved from %s to %s", before, after)
	}
}

// A commit whose rig.yaml does not load fails the install, and the previous install stays, so a
// broken commit runs none of its extensions.
func TestACommitWhoseRigYAMLIsMissingOrDoesNotLoadKeepsThePreviousInstall(t *testing.T) {
	for _, tt := range []struct {
		name   string
		commit func(t *testing.T, repo string)
		refuse bool
	}{
		{"a broken rig.yaml", func(t *testing.T, repo string) {
			t.Helper()
			write(t, repo, "rig.yaml", "sync:\n  every: soon\n")
			git(t, repo, "commit", "-qam", "broken rig.yaml")
		}, true},
		{"no rig.yaml in the commit, one in the working tree", func(t *testing.T, repo string) {
			t.Helper()
			git(t, repo, "rm", "-q", "--cached", "rig.yaml")
			git(t, repo, "commit", "-qam", "no rig.yaml")
		}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			repo, store := t.TempDir(), state.Open(t.TempDir())
			write(t, repo, "rig.yaml", "")
			write(t, repo, "extensions/changelog/index.ts", "// committed\n")
			git(t, repo, "init", "-q", "-b", "main")
			git(t, repo, "add", "-A")
			git(t, repo, "commit", "-qm", "extensions")
			if err := extensions.Install(context.Background(), store, repo); err != nil {
				t.Fatal(err)
			}
			before := installedFolder(t, store)
			write(t, repo, "extensions/changelog/index.ts", "// changed\n")
			tt.commit(t, repo)

			err := extensions.Install(context.Background(), store, repo)
			if refused := err != nil && strings.Contains(err.Error(), "rig.yaml"); refused != tt.refuse {
				t.Errorf("Install = %v, want a refusal of rig.yaml: %v", err, tt.refuse)
			}
			if after := installedFolder(t, store); after != before || read(t, filepath.Join(after, "extensions", "changelog", "index.ts")) != "// committed\n" {
				t.Errorf("the install moved from %s to %s", before, after)
			}
		})
	}
}

// fakeNode is a node in dir that prints version for any arguments and exits 0.
func fakeNode(t *testing.T, dir, version string) {
	t.Helper()
	nodeScript(t, dir, "#!/bin/sh\necho "+version+"\n", "@echo "+version+"\r\n")
}

// nodeScript writes a node in dir that runs sh, or cmd on Windows, and returns its path.
func nodeScript(t *testing.T, dir, sh, cmd string) string {
	t.Helper()
	path, text := filepath.Join(dir, "node"), sh
	if runtime.GOOS == "windows" {
		path, text = path+".cmd", cmd
	}
	if err := os.WriteFile(path, []byte(text), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

// Every extension fails, naming the minimum and what was found, when the tool path has no node or
// only one that does not run .ts files without a flag.
func TestExtensionsNeedANodeOnTheToolPathThatRunsTypeScript(t *testing.T) {
	repo, store := t.TempDir(), state.Open(t.TempDir())
	write(t, repo, "rig.yaml", "")
	write(t, repo, "extensions/changelog/index.ts", "// committed\n")
	git(t, repo, "init", "-q", "-b", "main")
	git(t, repo, "add", "-A")
	git(t, repo, "commit", "-qm", "extensions")
	if err := extensions.Install(context.Background(), store, repo); err != nil {
		t.Fatal(err)
	}
	for found, want := range map[string]string{
		"":         "extensions need node 22.18 or later (23.6 or later on node 23) on the tool path; found none",
		"v22.17.1": "extensions need node 22.18 or later (23.6 or later on node 23) on the tool path; found v22.17.1 at ",
		"v22.18.0": "",
		"v23.5.0":  "extensions need node 22.18 or later (23.6 or later on node 23) on the tool path; found v23.5.0 at ",
		"v23.6.0":  "",
	} {
		bin := t.TempDir()
		if found != "" {
			fakeNode(t, bin, found)
		}
		failed, err := extensions.Run(context.Background(), extensions.Env{
			Store: store, Home: t.TempDir(), Repo: repo, Path: bin, Getenv: os.Getenv, Environ: os.Environ(),
			Stdout: io.Discard, Stderr: io.Discard, Events: []report.Event{report.Apply}, Now: time.Now,
		})
		if err != nil {
			t.Fatal(err)
		}
		var got string
		if len(failed) > 0 {
			got = failed[0].Error
		}
		if len(failed) > 1 || !strings.HasPrefix(got, want) || (want == "") != (got == "") {
			t.Errorf("node %q: failed %+v, want %q", found, failed, want)
		}
	}
}

// A node on the tool path that does not run .ts files leaves the extensions to aqt-rig's own Node.
func TestAnOldNodeOnTheToolPathFallsBackToAqtRigsOwnNode(t *testing.T) {
	repo, store := t.TempDir(), state.Open(t.TempDir())
	write(t, repo, "rig.yaml", "")
	write(t, repo, "extensions/changelog/index.ts", "// committed\n")
	git(t, repo, "init", "-q", "-b", "main")
	git(t, repo, "add", "-A")
	git(t, repo, "commit", "-qm", "extensions")
	if err := extensions.Install(context.Background(), store, repo); err != nil {
		t.Fatal(err)
	}
	bin, own := t.TempDir(), t.TempDir()
	fakeNode(t, bin, "v20.11.0")
	fakeNode(t, own, "v26.14.0")
	ownNode := filepath.Join(own, "node")
	if runtime.GOOS == "windows" {
		ownNode += ".cmd"
	}
	failed, err := extensions.Run(context.Background(), extensions.Env{
		Store: store, Home: t.TempDir(), Repo: repo, Path: bin, OwnNode: ownNode, Getenv: os.Getenv, Environ: os.Environ(),
		Stdout: io.Discard, Stderr: io.Discard, Events: []report.Event{report.Apply}, Now: time.Now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(failed) != 0 {
		t.Errorf("failed %+v, want the extension run with aqt-rig's own Node", failed)
	}
}

func installedExtension(t *testing.T) (string, state.Store) {
	t.Helper()
	repo, store := t.TempDir(), state.Open(t.TempDir())
	write(t, repo, "rig.yaml", "")
	write(t, repo, "extensions/changelog/index.ts", "// committed\n")
	git(t, repo, "init", "-q", "-b", "main")
	git(t, repo, "add", "-A")
	git(t, repo, "commit", "-qm", "extensions")
	if err := extensions.Install(context.Background(), store, repo); err != nil {
		t.Fatal(err)
	}
	return repo, store
}

// aqt-rig's own Node counts only when it answers --version, and the reason offers a download only
// where aqt-rig has a Node to download, which an empty OwnNode says it has not.
func TestTheReasonOffersADownloadOnlyWhereThereIsOne(t *testing.T) {
	repo, store := installedExtension(t)
	broken := nodeScript(t, t.TempDir(), "#!/bin/sh\nexit 1\n", "@exit /b 1\r\n")
	const none = "extensions need node 22.18 or later (23.6 or later on node 23) on the tool path; found none"
	for own, want := range map[string]string{
		"":     none,
		broken: none + "; aqt-rig tools downloads one for this checkout",
	} {
		failed, err := extensions.Run(context.Background(), extensions.Env{
			Store: store, Home: t.TempDir(), Repo: repo, Path: t.TempDir(), OwnNode: own, Getenv: os.Getenv, Environ: os.Environ(),
			Stdout: io.Discard, Stderr: io.Discard, Events: []report.Event{report.Apply}, Now: time.Now,
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(failed) != 1 || failed[0].Error != want {
			t.Errorf("own node %q: failed %+v, want %q", own, failed, want)
		}
	}
}

// A mise shim installs a pinned Node that is missing when asked for its version, unless told not
// to. This node answers only when told not to.
func TestTheNodeCheckTurnsOffMiseAutoInstall(t *testing.T) {
	repo, store := installedExtension(t)
	bin := t.TempDir()
	nodeScript(t, bin,
		"#!/bin/sh\n[ \"$1\" = --version ] || exit 0\n[ \"$MISE_AUTO_INSTALL\" = false ] && [ \"$MISE_NOT_FOUND_AUTO_INSTALL\" = false ] || exit 1\necho v26.14.0\n",
		"@if not \"%1\"==\"--version\" exit /b 0\r\n@if not \"%MISE_AUTO_INSTALL%\"==\"false\" exit /b 1\r\n@if not \"%MISE_NOT_FOUND_AUTO_INSTALL%\"==\"false\" exit /b 1\r\n@echo v26.14.0\r\n")
	failed, err := extensions.Run(context.Background(), extensions.Env{
		Store: store, Home: t.TempDir(), Repo: repo, Path: bin, Getenv: os.Getenv, Environ: os.Environ(),
		Stdout: io.Discard, Stderr: io.Discard, Events: []report.Event{report.Apply}, Now: time.Now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(failed) != 0 {
		t.Errorf("failed %+v, want node asked with mise's auto-install off", failed)
	}
}
