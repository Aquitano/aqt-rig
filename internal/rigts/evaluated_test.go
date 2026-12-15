package rigts

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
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

func TestAnEmptyRepoHasNoLinkSources(t *testing.T) {
	t.Parallel()
	text, err := Helper(t.Context(), t.TempDir(), ValueTypes{})
	if err != nil || !strings.Contains(text, "export type RepoPath = never;") {
		t.Errorf("expected the helper to declare RepoPath as never, got error %v", err)
	}
}

// The skill names the types allow come from every folder of the repo that holds skills, as the
// linker finds them, and from no dot folder. A sync.commit folder is one even while it holds none.
func TestSkillFoldersMapsEachFolderOfSkillsToItsSkills(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	for name, text := range map[string]string{
		"rig.yaml":                      "sync: {commit: [shared, empty/skills]}\n",
		"shared/review/SKILL.md":        "# review\n",
		"shared/pdf/SKILL.md":           "# pdf\n",
		"shared/notes/README.md":        "# notes\n",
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
	want := "export type SkillFolders = {\n  readonly \"empty/skills\": never;\n  readonly \"mac/skills\": \"xcode\";\n  readonly \"shared\": \"pdf\" | \"review\";\n};\n"
	if err != nil || !strings.Contains(text, want) {
		t.Errorf("Helper: %v\n%s", err, text[strings.LastIndex(text, "export type SkillFolders"):])
	}
	none := t.TempDir()
	if err := os.WriteFile(filepath.Join(none, "rig.yaml"), []byte("sync: {commit: []}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	empty, err := Helper(t.Context(), none, ValueTypes{})
	if err != nil || !strings.Contains(empty, "export type SkillFolders = { readonly [folder: string]: string };") {
		t.Errorf("Helper of a repo without skills: %v\n%s", err, empty[strings.LastIndex(empty, "export type SkillFolders"):])
	}
}
