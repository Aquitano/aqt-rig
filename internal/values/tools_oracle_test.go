package values

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/secrets"
)

type oracleRun struct {
	// Files are those of the repo, by name.
	Files map[string]string
	// Varlock is the text of the program on the PATH, or empty for the one on this machine's PATH.
	Varlock   string
	Environ   []string
	NotChosen bool
	Calls     []oracleCall
	// Git is empty for a repo that is no checkout, or the .gitignore of one.
	Git     *string
	Tracked []string
	Answers []string
}

type oracleValue struct {
	Text               string
	Missing, Sensitive []string
}

type oracleRead struct {
	Error, Unread, Hint             string
	Names                           []string
	Values                          []oracleValue
	Sensitive, Problems, Missing    []string
	Hints, Hidden                   []string
	Unguarded                       []string
	Ignored                         bool
	Asked                           []string
	Ask, Described, Local, Recorded string
	LocalMode                       os.FileMode
}

type oraclePrompter struct {
	answers, asked []string
}

func (p *oraclePrompter) ReadLine(_ context.Context, prompt string) (string, error) {
	p.asked = append(p.asked, prompt)
	if len(p.answers) == 0 {
		return "", io.EOF
	}
	answer := p.answers[0]
	p.answers = p.answers[1:]
	return answer, nil
}

func (p *oraclePrompter) ReadSecret(ctx context.Context, prompt string) (string, error) {
	return p.ReadLine(ctx, "secret "+prompt)
}

func (p *oraclePrompter) Confirm(context.Context, string) (bool, error) {
	return false, errors.New("nothing to confirm")
}

func (q oracleRun) answer(t *testing.T) oracleRead {
	t.Helper()
	root := t.TempDir()
	home, repo, bin := filepath.Join(root, "home"), filepath.Join(root, "repo"), filepath.Join(root, "bin")
	for _, dir := range []string{home, repo, bin} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for name, text := range q.Files {
		path := filepath.Join(repo, name)
		if err := errors.Join(os.WriteFile(path, []byte(text), 0o600), os.Chmod(path, 0o644)); err != nil {
			t.Fatal(err)
		}
	}
	path := bin + ":" + os.Getenv("PATH")
	if q.Varlock != "" {
		path = bin + ":/usr/bin:/bin"
		if err := os.WriteFile(filepath.Join(bin, "varlock"), []byte(q.Varlock), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if q.Git != nil {
		git := func(args ...string) {
			if out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v %s", args, err, out)
			}
		}
		if err := os.WriteFile(filepath.Join(repo, ".gitignore"), []byte(*q.Git), 0o600); err != nil {
			t.Fatal(err)
		}
		git("init", "-q")
		for _, file := range q.Tracked {
			git("add", "-f", file)
		}
	}
	environ := append([]string{"PATH=" + path, "RECORD=" + filepath.Join(root, "record")}, q.Environ...)
	getenv := func(name string) string {
		if name == "PATH" {
			return path
		}
		return ""
	}
	var plan config.Plan
	for _, call := range q.Calls {
		plan.Calls = append(plan.Calls, call.call(t))
	}
	ctx := context.Background()
	tools := secrets.Tools{Home: home, Repo: repo, Getenv: getenv, Environ: environ, NotChosen: q.NotChosen}
	m, err := Load(ctx, tools, plan, map[config.Fact]string{config.FactUser: "me"})
	if err != nil {
		return oracleRead{Error: "failed"}
	}
	out := oracleRead{Names: Names(plan), Problems: m.Problems, Missing: m.Missing(plan), Hidden: m.Hidden()}
	if m.Unread() != nil {
		out.Unread = strings.ReplaceAll(m.Unread().Error(), root, "ROOT")
		out.Problems = out.Problems[1:]
	}
	for _, name := range slices.Sorted(maps.Keys(m.loaded.Items)) {
		if m.loaded.Items[name].Sensitive {
			out.Sensitive = append(out.Sensitive, name)
		}
	}
	for _, name := range out.Names {
		r := m.Resolve(config.Value{Kind: config.Reference, Ref: &config.Ref{Kind: config.RefEnv, Name: name}})
		out.Values = append(out.Values, oracleValue{r.Plain(), r.Missing, r.Sensitive})
		out.Hints = append(out.Hints, m.Hint([]string{name}))
	}
	out.Hint = m.Hint(out.Names)
	unguarded, err := FindUnguarded(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range unguarded {
		out.Unguarded = append(out.Unguarded, u.Problem())
	}
	if out.Ignored, err = LocalIgnored(ctx, repo); err != nil {
		t.Fatal(err)
	}
	if len(q.Answers) > 0 {
		prompter := &oraclePrompter{answers: q.Answers}
		var described bytes.Buffer
		if err := m.Ask(ctx, append(out.Missing, "UNDECLARED"), prompter, &described); err != nil {
			out.Ask = err.Error()
		}
		out.Asked, out.Described = prompter.asked, described.String()
	}
	local, _ := os.ReadFile(filepath.Join(repo, Local))
	if info, err := os.Stat(filepath.Join(repo, Local)); err == nil {
		out.LocalMode = info.Mode().Perm()
	}
	record, _ := os.ReadFile(filepath.Join(root, "record"))
	out.Local, out.Recorded = string(local), strings.ReplaceAll(string(record), root, "ROOT")
	return out
}

// TestOracleLoad reads the values of the repos the tests of crates/rig-tools made.
func TestOracleLoad(t *testing.T) {
	dir := os.Getenv("AQT_RIG_ORACLE")
	if dir == "" {
		t.Skip("cargo test runs this")
	}
	in, err := os.ReadFile(filepath.Join(dir, "in"))
	if err != nil {
		t.Fatal(err)
	}
	var questions []oracleRun
	if err := json.Unmarshal(in, &questions); err != nil {
		t.Fatal(err)
	}
	answers := make([]oracleRead, 0, len(questions))
	for _, q := range questions {
		answers = append(answers, q.answer(t))
	}
	out, err := json.Marshal(answers)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "out"), out, 0o600); err != nil {
		t.Fatal(err)
	}
}
