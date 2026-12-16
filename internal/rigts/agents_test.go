package rigts_test

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/rigts"
)

// agentsPlan builds a repo whose profile of os calls agents(m, options) from its copy of the module
// and lists what the profile asks for, one line per link, file, step and skills folder, in the order
// made, a link with the line of rig.ts that led to it.
func agentsPlan(t *testing.T, os string, options ...string) ([]string, error) {
	t.Helper()
	root := t.TempDir()
	write(t, root, "rig.yaml", "")
	write(t, root, "rig.ts", `import { env, profile, rig } from "aqt-rig";
import { agents } from "aqt-rig/agents";
import { opencode } from "aqt-rig/agents/adapters/opencode";

export default rig({ profiles: { p: profile("`+os+`", (m) => {
  agents(m, `+strings.Join(options, ");\n  agents(m, ")+`);
}) } });
`)
	if _, err := rigts.Add(t.Context(), root, "agents", "dev"); err != nil {
		t.Fatal(err)
	}
	built, err := rigts.Runtime{Home: t.TempDir()}.Evaluate(t.Context(), root)
	if err != nil {
		return nil, err
	}
	var plan struct {
		Profiles map[string]struct {
			Calls []struct {
				Kind, Target, Source, Format, Name string
				Via                                []string
				Doc                                json.RawMessage
				Env, Check, Run                    map[string]string
			}
			Skills []struct {
				Dir, From, At string
				Options       json.RawMessage
			}
		}
	}
	if err := json.Unmarshal(built.Plan, &plan); err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, c := range plan.Profiles["p"].Calls {
		switch c.Kind {
		case "link":
			lines = append(lines, fmt.Sprintf("link %s %s via %s", c.Target, c.Source, c.Via[len(c.Via)-1]))
		case "step":
			lines = append(lines, fmt.Sprintf("step %s check %v run %v env %v", c.Name, c.Check, c.Run, c.Env))
		default:
			lines = append(lines, fmt.Sprintf("%s %s %s", c.Format, c.Target, c.Doc))
		}
	}
	for _, s := range plan.Profiles["p"].Skills {
		lines = append(lines, fmt.Sprintf("skills %s from %s %s", s.Dir, s.From, s.Options))
	}
	return lines, nil
}

