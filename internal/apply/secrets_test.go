package apply_test

import (
	"context"
	"io"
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

const schema = `# @setValuesBulk(exec("sops -d --output-type json secrets.sops.json || echo {}"), format=json)
# ---
# Your email for git commits
# @required @sensitive=false
GIT_EMAIL=
NPM_AUTH_TOKEN=
`

// withSchema declares the values, and skips the test without sops and varlock, except in CI.
func (m *machine) withSchema() {
	m.t.Helper()
	for _, tool := range []string{"sops", "varlock"} {
		if _, err := exec.LookPath(tool); err != nil {
			if os.Getenv("CI") != "" {
				m.t.Fatalf("%s is not installed", tool)
			}
			m.t.Skipf("%s is not installed", tool)
		}
	}
	m.write(secrets.Schema, schema)
	m.write(values.Local, "GIT_EMAIL=me@example.test\n")
}

// withSharedToken stores NPM_AUTH_TOKEN in the repo's encrypted file, readable by this machine.
func (m *machine) withSharedToken() {
	m.t.Helper()
	m.withSchema()
	m.setFile(gitconfigOf("[npm]\n  token = ", rigtest.Secret("NPM_AUTH_TOKEN"), "\n"))
	ctx := context.Background()
	tools := secrets.Tools{Home: m.home, Repo: m.repo, Getenv: m.env("main").Getenv, Environ: os.Environ()}
	public, _, err := secrets.Key(m.home)
	if err != nil {
		m.t.Fatal(err)
	}
	if _, err := tools.Allow(ctx, public); err != nil {
		m.t.Fatal(err)
	}
	if err := tools.Set(ctx, "NPM_AUTH_TOKEN", "fake-shared-token"); err != nil {
		m.t.Fatal(err)
	}
}

func TestASharedValueRendersAndIsMarkedSensitive(t *testing.T) {
	m := newMachine(t)
	m.withSharedToken()
	report := m.apply(apply.Options{})
	if len(report.Failed) > 0 || m.read(".gitconfig") != "[npm]\n  token = fake-shared-token\n" {
		t.Fatalf("failed %v, gitconfig %q, printed %v", report.Failed, m.read(".gitconfig"), m.lines)
	}
	if records, ok, _ := state.Open(m.home).Records("~/.gitconfig"); !ok || len(records.Sensitive) == 0 {
		t.Error("the records are not marked as holding a sensitive value")
	}
}

func TestAMachineThatCannotDecryptWaitsAndNeverAsks(t *testing.T) {
	m := newMachine(t)
	m.withSharedToken()
	m.setFile(rigtest.File{Target: "~/.config/app/settings.json", JSON: map[string]any{"email": rigtest.Var("GIT_EMAIL")}})
	if err := os.Remove(secrets.KeyFile(m.home)); err != nil {
		t.Fatal(err)
	}
	env := m.env("main")
	env.Prompter = refuse{t}
	report, err := apply.Run(context.Background(), env, apply.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(report.Waiting, "~/.gitconfig") || !m.printed("no value from secrets.sops.json") || !m.printed("aqt-rig secret allow") {
		t.Errorf("waiting %v, printed %v", report.Waiting, m.lines)
	}
	if strings.Contains(m.read(".gitconfig"), "token =") {
		t.Error("gitconfig was written without the token")
	}
	if m.read(".config/app/settings.json") != "{\n  \"email\": \"me@example.test\"\n}\n" {
		t.Errorf("a file without shared values waited too: %q", m.read(".config/app/settings.json"))
	}
}

func TestMissingValuesAreAskedAtATerminal(t *testing.T) {
	m := newMachine(t)
	m.withSchema()
	m.write(values.Local, "")
	m.setFile(gitconfigOf("[user]\n  email = ", rigtest.Var("GIT_EMAIL"), "\n"))
	env := m.env("main")
	env.Prompter = &prompter{answers: []string{"asked@example.test", "fake-token"}}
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

// The example repo guards a file with a condition on an optional value. A machine that leaves
// it unset is never asked for it, at a terminal either.
func TestAnOptionalValueLeftUnsetIsNotAskedFor(t *testing.T) {
	m := newMachine(t)
	m.write(".env.schema", "# ---\n\n# @sensitive=false @optional @type=enum(ssh, gpg)\nGIT_SIGNING_FORMAT=\n")
	m.write(values.Local, "")
	m.setFile(rigtest.File{Target: "~/.gitconfig", Text: []any{"ssh\n"}, When: &rigtest.Cond{Var: "GIT_SIGNING_FORMAT", Is: "ssh"}})
	env := m.env("main")
	env.Prompter = &prompter{}
	report, err := apply.Run(context.Background(), env, apply.Options{})
	if err != nil || len(report.Failed) > 0 || len(report.Waiting) > 0 || m.printed("this machine needs") {
		t.Errorf("%v, failed %v, waiting %v\n%s", err, report.Failed, report.Waiting, strings.Join(m.lines, "\n"))
	}
	if _, err := os.Lstat(filepath.Join(m.home, ".gitconfig")); err == nil {
		t.Error("the file under a condition that does not hold was written")
	}
}

func TestWithoutVarlockFilesWaitAndTheRestApplies(t *testing.T) {
	m := newMachine(t)
	m.withSchema()
	m.setFile(gitconfigOf("[user]\n  email = ", rigtest.Var("GIT_EMAIL").Or("nobody"), "\n"))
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
	m := newMachine(t)
	m.withSchema()
	m.setModule(rigtest.Module{
		Dir:       "common",
		Files:     []rigtest.File{gitconfigOf("[user]\n  email = ", rigtest.Var("GIT_EMAIL"), "\n")},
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
	m := newMachine(t)
	m.withSchema()
	m.write(values.Local, "")
	m.setFile(gitconfigOf("[user]\n  email = ", rigtest.Var("GIT_EMAIL"), "\n"))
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

func TestAConditionThatReadsASensitiveValueAsVarsFailsTheCall(t *testing.T) {
	m := newMachine(t)
	m.withSchema()
	m.write(values.Local, "GIT_EMAIL=me@example.test\nNPM_AUTH_TOKEN=fake-token\n")
	m.setModule(rigtest.Module{
		Dir:   "common",
		Files: []rigtest.File{{Target: "~/.npmrc", Text: []any{"guarded\n"}, When: &rigtest.Cond{Var: "NPM_AUTH_TOKEN", Is: "fake-token"}}},
	})
	report := m.apply(apply.Options{})
	if m.read(".npmrc") != "" || !slices.Contains(report.Failed, "~/.npmrc") || !m.printed("NPM_AUTH_TOKEN is sensitive; use secret.NPM_AUTH_TOKEN") {
		t.Errorf("npmrc %q, failed %v, printed %v", m.read(".npmrc"), report.Failed, m.lines)
	}
}

func TestAConditionThatReadsASensitiveFallbackAsVarsFailsTheCall(t *testing.T) {
	m := newMachine(t)
	m.withSchema()
	m.write(secrets.Schema, schema+"# @optional @sensitive=false\nOPTIONAL=\n")
	m.write(values.Local, "GIT_EMAIL=me@example.test\nNPM_AUTH_TOKEN=fake-token\n")
	m.setModule(rigtest.Module{
		Dir:   "common",
		Files: []rigtest.File{{Target: "~/.npmrc", Text: []any{"guarded\n"}, When: &rigtest.Cond{On: rigtest.Var("OPTIONAL").Or(rigtest.Var("NPM_AUTH_TOKEN")), Is: "fake-token"}}},
	})
	report := m.apply(apply.Options{})
	if m.read(".npmrc") != "" || !slices.Contains(report.Failed, "~/.npmrc") || !m.printed("NPM_AUTH_TOKEN is sensitive; use secret.NPM_AUTH_TOKEN") {
		t.Errorf("npmrc %q, failed %v, printed %v", m.read(".npmrc"), report.Failed, m.lines)
	}
}

func TestWithoutASchemaAFallbackIsNoValue(t *testing.T) {
	m := newMachine(t)
	m.setFile(gitconfigOf("[user]\n  email = ", rigtest.Var("GIT_EMAIL").Or("nobody"), "\n"))
	report := m.apply(apply.Options{})
	if m.read(".gitconfig") != "" || !slices.Contains(report.Waiting, "~/.gitconfig") {
		t.Errorf("gitconfig %q, waiting %v, printed %v", m.read(".gitconfig"), report.Waiting, m.lines)
	}
}
