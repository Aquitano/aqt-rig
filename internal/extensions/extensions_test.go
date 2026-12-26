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
	repo, store := installedExtension(t)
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

// A commit that changes no extension keeps the install, and what a run that was cut off left beside
// it goes with the next run.
func TestAnInstallStaysWhileItsFilesDoAndLeavesNothingBeside(t *testing.T) {
	repo, store := installedExtension(t)
	folder := installedFolder(t, store)
	commit := func(file, text string) string {
		t.Helper()
		write(t, repo, file, text)
		git(t, repo, "add", "-A")
		git(t, repo, "commit", "-qm", file)
		return git(t, repo, "rev-parse", "HEAD")
	}
	install := func(head string) string {
		t.Helper()
		left := filepath.Join(extensions.Dir(store), ".install-1")
		write(t, left, "index.ts", "")
		if err := extensions.Install(context.Background(), store, repo); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(left); err == nil {
			t.Error("what a cut-off install left is still there")
		}
		if st, err := store.Load(); err != nil || st.Extensions.Commit != head {
			t.Errorf("state: %+v (%v), want commit %s", st.Extensions, err, head)
		}
		return installedFolder(t, store)
	}
	head := commit("other", "1\n")
	for range 2 {
		if got := install(head); got != folder {
			t.Errorf("a commit of another file moved the install to %s", got)
		}
	}
	if got := install(commit("extensions/changelog/index.ts", "// new\n")); got == folder || read(t, filepath.Join(got, "extensions", "changelog", "index.ts")) != "// new\n" {
		t.Errorf("a commit of an extension left the install as it was: %s", got)
	}
}

