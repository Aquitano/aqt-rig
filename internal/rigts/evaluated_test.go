package rigts

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/config"
)

// A save while rig.ts runs must not give the old result the new file's hash.
func TestAFileSavedWhileRigTSRanFailsTheBuild(t *testing.T) {
	repo := t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, "rig.ts"), []byte("saved after the run\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := evaluatedFiles(repo, map[string][]byte{"rig.ts": []byte("what ran\n")}); err == nil || !strings.Contains(err.Error(), "rig.ts changed while rig.ts ran") {
		t.Errorf("evaluatedFiles = %v", err)
	}
	if err := evaluatedFiles(repo, map[string][]byte{"rig.ts": []byte("saved after the run\r\n")}); err != nil {
		t.Errorf("the same bytes with CRLF: %v", err)
	}
}

// CI installs the Node of mise.toml for the tests that run extensions, and a config repo's tsc
// runs with the Node of its mise.toml; both must be the one extensions run with by default.
func TestMiseTomlPinsTheNodeExtensionsRunWith(t *testing.T) {
	want := `node = "` + strings.TrimPrefix(config.DefaultRuntime, "node@") + `"`
	for _, file := range []string{"mise.toml", "examples/config-repo-ts/mise.toml"} {
		data, err := os.ReadFile(filepath.Join("..", "..", filepath.FromSlash(file)))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(data), want) {
			t.Errorf("%s does not pin %s", file, want)
		}
	}
}

func TestAPathOfThisMachineEndsAtAPathBoundary(t *testing.T) {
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
	evaluated, _ := json.Marshal(map[string]string{"URL": "https://example.com/"})
	if got := machinePath(evaluated, "/tmp/rig", "/"); got != "" {
		t.Errorf("a path of this machine = %q", got)
	}
}

// The skill names the types allow are those of skills.source in rig.yaml, where the linker
// looks, and no other folder's.
func TestSkillNameComesFromTheSkillSource(t *testing.T) {
	repo := t.TempDir()
	for name, text := range map[string]string{
		"rig.yaml":                          "config: ts\nsync: {commit: [shared, other]}\nskills: {source: shared}\n",
		"shared/review/SKILL.md":            "# review\n",
		"other/elsewhere/SKILL.md":          "# elsewhere\n",
		"common/agents/skills/old/SKILL.md": "# old\n",
	} {
		path := filepath.Join(repo, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	text, err := Helper(repo)
	if err != nil || !strings.Contains(text, `export type SkillName = "review";`) {
		t.Errorf("Helper: %v\n%s", err, text[strings.LastIndex(text, "export type SkillName"):])
	}
}