func TestAgentsSetsUpEachAgentFromItsAdapter(t *testing.T) {
	for _, c := range []struct {
		name, os, options string
		want              []string
	}{
		{
			"instructions and skills", "linux", `{ instructions: "AGENTS.md", for: { claude: {}, codex: { skills: { only: ["review"] } } }, skills: { from: "skills", exclude: ["old"], requires: { pdf: "pdftotext" } } }`,
			[]string{
				"link ~/.claude/CLAUDE.md AGENTS.md via rig.ts:6:9", "link ~/.codex/AGENTS.md AGENTS.md via rig.ts:6:9",
				`skills ~/.claude/skills from skills {"exclude":["old"],"requires":{"pdf":"pdftotext"}}`,
				`skills ~/.agents/skills from skills {"only":["review"],"exclude":["old"],"requires":{"pdf":"pdftotext"}}`,
			},
		},
		{
			"OpenCode alone uses the shared folder", "linux", `{ instructions: "AGENTS.md", for: { opencode: {} }, skills: { from: "skills" } }`,
			[]string{"link ~/.config/opencode/AGENTS.md AGENTS.md via rig.ts:6:9", `skills ~/.agents/skills from skills {"exclude":[]}`},
		},
		{
			"an option replaces a field of the adapter", "linux", `{ instructions: "AGENTS.md", for: { claude: { instructionsFile: "~/work/CLAUDE.md", skillsDir: undefined } }, skills: { from: "skills" } }`,
			[]string{"link ~/work/CLAUDE.md AGENTS.md via rig.ts:6:9"},
		},
		{
			"false turns a part off", "linux", `{ instructions: "AGENTS.md", for: { opencode: { skills: false, mcp: false } }, skills: { from: "skills" }, mcp: { docs: { url: "https://mcp.example.com" } } }`,
			[]string{"link ~/.config/opencode/AGENTS.md AGENTS.md via rig.ts:6:9"},
		},
		{
			"an agent aqt-rig does not know", "linux", `{ instructions: "AGENTS.md", for: { cursor: { instructionsFile: "~/.cursor/AGENTS.md", skillsDir: "~/.cursor/skills" } }, skills: { from: "skills" } }`,
			[]string{"link ~/.cursor/AGENTS.md AGENTS.md via rig.ts:6:9", `skills ~/.cursor/skills from skills {"exclude":[]}`},
		},
		{
			"a shipped adapter spread into an entry", "linux", `{ instructions: "AGENTS.md", for: { opencode: { ...opencode, skills: false, instructionsFile: "~/oc/AGENTS.md" } }, skills: false }`,
			[]string{"link ~/oc/AGENTS.md AGENTS.md via rig.ts:6:9"},
		},
		{
			"settings in the agent's own file and format", "linux", `{ instructions: "AGENTS.md", for: { claude: { settings: { model: "opus" } }, codex: { settings: { model: "gpt" } } }, skills: false }`,
			[]string{
				"link ~/.claude/CLAUDE.md AGENTS.md via rig.ts:6:9", `json ~/.claude/settings.json {"model":"opus"}`,
				"link ~/.codex/AGENTS.md AGENTS.md via rig.ts:6:9", `toml ~/.codex/config.toml {"model":"gpt"}`,
			},
		},
		{
			"subagents into each agent that has a folder", "linux", `{ instructions: "AGENTS.md", subagents: "agents", for: { claude: {}, codex: {} }, skills: false }`,
			[]string{
				"link ~/.claude/CLAUDE.md AGENTS.md via rig.ts:6:9", "link ~/.claude/agents agents via rig.ts:6:9",
				"link ~/.codex/AGENTS.md AGENTS.md via rig.ts:6:9",
			},
		},
		{
			"MCP servers and a gateway", "linux", `{ instructions: "AGENTS.md", for: { claude: {}, codex: {}, opencode: {} }, skills: false,
  mcp: { docs: { url: "https://mcp.example.com", token: env.DOCS } }, gateway: { anthropic: "https://gw.example.com", openai: "https://gw.example.com/v1" } }`,
			[]string{
				"link ~/.claude/CLAUDE.md AGENTS.md via rig.ts:6:9",
				`json ~/.claude/settings.json {"env":{"ANTHROPIC_BASE_URL":"https://gw.example.com"}}`,
				"link ~/.codex/AGENTS.md AGENTS.md via rig.ts:6:9",
				`toml ~/.codex/config.toml {"model_provider":"gateway","model_providers":{"gateway":{"name":"gateway","base_url":"https://gw.example.com/v1","requires_openai_auth":true}}}`,
				"link ~/.config/opencode/AGENTS.md AGENTS.md via rig.ts:6:9",
				`json ~/.config/opencode/opencode.json {"providers":{"anthropic":{"settings":{"baseURL":"https://gw.example.com/v1"}},"openai":{"settings":{"baseURL":"https://gw.example.com/v1"}}}}`,
				`text ~/.config/mcp-tokens/token-docs {"$rig":{"env":"DOCS"}}`,
				`json ~/.claude.json {"mcpServers":{"docs":{"type":"http","url":"https://mcp.example.com","headersHelper":"printf '{\"Authorization\":\"Bearer %s\"}' \"$(cat \"$HOME/.config/mcp-tokens/token-docs\")\""}}}`,
				`toml ~/.codex/config.toml {"mcp_servers":{"docs":{"url":"https://mcp.example.com","http_headers_helper":"printf '{\"Authorization\":\"Bearer %s\"}' \"$(cat \"$HOME/.config/mcp-tokens/token-docs\")\""}}}`,
				`json ~/.config/opencode/opencode.json {"mcp":{"servers":{"docs":{"type":"remote","url":"https://mcp.example.com","headers":{"Authorization":"Bearer {file:~/.config/mcp-tokens/token-docs}"}}}}}`,
			},
		},
		{
			"install", "linux", `{ instructions: "AGENTS.md", for: { claude: { install: true }, codex: { install: true }, opencode: { install: true } }, skills: false }`,
			[]string{
				"link ~/.claude/CLAUDE.md AGENTS.md via rig.ts:6:9",
				"step claude-install check map[exists:~/.local/bin/claude] run map[installer:https://claude.ai/install.sh] env map[]",
				"link ~/.codex/AGENTS.md AGENTS.md via rig.ts:6:9",
				`step codex-install check map[onPath:codex] run map[shell:set -o pipefail; curl -fsSL https://chatgpt.com/codex/install.sh | PATH="$HOME/.local/bin:$PATH" sh] env map[CODEX_NON_INTERACTIVE:1]`,
				"link ~/.config/opencode/AGENTS.md AGENTS.md via rig.ts:6:9",
				`step opencode-install check map[onPath:opencode] run map[shell:set -o pipefail; curl -fsSL https://opencode.ai/v2/install | bash -s -- --no-modify-path && mkdir -p "$HOME/.local/bin" && ln -sf "$HOME/.opencode/bin/opencode" "$HOME/.local/bin/opencode"] env map[]`,
			},
		},
		{
			"OpenCode's v1 format", "linux", `{ instructions: "AGENTS.md", for: { opencode: { format: "v1" } }, skills: false, mcp: { docs: { url: "https://mcp.example.com" } } }`,
			[]string{
				"link ~/.config/opencode/AGENTS.md AGENTS.md via rig.ts:6:9",
				`json ~/.config/opencode/opencode.json {"mcp":{"docs":{"type":"remote","url":"https://mcp.example.com"}}}`,
			},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, err := agentsPlan(t, c.os, c.options)
			if err != nil || !slices.Equal(got, c.want) {
				t.Errorf("%v\n%s\nwant:\n%s", err, strings.Join(got, "\n"), strings.Join(c.want, "\n"))
			}
		})
	}
}