// An installed file that changed comes back from the commit, also when HEAD did not move, and the draft in
// the checkout is not what comes back.
func TestAnInstallThatChangedOnDiskIsMadeAgainFromTheCommit(t *testing.T) {
	const entry, helper, script = "extensions/changelog/index.ts", "extensions/lib/helper.ts", "extensions/lib/run.sh"
	committed := map[string]string{entry: "// committed\n", helper: "// helper\n", script: "#!/bin/sh\n"}
	at := func(install, path string) string { return filepath.Join(install, filepath.FromSlash(path)) }
	remove := func(t *testing.T, path string) {
		t.Helper()
		if err := os.RemoveAll(path); err != nil {
			t.Fatal(err)
		}
	}
	link := func(t *testing.T, to, path string) {
		t.Helper()
		remove(t, path)
		if err := os.Symlink(to, path); err != nil {
			t.Skipf("no links here: %v", err)
		}
	}
	// Each gets the install and a copy of it elsewhere, which stays as it is.
	for name, c := range map[string]struct {
		change func(t *testing.T, install, elsewhere string)
		stays  bool
	}{
		"an extension is empty": {change: func(t *testing.T, install, _ string) { t.Helper(); write(t, install, entry, "") }},
		"a helper says other":   {change: func(t *testing.T, install, _ string) { t.Helper(); write(t, install, helper, "// hElper\n") }},
		"a helper is gone":      {change: func(t *testing.T, install, _ string) { t.Helper(); remove(t, at(install, helper)) }},
		"an extension is a link": {change: func(t *testing.T, install, elsewhere string) {
			t.Helper()
			link(t, at(elsewhere, entry), at(install, entry))
		}},
		"a folder is a link": {change: func(t *testing.T, install, elsewhere string) {
			t.Helper()
			link(t, at(elsewhere, "extensions/lib"), at(install, "extensions/lib"))
		}},
		"the own helper is a link": {change: func(t *testing.T, install, elsewhere string) {
			t.Helper()
			link(t, at(elsewhere, ".rig"), at(install, ".rig"))
		}},
		"a script cannot run": {change: func(t *testing.T, install, _ string) {
			t.Helper()
			if runtime.GOOS == "windows" {
				t.Skip("Windows has no file modes")
			}
			if err := os.Chmod(at(install, script), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		"an extension nobody committed": {change: func(t *testing.T, install, _ string) { t.Helper(); write(t, install, "extensions/more/index.ts", "") }},
		"a module the helper omits": {change: func(t *testing.T, install, _ string) {
			t.Helper()
			write(t, install, "extensions/node_modules/extra/index.js", "")
		}},
		"nothing": {change: func(*testing.T, string, string) {}, stays: true},
	} {
		for _, isNewCommit := range []bool{false, true} {
			t.Run(name+pick(isNewCommit, " and HEAD moved", ""), func(t *testing.T) {
				repo, store := t.TempDir(), state.Open(t.TempDir())
				write(t, repo, "rig.yaml", "")
				for path, text := range committed {
					write(t, repo, path, text)
				}
				git(t, repo, "init", "-q", "-b", "main")
				git(t, repo, "add", "-A")
				git(t, repo, "update-index", "--chmod=+x", script)
				git(t, repo, "commit", "-qm", "extensions")
				if err := extensions.Install(context.Background(), store, repo); err != nil {
					t.Fatal(err)
				}
				install, elsewhere := installedFolder(t, store), t.TempDir()
				if err := os.CopyFS(elsewhere, os.DirFS(install)); err != nil {
					t.Fatal(err)
				}
				if isNewCommit {
					write(t, repo, "README.md", "more\n")
					git(t, repo, "add", "README.md")
					git(t, repo, "commit", "-qm", "readme")
				}
				write(t, repo, entry, "// draft\n")
				c.change(t, install, elsewhere)

				if err := extensions.Install(context.Background(), store, repo); err != nil {
					t.Fatal(err)
				}
				now := installedFolder(t, store)
				if (now == install) != c.stays {
					t.Errorf("the install went from %s to %s", install, now)
				}
				for path, text := range committed {
					info, err := os.Lstat(at(now, path))
					if err != nil || !info.Mode().IsRegular() || read(t, at(now, path)) != text {
						t.Errorf("%s is %v (%v), want what the commit has", path, info, err)
					}
					if runtime.GOOS != "windows" && err == nil && (info.Mode().Perm() == 0o700) != (path == script) {
						t.Errorf("%s has mode %v", path, info.Mode())
					}
					if got := read(t, at(elsewhere, path)); got != text {
						t.Errorf("%s elsewhere is %q now", path, got)
					}
				}
				if _, err := os.Lstat(at(now, "extensions/more")); err == nil {
					t.Error("the extension nobody committed is still installed")
				}
				if got := read(t, at(repo, entry)); got != "// draft\n" {
					t.Errorf("the draft is %q now", got)
				}
				if err := extensions.Install(context.Background(), store, repo); err != nil || installedFolder(t, store) != now {
					t.Errorf("the next run installed again: %v", err)
				}
			})
		}
	}
}

// What git replace shows for a file is not what the commit holds.
func TestAnInstallTakesNoReplacedObject(t *testing.T) {
	repo, store := installedExtension(t)
	install := installedFolder(t, store)
	write(t, repo, "other", "// replaced\n")
	other := git(t, repo, "hash-object", "-w", "other")
	git(t, repo, "replace", git(t, repo, "rev-parse", "HEAD:extensions/changelog/index.ts"), other)
	write(t, install, "extensions/changelog/index.ts", "")
	for range 2 {
		if err := extensions.Install(context.Background(), store, repo); err != nil {
			t.Fatal(err)
		}
	}
	if got := read(t, filepath.Join(installedFolder(t, store), "extensions", "changelog", "index.ts")); got != "// committed\n" {
		t.Errorf("the install has %q", got)
	}
}

func pick(yes bool, one, other string) string {
	if yes {
		return one
	}
	return other
}

// A file whose name holds a line break fails the install, and the previous install stays.
func TestAFileNameWithALineBreakFailsTheInstall(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows file names cannot hold a line break")
	}
	repo, store := installedExtension(t)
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
	}{
		{"a broken rig.yaml", func(t *testing.T, repo string) {
			t.Helper()
			write(t, repo, "rig.yaml", "sync:\n  every: soon\n")
			git(t, repo, "commit", "-qam", "broken rig.yaml")
		}},
		{"no rig.yaml in the commit, one in the working tree", func(t *testing.T, repo string) {
			t.Helper()
			git(t, repo, "rm", "-q", "--cached", "rig.yaml")
			git(t, repo, "commit", "-qam", "no rig.yaml")
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			repo, store := installedExtension(t)
			before := installedFolder(t, store)
			write(t, repo, "extensions/changelog/index.ts", "// changed\n")
			tt.commit(t, repo)

			err := extensions.Install(context.Background(), store, repo)
			if err == nil || !strings.Contains(err.Error(), "rig.yaml") {
				t.Errorf("Install = %v, want an error that names rig.yaml", err)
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
	repo, store := installedExtension(t)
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
		failed := runAfterApply(t, repo, store, bin, "")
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
	repo, store := installedExtension(t)
	bin, own := t.TempDir(), t.TempDir()
	fakeNode(t, bin, "v20.11.0")
	fakeNode(t, own, "v26.14.0")
	ownNode := filepath.Join(own, "node")
	if runtime.GOOS == "windows" {
		ownNode += ".cmd"
	}
	failed := runAfterApply(t, repo, store, bin, ownNode)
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

// runAfterApply runs the extensions installed in store after an apply, with the first node on path
// and own as aqt-rig's own Node, and returns those that failed.
func runAfterApply(t *testing.T, repo string, store state.Store, path, own string) []state.ExtensionFailure {
	t.Helper()
	failed, err := extensions.Run(context.Background(), extensions.Env{
		Store: store, Home: t.TempDir(), Repo: repo, Path: path, OwnNode: own, Getenv: os.Getenv, Environ: os.Environ(),
		Stdout: io.Discard, Stderr: io.Discard, Events: []report.Event{report.Apply}, Now: time.Now,
	})
	if err != nil {
		t.Fatal(err)
	}
	return failed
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
		failed := runAfterApply(t, repo, store, t.TempDir(), own)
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
	failed := runAfterApply(t, repo, store, bin, "")
	if len(failed) != 0 {
		t.Errorf("failed %+v, want node asked with mise's auto-install off", failed)
	}
}
