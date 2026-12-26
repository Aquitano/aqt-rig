package rigts

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// A save while rig.ts runs must not give the old result the new file's hash.
func TestAFileSavedWhileRigTSRanFailsTheBuild(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, "rig.ts"), []byte("saved after the run\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := evaluatedFiles(repo, map[string][]byte{"rig.ts": []byte("what ran\n")}, nil); err == nil || !strings.Contains(err.Error(), "rig.ts changed while rig.ts ran") {
		t.Errorf("evaluatedFiles = %v", err)
	}
	if err := evaluatedFiles(repo, map[string][]byte{"rig.ts": []byte("saved after the run\r\n")}, nil); err != nil {
		t.Errorf("the same bytes with CRLF: %v", err)
	}
}

func TestAPathOfThisMachineEndsAtAPathBoundary(t *testing.T) {
	t.Parallel()
	for value, leaks := range map[string]bool{
		"/tmp/rig":                    true,
		"/tmp/rig/base":               true,
		`\TMP\Rig\base`:               true,
		"cd /tmp/rig && make":         true,
		"/tmp/rig-cache and /tmp/rig": true,
		"/tmp/rig-cache":              false,
		"/tmp/rig.bak/x":              false,
		"/tmp/rigs":                   false,
	} {
		evaluated, _ := json.Marshal(map[string]string{"LEAK": value})
		if got := machinePath(evaluated, "/tmp/rig", "") != ""; got != leaks {
			t.Errorf("%q: a path of this machine = %v, want %v", value, got, leaks)
		}
	}
}

// A home folder of /, as a container may have, holds no path of this machine.
func TestAHomeFolderAtTheRootIsNoPathOfThisMachine(t *testing.T) {
	t.Parallel()
	evaluated, _ := json.Marshal(map[string]string{"URL": "https://example.com/"})
	if got := machinePath(evaluated, "/tmp/rig", "/"); got != "" {
		t.Errorf("a path of this machine = %q", got)
	}
}

