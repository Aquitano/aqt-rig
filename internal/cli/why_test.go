package cli_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// whyRepo is the fixture with base/rig.ts calling a link, a step that checks it, and a file that
// holds only where MODE is "x".
func whyRepo(t *testing.T) *fixture {
	t.Helper()
	f := setup(t)
	f.write(f.repo, "base/toolrc", "tool\n")
	f.writeBase(`m.link("~/.toolrc", "base/toolrc");`, "m.step(\"tool\", { check: exists(\"~/.toolrc\"), run: shell`true` });", `m.when(env.MODE.is("x"), () => {
    m.text("~/.other", "x");
  });`)
	return f
}

// writeBase makes base/rig.ts the module base with calls, one per line from line 4.
func (f *fixture) writeBase(calls ...string) {
	f.t.Helper()
	f.write(f.repo, "base/rig.ts", "import { env, exists, shell, type Machine } from \"aqt-rig\";\n\nexport function base(m: Machine) {\n  "+strings.Join(calls, "\n  ")+"\n}\n")
}

func TestWhyNamesTheLineOfEachCallForAPath(t *testing.T) {
	t.Parallel()
	f := whyRepo(t)
	want := "link ~/.toolrc\n  at      base/rig.ts:4:9\n  via     rig.ts:8:9\n  source  base/toolrc\n" +
		"step tool\n  at      base/rig.ts:5:9\n  via     rig.ts:8:9\n"
	for _, path := range []string{"~/.toolrc", filepath.Join(f.home, ".toolrc")} {
		if out := f.expect(0, "--repo", f.repo, "why", path); !strings.HasSuffix(out, want) {
			t.Errorf("why %s:\n%s\nwant it to end in:\n%s", path, out, want)
		}
	}
	if out := f.expect(0, "--repo", f.repo, "why", "~/.other"); !strings.Contains(out, "  when    env.MODE.is(\"x\")\n") {
		t.Errorf("why of a file under m.when:\n%s", out)
	}
}

func TestWhyOfAPathNothingDeclaresExitsOne(t *testing.T) {
	t.Parallel()
	f := whyRepo(t)
	f.expect(1, "--repo", f.repo, "why", "~/.toolr")
	if !strings.Contains(f.err.String(), "~/.toolr: no call of profile main declares it; did you mean ~/.toolrc?") {
		t.Errorf("stderr:\n%s", f.err.String())
	}
}

// --json says where each leaf of a file comes from, and never shows a secret's value.
func TestWhyJSONSaysWhereEachLeafComesFrom(t *testing.T) {
	t.Parallel()
	f := whyRepo(t)
	needVarlock(t)
	f.write(f.repo, ".env.schema", "# ---\n# @sensitive=false\nGIT_EMAIL=\nNPM_AUTH_TOKEN=\n")
	f.write(f.repo, ".env.local", "GIT_EMAIL=me@example.test\nNPM_AUTH_TOKEN=s3cr3t-value\n")
	f.writeBase(`m.json("~/.npm.json", { model: "opus", email: env.GIT_EMAIL, token: env.NPM_AUTH_TOKEN, user: m.user });`)
	out := f.expect(0, "--repo", f.repo, "why", "--json", "~/.npm.json")
	if strings.Contains(out, "s3cr3t-value") {
		t.Fatalf("why showed a secret:\n%s", out)
	}
	var report struct {
		Path     string `json:"path"`
		Profile  string `json:"profile"`
		Declared []struct {
			ID     string `json:"id"`
			At     string `json:"at"`
			Leaves []struct {
				Key       string `json:"key"`
				Source    string `json:"source"`
				Name      string `json:"name"`
				Value     any    `json:"value"`
				Available bool   `json:"available"`
			} `json:"leaves"`
		} `json:"declared"`
	}
	if err := json.Unmarshal([]byte(out), &report); err != nil || report.Path != "~/.npm.json" || report.Profile != "main" || len(report.Declared) != 1 {
		t.Fatalf("%v:\n%s", err, out)
	}
	var got []string
	for _, leaf := range report.Declared[0].Leaves {
		got = append(got, strings.Join([]string{leaf.Key, leaf.Source, leaf.Name, toText(leaf.Value), boolText(leaf.Available)}, " "))
	}
	want := []string{
		"model literal  opus yes",
		"email env GIT_EMAIL me@example.test yes",
		"token env NPM_AUTH_TOKEN  yes",
		"user fact user tester yes",
	}
	if !slices.Equal(got, want) || report.Declared[0].At != "base/rig.ts:4:9" {
		t.Errorf("leaves:\n%s\nwant:\n%s\nat %s", strings.Join(got, "\n"), strings.Join(want, "\n"), report.Declared[0].At)
	}
}

