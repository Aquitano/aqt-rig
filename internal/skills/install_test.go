package skills_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/links"
	"github.com/Aquitano/aqt-rig/internal/skills"
	rigskill "github.com/Aquitano/aqt-rig/skills"
)

func TestInstallGlobalWritesBothFoldersAndUpdatesOnNewRelease(t *testing.T) {
	home := t.TempDir()

	got, err := skills.InstallGlobal(home, "1.0.0 (commit abc1234)")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Display != "~/.claude/skills/aqt-rig" || got[1].Display != "~/.agents/skills/aqt-rig" {
		t.Fatalf("targets = %+v", got)
	}
	for _, r := range got {
		if r.Outcome != skills.Installed || r.Version != "1.0.0" {
			t.Errorf("%s: got %+v, want installed 1.0.0", r.Display, r)
		}
		data, err := os.ReadFile(filepath.Join(r.Path, "SKILL.md"))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(data), "name: aqt-rig") || !strings.Contains(string(data), "Written by aqt-rig 1.0.0;") {
			t.Errorf("%s SKILL.md:\n%s", r.Display, data)
		}
	}

	// Re-running the same release leaves both unchanged.
	again, err := skills.InstallGlobal(home, "1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range again {
		if r.Outcome != skills.Unchanged || r.Previous != "1.0.0" {
			t.Errorf("second run %s: got %+v, want unchanged", r.Display, r)
		}
	}

	// A reference file that differs from the release is written again, as is one that is gone.
	codes := filepath.Join(got[0].Path, "codes.md")
	if err := os.WriteFile(codes, []byte("edited"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(got[1].Path, "codes.md")); err != nil {
		t.Fatal(err)
	}
	repaired, err := skills.InstallGlobal(home, "1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range repaired {
		if r.Outcome != skills.Updated {
			t.Errorf("repair run %s: got %+v, want updated", r.Display, r)
		}
		if data, err := os.ReadFile(filepath.Join(r.Path, "codes.md")); err != nil || !strings.Contains(string(data), "# Codes and states") {
			t.Errorf("%s codes.md not written again: %q, %v", r.Display, data, err)
		}
	}

	// Re-running a newer release updates both copies.
	updated, err := skills.InstallGlobal(home, "1.1.0")
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range updated {
		if r.Outcome != skills.Updated || r.Previous != "1.0.0" || r.Version != "1.1.0" {
			t.Errorf("upgrade run %s: got %+v, want updated 1.0.0 -> 1.1.0", r.Display, r)
		}
		data, err := os.ReadFile(filepath.Join(r.Path, "SKILL.md"))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(data), "Written by aqt-rig 1.1.0;") {
			t.Errorf("%s not updated:\n%s", r.Display, data)
		}
	}
}

// A folder where a reference file goes stops the update before it writes, so the old skill stays.
func TestAnUpdateWithAFolderInTheWayLeavesTheOldSkill(t *testing.T) {
	home := t.TempDir()
	got, err := skills.InstallGlobal(home, "1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	dir := got[0].Path
	before, err := os.ReadFile(filepath.Join(dir, "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(dir, "config.md")
	if err := os.Remove(config); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(config, 0o750); err != nil {
		t.Fatal(err)
	}
	if _, err := skills.InstallGlobal(home, "1.1.0"); err == nil {
		t.Error("an update over a folder in the way passed")
	}
	if after, err := os.ReadFile(filepath.Join(dir, "SKILL.md")); err != nil || string(after) != string(before) {
		t.Errorf("SKILL.md changed although the update stopped:\n%s", after)
	}
}

func TestInstallLocalUsesConfiguredSkillSource(t *testing.T) {
	repo := t.TempDir()

	got, err := skills.InstallLocal(repo, "custom/skills", "1.2.3")
	if err != nil {
		t.Fatal(err)
	}
	if got.Outcome != skills.Installed || got.Display != "custom/skills/aqt-rig" {
		t.Fatalf("got %+v", got)
	}
	data, err := os.ReadFile(filepath.Join(repo, "custom", "skills", "aqt-rig", "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), string(rigskill.Markdown[strings.Index(string(rigskill.Markdown), "# aqt-rig"):])) {
		t.Errorf("installed file does not carry embedded skill body")
	}
}

// Git stages nothing behind a link, so sync would never commit a skill written there.
func TestInstallLocalRefusesALinkOnTheWayInsideTheRepo(t *testing.T) {
	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, "shared"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := links.Make(filepath.Join(repo, "common"), filepath.Join(repo, "shared")); err != nil {
		t.Fatal(err)
	}
	if _, err := skills.InstallLocal(repo, "common/agents/skills", "1.2.3"); err == nil || !strings.Contains(err.Error(), "is a link") {
		t.Fatalf("got %v, want a refusal that names the link", err)
	}
	if _, err := os.Lstat(filepath.Join(repo, "shared", "agents")); !os.IsNotExist(err) {
		t.Errorf("wrote behind the link: %v", err)
	}
}

func TestInstallNeverOverwritesForeignSkillFolderOrLink(t *testing.T) {
	home := t.TempDir()
	// Put a foreign folder at ~/.claude/skills/aqt-rig and a link at ~/.agents/skills/aqt-rig.
	claudeDir := filepath.Join(home, ".claude", "skills", "aqt-rig")
	if err := os.MkdirAll(claudeDir, 0o750); err != nil {
		t.Fatal(err)
	}
	foreignText := "---\nname: aqt-rig\n---\n# my own skill\n"
	if err := os.WriteFile(filepath.Join(claudeDir, "SKILL.md"), []byte(foreignText), 0o600); err != nil {
		t.Fatal(err)
	}

	other := filepath.Join(t.TempDir(), "aqt-rig")
	if err := os.MkdirAll(other, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(other, "SKILL.md"), skills.Render(rigskill.Markdown, "0.9.0"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := links.Make(filepath.Join(home, ".agents", "skills", "aqt-rig"), other); err != nil {
		t.Fatal(err)
	}

	got, err := skills.InstallGlobal(home, "1.2.3")
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range got {
		if r.Outcome != skills.Foreign {
			t.Errorf("%s: got %+v, want foreign", r.Display, r)
		}
	}
	if data, err := os.ReadFile(filepath.Join(claudeDir, "SKILL.md")); err != nil || string(data) != foreignText {
		t.Errorf("foreign SKILL.md changed: %q, %v", data, err)
	}
	if data, err := os.ReadFile(filepath.Join(other, "SKILL.md")); err != nil || !strings.Contains(string(data), "Written by aqt-rig 0.9.0;") {
		t.Errorf("linked target was modified through the link: %q, %v", data, err)
	}
}