func TestAgentsSharesSkillsAcrossCallsWithDifferentInstructions(t *testing.T) {
	got, err := agentsPlan(t, "linux",
		`{ instructions: "opencode.md", for: { opencode: { skills: { only: ["git-*", "review"] } } }, skills: { from: "skills" } }`,
		`{ instructions: "codex.md", for: { codex: { skills: { only: ["review", "git-*"] } } }, skills: { from: "skills" } }`)
	want := []string{
		"link ~/.config/opencode/AGENTS.md opencode.md via rig.ts:6:9",
		"link ~/.codex/AGENTS.md codex.md via rig.ts:7:9",
		`skills ~/.agents/skills from skills {"only":["git-*","review"],"exclude":[]}`,
	}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("%v\n%s\nwant:\n%s", err, strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestAgentsRefusesWhatAnAgentCannotDo(t *testing.T) {
	for _, c := range []struct{ name, os, options, want string }{
		{"different filters for the same folder", "linux", `{ instructions: "AGENTS.md", for: { codex: { skills: { exclude: ["private-*"] } }, opencode: {} }, skills: { from: "skills" } }`, "codex and opencode share ~/.agents/skills but request different skills"},
		{"a folder another agent shares, inside m.when", "linux", `{ instructions: "AGENTS.md", for: { codex: {} }, skills: { from: "skills" } }); m.when(env.X.is("1"), () => agents(m, { instructions: "AGENTS.md", for: { opencode: {} }, skills: { from: "skills" } })`, "m.skills() cannot be inside m.when()"},
		{"an unknown agent without instructions", "linux", `{ instructions: "AGENTS.md", for: { cursor: {} }, skills: false }`, "agents(): aqt-rig knows no agent cursor; give it instructionsFile"},
		{"skills for an agent without a skills folder", "linux", `{ instructions: "AGENTS.md", for: { claude: { skillsDir: undefined, skills: { only: ["review"] } } }, skills: { from: "skills" } }`, "agents(): claude has no skills folder"},
		{"a token Codex cannot read on Windows", "windows", `{ instructions: "AGENTS.md", for: { codex: {} }, skills: false, mcp: { docs: { url: "https://mcp.example.com", token: env.DOCS } } }`, "agents(): Codex on Windows cannot read the token of the MCP server docs"},
		{"install for an agent aqt-rig does not know", "linux", `{ instructions: "AGENTS.md", for: { cursor: { instructionsFile: "~/.cursor/AGENTS.md", install: true } }, skills: false }`, "agents(): aqt-rig cannot install cursor"},
		{"OpenCode's install on Windows", "windows", `{ instructions: "AGENTS.md", for: { opencode: { install: true } }, skills: false }`, "agents(): aqt-rig installs OpenCode only on macOS and Linux"},
		{"no word on the shared skills", "linux", `{ instructions: "AGENTS.md", for: { claude: {} } } as never`, `agents(): skills names the folder of the repo that holds the shared skills, as in skills: { from: "common/agents/skills" }, or is false for none`},
	} {
		t.Run(c.name, func(t *testing.T) {
			if _, err := agentsPlan(t, c.os, c.options); err == nil || !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), "lib/agents/") {
				t.Errorf("Evaluate = %v, want %q at a line of the copy", err, c.want)
			}
		})
	}
}

