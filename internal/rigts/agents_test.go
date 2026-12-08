package rigts_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Aquitano/aqt-rig/internal/rigts"
)

// agentsPlan builds a repo whose profile of os calls agents(m, options) and lists what the
// profile asks for, one line per link, file and skills folder, in the order made.
func agentsPlan(t *testing.T, os, options string) ([]string, error) {
	t.Helper()
	root := t.TempDir()
	write(t, root, "rig.yaml", "")
	write(t, root, "rig.ts", `import { env, profile, rig } from "aqt-rig";
import { agents } from "aqt-rig/agents";
import { opencode } from "aqt-rig/agents/adapters/opencode";

export default rig({ profiles: { p: profile("`+os+`", (m) => {
  agents(m, `+options+`);
}) } });
`)
	built, err := rigts.Runtime{Home: t.TempDir()}.Evaluate(t.Context(), root)
	if err != nil {
		return nil, err
	}
	var plan struct {
		Profiles map[string]struct {
			Calls []struct {
				Kind, Target, Source, Format, At string
				Doc                              json.RawMessage
			}
			Skills []struct {
				Dir, At string
				Options json.RawMessage
			}
		}
	}
	if err := json.Unmarshal(built.Plan, &plan); err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, c := range plan.Profiles["p"].Calls {
		if c.Kind == "link" {
			lines = append(lines, fmt.Sprintf("link %s %s at %s", c.Target, c.Source, c.At))
		} else {
			lines = append(lines, fmt.Sprintf("%s %s %s", c.Format, c.Target, c.Doc))
		}
	}
	for _, s := range plan.Profiles["p"].Skills {
		lines = append(lines, fmt.Sprintf("skills %s %s", s.Dir, s.Options))
	}
	return lines, nil
}

