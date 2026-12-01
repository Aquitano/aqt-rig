package generated_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/generated"
	"github.com/Aquitano/aqt-rig/internal/state"
)

func TestCompareReportsEveryKindWithoutWriting(t *testing.T) {
	repo, home := t.TempDir(), t.TempDir()
	out := filepath.Join(repo, generated.OutDir)
	write := func(path, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var files []generated.File
	for _, f := range []struct{ name, template, live string }{
		{"same", "same\n", "same\n"},
		{"tmux.conf", "line one\nline two\n", "line one\nedited by an app\n"},
		{"bunfig.toml", "same\n", ""},
		{"waiting", "{{ token }}\n", "whatever\n"},
		{"npmrc", "token={{ npm_auth_token }}\n", "token=old-token\n"},
	} {
		template := filepath.Join(repo, f.name+".template")
		write(template, f.template)
		if f.live != "" {
			write(filepath.Join(out, f.name), f.live)
		}
		files = append(files, generated.File{Target: "~/." + f.name, Name: f.name, Template: template})
	}
	env := generated.Env{Repo: repo, Home: home, Store: state.Open(home), Variables: map[string]string{"npm_auth_token": "new-token"}}
	got := map[string]generated.Comparison{}
	for _, c := range generated.Compare(env, files, []string{"new-token"}) {
		got[c.Name] = c
	}
	want := map[string]generated.Difference{
		"same": generated.Same, "tmux.conf": generated.Differs, "bunfig.toml": generated.NotGenerated,
		"waiting": generated.WaitsForValues, "npmrc": generated.Differs,
	}
	for name, difference := range want {
		if got[name].Difference != difference {
			t.Errorf("%s: %v, want %v", name, got[name].Difference, difference)
		}
	}
	diff := got["tmux.conf"].Diff
	if !strings.Contains(diff, "-edited by an app") || !strings.Contains(diff, "+line two") {
		t.Errorf("diff = %q", diff)
	}
	if npmrc := got["npmrc"]; !npmrc.Hidden || npmrc.Diff != "" {
		t.Errorf("a file with a secret showed its diff: %+v", npmrc)
	}
	if _, err := os.Stat(filepath.Join(out, "bunfig.toml")); err == nil {
		t.Error("compare wrote a file")
	}
}

func TestASecretRemovedFromTemplateAndValuesStaysHidden(t *testing.T) {
	repo, home := t.TempDir(), t.TempDir()
	template := filepath.Join(repo, "settings.template")
	if err := os.WriteFile(template, []byte("{{ service_token }}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	files := []generated.File{{Target: "~/.settings", Name: "settings", Template: template}}
	env := generated.Env{Repo: repo, Home: home, Store: state.Open(home), Variables: map[string]string{"service_token": "fixture-old-token"}}
	generated.Execute(repo, env.Store, generated.Plan(env, files))
	if err := os.WriteFile(template, []byte("token is no longer needed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	env.Variables = nil
	if c := generated.Compare(env, files, nil)[0]; !c.Hidden || strings.Contains(c.Diff, "fixture-old-token") {
		t.Errorf("comparison = %+v", c)
	}
}

func TestAMergeThatKeepsAnOldSecretKeepsItHidden(t *testing.T) {
	repo, home := t.TempDir(), t.TempDir()
	template, live := filepath.Join(repo, "settings.template"), filepath.Join(repo, generated.OutDir, "settings.json")
	write := func(path, text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	files := []generated.File{{Target: "~/.settings.json", Name: "settings.json", Template: template}}
	env := generated.Env{Repo: repo, Home: home, Store: state.Open(home), Variables: map[string]string{"service_token": "fixture-old-token"}}
	write(template, `{"token": "{{ service_token }}", "theme": "light"}`)
	generated.Execute(repo, env.Store, generated.Plan(env, files))
	write(live, `{"token": "Bearer fixture-old-token", "theme": "light"}`)
	write(template, `{"theme": "dark"}`)
	env.Variables = nil
	if o := generated.Execute(repo, env.Store, generated.Plan(env, files))[0]; o.State != generated.Merged || o.Err != nil {
		t.Fatalf("outcome = %+v", o)
	}
	if c := generated.Compare(env, files, nil)[0]; !c.Hidden || strings.Contains(c.Diff, "fixture-old-token") {
		t.Errorf("comparison = %+v", c)
	}
}

func TestAFileWithAnOldSecretHidesItsDiff(t *testing.T) {
	repo, home := t.TempDir(), t.TempDir()
	template := filepath.Join(repo, "npmrc.template")
	if err := os.WriteFile(template, []byte("token={{ npm_auth_token|none }}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repo, generated.OutDir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, generated.OutDir, "npmrc"), []byte("token=old-token\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	env := generated.Env{Repo: repo, Home: home, Store: state.Open(home)}
	c := generated.Compare(env, []generated.File{{Target: "~/.npmrc", Name: "npmrc", Template: template}}, nil)[0]
	if !c.Hidden || strings.Contains(c.Diff, "old-token") {
		t.Errorf("comparison = %+v", c)
	}
}
