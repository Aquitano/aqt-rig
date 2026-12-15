package apply_test

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/apply"
	"github.com/Aquitano/aqt-rig/internal/command"
	"github.com/Aquitano/aqt-rig/internal/rigtest"
	"github.com/Aquitano/aqt-rig/internal/secrets"
	"github.com/Aquitano/aqt-rig/internal/state"
	"github.com/Aquitano/aqt-rig/internal/values"
)

const schema = `# Your email for git commits
# @required @sensitive=false
GIT_EMAIL=
NPM_AUTH_TOKEN=
`

// withSchema declares the values, and skips the test without varlock, except in CI.
func (m *machine) withSchema() {
	m.t.Helper()
	if _, err := exec.LookPath("varlock"); err != nil {
		if os.Getenv("CI") != "" {
			m.t.Fatal("varlock is not installed")
		}
		m.t.Skip("varlock is not installed")
	}
	m.write(secrets.Schema, schema)
	m.write(values.Local, "GIT_EMAIL=me@example.test\n")
}

func TestASensitiveValueRendersAndIsMarkedSensitive(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.withSchema()
	m.write(values.Local, "GIT_EMAIL=me@example.test\nNPM_AUTH_TOKEN=fake-token\n")
	m.setFile(gitconfigOf("[npm]\n  token = ", rigtest.Env("NPM_AUTH_TOKEN"), "\n"))
	report := m.apply(apply.Options{})
	if len(report.Failed) > 0 || m.read(".gitconfig") != "[npm]\n  token = fake-token\n" {
		t.Fatalf("failed %v, gitconfig %q, printed %v", report.Failed, m.read(".gitconfig"), m.lines)
	}
	if records, ok, _ := state.Open(m.home).Records("~/.gitconfig"); !ok || !records.Secret {
		t.Error("the records are not marked as holding a sensitive value")
	}
}

func TestMissingValuesAreAskedAtATerminal(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.withSchema()
	m.write(values.Local, "")
	m.setFile(gitconfigOf("[user]\n  email = ", rigtest.Env("GIT_EMAIL"), "\n"))
	env := m.env("main")
	env.Prompter = &transcript{answers: []string{"asked@example.test", "fake-token"}}
	report, err := apply.Run(context.Background(), env, apply.Options{})
	if err != nil || len(report.Failed) > 0 {
		t.Fatalf("%v %v %v", err, report.Failed, m.lines)
	}
	if m.read(".gitconfig") != "[user]\n  email = asked@example.test\n" {
		t.Errorf("gitconfig = %q", m.read(".gitconfig"))
	}
	data, _ := os.ReadFile(filepath.Join(m.repo, values.Local))
	if string(data) != "GIT_EMAIL='asked@example.test'\nNPM_AUTH_TOKEN='fake-token'\n" {
		t.Errorf("%s = %q", values.Local, data)
	}
}