func TestAgentsSetsUpEachAgentFromItsAdapter(t *testing.T) {
	for _, c := range []struct {
		name, os, options string
		want              []string
	}{
		{
			"instructions and skills", "linux", `{ instructions: "AGENTS.md", for: { claude: {}, codex: { skills: { only: ["review"] } } }, skills: { exclude: ["old"], requires: { pdf: "pdftotext" } } }`,
			[]string{
				"link ~/.claude/CLAUDE.md AGENTS.md at rig.ts:6:9", "link ~/.codex/AGENTS.md AGENTS.md at rig.ts:6:9",
				`skills ~/.claude/skills {"exclude":["old"],"requires":{"pdf":"pdftotext"}}`,
				`skills ~/.agents/skills {"only":["review"],"exclude":["old"],"requires":{"pdf":"pdftotext"}}`,
			},
		},
		{
			"an option replaces a field of the adapter", "linux", `{ instructions: "AGENTS.md", for: { claude: { instructionsFile: "~/work/CLAUDE.md", skillsDir: undefined } } }`,
			[]string{"link ~/work/CLAUDE.md AGENTS.md at rig.ts:6:9"},
		},
		{
			"false turns a part off", "linux", `{ instructions: "AGENTS.md", for: { opencode: { skills: false, mcp: false } }, mcp: { docs: { url: "https://mcp.example.com" } } }`,
			[]string{"link ~/.config/opencode/AGENTS.md AGENTS.md at rig.ts:6:9"},
		},
		{
			"an agent aqt-rig does not know", "linux", `{ instructions: "AGENTS.md", for: { cursor: { instructionsFile: "~/.cursor/AGENTS.md", skillsDir: "~/.cursor/skills" } } }`,
			[]string{"link ~/.cursor/AGENTS.md AGENTS.md at rig.ts:6:9", `skills ~/.cursor/skills {"exclude":[]}`},
		},
		{
			"an adapter of the repo's own", "linux", `{ instructions: "AGENTS.md", for: { opencode: { skills: false } }, adapters: { opencode: { ...opencode, instructionsFile: "~/oc/AGENTS.md" } } }`,
			[]string{"link ~/oc/AGENTS.md AGENTS.md at rig.ts:6:9"},
		},
		{
			"settings in the agent's own file and format", "linux", `{ instructions: "AGENTS.md", for: { claude: { skills: false, settings: { model: "opus" } }, codex: { skills: false, settings: { model: "gpt" } } } }`,
			[]string{
				"link ~/.claude/CLAUDE.md AGENTS.md at rig.ts:6:9", `json ~/.claude/settings.json {"model":"opus"}`,
				"link ~/.codex/AGENTS.md AGENTS.md at rig.ts:6:9", `toml ~/.codex/config.toml {"model":"gpt"}`,
			},
		},
		{
			"subagents into each agent that has a folder", "linux", `{ instructions: "AGENTS.md", subagents: "agents", for: { claude: { skills: false }, codex: { skills: false } } }`,
			[]string{
				"link ~/.claude/CLAUDE.md AGENTS.md at rig.ts:6:9", "link ~/.claude/agents agents at rig.ts:6:9",
				"link ~/.codex/AGENTS.md AGENTS.md at rig.ts:6:9",
			},
		},
		{
			"MCP servers and a gateway", "linux", `{ instructions: "AGENTS.md", for: { claude: { skills: false }, codex: { skills: false }, opencode: { skills: false } },
  mcp: { docs: { url: "https://mcp.example.com", token: env.DOCS } }, gateway: { anthropic: "https://gw.example.com", openai: "https://gw.example.com/v1" } }`,
			[]string{
				"link ~/.claude/CLAUDE.md AGENTS.md at rig.ts:6:9",
				`json ~/.claude/settings.json {"env":{"ANTHROPIC_BASE_URL":"https://gw.example.com"}}`,
				"link ~/.codex/AGENTS.md AGENTS.md at rig.ts:6:9",
				`toml ~/.codex/config.toml {"model_provider":"gateway","model_providers":{"gateway":{"name":"gateway","base_url":"https://gw.example.com/v1","requires_openai_auth":true}}}`,
				"link ~/.config/opencode/AGENTS.md AGENTS.md at rig.ts:6:9",
				`json ~/.config/opencode/opencode.json {"providers":{"anthropic":{"settings":{"baseURL":"https://gw.example.com/v1"}},"openai":{"settings":{"baseURL":"https://gw.example.com/v1"}}}}`,
				`text ~/.config/mcp-tokens/token-docs {"$rig":{"env":"DOCS"}}`,
				`json ~/.claude.json {"mcpServers":{"docs":{"type":"http","url":"https://mcp.example.com","headersHelper":"printf '{\"Authorization\":\"Bearer %s\"}' \"$(cat \"$HOME/.config/mcp-tokens/token-docs\")\""}}}`,
				`toml ~/.codex/config.toml {"mcp_servers":{"docs":{"url":"https://mcp.example.com","http_headers_helper":"printf '{\"Authorization\":\"Bearer %s\"}' \"$(cat \"$HOME/.config/mcp-tokens/token-docs\")\""}}}`,
				`json ~/.config/opencode/opencode.json {"mcp":{"servers":{"docs":{"type":"remote","url":"https://mcp.example.com","headers":{"Authorization":"Bearer {file:~/.config/mcp-tokens/token-docs}"}}}}}`,
			},
		},
		{
			"OpenCode's v1 format", "linux", `{ instructions: "AGENTS.md", for: { opencode: { skills: false, format: "v1" } }, mcp: { docs: { url: "https://mcp.example.com" } } }`,
			[]string{
				"link ~/.config/opencode/AGENTS.md AGENTS.md at rig.ts:6:9",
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

func TestAgentsRefusesWhatAnAgentCannotDo(t *testing.T) {
	for _, c := range []struct{ name, os, options, want string }{
		{"an unknown agent without instructions", "linux", `{ instructions: "AGENTS.md", for: { cursor: {} } }`, "agents(): aqt-rig knows no agent cursor; give it instructionsFile"},
		{"skills for an agent without a skills folder", "linux", `{ instructions: "AGENTS.md", for: { claude: { skillsDir: undefined, skills: { only: ["review"] } } } }`, "agents(): claude has no skills folder"},
		{"a token Codex cannot read on Windows", "windows", `{ instructions: "AGENTS.md", for: { codex: {} }, mcp: { docs: { url: "https://mcp.example.com", token: env.DOCS } } }`, "agents(): Codex on Windows cannot read the token of the MCP server docs"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if _, err := agentsPlan(t, c.os, c.options); err == nil || !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), "at rig.ts:6:") {
				t.Errorf("Evaluate = %v, want %q at the line of agents()", err, c.want)
			}
		})
	}
}

func TestAnImportOfAModuleAqtRigDoesNotServeFails(t *testing.T) {
	_, _, _, err := build(t, `import { agents } from "aqt-rig/agent";`, "")
	if err == nil || !strings.Contains(err.Error(), "aqt-rig has no module aqt-rig/agent; it serves aqt-rig/agents") {
		t.Errorf("Build = %v", err)
	}
}

func TestBuildWritesTheLibraryForAnEditorAndRemovesWhatItNoLongerHas(t *testing.T) {
	root := t.TempDir()
	write(t, root, "rig.yaml", "")
	index := filepath.Join(root, ".rig", "lib", "agents", "index.ts")
	if err := rigts.WriteLib(root, "1.2.3"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(index)
	if err != nil || !strings.HasPrefix(string(data), "// Written by aqt-rig 1.2.3 from the library built into it") || !strings.Contains(string(data), "export function agents(") {
		t.Fatalf("%s: %v\n%s", index, err, data)
	}
	old := time.Now().Add(-time.Hour).Truncate(time.Second)
	if err := os.Chtimes(index, old, old); err != nil {
		t.Fatal(err)
	}
	write(t, root, ".rig/lib/agents/adapters/gone.ts", strings.Replace(string(data), "export function agents(", "export function gone(", 1))
	write(t, root, ".rig/lib/agents/mine.ts", "export const mine = 1;\n")
	if err := rigts.WriteLib(root, "1.2.3"); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(index); err != nil || !info.ModTime().Equal(old) {
		t.Errorf("a file whose bytes did not change was written again: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, ".rig", "lib", "agents", "adapters", "gone.ts")); !os.IsNotExist(err) {
		t.Errorf("a file aqt-rig wrote and the library no longer has is still there: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, ".rig", "lib", "agents", "mine.ts")); err != nil {
		t.Errorf("a file aqt-rig did not write was removed: %v", err)
	}
	if err := rigts.WriteLib(root, "1.2.4"); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(index); !strings.HasPrefix(string(data), "// Written by aqt-rig 1.2.4 ") {
		t.Errorf("another release did not rewrite the header:\n%s", data)
	}
}

func TestValidateReadsThePathsOfTsconfigAsTscDoes(t *testing.T) {
	root := t.TempDir()
	write(t, root, "modules/agents.ts", "import { agents } from \"aqt-rig/agents\";\n")
	write(t, root, "tsconfig.json", "{\n  // tsc reads comments and a comma before a bracket\n  \"compilerOptions\": { \"paths\": { \"aqt-rig/*\": [\"./.rig/lib/*\"], }, },\n}\n")
	if file := rigts.UnmappedLibImport(t.Context(), root); file != "" {
		t.Errorf("UnmappedLibImport = %q for a tsconfig.json that maps aqt-rig/*", file)
	}
	write(t, root, "tsconfig.json", "{ \"compilerOptions\": { \"paths\": { \"aqt-rig\": [\"./.rig/aqt-rig.ts\"] } }, \"exclude\": [\"aqt-rig/*\"] }\n")
	if file := rigts.UnmappedLibImport(t.Context(), root); file != "modules/agents.ts" {
		t.Errorf("UnmappedLibImport = %q, want modules/agents.ts when only exclude names aqt-rig/*", file)
	}
}
