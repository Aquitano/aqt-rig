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

// .env.local overrides a default of .env.schema. The plan's names are left out of Varlock's
// environment, so a shell and the timer read the same values.
func TestValuesComeFromTheFilesAndNotFromTheShell(t *testing.T) {
	tools, plan := repo(t, "GIT_SIGNING_FORMAT", "GIT_EMAIL", "NPM_AUTH_TOKEN")
	write(t, tools.Repo, values.Local, "GIT_SIGNING_FORMAT=ssh\nGIT_EMAIL=me@example.test\nNPM_AUTH_TOKEN=npm_fake\n")
	tools.Environ = append(slices.Clone(tools.Environ), "GIT_EMAIL=from-the-shell@example.test")
	m, err := values.Load(context.Background(), tools, plan, facts)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"GIT_SIGNING_FORMAT": "ssh", "GIT_EMAIL": "me@example.test", "NPM_AUTH_TOKEN": "npm_fake"}
	if !reflect.DeepEqual(m.Values, want) || len(m.Unavailable)+len(m.Problems) > 0 {
		t.Errorf("variables %v, unavailable %v, problems %v", m.Values, m.Unavailable, m.Problems)
	}
	if !slices.Equal(m.Sensitive, []string{"NPM_AUTH_TOKEN"}) || !slices.Equal(m.Hidden(), []string{"npm_fake"}) {
		t.Errorf("sensitive %v, hidden %v", m.Sensitive, m.Hidden())
	}
	if known := m.Known; known.Facts[config.FactUser] != "me" {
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
	if m.Values["NPM_AUTH_TOKEN"] != typed || m.Values["GIT_EMAIL"] != "me@example.test" || m.Values["GIT_SIGNING_FORMAT"] != "ssh" {
		t.Errorf("variables %v", m.Values)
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
	// An invalid value may come from .env.local or from .env.schema, and validate names which.
	if hint := m.Hint([]string{"GIT_EMAIL", "TIMEOUT_MS"}); !strings.Contains(hint, "where aqt-rig validate names the file and line") {
		t.Errorf("hint for an invalid value %q", hint)
	}
	if hint := m.Hint([]string{"GIT_EMAIL"}); !strings.Contains(hint, "fix them in .env.local") {
		t.Errorf("hint for a value .env.local leaves empty %q", hint)
	}
}

// A locked password manager breaks no rule, so apply does not send anyone to correct the value. A
// call that fails on every machine is for validate, which names its line.
func TestAValueItsSourceDoesNotGiveIsNotCalledWrong(t *testing.T) {
	tools, plan := repo(t, "API_KEY", "MISUSED")
	write(t, tools.Repo, secrets.Schema, "# @sensitive\nAPI_KEY=exec(\"exit 3\")\n# @sensitive\nMISUSED=exec()\n")
	m, err := values.Load(context.Background(), tools, plan, facts)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"API_KEY got no value from the source .env.schema names, such as a password manager that is locked; the owner can see why with varlock load in the repo, which prints parts of secret values",
		"MISUSED breaks its rule in .env.schema; the value is sensitive, so Varlock's message is not shown",
	}
	if !slices.Equal(m.Problems, want) {
		t.Errorf("problems %q", m.Problems)
	}
	if hint := m.Hint([]string{"MISUSED"}); !strings.Contains(hint, "where aqt-rig validate names the file and line") {
		t.Errorf("hint for a misused function %q", hint)
	}
	if hint := m.Hint([]string{"API_KEY"}); hint != "see the values warning" {
		t.Errorf("hint %q", hint)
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

// A value only some profiles read is @optional, so a machine is asked for it only when a call of
// its profile reads it.
func TestAnOptionalValueIsAskedForOnlyWhereACallReadsIt(t *testing.T) {
	tools, reads := repo(t, "DEVBOX_TOKEN")
	write(t, tools.Repo, secrets.Schema, "# ---\n# @optional\nDEVBOX_TOKEN=\n")
	for _, test := range []struct {
		plan config.Plan
		want []string
	}{{reads, []string{"DEVBOX_TOKEN"}}, {fileUsing(), nil}} {
		m, err := values.Load(context.Background(), tools, test.plan, facts)
		if err != nil {
			t.Fatal(err)
		}
		if got := m.Missing(test.plan); !slices.Equal(got, test.want) {
			t.Errorf("asked for %v, want %v", got, test.want)
		}
	}
}

// The fallback of a value that is set is not read, so nobody is asked for it.
func TestAFallbackIsAskedForOnlyWhileTheValueBeforeItIsUnset(t *testing.T) {
	tools, plan := repo(t, "WORK_EMAIL")
	write(t, tools.Repo, secrets.Schema, "# @defaultSensitive=false\n# ---\n# @optional\nWORK_EMAIL=\n# @optional\nGIT_EMAIL=\n")
	plan.Calls[0].Doc.Ref.Parts[1].Ref.Or = &config.Value{Kind: config.Reference, Ref: &config.Ref{Kind: config.RefEnv, Name: "GIT_EMAIL"}}
	for local, want := range map[string][]string{"WORK_EMAIL=me@work.test\n": nil, "OTHER=1\n": {"GIT_EMAIL"}} {
		write(t, tools.Repo, values.Local, local)
		m, err := values.Load(context.Background(), tools, plan, facts)
		if err != nil {
			t.Fatal(err)
		}
		if got := m.Missing(plan); !slices.Equal(got, want) {
			t.Errorf("with %q: asked for %v, want %v", local, got, want)
		}
	}
}

// Only a decorator of the header of .env.schema, before its # --- line or first item, makes the
// profile's files count, so a comment that mentions it or a line after the header does not.
func TestProfileHeaderReadsOnlyTheDecoratorsOfTheHeader(t *testing.T) {
	for schema, want := range map[string]int{
		"# Values\n# @currentEnv=$RIG_PROFILE\n# ---\nRIG_PROFILE=\n":        2,
		"# @defaultSensitive=false @currentEnv=$RIG_PROFILE\nRIG_PROFILE=\n": 1,
		"# removed @currentEnv=$RIG_PROFILE\n# ---\nGIT_EMAIL=\n":            0,
		"# ---\n# @currentEnv=$RIG_PROFILE\nGIT_EMAIL=\n":                    0,
		"GIT_EMAIL=\n# @currentEnv=$RIG_PROFILE\n":                           0,
		"# @currentEnv=$APP_ENV\n# ---\nAPP_ENV=\n":                          0,
	} {
		repo := t.TempDir()
		write(t, repo, secrets.Schema, schema)
		if got, err := values.ProfileHeader(repo); got != want || err != nil {
			t.Errorf("ProfileHeader(%q) = %d, %v; want %d", schema, got, err, want)
		}
	}
}

// A shell's RIG_PROFILE never reaches Varlock, so a schema from before 0.8.0, which validate still
// loads, layers no .env.<profile> there either.
func TestTheShellsProfileNeverReachesVarlock(t *testing.T) {
	tools, _ := repo(t)
	write(t, tools.Repo, secrets.Schema, "# @currentEnv=$RIG_PROFILE\n# ---\n# @sensitive=false\nRIG_PROFILE=\n# @sensitive=false\nGIT_SIGNING_FORMAT=openpgp\n")
	write(t, tools.Repo, ".env.lin", "GIT_SIGNING_FORMAT=ssh\n")
	tools.Environ = append(slices.Clone(tools.Environ), "RIG_PROFILE=lin")
	loaded, err := tools.Values(context.Background(), nil)
	if err != nil || loaded.Unread != nil || loaded.Items["GIT_SIGNING_FORMAT"].Value != "openpgp" {
		t.Errorf("values %+v, unread %v, %v", loaded.Items, loaded.Unread, err)
	}
}
