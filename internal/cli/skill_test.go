package cli_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/cli"
	"github.com/Aquitano/aqt-rig/internal/lock"
	"github.com/Aquitano/aqt-rig/internal/rigtest"
	"github.com/Aquitano/aqt-rig/internal/state"
	rigskill "github.com/Aquitano/aqt-rig/skills"
)

func TestSkillInstallGlobalInstallsUpdatesAndSkipsForeign(t *testing.T) {
	f := setup(t)
	// --global works even when no config repo exists.
	if err := os.RemoveAll(f.repo); err != nil {
		t.Fatal(err)
	}
	for _, run := range []struct {
		version string
		// foreign puts a skill aqt-rig did not write in the claude folder before the run.
		foreign        bool
		claude, agents string
	}{
		{"1.0.0", false, "installed (1.0.0)", "installed (1.0.0)"},
		{"1.1.0", false, "updated from 1.0.0 to 1.1.0", "updated from 1.0.0 to 1.1.0"},
		{"1.2.0", true, "not written by aqt-rig, so it stays", "updated from 1.1.0 to 1.2.0"},
	} {
		if run.foreign {
			f.write(f.home, ".claude/skills/aqt-rig/SKILL.md", "---\nname: aqt-rig\n---\n# custom\n")
		}
		f.version = run.version
		out := f.expect(0, "skill", "install", "--global")
		for _, want := range []string{"~/.claude/skills/aqt-rig: " + run.claude, "~/.agents/skills/aqt-rig: " + run.agents} {
			if !strings.Contains(out, want) {
				t.Errorf("skill install --global of %s does not say %q:\n%s", run.version, want, out)
			}
		}
	}
}

// The folder is the from of the profile this machine would apply, here the default for its OS.
func TestSkillInstallLocalUsesTheSourceOfTheProfile(t *testing.T) {
	f := setup(t)
	f.config.Skills = &rigtest.Skills{From: "shared/skills", Agents: map[string]rigtest.Agent{"claude": {}}}
	rigtest.Write(t, f.repo, f.config)

	out := f.expect(0, "--repo", f.repo, "skill", "install", "--local")
	if !strings.Contains(out, "shared/skills/aqt-rig: installed (1.2.3)") || !exists(f.repo, "shared/skills/aqt-rig/SKILL.md") {
		t.Errorf("local install output:\n%s", out)
	}
}

func TestSkillInstallLocalRefusesASourceOutsideTheRepoOrNoSource(t *testing.T) {
	f := setup(t)
	f.expect(1, "--repo", f.repo, "skill", "install", "--local")
	if !strings.Contains(f.err.String(), "profile main links no shared skills, so it names no folder for them") {
		t.Errorf("without m.skills, stderr:\n%s", f.err.String())
	}
	f.config.Skills = &rigtest.Skills{From: "../skills", Agents: map[string]rigtest.Agent{"claude": {}}}
	rigtest.Write(t, f.repo, f.config)
	f.expect(1, "--repo", f.repo, "skill", "install", "--local")
	if !strings.Contains(f.err.String(), "from: ../skills is outside the repo") || exists(filepath.Dir(f.repo), "skills") {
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
	f.config.Skills = &rigtest.Skills{Agents: map[string]rigtest.Agent{"claude": {}}}
	rigtest.Write(t, f.repo, f.config)
	t.Cleanup(cli.AnswerSkillScopeWith("local"))
	f.terminal = true
	out := f.expect(0, "--repo", f.repo, "skill", "install")
	if !strings.Contains(out, "common/agents/skills/aqt-rig: installed (1.2.3)") {
		t.Errorf("terminal prompt output:\n%s", out)
	}
}

func TestSkillInstallJSONEnvelope(t *testing.T) {
	f := setup(t)
	f.config.Skills = &rigtest.Skills{Agents: map[string]rigtest.Agent{"claude": {}}}
	rigtest.Write(t, f.repo, f.config)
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
	if !strings.Contains(f.err.String(), "SKILL.md") {
		t.Errorf("unknown file error:\n%s", f.err.String())
	}
}

func TestGlobalSkillWritersLeaveAnInstallInProgressAlone(t *testing.T) {
	t.Parallel()
	f := setup(t)
	held, err := lock.Take(filepath.Join(state.Open(f.home).Dir(), "skills.lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = held.Release() }()
	dir := filepath.Join(f.home, "new")
	f.expect(1, "skill", "install", "--global")
	f.expect(1, "new", dir, "--yes", "--skill", "global")
	f.expect(1, "--repo", f.repo, "apply")
	for _, path := range []string{"new", ".npmrc", ".agents/skills/aqt-rig", ".claude/skills/aqt-rig"} {
		if exists(f.home, path) {
			t.Errorf("%s was written during another install", path)
		}
	}
}

func TestApplyCanInstallTheGlobalSkillFromAStep(t *testing.T) {
	t.Parallel()
	f := setup(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	f.setModule(rigtest.Module{Dir: "base", Install: []rigtest.Step{{
		Name: "skill", Check: "false",
		Run: asBinary + `=1 "$RIG_BINARY" --home "$HOME" skill install --global`,
		Env: map[string]any{"RIG_BINARY": filepath.ToSlash(exe)},
	}}})
	f.expect(0, "--repo", f.repo, "apply")
	if !exists(f.home, ".agents/skills/aqt-rig/SKILL.md") {
		t.Fatal("apply did not install the global skill")
	}
}
