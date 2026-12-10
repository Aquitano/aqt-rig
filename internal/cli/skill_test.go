package cli_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/cli"
	rigskill "github.com/Aquitano/aqt-rig/skills"
)

func TestSkillInstallGlobalInstallsUpdatesAndSkipsForeign(t *testing.T) {
	f := setup(t)
	// --global works even when no config repo exists.
	if err := os.RemoveAll(f.repo); err != nil {
		t.Fatal(err)
	}
	f.version = "1.0.0"

	out := f.expect(0, "skill", "install", "--global")
	for _, want := range []string{"~/.claude/skills/aqt-rig: installed (1.0.0)", "~/.agents/skills/aqt-rig: installed (1.0.0)"} {
		if !strings.Contains(out, want) {
			t.Errorf("install output missing %q:\n%s", want, out)
		}
	}

	// Re-running with a newer release updates installed copies and says so.
	f.version = "1.1.0"
	out = f.expect(0, "skill", "install", "--global")
	for _, want := range []string{"~/.claude/skills/aqt-rig: updated from 1.0.0 to 1.1.0", "~/.agents/skills/aqt-rig: updated from 1.0.0 to 1.1.0"} {
		if !strings.Contains(out, want) {
			t.Errorf("update output missing %q:\n%s", want, out)
		}
	}

	// A skill folder aqt-rig did not write is left alone with a warning.
	foreign := filepath.Join(f.home, ".claude", "skills", "aqt-rig", "SKILL.md")
	f.write(filepath.Dir(foreign), "SKILL.md", "---\nname: aqt-rig\n---\n# custom\n")
	f.version = "1.2.0"
	out = f.expect(0, "skill", "install", "--global")
	if !strings.Contains(out, "~/.claude/skills/aqt-rig: not written by aqt-rig, so it stays") {
		t.Errorf("foreign warning missing:\n%s", out)
	}
	if !strings.Contains(out, "~/.agents/skills/aqt-rig: updated from 1.1.0 to 1.2.0") {
		t.Errorf("other target not updated:\n%s", out)
	}
	if got := mustRead(t, foreign); !strings.Contains(got, "# custom") {
		t.Errorf("foreign SKILL.md overwritten:\n%s", got)
	}
}

func TestSkillInstallLocalUsesSkillsSource(t *testing.T) {
	f := setup(t)
	f.write(f.repo, "rig.yaml", "sync:\n  commit: [shared/skills]\nskills:\n  source: shared/skills\n")

	out := f.expect(0, "--repo", f.repo, "skill", "install", "--local")
	if !strings.Contains(out, "shared/skills/aqt-rig: installed (1.2.3)") {
		t.Errorf("local install output:\n%s", out)
	}
	got := mustRead(t, filepath.Join(f.repo, "shared", "skills", "aqt-rig", "SKILL.md"))
	if !strings.Contains(got, "Written by aqt-rig 1.2.3;") {
		t.Errorf("installed SKILL.md:\n%s", got)
	}
	if got := mustRead(t, filepath.Join(f.repo, "shared", "skills", "aqt-rig", "codes.md")); !strings.Contains(got, "# Codes and states") {
		t.Errorf("installed codes.md:\n%s", got)
	}
}

func TestSkillInstallLocalRefusesASourceSyncDoesNotCommit(t *testing.T) {
	f := setup(t)
	f.write(f.repo, "rig.yaml", "skills:\n  source: shared/skills\n")
	f.expect(1, "--repo", f.repo, "skill", "install", "--local")
	if !strings.Contains(f.err.String(), "not one of the sync.commit folders") || exists(f.repo, "shared") {
		t.Errorf("stderr:\n%s", f.err.String())
	}
}

func TestSkillInstallPromptAndFlags(t *testing.T) {
	f := setup(t)
	// Without a terminal, require --global or --local.
	f.expect(2, "skill", "install")
	if !strings.Contains(f.err.String(), "--global or --local") {
		t.Errorf("missing flag error:\n%s", f.err.String())
	}
	// Passing both flags is wrong usage.
	f.expect(2, "skill", "install", "--global", "--local")
	if !strings.Contains(f.err.String(), "not both") {
		t.Errorf("both flags error:\n%s", f.err.String())
	}
	// At a terminal without a flag, ask which scope to use.
	t.Cleanup(cli.AnswerSkillScopeWith("local"))
	f.terminal = true
	out := f.expect(0, "--repo", f.repo, "skill", "install")
	if !strings.Contains(out, "common/agents/skills/aqt-rig: installed (1.2.3)") {
		t.Errorf("terminal prompt output:\n%s", out)
	}
}

func TestSkillInstallJSONEnvelope(t *testing.T) {
	f := setup(t)
	doc := document(t, f.expect(0, "--repo", f.repo, "skill", "install", "--local", "--json"))
	if doc["command"] != "skill install" || doc["exit_code"] != 0.0 {
		t.Fatalf("envelope: %v", doc)
	}
	result, _ := doc["result"].(map[string]any)
	targets, _ := result["targets"].([]any)
	if result["scope"] != "local" || result["version"] != "1.2.3" || result["repo"] != f.repo || len(targets) != 1 {
		t.Fatalf("result: %v", result)
	}
	target, _ := targets[0].(map[string]any)
	if target["path"] != "common/agents/skills/aqt-rig" || target["outcome"] != "installed" {
		t.Errorf("target: %v", target)
	}
}

func TestSkillPrintWritesEmbeddedSkill(t *testing.T) {
	f := setup(t)
	if out := f.expect(0, "skill", "print"); out != string(rigskill.Markdown) {
		t.Errorf("skill print output differs from embedded SKILL.md")
	}
	doc := document(t, f.expect(0, "skill", "print", "--json"))
	result, _ := doc["result"].(map[string]any)
	if doc["command"] != "skill print" || result["text"] != string(rigskill.Markdown) {
		t.Errorf("skill print --json: %v", doc)
	}
	if out := f.expect(0, "skill", "print", "codes.md"); !strings.Contains(out, "# Codes and states") {
		t.Errorf("skill print codes.md:\n%s", out)
	}
	f.expect(2, "skill", "print", "nope.md")
	if !strings.Contains(f.err.String(), "the skill has no file nope.md; it has SKILL.md, ") {
		t.Errorf("unknown file error:\n%s", f.err.String())
	}
}
