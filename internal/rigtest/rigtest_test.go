package rigtest_test

import (
	"context"
	"os"
	"reflect"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/rigtest"
	"github.com/Aquitano/aqt-rig/internal/rigts"
)

// TestMain is also the child that evaluates rig.ts, since Evaluate starts this test binary again.
func TestMain(m *testing.M) {
	code, child := rigts.Child(os.Args[1:], os.Stdin, os.Stdout, os.Stderr)
	if !child {
		code = m.Run()
	}
	os.Exit(code) //nolint:forbidigo // A test binary has no main to return the code to.
}

// The plan rigtest gives is the one the build gives from the same TypeScript, so a test that uses
// rigtest reads what a user's repo would give.
func TestThePlanIsWhatTheBuildGives(t *testing.T) {
	configs := map[string]rigtest.Config{
		"two profiles and a default": {
			Profiles: map[string]rigtest.Profile{
				"main": {OS: config.Linux, Use: []string{"base"}},
				"work": {OS: config.Linux, Use: []string{"base", "work"}},
				"mac":  {OS: config.Mac},
			},
			Default: map[config.OS]string{config.Linux: "main", config.Mac: "mac"},
			Modules: []rigtest.Module{
				{Dir: "base", Link: rigtest.Paths{{"~/.l", "l"}}, LinkSync: true, LinkWhen: &rigtest.Cond{On: rigtest.Fact("user"), Is: "tester"}, Files: []rigtest.File{
					{Target: "~/.npmrc", Text: []any{"registry=", rigtest.Env("REGISTRY").Or("https://registry.example.test"), "\n//x/:_authToken=", rigtest.Env("TOKEN")}},
					{Target: "~/.config/app.json", JSON: map[string]any{"n": 600000, "on": true, "none": nil, "home": rigtest.Fact("home"), "list": []any{"a", rigtest.Env("FLAG")}}, When: &rigtest.Cond{Env: "MODE", Is: "work"}},
					{Target: "~/.tool.toml", Format: "toml", JSON: map[string]any{"name": rigtest.Env("NAME"), "port": 8080}, When: &rigtest.Cond{On: rigtest.Env("SIDE").Or("left"), Is: "right"}},
					{Target: "~/.modes.json", JSON: rigtest.Local(map[string]any{"model": rigtest.Env("MODEL"), "inner": rigtest.Enforce(map[string]any{"on": true}), "list": rigtest.Enforce([]any{"a"}), "theme": rigtest.Sync("dark", "dark", "light"), "voice": rigtest.Sync(true)})},
					{Target: "~/.plain", Text: []any{"just text\n"}},
					{Target: "~/.one", Text: []any{rigtest.Env("ONE")}},
				}},
				{Dir: "work", Install: []rigtest.Step{
					{Name: "broken", Check: "false", Run: "exit 1", When: &rigtest.Cond{Env: "ON", Is: true}},
					{Name: "tool", Run: "touch tool", Undo: "rm tool"},
					{Name: "build", Run: "make", Unchanged: "work/src", Env: map[string]any{"MODE": "fast", "TOKEN": rigtest.Env("TOKEN").Or("none")}},
				}},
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
			_, want, err := rigtest.Files(c)
			if err != nil {
				t.Fatal(err)
			}
			rigtest.Write(t, repo, c)
			got, err := rigts.Runtime{Home: t.TempDir()}.Evaluate(context.Background(), repo)
			if err != nil {
				t.Fatal(err)
			}
			if string(got.Plan) != string(want.Plan) || !reflect.DeepEqual(got.Files, want.Files) {
				t.Errorf("the build gave\n%s %v\nrigtest gave\n%s %v", got.Plan, got.Files, want.Plan, want.Files)
			}
		})
	}
}
