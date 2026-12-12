package values_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/secrets"
	"github.com/Aquitano/aqt-rig/internal/values"
)

const schema = `# Your email for git commits
# @required @sensitive=false
GIT_EMAIL=
# @sensitive=false
GIT_SIGNING_FORMAT=openpgp
# @required
NPM_AUTH_TOKEN=
`

type prompter struct {
	answers []string
	secret  []string
}

func (p *prompter) ReadLine(context.Context, string) (string, error) {
	if len(p.answers) == 0 {
		return "", io.EOF
	}
	answer := p.answers[0]
	p.answers = p.answers[1:]
	return answer, nil
}

func (p *prompter) ReadSecret(ctx context.Context, prompt string) (string, error) {
	p.secret = append(p.secret, prompt)
	return p.ReadLine(ctx, prompt)
}

func (p *prompter) Confirm(context.Context, string) (bool, error) { return false, nil }

// repo writes a repo with the schema, and a plan whose one text file reads the names.
func repo(t *testing.T, names ...string) (secrets.Tools, config.Plan) {
	t.Helper()
	if _, err := exec.LookPath("varlock"); err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal("varlock is not installed")
		}
		t.Skip("varlock is not installed")
	}
	tools := secrets.Tools{Home: t.TempDir(), Repo: t.TempDir(), Getenv: os.Getenv, Environ: os.Environ()}
	write(t, tools.Repo, secrets.Schema, schema)
	return tools, fileUsing(names...)
}

func fileUsing(names ...string) config.Plan {
	parts := []config.Value{config.Text("")}
	for _, name := range names {
		parts = append(parts, config.Value{Kind: config.Reference, Ref: &config.Ref{Kind: config.RefEnv, Name: name}}, config.Text("\n"))
	}
	doc := config.Value{Kind: config.Reference, Ref: &config.Ref{Kind: config.RefFmt, Parts: parts}}
	return config.Plan{OS: config.Linux, Calls: []config.Call{{ID: "file:~/.file", Kind: config.FileCall, Target: "~/.file", Format: config.TextFile, Doc: doc}}}
}

func write(t *testing.T, dir, name, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

var facts = map[config.Fact]string{config.FactUser: "me"}

// The plan's names are left out of Varlock's environment, so a shell and the timer read the same
// values.
func TestValuesComeFromTheFilesAndNotFromTheShell(t *testing.T) {
	tools, plan := repo(t, "GIT_SIGNING_FORMAT", "GIT_EMAIL", "NPM_AUTH_TOKEN")
	write(t, tools.Repo, values.Local, "GIT_SIGNING_FORMAT=ssh\nGIT_EMAIL=me@example.test\nNPM_AUTH_TOKEN=npm_fake\n")
	tools.Environ = append(slices.Clone(tools.Environ), "GIT_EMAIL=from-the-shell@example.test")
	m, err := values.Load(context.Background(), tools, plan, facts)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"GIT_SIGNING_FORMAT": "ssh", "GIT_EMAIL": "me@example.test", "NPM_AUTH_TOKEN": "npm_fake"}
	if !reflect.DeepEqual(m.Variables, want) || len(m.Unavailable)+len(m.Problems) > 0 {
		t.Errorf("variables %v, unavailable %v, problems %v", m.Variables, m.Unavailable, m.Problems)
	}
	if !slices.Equal(m.Sensitive, []string{"NPM_AUTH_TOKEN"}) || !slices.Equal(m.Hidden(), []string{"npm_fake"}) {
		t.Errorf("sensitive %v, hidden %v", m.Sensitive, m.Hidden())
	}
	if known := m.Known(); known.Facts[config.FactUser] != "me" {
		t.Errorf("facts %v", known.Facts)
	}
}

func TestARequiredValueWithoutOneWaitsAndIsAskedFor(t *testing.T) {
	tools, plan := repo(t, "GIT_EMAIL", "UNDECLARED")
	m, err := values.Load(context.Background(), tools, plan, facts)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(m.Unavailable, "GIT_EMAIL") || !slices.Equal(m.Problems, []string{"GIT_EMAIL is required and has no value"}) {
		t.Errorf("unavailable %v, problems %v", m.Unavailable, m.Problems)
	}
	if got := m.Missing(config.Plan{}); !slices.Equal(got, []string{"GIT_EMAIL", "NPM_AUTH_TOKEN"}) {
		t.Errorf("missing without calls %v", got)
	}
}