// rig.ts imports only the helper from aqt-rig. A module of the library is the repo's own copy, so
// an import of one fails on its line and names what makes the copy.
func TestAnImportOfAModuleOfTheLibraryFailsOnItsLine(t *testing.T) {
	for _, c := range []struct{ name, specifier, want string }{
		{"a module", "aqt-rig/agents/adapters/opencode", `imports "aqt-rig/agents/adapters/opencode", but aqt-rig serves only "aqt-rig"; aqt-rig module add agents copies the module into lib/agents`},
		{"a module the library does not have", "aqt-rig/agent", `imports "aqt-rig/agent", but aqt-rig serves only "aqt-rig", and its library has no module agent; it has agents`},
	} {
		t.Run(c.name, func(t *testing.T) {
			root, _, _, err := build(t, `import "./base/mods.ts";`, "", "base/mods.ts", "import type { Adapter } from \""+c.specifier+"\";\nimport { opencode } from \""+c.specifier+"\";\nexport { opencode };\n")
			if err == nil || !strings.Contains(err.Error(), "base/mods.ts:2: "+c.want) {
				t.Errorf("Build = %v, want %q on base/mods.ts:2", err, c.want)
			}
			t.Cleanup(config.UsePlan(root, config.Built{Err: err}))
			if _, problems := config.Check(root); len(problems) != 1 || problems[0].Path != "base/mods.ts" || problems[0].Line != 2 {
				t.Errorf("Check = %v, want the one problem on base/mods.ts:2", problems)
			}
		})
	}
}

func TestAnAwaitedImportOfAModuleOfTheLibraryFailsOnItsLine(t *testing.T) {
	root, _, _, err := build(t, `import "./base/mods.ts";`, "", "base/mods.ts", "// a module\nconst { opencode } = await import(\"aqt-rig/agents/adapters/opencode\");\nexport { opencode };\n")
	t.Cleanup(config.UsePlan(root, config.Built{Err: err}))
	if _, problems := config.Check(root); len(problems) != 1 || problems[0].Path != "base/mods.ts" || problems[0].Line != 2 {
		t.Errorf("Check = %v, want the one problem on base/mods.ts:2", problems)
	}
}

// .rig/lib/ is what an earlier aqt-rig wrote, so an import of it fails alike whether a stale copy
// is still on disk or not.
func TestAnImportFromTheOldLibFolderFailsWithOrWithoutItsFiles(t *testing.T) {
	const want = "imports .rig/lib/agents/index.ts, which an earlier aqt-rig wrote and this one no longer reads; import the repo's own copy from lib/agents, which aqt-rig module add agents makes"
	rig := `import "./base/mods.ts";`
	mods := "import { opencode } from \"../.rig/lib/agents/index.ts\";\nexport { opencode };\n"
	for name, files := range map[string][]string{
		"without the files": {"base/mods.ts", mods},
		"with stale files":  {"base/mods.ts", mods, ".rig/lib/agents/index.ts", "export const opencode = 1;\n"},
	} {
		t.Run(name, func(t *testing.T) {
			_, _, _, err := build(t, rig, "", files...)
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("Build = %v, want %q", err, want)
			}
		})
	}
}
