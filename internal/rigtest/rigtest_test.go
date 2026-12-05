package rigtest_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/rigtest"
	"github.com/Aquitano/aqt-rig/internal/rigts"
)

// TestMain is also the child that evaluates rig.ts, since Evaluate starts this test binary again.
func TestMain(m *testing.M) {
	code, child := rigts.Child(os.Args[1:], os.Stdout, os.Stderr)
	if !child {
		code = m.Run()
	}
	os.Exit(code) //nolint:forbidigo // A test binary has no main to return the code to.
}

// The lock file rigtest writes is the one aqt-rig build writes from the same TypeScript, so a
// test that uses rigtest reads what a user's repo would give.
func TestTheLockFileIsWhatTheBuildWrites(t *testing.T) {
	configs := map[string]rigtest.Config{
		"two profiles and a default": {
			Profiles: map[string]rigtest.Profile{
				"main": {OS: config.Linux, Use: []string{"base"}, Vars: map[string]string{"REGISTRY": "registry.example.test", "FLAG": "yes"}},
				"work": {OS: config.Linux, Use: []string{"base", "work"}},
				"mac":  {OS: config.Mac},
			},
			Default: map[config.OS]string{config.Linux: "main", config.Mac: "mac"},
			Modules: []rigtest.Module{
				{Dir: "base", Generate: rigtest.Paths{{"~/.npmrc", "npmrc.template"}, {"~/.gitconfig", "gitconfig.template"}}},
				{Dir: "work", Install: []rigtest.Step{{Name: "broken", Check: "false", Run: "exit 1"}}},
			},
		},
		"modules that use others, nested and unused": {
			Profiles: map[string]rigtest.Profile{"dev": {OS: config.Windows, Use: []string{"linux/devbox", "shared"}}},
			Skills: &rigtest.Skills{
				Agents:   map[string]rigtest.Agent{"claude": {}, "agents": {Exclude: []string{"pdf-*"}}, "opencode": {Dir: "~/.config/opencode/skills"}},
				Requires: map[string]string{"pdf-tools": "pdftotext"},
			},
			Modules: []rigtest.Module{
				{Dir: "shared", Link: rigtest.Paths{{"~/.x", "x"}, {"~/.a", "a"}}, Clean: []string{"~", "~/.config"}},
				{Dir: "linux/devbox", Use: []string{"shared"}, AfterLink: []rigtest.Step{{Name: "two", Run: "echo <&>\nline two", Check: "false"}}},
				{Dir: "unused", Link: rigtest.Paths{{"~/.u", "u"}}},
			},
		},
		"a profile named __proto__": {
			Profiles: map[string]rigtest.Profile{"__proto__": {OS: config.Linux}},
		},
	}
	for label, c := range configs {
		t.Run(label, func(t *testing.T) {
			repo := t.TempDir()
			if err := os.WriteFile(filepath.Join(repo, "rig.yaml"), []byte("config: ts\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			rigtest.Write(t, repo, c)
			want, err := os.ReadFile(filepath.Join(repo, filepath.FromSlash(config.LockFile)))
			if err != nil {
				t.Fatal(err)
			}
			got, err := rigts.Runtime{Home: t.TempDir()}.Evaluate(context.Background(), repo)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != string(want) {
				t.Errorf("the build wrote\n%s\nrigtest wrote\n%s", got, want)
			}
		})
	}
}