func TestAnswersReachVarlockAsTypedAndSensitiveOnesAreNotEchoed(t *testing.T) {
	tools, plan := repo(t, "GIT_EMAIL", "NPM_AUTH_TOKEN")
	write(t, tools.Repo, values.Local, "GIT_SIGNING_FORMAT=ssh")
	m, err := values.Load(context.Background(), tools, plan, facts)
	if err != nil {
		t.Fatal(err)
	}
	typed := `it's "$HOME" ${X} C:\Users\new\tab #not a comment`
	p := &prompter{answers: []string{"me@example.test", typed}}
	var out bytes.Buffer
	if err := m.Ask(context.Background(), []string{"GIT_EMAIL", "NPM_AUTH_TOKEN"}, p, &out); err != nil {
		t.Fatal(err)
	}
	if out.String() != "Your email for git commits\n" || !slices.Equal(p.secret, []string{"NPM_AUTH_TOKEN: "}) {
		t.Errorf("descriptions %q, hidden prompts %v", out.String(), p.secret)
	}
	if m, err = values.Load(context.Background(), tools, plan, facts); err != nil {
		t.Fatal(err)
	}
	if m.Variables["NPM_AUTH_TOKEN"] != typed || m.Variables["GIT_EMAIL"] != "me@example.test" || m.Variables["GIT_SIGNING_FORMAT"] != "ssh" {
		t.Errorf("variables %v", m.Variables)
	}
	if runtime.GOOS != "windows" {
		if info, _ := os.Stat(filepath.Join(tools.Repo, values.Local)); info.Mode().Perm() != 0o600 {
			t.Errorf("mode = %v, want 0600", info.Mode().Perm())
		}
	}
}

func TestCancellingSavesNothing(t *testing.T) {
	tools, plan := repo(t)
	m, err := values.Load(context.Background(), tools, plan, facts)
	if err != nil {
		t.Fatal(err)
	}
	err = m.Ask(context.Background(), []string{"GIT_EMAIL", "NPM_AUTH_TOKEN"}, &prompter{answers: []string{"first"}}, io.Discard)
	if !errors.Is(err, values.ErrCancelled) {
		t.Fatalf("error = %v, want ErrCancelled", err)
	}
	if _, err := os.Stat(filepath.Join(tools.Repo, values.Local)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("%s was written", values.Local)
	}
}

func TestWithoutASchemaVarlockDoesNotRun(t *testing.T) {
	repo := t.TempDir()
	tools := secrets.Tools{Home: t.TempDir(), Repo: repo, Getenv: func(string) string { return "" }}
	m, err := values.Load(context.Background(), tools, fileUsing("EDITOR"), facts)
	if err != nil || len(m.Variables) > 0 || len(m.Problems) > 0 {
		t.Errorf("variables %v, problems %v: %v", m.Variables, m.Problems, err)
	}
}

func TestUserReadsTheEnvironmentInPythonsOrder(t *testing.T) {
	env := map[string]string{"USER": "second", "USERNAME": "fourth"}
	if got := values.User(func(k string) string { return env[k] }); got != "second" {
		t.Errorf("user = %s", got)
	}
}

func TestAnInvalidValueIsReportedAndNeverAskedFor(t *testing.T) {
	tools, plan := repo(t, "TIMEOUT_MS", "PORT", "GIT_EMAIL")
	write(t, tools.Repo, secrets.Schema, schema+"# @type=number(isInt=true, min=1)\nTIMEOUT_MS=\n# @sensitive=false @type=port\nPORT=\n")
	write(t, tools.Repo, values.Local, "TIMEOUT_MS='abc'\nPORT='99999999'\nGIT_EMAIL=\n")
	m, err := values.Load(context.Background(), tools, plan, facts)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"GIT_EMAIL is required and has no value",
		"PORT: Value must be a valid port number (0-65535)",
		"TIMEOUT_MS breaks its rule in .env.schema; the value is sensitive, so Varlock's message is not shown",
	}
	if !slices.Equal(m.Problems, want) {
		t.Errorf("problems %q", m.Problems)
	}
	if got := m.Missing(config.Plan{}); !slices.Equal(got, []string{"NPM_AUTH_TOKEN"}) {
		t.Errorf("asked for %v; an invalid value and a name .env.local sets are never asked for", got)
	}
	// An invalid value may come from a profile's file that wins over .env.local, which validate names.
	if hint := m.Hint([]string{"GIT_EMAIL", "TIMEOUT_MS"}); !strings.Contains(hint, "where aqt-rig validate names the file and line") {
		t.Errorf("hint for an invalid value %q", hint)
	}
	if hint := m.Hint([]string{"GIT_EMAIL"}); !strings.Contains(hint, "fix them in .env.local") {
		t.Errorf("hint for a value .env.local leaves empty %q", hint)
	}
}