func TestMapperWatchesImportedEnvFilesAndSkillMarkers(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	files := []string{"shared/.env.defaults", "skills/lint/SKILL.md"}
	for _, file := range files {
		name := filepath.Join(repo, filepath.FromSlash(file))
		if err := os.MkdirAll(filepath.Dir(name), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	project := editorProject(repo)
	if project.Close != nil {
		defer project.Close()
	}
	for _, file := range files {
		if !slices.Contains(project.Watched, filepath.ToSlash(filepath.Join(repo, file))) {
			t.Errorf("no watch for %s in %v", file, project.Watched)
		}
	}
}

func TestAnEmptyRepoHasNoLinkSources(t *testing.T) {
	t.Parallel()
	text, err := Helper(t.Context(), t.TempDir(), ValueTypes{})
	if err != nil || !strings.Contains(text, `"paths":[],"folders":[]`) {
		t.Errorf("expected the helper to declare RepoPath as never, got error %v", err)
	}
}

// The skill names the types allow come from every folder of the repo that holds skills, directly
// or in a group, as the linker finds them, and from no dot folder.
func TestSkillFoldersMapsEachFolderOfSkillsToItsSkills(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	if runtime.GOOS == "linux" {
		dir := filepath.Join(repo, "shared", "\xff")
		if err := os.MkdirAll(dir, 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for name, text := range map[string]string{
		"rig.yaml":                      "",
		"shared/review/SKILL.md":        "# review\n",
		"shared/pdf/SKILL.md":           "# pdf\n",
		"shared/notes/README.md":        "# notes\n",
		"shared/tstack/lint/SKILL.md":   "# lint\n",
		"mac/skills/xcode/SKILL.md":     "# xcode\n",
		".claude/skills/local/SKILL.md": "# local\n",
		"node_modules/x/skill/SKILL.md": "# x\n",
		"loose/SKILL.md":                "# loose\n",
	} {
		path := filepath.Join(repo, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	text, err := Helper(t.Context(), repo, ValueTypes{})
	want := `"skills":{"mac":["skills/xcode"],"mac/skills":["xcode"],"shared":["pdf","review","tstack/lint"],"shared/tstack":["lint"]}`
	if err != nil || !strings.Contains(text, want) {
		t.Errorf("Helper: %v, want %s", err, want)
	}
	empty, err := Helper(t.Context(), t.TempDir(), ValueTypes{})
	if err != nil || !strings.Contains(empty, `"skills":{}`) {
		t.Errorf("Helper of a repo without skills: %v", err)
	}
}

func TestMapperCleanupTreatsTheRepoNameLiterally(t *testing.T) {
	t.Parallel()
	parent := t.TempDir()
	repo := filepath.Join(parent, "cfg[1]")
	own := filepath.Join(repo, ".rig", "types-1")
	other := filepath.Join(parent, "cfg1", ".rig", "types-1")
	for _, dir := range []string{own, other} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		at := time.Now().Add(-time.Hour)
		if err := os.Chtimes(dir, at, at); err != nil {
			t.Fatal(err)
		}
	}
	removeOldTypes(repo)
	if _, err := os.Stat(other); err != nil {
		t.Errorf("the other checkout lost its folder: %v", err)
	}
	if _, err := os.Stat(own); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the expired folder in this checkout remains: %v", err)
	}
}

// A worktree has its index in the git folder of the main checkout. A mapper an editor stopped while
// Varlock ran leaves its folder, which the next one removes.
func TestTheMapperWatchesTheIndexOfAWorktreeAndRemovesOldFolders(t *testing.T) {
	t.Parallel()
	parent := t.TempDir()
	run := func(dir string, args ...string) {
		t.Helper()
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	run(parent, "init", "-q", "main")
	run(filepath.Join(parent, "main"), "commit", "-q", "--no-gpg-sign", "--allow-empty", "-m", "a")
	repo := filepath.Join(parent, "tree")
	run(filepath.Join(parent, "main"), "worktree", "add", "-q", repo)
	stopped, running := filepath.Join(repo, ".rig", "types-1"), filepath.Join(repo, ".rig", "types-2")
	for _, dir := range []string{stopped, running} {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	at := time.Now().Add(-time.Hour)
	if err := os.Chtimes(stopped, at, at); err != nil {
		t.Fatal(err)
	}
	project := editorProject(repo)
	if project.Close != nil {
		defer project.Close()
	}
	removeOldTypes(repo)
	for _, dir := range []string{stopped, running} {
		if _, err := os.Stat(dir); (err == nil) != (dir == running) {
			t.Errorf("%s: %v", dir, err)
		}
	}
	index := slices.IndexFunc(project.Watched, func(name string) bool { return strings.HasSuffix(name, "/index") })
	if index < 0 {
		t.Fatalf("no index in %v", project.Watched)
	}
	if _, err := os.Stat(filepath.FromSlash(project.Watched[index])); err != nil {
		t.Errorf("the mapper watches an index that is not there: %v", err)
	}
}

// While add and update work, the owner or another run may put files where the copy goes.
func TestACopyNeverTakesThePlaceOfFilesThatAppearedMeanwhile(t *testing.T) {
	t.Parallel()
	mine := filepath.Join("lib", "agents", "mine.ts")
	shipped := map[string][]byte{"index.ts": []byte("shipped")}
	for name, was := range map[string]map[string][]byte{"add": nil, "update": {"index.ts": []byte("older")}} {
		dir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(dir, "lib", "agents"), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, mine), []byte("mine"), 0o600); err != nil {
			t.Fatal(err)
		}
		root, err := os.OpenRoot(dir)
		if err != nil {
			t.Fatal(err)
		}
		err = placeCopy(root, "lib/agents", was, shipped)
		data, _ := os.ReadFile(filepath.Join(dir, mine))
		left, _ := os.ReadDir(filepath.Join(dir, "lib"))
		if err == nil || string(data) != "mine" || len(left) != 1 {
			t.Errorf("%s: %v; the file holds %q, and lib %v", name, err, data, left)
		}
		if err := root.Close(); err != nil {
			t.Error(err)
		}
	}
}