// A checkout whose .gitignore does not cover .env.local is never asked for a value, since the
// answer would land in a file git would commit.
func TestNoValueIsAskedWhileGitWouldCommitTheAnswer(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.withSchema()
	if err := os.Remove(filepath.Join(m.repo, values.Local)); err != nil {
		t.Fatal(err)
	}
	m.setFile(gitconfigOf("[user]\n  email = ", rigtest.Env("GIT_EMAIL"), "\n"))
	m.commitAll()
	env := m.env("main")
	env.Prompter = &transcript{answers: []string{"asked@example.test", "fake-token"}}
	if _, err := apply.Run(context.Background(), env, apply.Options{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(m.repo, values.Local)); !errors.Is(err, fs.ErrNotExist) || !m.printed("git does not ignore "+values.Local) {
		t.Errorf("apply asked for a value git would commit: %v\n%s", err, strings.Join(m.lines, "\n"))
	}
}

// The example repo guards a file with a condition on an optional value. A machine that leaves
// it unset is never asked for it, at a terminal either.
func TestAnOptionalValueLeftUnsetIsNotAskedFor(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.write(".env.schema", "# ---\n\n# @sensitive=false @optional @type=enum(ssh, gpg)\nGIT_SIGNING_FORMAT=\n")
	m.write(values.Local, "")
	m.setFile(rigtest.File{Target: "~/.gitconfig", Text: []any{"ssh\n"}, When: &rigtest.Cond{Env: "GIT_SIGNING_FORMAT", Is: "ssh"}})
	env := m.env("main")
	asked := &transcript{}
	env.Prompter = asked
	report, err := apply.Run(context.Background(), env, apply.Options{})
	if err != nil || len(report.Failed) > 0 || len(report.Waiting) > 0 || len(asked.asked) > 0 || m.printed("this machine needs") {
		t.Errorf("%v, failed %v, waiting %v, asked %q\n%s", err, report.Failed, report.Waiting, asked.asked, strings.Join(m.lines, "\n"))
	}
	if _, err := os.Lstat(filepath.Join(m.home, ".gitconfig")); err == nil {
		t.Error("the file under a condition that does not hold was written")
	}
}

// A schema from before 0.8.0 still says @currentEnv=$RIG_PROFILE, which would make Varlock require
// RIG_PROFILE, and an answer saved to .env.local would have it layer .env.<profile> again on this
// machine alone. So no value is read: a file that reads one waits, and nothing is asked.
func TestASchemaThatStillLayersProfileFilesHoldsValuesBack(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.write(secrets.Schema, "# @currentEnv=$RIG_PROFILE\n# ---\n# @sensitive=false\nRIG_PROFILE=\n# @sensitive=false\nGIT_EMAIL=\n")
	m.write(".env.main", "GIT_EMAIL=main@example.test\n")
	m.write(values.Local, "")
	m.setFile(gitconfigOf("[user]\n  email = ", rigtest.Env("GIT_EMAIL"), "\n"))
	env := m.env("main")
	asked := &transcript{answers: []string{"main"}}
	env.Prompter = asked
	report, err := apply.Run(context.Background(), env, apply.Options{})
	if err != nil || !slices.Equal(report.Waiting, []string{"~/.gitconfig"}) || len(asked.asked) > 0 || !m.printed(".env.schema:1 still says @currentEnv=$RIG_PROFILE") {
		t.Errorf("%v, waiting %v, asked %q\n%s", err, report.Waiting, asked.asked, strings.Join(m.lines, "\n"))
	}
	if m.read(".gitconfig") != "" {
		t.Errorf("gitconfig %q", m.read(".gitconfig"))
	}
}

func TestWithoutVarlockFilesWaitAndTheRestApplies(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.withSchema()
	m.setFile(gitconfigOf("[user]\n  email = ", rigtest.Env("GIT_EMAIL").Or("nobody"), "\n"))
	empty := t.TempDir()
	env := m.env("main")
	env.Getenv = func(name string) string {
		return map[string]string{"USER": "tester", "PATH": empty, "PATHEXT": os.Getenv("PATHEXT")}[name]
	}
	// mise would otherwise find a Varlock this machine installed.
	env.Environ = command.WithEnv(os.Environ(), map[string]string{"MISE_DATA_DIR": t.TempDir()})
	report, err := apply.Run(context.Background(), env, apply.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Failed) > 0 || !slices.Equal(report.Waiting, []string{"~/.gitconfig"}) || !m.printed("values varlock is not on the tool path") || m.read(".gitconfig") != "" {
		t.Errorf("failed %v, gitconfig %q, printed %v", report.Failed, m.read(".gitconfig"), m.lines)
	}
	if m.read(".tool.conf") != "tool\n" || !fileExists(filepath.Join(m.home, ".agents", "skills", "alpha")) {
		t.Errorf("links or skill links were not made: %v", m.lines)
	}
}

// Varlock loads once, before the first call, so a Varlock a step installs serves the next run.
func TestVarlockThatAStepInstallsServesTheNextRun(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.withSchema()
	m.setModule(rigtest.Module{
		Dir:       "common",
		Files:     []rigtest.File{gitconfigOf("[user]\n  email = ", rigtest.Env("GIT_EMAIL"), "\n")},
		AfterLink: []rigtest.Step{{Name: "varlock", Check: `test -e "$HOME/installed"`, Run: `: > "$HOME/installed"`}},
	})
	empty := t.TempDir()
	env := m.env("main")
	env.Getenv = func(name string) string {
		path := empty
		if fileExists(filepath.Join(m.home, "installed")) {
			path = os.Getenv("PATH")
		}
		return map[string]string{"USER": "tester", "PATH": path, "PATHEXT": os.Getenv("PATHEXT")}[name]
	}
	if report, err := apply.Run(context.Background(), env, apply.Options{}); err != nil || len(report.Failed) > 0 || m.read(".gitconfig") != "" || len(report.Waiting) == 0 {
		t.Errorf("first run: %v, failed %v, waiting %v, gitconfig %q, printed %v", err, report.Failed, report.Waiting, m.read(".gitconfig"), m.lines)
	}
	if report, err := apply.Run(context.Background(), env, apply.Options{}); err != nil || len(report.Failed) > 0 || m.read(".gitconfig") != "[user]\n  email = me@example.test\n" {
		t.Errorf("next run: %v, failed %v, gitconfig %q, printed %v", err, report.Failed, m.read(".gitconfig"), m.lines)
	}
}

// transcript answers yes to every question and the values in turn, and keeps every question.
type transcript struct {
	answers []string
	asked   []string
}

func (p *transcript) ReadLine(_ context.Context, prompt string) (string, error) {
	p.asked = append(p.asked, prompt)
	if len(p.answers) == 0 {
		return "", io.EOF
	}
	answer := p.answers[0]
	p.answers = p.answers[1:]
	return answer, nil
}

func (p *transcript) ReadSecret(ctx context.Context, prompt string) (string, error) {
	return p.ReadLine(ctx, prompt)
}

func (p *transcript) Confirm(_ context.Context, question string) (bool, error) {
	p.asked = append(p.asked, question)
	return true, nil
}

func TestATerminalAsksForTheMissingValuesBeforeWhatIsInTheWay(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.withSchema()
	m.write(values.Local, "")
	m.setFile(gitconfigOf("[user]\n  email = ", rigtest.Env("GIT_EMAIL"), "\n"))
	if err := os.WriteFile(filepath.Join(m.home, ".tool.conf"), []byte("mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	p := &transcript{answers: []string{"asked@example.test", "fake-token"}}
	env := m.env("main")
	env.Prompter = p
	report, err := apply.Run(context.Background(), env, apply.Options{})
	if err != nil || len(report.Failed) > 0 {
		t.Fatalf("%v %v %v", err, report.Failed, m.lines)
	}
	if len(p.asked) != 3 || p.asked[0] != "GIT_EMAIL: " || p.asked[1] != "NPM_AUTH_TOKEN: " || !strings.Contains(p.asked[2], "~/.tool.conf") {
		t.Errorf("asked %q", p.asked)
	}
	if m.read(".tool.conf") != "tool\n" || m.read(".gitconfig") != "[user]\n  email = asked@example.test\n" {
		t.Errorf("tool.conf %q, gitconfig %q", m.read(".tool.conf"), m.read(".gitconfig"))
	}
}

const onlyInContent = "env.NPM_AUTH_TOKEN is sensitive, so it may go only into a file's content"

func TestAConditionThatReadsASensitiveValueFailsTheCall(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.withSchema()
	m.write(values.Local, "GIT_EMAIL=me@example.test\nNPM_AUTH_TOKEN=fake-token\n")
	m.setModule(rigtest.Module{
		Dir:   "common",
		Files: []rigtest.File{{Target: "~/.npmrc", Text: []any{"guarded\n"}, When: &rigtest.Cond{Env: "NPM_AUTH_TOKEN", Is: "fake-token"}}},
	})
	report := m.apply(apply.Options{})
	if m.read(".npmrc") != "" || !slices.Contains(report.Failed, "~/.npmrc") || !m.printed(onlyInContent) {
		t.Errorf("npmrc %q, failed %v, printed %v", m.read(".npmrc"), report.Failed, m.lines)
	}
}

// A step's environment shows in the process list, so a step whose env takes a sensitive value
// fails before its check runs, and shows nothing of the value.
func TestAStepWhoseEnvTakesASensitiveValueFailsBeforeItRuns(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.withSchema()
	m.write(values.Local, "GIT_EMAIL=me@example.test\nNPM_AUTH_TOKEN=fake-token\n")
	withToken := tool
	withToken.Check = `touch "$HOME/checked"; test -e "$HOME/tool"`
	withToken.Env = map[string]any{"TOKEN": rigtest.Env("NPM_AUTH_TOKEN")}
	m.setSteps("common", withToken)
	report := m.apply(apply.Options{})
	if fileExists(filepath.Join(m.home, "checked")) || m.hasTool() || !slices.Contains(report.Failed, "tool") || !m.printed("tool: "+onlyInContent) || m.printed("fake-token") {
		t.Errorf("checked %v, tool %v, failed %v, printed %v", fileExists(filepath.Join(m.home, "checked")), m.hasTool(), report.Failed, m.lines)
	}
}

func TestAConditionThatReadsASensitiveFallbackFailsTheCall(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.withSchema()
	m.write(secrets.Schema, schema+"# @optional @sensitive=false\nOPTIONAL=\n")
	m.write(values.Local, "GIT_EMAIL=me@example.test\nNPM_AUTH_TOKEN=fake-token\n")
	m.setModule(rigtest.Module{
		Dir:   "common",
		Files: []rigtest.File{{Target: "~/.npmrc", Text: []any{"guarded\n"}, When: &rigtest.Cond{On: rigtest.Env("OPTIONAL").Or(rigtest.Env("NPM_AUTH_TOKEN")), Is: "fake-token"}}},
	})
	report := m.apply(apply.Options{})
	if m.read(".npmrc") != "" || !slices.Contains(report.Failed, "~/.npmrc") || !m.printed(onlyInContent) {
		t.Errorf("npmrc %q, failed %v, printed %v", m.read(".npmrc"), report.Failed, m.lines)
	}
}

func TestWithoutASchemaAFallbackIsNoValue(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.setFile(gitconfigOf("[user]\n  email = ", rigtest.Env("GIT_EMAIL").Or("nobody"), "\n"))
	report := m.apply(apply.Options{})
	if m.read(".gitconfig") != "" || !slices.Contains(report.Waiting, "~/.gitconfig") {
		t.Errorf("gitconfig %q, waiting %v, printed %v", m.read(".gitconfig"), report.Waiting, m.lines)
	}
}