// A name .env.schema does not declare is declared there, not answered or added to .env.local.
func TestANameTheSchemaDoesNotDeclareIsNeverAskedFor(t *testing.T) {
	tools, plan := repo(t, "GIT_SIGNING_FORMAT", "UNDECLARED", "PORT")
	plan.Calls = append(plan.Calls, config.Call{Kind: config.StepCall, Env: map[string]config.Value{
		"PORT": {Kind: config.Reference, Ref: &config.Ref{Kind: config.RefEnv, Name: "PORT"}},
	}})
	m, err := values.Load(context.Background(), tools, plan, facts)
	if err != nil {
		t.Fatal(err)
	}
	if got := m.Missing(plan); slices.Contains(got, "UNDECLARED") {
		t.Errorf("asked for %v", got)
	}
	if hint := m.Hint([]string{"UNDECLARED", "PORT"}); !strings.Contains(hint, "aqt-rig env add UNDECLARED. aqt-rig env add --public PORT if it may be shown") {
		t.Errorf("hint %q", hint)
	}
}

const profileSchema = `# @currentEnv=$RIG_PROFILE
# ---
# @sensitive=false
RIG_PROFILE=
# @sensitive=false
GIT_SIGNING_FORMAT=openpgp
# @required=forEnv(devbox)
DEVBOX_TOKEN=
`

// The profile the plan is for reaches Varlock as RIG_PROFILE, whatever the shell sets, so the
// profile's committed file wins over .env.local, and its own .local file over both.
func TestThePlansProfileChoosesWhichFilesVarlockLayers(t *testing.T) {
	tools, plan := repo(t, "GIT_SIGNING_FORMAT", "RIG_PROFILE")
	write(t, tools.Repo, secrets.Schema, profileSchema)
	write(t, tools.Repo, values.Local, "GIT_SIGNING_FORMAT=gpg\n")
	write(t, tools.Repo, ".env.lin", "GIT_SIGNING_FORMAT=ssh\n")
	write(t, tools.Repo, ".env.win", "GIT_SIGNING_FORMAT=x509\n")
	tools.Environ = append(slices.Clone(tools.Environ), "RIG_PROFILE=win")
	for profile, want := range map[string]string{"lin": "ssh", "mac": "gpg"} {
		plan.Profile = profile
		m, err := values.Load(context.Background(), tools, plan, facts)
		if err != nil {
			t.Fatal(err)
		}
		if got := m.Variables; got["GIT_SIGNING_FORMAT"] != want || got["RIG_PROFILE"] != profile || len(m.Hidden()) > 0 {
			t.Errorf("profile %s: variables %v, hidden %v", profile, got, m.Hidden())
		}
	}
	write(t, tools.Repo, ".env.lin.local", "GIT_SIGNING_FORMAT=none\n")
	plan.Profile = "lin"
	if m, err := values.Load(context.Background(), tools, plan, facts); err != nil || m.Variables["GIT_SIGNING_FORMAT"] != "none" {
		t.Errorf("with .env.lin.local: variables %v, %v", m.Variables, err)
	}
}

// @required=forEnv(...) is Varlock's: a value only one profile needs is asked for on that one.
func TestAValueOneProfileRequiresIsAskedForOnlyThere(t *testing.T) {
	tools, plan := repo(t)
	write(t, tools.Repo, secrets.Schema, profileSchema)
	for profile, want := range map[string][]string{"devbox": {"DEVBOX_TOKEN"}, "lin": nil} {
		plan.Profile = profile
		m, err := values.Load(context.Background(), tools, plan, facts)
		if err != nil {
			t.Fatal(err)
		}
		if got := m.Missing(plan); !slices.Equal(got, want) {
			t.Errorf("profile %s: asked for %v, want %v", profile, got, want)
		}
	}
}
