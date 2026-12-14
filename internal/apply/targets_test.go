package apply_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/apply"
	"github.com/Aquitano/aqt-rig/internal/rigtest"
	"github.com/Aquitano/aqt-rig/internal/values"
)

// The one question names only what a yes replaces: nothing of a call whose condition does not
// hold here, and no key that already holds what the profile wants from a value of the machine.
func TestTheQuestionNamesOnlyWhatAYesReplaces(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.write(".env.schema", "# ---\n\n# @sensitive=false\nGIT_EMAIL=\n")
	m.write(values.Local, "GIT_EMAIL=me@example.test\n")
	here := &rigtest.Cond{On: rigtest.Fact("home"), Is: m.home}
	elsewhere := &rigtest.Cond{On: rigtest.Fact("home"), Is: "/nowhere"}
	m.setModule(rigtest.Module{Dir: "common", Link: rigtest.Paths{{"~/.tool.conf", "tool.conf"}}, LinkWhen: here, Files: []rigtest.File{
		{Target: "~/.here.json", JSON: map[string]any{"a": 1}, When: here},
		{Target: "~/.mail.json", JSON: map[string]any{"email": rigtest.Env("GIT_EMAIL")}},
	}})
	m.write("other/other.conf", "other\n")
	m.config.Modules = append(m.config.Modules, rigtest.Module{
		Dir: "other", Link: rigtest.Paths{{"~/.other.conf", "other.conf"}}, LinkWhen: elsewhere,
		Files: []rigtest.File{{Target: "~/.elsewhere.json", JSON: map[string]any{"a": 1}, When: elsewhere}},
	})
	m.config.Profiles["main"] = rigtest.Profile{OS: m.os, Use: []string{"common", "other"}}
	rigtest.Write(t, m.repo, m.config)
	for path, content := range map[string]string{".tool.conf": "mine\n", ".other.conf": "mine\n", ".here.json": `{"a": 2}`, ".elsewhere.json": `{"a": 2}`, ".mail.json": `{"email": "me@example.test"}`} {
		m.writeHome(path, content)
	}
	yes := m.applyAtTerminal("main")
	if len(yes.asked) != 1 || !strings.Contains(yes.asked[0], "~/.tool.conf (a real file)") || !strings.Contains(yes.asked[0], "~/.here.json a") ||
		strings.Contains(yes.asked[0], "other.conf") || strings.Contains(yes.asked[0], "elsewhere.json") || strings.Contains(yes.asked[0], "mail.json") {
		t.Fatalf("questions: %q\n%s", yes.asked, strings.Join(m.lines, "\n"))
	}
	if m.read(".tool.conf") != "tool\n" || !strings.Contains(m.read(".here.json"), "1") || m.read(".other.conf") != "mine\n" || m.read(".elsewhere.json") != `{"a": 2}` {
		t.Errorf("tool.conf %q, here.json %q, other.conf %q, elsewhere.json %q", m.read(".tool.conf"), m.read(".here.json"), m.read(".other.conf"), m.read(".elsewhere.json"))
	}
}

func TestAYesLeavesASkillFolderAStepPutInPlaceOfTheOneItNamed(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	skill := filepath.Join(m.home, ".agents", "skills", "alpha")
	if err := os.MkdirAll(skill, 0o755); err != nil {
		t.Fatal(err)
	}
	m.setModule(rigtest.Module{Dir: "common", Install: []rigtest.Step{{
		Name: "swap", Run: `rm -rf "$HOME/.agents/skills/alpha" && mkdir "$HOME/.agents/skills/alpha" && echo mine > "$HOME/.agents/skills/alpha/SKILL.md"`,
	}}})
	env := m.env("main")
	p := &transcript{}
	env.Prompter = p
	if _, err := apply.Run(context.Background(), env, apply.Options{}); err != nil {
		t.Fatal(err)
	}
	if m.read(".agents/skills/alpha/SKILL.md") != "mine\n" || len(p.asked) != 1 {
		t.Errorf("asked %q; the folder a step put there is replaced: %q %v", p.asked, m.read(".agents/skills/alpha/SKILL.md"), m.lines)
	}
}
