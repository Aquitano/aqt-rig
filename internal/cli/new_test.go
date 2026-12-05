package cli_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/cli"
	"github.com/Aquitano/aqt-rig/internal/config"
)

// agentsOf names the agents a new repo links skills into, with their folders as written.
func agentsOf(t *testing.T, dir string) []string {
	t.Helper()
	skills, err := config.LoadSkills(dir)
	if err != nil {
		t.Fatalf("skills: %v", err)
	}
	var agents []string
	for _, a := range skills.Agents {
		agents = append(agents, a.Name+"="+a.Dir)
	}
	return agents
}

func exists(dir, file string) bool {
	_, err := os.Stat(filepath.Join(dir, filepath.FromSlash(file)))
	return err == nil
}

func TestEachAnswerOfNewWritesItsFiles(t *testing.T) {
	f := setup(t)
	tests := []struct {
		name  string
		args  []string
		check func(t *testing.T, dir string)
	}{
		{"no hook", []string{"--pre-push=false"}, func(t *testing.T, dir string) {
			t.Helper()
			if rig := mustRead(t, filepath.Join(dir, "rig.yaml")); !strings.Contains(rig, "  pre-push: false\n") {
				t.Errorf("rig.yaml:\n%s", rig)
			}
		}},
		{"ask for the runtime", []string{"--runtime-install", "ask"}, func(t *testing.T, dir string) {
			t.Helper()
			if rig := mustRead(t, filepath.Join(dir, "rig.yaml")); !strings.Contains(rig, "install: ask") {
				t.Errorf("rig.yaml:\n%s", rig)
			}
		}},
		{"no shared secrets", []string{"--secrets", "none"}, func(t *testing.T, dir string) {
			t.Helper()
			if schema := mustRead(t, filepath.Join(dir, ".env.schema")); strings.Contains(schema, "@setValuesBulk") {
				t.Errorf(".env.schema:\n%s", schema)
			}
		}},
		{"agents in TypeScript", []string{"--agents", "codex,opencode,claude"}, func(t *testing.T, dir string) {
			t.Helper()
			want := []string{"claude=~/.claude/skills", "codex=~/.codex/skills", "opencode=~/.config/opencode/skills"}
			if got := agentsOf(t, dir); !slices.Equal(got, want) {
				t.Errorf("agents %v\n%s", got, mustRead(t, filepath.Join(dir, "rig.ts")))
			}
		}},
		{"no agent", []string{"--agents="}, func(t *testing.T, dir string) {
			t.Helper()
			if got := agentsOf(t, dir); len(got) > 0 || !strings.Contains(mustRead(t, filepath.Join(dir, "rig.ts")), "    agents: {},\n") {
				t.Errorf("agents %v", got)
			}
		}},
		{"agents in YAML", []string{"--config", "yaml", "--agents", "agents,codex"}, func(t *testing.T, dir string) {
			t.Helper()
			want := []string{"agents=~/.agents/skills", "codex=~/.codex/skills"}
			if got := agentsOf(t, dir); !slices.Equal(got, want) {
				t.Errorf("agents %v\n%s", got, mustRead(t, filepath.Join(dir, "rig.yaml")))
			}
		}},
		{"workflow", []string{"--workflow"}, func(t *testing.T, dir string) {
			t.Helper()
			workflow := mustRead(t, filepath.Join(dir, ".github", "workflows", "aqt-rig.yml"))
			steps := []string{
				"AQT_RIG_REPO: ${{ github.workspace }}", "uses: actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7.0.1",
				"uses: jdx/mise-action@236a21c3b91f5db6d4e174b348674a0f0caac06d # v5.2.9", "releases/download/v1.2.3", `curl -fsSL "$url/checksums.txt" | grep ' aqt-rig_1.2.3_linux_amd64.tar.gz$' | sha256sum -c -`,
				"run: aqt-rig build\n", "run: aqt-rig validate", "run: mise exec -- tsc --noEmit",
			}
			at := 0
			for _, step := range steps {
				next := strings.Index(workflow[at:], step)
				if next < 0 {
					t.Fatalf("the workflow has no %q after the steps before it:\n%s", step, workflow)
				}
				at += next
			}
		}},
		{"workflow for YAML", []string{"--config", "yaml", "--workflow"}, func(t *testing.T, dir string) {
			t.Helper()
			workflow := mustRead(t, filepath.Join(dir, ".github", "workflows", "aqt-rig.yml"))
			if !strings.Contains(workflow, "run: aqt-rig validate") || strings.Contains(workflow, "mise") || strings.Contains(workflow, "build") {
				t.Errorf("workflow:\n%s", workflow)
			}
		}},
	}
	for i, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			dir := filepath.Join(f.home, "config", string(rune('a'+i)))
			f.expect(0, append([]string{"new", dir}, test.args...)...)
			test.check(t, dir)
		})
	}
}

