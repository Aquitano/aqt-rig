package rigts_test

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/git"
	"github.com/Aquitano/aqt-rig/internal/rigts"
)

func readFolderHelper(t *testing.T, repo, dir string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repo, filepath.FromSlash(config.TypesDir), filepath.FromSlash(dir), rigts.FolderHelper))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestEachFolderWithTypeScriptGetsItsSources(t *testing.T) {
	repo := t.TempDir()
	write(t, repo, "rig.ts", "")
	write(t, repo, "git/rig.ts", "")
	write(t, repo, "git/gitconfig", "")
	write(t, repo, "git/hooks/pre-commit", "")
	write(t, repo, "notes/readme.md", "")
	write(t, repo, "node_modules/x/index.ts", "")
	if _, err := rigts.WriteHelper(t.Context(), repo); err != nil {
		t.Fatal(err)
	}
	if got, want := readFolderHelper(t, repo, "git"), `export type Source = "gitconfig" | "hooks" | "hooks/pre-commit" | "rig.ts";`; !strings.Contains(got, want) {
		t.Errorf("git's helper holds no %q:\n%s", want, got)
	}
	if got := readFolderHelper(t, repo, "."); !strings.Contains(got, `"git/hooks/pre-commit"`) || strings.Contains(got, "node_modules") {
		t.Errorf("the root helper lists the wrong sources:\n%s", got)
	}
	for _, dir := range []string{"notes", "node_modules/x"} {
		if _, err := os.Stat(filepath.Join(repo, filepath.FromSlash(config.TypesDir), filepath.FromSlash(dir))); err == nil {
			t.Errorf("%s holds no module, but got a helper", dir)
		}
	}

	if err := os.RemoveAll(filepath.Join(repo, "git")); err != nil {
		t.Fatal(err)
	}
	if _, err := rigts.WriteHelper(t.Context(), repo); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(repo, filepath.FromSlash(config.TypesDir), "git")); err == nil {
		t.Error("the helper of a removed folder is still there")
	}
}

func TestAFileGitIgnoresIsNoSource(t *testing.T) {
	repo := t.TempDir()
	if err := git.Init(t.Context(), repo, "main"); err != nil {
		t.Fatal(err)
	}
	write(t, repo, ".gitignore", ".env.local\nlocal/\n")
	write(t, repo, "rig.ts", "")
	write(t, repo, "gitconfig", "")
	write(t, repo, ".env.local", "")
	write(t, repo, "local/notes", "")
	if _, err := rigts.WriteHelper(t.Context(), repo); err != nil {
		t.Fatal(err)
	}
	if got, want := readFolderHelper(t, repo, "."), `export type Source = ".gitignore" | "gitconfig" | "rig.ts";`; !strings.Contains(got, want) {
		t.Errorf("the root helper holds no %q:\n%s", want, got)
	}
}

func TestALargeFolderListsFewerLevels(t *testing.T) {
	repo := t.TempDir()
	write(t, repo, "rig.ts", "")
	write(t, repo, "nvim/lua/plugins/lsp/init.lua", "")
	for i := range 1000 {
		write(t, repo, "skills/s"+strconv.Itoa(i)+"/SKILL.md", "")
	}
	if _, err := rigts.WriteHelper(t.Context(), repo); err != nil {
		t.Fatal(err)
	}
	got := readFolderHelper(t, repo, ".")
	for _, want := range []string{`"nvim"`, "`nvim/${string}`", `"skills"`, "`skills/${string}`"} {
		if !strings.Contains(got, want) {
			t.Errorf("the root helper holds no %s:\n%.600s", want, got)
		}
	}
	if strings.Contains(got, `"skills/s1"`) {
		t.Errorf("the root helper lists every skill:\n%.600s", got)
	}
}

func TestOnlyAStaleHelperOfAqtRigIsRemoved(t *testing.T) {
	repo := t.TempDir()
	write(t, repo, "rig.ts", "")
	write(t, repo, "git/rig.ts", "")
	types := filepath.Join(repo, filepath.FromSlash(config.TypesDir))
	write(t, types, "notes.txt", "mine")
	write(t, types, "own/$rig.ts", "mine")
	if err := os.MkdirAll(filepath.Join(types, "empty"), 0o750); err != nil {
		t.Fatal(err)
	}
	if _, err := rigts.WriteHelper(t.Context(), repo); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(repo, "git")); err != nil {
		t.Fatal(err)
	}
	if _, err := rigts.WriteHelper(t.Context(), repo); err != nil {
		t.Fatal(err)
	}
	for _, kept := range []string{"notes.txt", "own/$rig.ts", "empty"} {
		if _, err := os.Stat(filepath.Join(types, filepath.FromSlash(kept))); err != nil {
			t.Errorf("a build removed %s, which aqt-rig did not write: %v", kept, err)
		}
	}
	if _, err := os.Stat(filepath.Join(types, "git")); err == nil {
		t.Error("the helper of a removed folder is still there")
	}
}

func TestAFolderRenamedInCaseKeepsItsHelper(t *testing.T) {
	repo := t.TempDir()
	write(t, repo, "rig.ts", "")
	write(t, repo, "Git/rig.ts", "")
	if _, err := rigts.WriteHelper(t.Context(), repo); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(repo, "Git"), filepath.Join(repo, "git")); err != nil {
		t.Fatal(err)
	}
	if _, err := rigts.WriteHelper(t.Context(), repo); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(filepath.Join(repo, filepath.FromSlash(config.TypesDir)))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	if !slices.Equal(names, []string{"$rig.ts", "git"}) {
		t.Errorf("%s holds %v, want [$rig.ts git]", config.TypesDir, names)
	}
	readFolderHelper(t, repo, "git")
}

func TestAHelperIsNeverWrittenThroughALinkBelowTheTypes(t *testing.T) {
	parent := t.TempDir()
	repo := filepath.Join(parent, "repo")
	outside := filepath.Join(parent, "outside")
	write(t, repo, "rig.ts", "")
	write(t, repo, "git/hooks/rig.ts", "")
	if err := os.MkdirAll(outside, 0o750); err != nil {
		t.Fatal(err)
	}
	types := filepath.Join(repo, filepath.FromSlash(config.TypesDir))
	if err := os.MkdirAll(types, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(types, "git")); err != nil {
		t.Skipf("this machine cannot make links: %v", err)
	}
	if _, err := rigts.WriteHelper(t.Context(), repo); err == nil || !strings.Contains(err.Error(), ".rig/types/git is a link or a file, not a folder") {
		t.Errorf("WriteHelper = %v", err)
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 0 {
		t.Errorf("a helper was written outside the repo: %v", entries)
	}
}

func TestASourceNameIsSpelledForJavaScript(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows allows no control character in a file name")
	}
	repo := t.TempDir()
	write(t, repo, "rig.ts", "")
	write(t, repo, "bell\a", "")
	write(t, repo, "a/b/cr\r/x", "")
	if runtime.GOOS == "linux" {
		write(t, repo, "latin\xff", "")
	}
	if _, err := rigts.WriteHelper(t.Context(), repo); err != nil {
		t.Fatal(err)
	}
	got := readFolderHelper(t, repo, ".")
	for _, want := range []string{`"bell\u0007"`, `"a/b/cr\u000d"`, "`a/b/cr\\u000d/${string}`"} {
		if !strings.Contains(got, want) {
			t.Errorf("the root helper holds no %s:\n%s", want, got)
		}
	}
	if strings.Contains(got, "latin") {
		t.Errorf("the root helper lists a name that is not UTF-8:\n%s", got)
	}
}