func toText(value any) string {
	if value == nil {
		return ""
	}
	text, _ := value.(string)
	return text
}

func boolText(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

// why says for each leaf whether aqt-rig wrote it, found it already so, or does not hold it yet,
// and never what was there before.
func TestWhySaysWhichLeavesAqtRigHolds(t *testing.T) {
	t.Parallel()
	f := whyRepo(t)
	f.writeBase(`m.json("~/.app.json", { model: "opus", theme: "dark", font: "mono" });`)
	f.write(f.home, ".app.json", `{"model": "opus", "font": "serif-before"}`)
	if out := f.expect(0, "--repo", f.repo, "why", "~/.app.json"); !strings.Contains(out, "sets    theme: \"dark\"; aqt-rig does not hold it yet") {
		t.Errorf("before apply:\n%s", out)
	}
	f.expect(0, "--repo", f.repo, "apply")
	out := f.expect(0, "--repo", f.repo, "why", "~/.app.json")
	for _, want := range []string{"model: \"opus\"; aqt-rig found it already so", "theme: \"dark\"; aqt-rig wrote it", "font: \"mono\"; aqt-rig does not hold it yet"} {
		if !strings.Contains(out, want) {
			t.Errorf("why after apply does not say %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "serif-before") {
		t.Errorf("why showed a value the file held before:\n%s", out)
	}
}

// why holds a leaf only while the records of its file show that aqt-rig wrote it as it is now.
func TestWhySaysWhichLeavesTheRecordsHold(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		// Each of applied is base/rig.ts for one apply in turn. then, when set, is written after the
		// last apply, so why reads calls no apply has seen.
		applied []string
		then    string
		// mode is the value of MODE, which needs Varlock, or empty for none.
		mode string
		path string
		want []string
	}{
		{
			name:    "a key that holds a dot is one key, found by the key and not its printed name",
			applied: []string{`m.json("~/.app.json", { "literal.dot": "x" });`},
			path:    "~/.app.json",
			want:    []string{`literal.dot: "x"; aqt-rig wrote it`},
		},
		{
			name: "a file written whole holds only the leaves of the parts that hold here",
			applied: []string{`m.gitconfig("~/.gitconfig", { user: { name: "me" } });
  m.when(env.MODE.is("ssh"), () => {
    m.gitconfig("~/.gitconfig", { gpg: { format: "ssh" } });
  });`},
			mode: "gpg",
			path: "~/.gitconfig",
			want: []string{`user.name: "me"; aqt-rig wrote it`, `gpg.format: "ssh"; aqt-rig does not hold it yet`},
		},
		{
			name:    "a file written whole holds no leaf added since the last apply",
			applied: []string{`m.ini("~/.npmrc", { fund: false });`},
			then:    `m.ini("~/.npmrc", { fund: false, "save-exact": true });`,
			path:    "~/.npmrc",
			want:    []string{"sets    save-exact: true; aqt-rig does not hold it yet"},
		},
		{
			name:    "a file written whole holds the leaf once an apply wrote it",
			applied: []string{`m.ini("~/.npmrc", { fund: false });`, `m.ini("~/.npmrc", { fund: false, "save-exact": true });`},
			path:    "~/.npmrc",
			want:    []string{"sets    save-exact: true; aqt-rig wrote it"},
		},
		{
			name:    "a target that leaves the home folder is found by the plan's own target",
			applied: []string{`m.ini("~/../outside.ini", { fund: false });`},
			path:    "~/../outside.ini",
			want:    []string{"sets    fund: false; aqt-rig wrote it"},
		},
		{
			name:    "records of another format belong to another file, even when it renders the same",
			applied: []string{`m.text("~/.npmrc", "fund=false\n");`},
			then:    `m.ini("~/.npmrc", { fund: false });`,
			path:    "~/.npmrc",
			want:    []string{"sets    fund: false; aqt-rig does not hold it yet"},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			f := whyRepo(t)
			if c.mode != "" {
				needVarlock(t)
				f.write(f.repo, ".env.schema", "# ---\n# @sensitive=false\nMODE=\n")
				f.write(f.repo, ".env.local", "MODE="+c.mode+"\n")
			}
			for _, calls := range c.applied {
				f.writeBase(calls)
				f.expect(0, "--repo", f.repo, "apply")
			}
			if c.then != "" {
				f.writeBase(c.then)
			}
			out := f.expect(0, "--repo", f.repo, "why", c.path)
			for _, want := range c.want {
				if !strings.Contains(out, want) {
					t.Errorf("why does not say %q:\n%s", want, out)
				}
			}
		})
	}
}

// fakeVarlock writes a varlock into dir that answers --version with 1.25.0 and prints stdout with exitCode.
func fakeVarlock(t *testing.T, dir string, exitCode int, stdout string) {
	t.Helper()
	out := filepath.Join(dir, "varlock.out")
	path := filepath.Join(dir, "varlock")
	text := fmt.Sprintf("#!/bin/sh\nif [ \"$1\" = --version ]; then echo 1.25.0; exit 0; fi\n/bin/cat '%s'\nexit %d\n", out, exitCode)
	if runtime.GOOS == "windows" {
		path += ".cmd"
		text = fmt.Sprintf("@echo off\r\nif \"%%~1\"==\"--version\" (\r\n  echo 1.25.0\r\n  exit /b 0\r\n)\r\ntype \"%s\"\r\nexit /b %d\r\n", out, exitCode)
	}
	for file, content := range map[string]string{out: stdout, path: text} {
		if err := os.WriteFile(file, []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

func TestWhyShowsTheOrFallbackWhenAnOptionalValueIsUnset(t *testing.T) {
	t.Parallel()
	f := whyRepo(t)
	bin := t.TempDir()
	fakeVarlock(t, bin, 0, `{"config":{"GIT_SIGNING_FORMAT":{"isSensitive":false},"GIT_EDITOR":{"value":"nvim","isSensitive":false}}}`)
	f.env["PATH"] = bin
	f.write(f.repo, ".env.schema", "# ---\n# @optional @sensitive=false\nGIT_SIGNING_FORMAT=\n# @optional @sensitive=false\nGIT_EDITOR=\n")
	f.writeBase(`m.gitconfig("~/.gitconfig", {
    gpg: { format: env.GIT_SIGNING_FORMAT.or("openpgp") },
    core: { editor: env.GIT_EDITOR.or("vi") },
  });`)
	f.expect(0, "--repo", f.repo, "apply")
	out := f.expect(0, "--repo", f.repo, "why", "~/.gitconfig")
	for _, want := range []string{
		`gpg.format: env.GIT_SIGNING_FORMAT, not set here, falls back to "openpgp"; aqt-rig wrote it`,
		`core.editor: env.GIT_EDITOR, here "nvim"; aqt-rig wrote it`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("why did not say %q:\n%s", want, out)
		}
	}
	raw := f.expect(0, "--repo", f.repo, "why", "--json", "~/.gitconfig")
	var report struct {
		Declared []struct {
			Leaves []struct {
				Key       string `json:"key"`
				Value     any    `json:"value"`
				Available bool   `json:"available"`
				Fallback  bool   `json:"fallback"`
			} `json:"leaves"`
		} `json:"declared"`
	}
	if err := json.Unmarshal([]byte(raw), &report); err != nil || len(report.Declared) != 1 || len(report.Declared[0].Leaves) != 2 {
		t.Fatalf("why --json: %v\n%s", err, raw)
	}
	if got := report.Declared[0].Leaves[0]; got.Key != "gpg.format" || got.Value != "openpgp" || got.Available || !got.Fallback {
		t.Errorf("fallback leaf in --json = %+v", got)
	}
}

func TestSettingModes(t *testing.T) {
	t.Parallel()
	f := setup(t)
	declare := func(v string) {
		f.write(f.repo, "base/rig.ts", `import { initial, track, type Machine } from "aqt-rig";
export function base(m: Machine) {
 m.json("~/.app.json",{model:"opus",theme:initial("dark"),existing:initial(false),notifications:track(`+v+`),allow:["read"]});
}`)
	}
	f.write(f.home, ".app.json", `{"existing":true}`)
	declare("true")
	run := func() map[string]any {
		f.expect(0, "--repo", f.repo, "apply")
		data, err := os.ReadFile(filepath.Join(f.home, ".app.json"))
		var result map[string]any
		if err != nil || json.Unmarshal(data, &result) != nil {
			t.Fatalf("read settings: %v", err)
		}
		return result
	}
	if first := run(); first["theme"] != "dark" || first["existing"] != true || first["notifications"] != true {
		t.Fatal(first)
	}
	f.write(f.home, ".app.json", `{"model":"other","notifications":false,"allow":["read","write"],"app":true}`)
	if next := run(); next["model"] != "opus" || next["notifications"] != false || next["theme"] != nil || next["existing"] != nil || next["app"] != true || len(next["allow"].([]any)) != 2 {
		t.Fatal(next)
	}
	f.write(f.home, ".app.json", `{"model":"opus","notifications":true}`)
	declare("false")
	if next := run(); next["notifications"] != false {
		t.Fatal(next)
	}
}