// new builds the rig.ts it writes for the chosen agents, for every set of agents.
func TestTheRigTSNewWritesBuildsForEveryChoiceOfAgents(t *testing.T) {
	f := setup(t)
	names := []string{"claude", "agents", "opencode", "codex"}
	for set := range 1 << len(names) {
		var agents []string
		for i, name := range names {
			if set&(1<<i) != 0 {
				agents = append(agents, name)
			}
		}
		dir := filepath.Join(f.home, "config", strings.Join(append(agents, "none"), "-"))
		f.expect(0, "new", dir, "--agents="+strings.Join(agents, ","))
	}
}

func TestNewRefusesFlagsThatDoNotGoTogether(t *testing.T) {
	f := setup(t)
	for _, args := range [][]string{
		{"--config", "yaml", "--runtime-install", "never"},
		{"--config", "yaml", "--pre-push"},
		{"--agents", "cursor"},
	} {
		dir := filepath.Join(f.home, "config")
		f.expect(2, append([]string{"new", dir}, args...)...)
		if exists(dir, "rig.yaml") {
			t.Errorf("new %v wrote the repo", args)
		}
	}
	f.version = "dev (commit 1a2b3c4d5e6f)"
	f.expect(2, "new", filepath.Join(f.home, "config"), "--workflow")
	if !strings.Contains(f.err.String(), "this build is none") {
		t.Errorf("--workflow from a dev build:\n%s", f.err.String())
	}
}

// Without a terminal, and at one with --yes, new asks nothing and takes the defaults.
func TestNewAsksNothingWithoutATerminalOrWithYes(t *testing.T) {
	f := setup(t)
	for i, terminal := range []bool{false, true} {
		f.terminal = terminal
		dir := filepath.Join(f.home, "config", string(rune('a'+i)))
		args := []string{"new", dir}
		if terminal {
			args = append(args, "--yes")
		}
		out := f.expect(0, args...)
		if strings.Contains(out, "Config format") || strings.Contains(f.err.String(), "Config format") {
			t.Errorf("new asked:\n%s%s", out, f.err.String())
		}
		rig := mustRead(t, filepath.Join(dir, "rig.yaml"))
		if !strings.Contains(rig, "config: ts") || !strings.Contains(rig, "pre-push: true") || exists(dir, ".github") {
			t.Errorf("the defaults:\n%s", rig)
		}
	}
}

// A flag the form's answers no longer fit is wrong usage after the form too, and nothing is
// written.
func TestNewRefusesAFlagTheFormsAnswersDoNotFit(t *testing.T) {
	f := setup(t)
	f.terminal = true
	for _, test := range []struct {
		format config.Format
		flags  []string
	}{
		{config.YAML, []string{"--runtime-install", "never"}},
		{config.YAML, []string{"--pre-push=true"}},
	} {
		restore := cli.AnswerNewWith(test.format)
		dir := filepath.Join(f.home, "config")
		f.expect(2, append([]string{"new", dir}, test.flags...)...)
		restore()
		if exists(dir, "rig.yaml") {
			t.Errorf("new %v wrote the repo after the form chose %s", test.flags, test.format)
		}
	}
}
