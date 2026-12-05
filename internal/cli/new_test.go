package cli_test

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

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
		{"no shared secrets", []string{"--secrets", "none"}, func(t *testing.T, dir string) {
			t.Helper()
			if schema := mustRead(t, filepath.Join(dir, ".env.schema")); strings.Contains(schema, "@setValuesBulk") {
				t.Errorf(".env.schema:\n%s", schema)
			}
		}},
		{"agents", []string{"--agents", "codex,opencode,claude"}, func(t *testing.T, dir string) {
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
		{"workflow", []string{"--workflow"}, func(t *testing.T, dir string) {
			t.Helper()
			workflow := mustRead(t, filepath.Join(dir, ".github", "workflows", "aqt-rig.yml"))
			steps := []string{
				"AQT_RIG_REPO: ${{ github.workspace }}", "uses: actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7.0.1",
				"uses: jdx/mise-action@236a21c3b91f5db6d4e174b348674a0f0caac06d # v5.2.9", "releases/download/v1.2.3", `curl -fsSL "$url/checksums.txt" | grep ' aqt-rig_1.2.3_linux_amd64.tar.gz$' | sha256sum -c -`,
				"run: aqt-rig validate", "run: aqt-rig build\n", "run: mise exec -- tsc --noEmit",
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
		if strings.Contains(out, "Shared secrets") || strings.Contains(f.err.String(), "Shared secrets") {
			t.Errorf("new asked:\n%s%s", out, f.err.String())
		}
		rig := mustRead(t, filepath.Join(dir, "rig.yaml"))
		if !strings.Contains(rig, "pre-push: true") || exists(dir, ".github") {
			t.Errorf("the defaults:\n%s", rig)
		}
	}
}

// The next steps name the repo and the other home in a form PowerShell, or sh off Windows, reads
// back as written: no wildcard, variable or quote in a path changes it.
func TestNewNamesTheRepoAndAnotherHomeInTheNextStepsAsWritten(t *testing.T) {
	f := setup(t)
	other := t.TempDir()
	dir := filepath.Join(f.home, "[x] $a 'b’c")
	out := f.expect(0, "--home", other, "new", dir)
	repo := "'" + f.home + `/[x] $a '\''b’c'`
	if runtime.GOOS == "windows" {
		repo = "'" + f.home + `\[x] $a ''b’’c'`
	}
	flags := " --repo " + repo + " --home " + printed(other)
	setUp := "aqt-rig init" + flags
	if runtime.GOOS == "linux" {
		setUp += " --no-timer"
	}
	for _, want := range []string{"aqt-rig apply --dry-run" + flags + "  ", setUp + "  "} {
		if !strings.Contains(out, want) {
			t.Errorf("the next steps do not say %s:\n%s", want, out)
		}
	}
	if strings.Contains(out, " cd ") || strings.Contains(out, "these commands are for PowerShell") != (runtime.GOOS == "windows") {
		t.Errorf("the next steps:\n%s", out)
	}
}

// A shell with AQT_RIG_HOME set would send the next steps to that home without --home.
func TestNewRepeatsAnOwnHomeFlagWhileAQTRIGHOMEIsSet(t *testing.T) {
	f := setup(t)
	f.env["AQT_RIG_HOME"] = t.TempDir()
	dir := filepath.Join(f.home, "config")
	out := f.expect(0, "--home", f.home, "new", dir)
	flags := " --repo " + printed(dir) + " --home " + printed(f.home) + "  "
	if !strings.Contains(out, "aqt-rig apply --dry-run"+flags) || !strings.Contains(out, "aqt-rig init"+flags) {
		t.Errorf("the next steps leave out --home %s:\n%s", f.home, out)
	}
}

func TestNewPrintsNoCommandToCopyForAPathWithALineBreak(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows allows no line break in a file name")
	}
	f := setup(t)
	out := f.expect(0, "new", filepath.Join(f.home, "a\nb"))
	if !strings.Contains(out, "a path holds a line break, so type aqt-rig apply --dry-run and then aqt-rig init by hand, with --repo\n") || strings.Contains(out, "--repo '") {
		t.Errorf("new with a line break in the path:\n%s", out)
	}
}
