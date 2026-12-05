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
	m.write("common/gitconfig.template", "[npm]\n  token = {{ NPM_AUTH_TOKEN|none }}\n")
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
	if !state.Open(m.home).BaseHeldSecret("gitconfig") {
		t.Error("the base is not marked as holding a sensitive value")
	}
}

func TestAMachineThatCannotDecryptWaitsAndNeverAsks(t *testing.T) {
	m := newMachine(t)
	m.withSharedToken()
	m.write("common/settings.json.template", `{"email": "{{ GIT_EMAIL }}"}`)
	if err := os.Remove(secrets.KeyFile(m.home)); err != nil {
		t.Fatal(err)
	}
	env := m.env("main")
	env.Prompter = refuse{t}
	report, err := apply.Run(context.Background(), env, apply.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(report.Waiting, "gitconfig") || !m.printed("no value from secrets.sops.json") || !m.printed("aqt-rig secret allow") {
		t.Errorf("waiting %v, printed %v", report.Waiting, m.lines)
	}
	if strings.Contains(m.read(".gitconfig"), "token =") {
		t.Error("gitconfig rendered its default without the token")
	}
	if m.read(".config/app/settings.json") != `{"email": "me@example.test"}` {
		t.Errorf("a file without shared values waited too: %q", m.read(".config/app/settings.json"))
	}
}

func TestMissingValuesAreAskedAtATerminal(t *testing.T) {
	m := newMachine(t)
	m.withSchema()
	m.write(values.Local, "")
	m.write("common/gitconfig.template", "[user]\n  email = {{ GIT_EMAIL }}\n")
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

func TestWithoutVarlockFilesWaitAndTheRestApplies(t *testing.T) {
	m := newMachine(t)
	m.withSchema()
	m.write("common/gitconfig.template", "[user]\n  email = {{ GIT_EMAIL|nobody }}\n")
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
	if len(report.Failed) > 0 || !slices.Equal(report.Waiting, []string{"gitconfig"}) || !m.printed("values varlock is not on the tool path") || m.read(".gitconfig") != "" {
		t.Errorf("failed %v, gitconfig %q, printed %v", report.Failed, m.read(".gitconfig"), m.lines)
	}
	if m.read(".tool.conf") != "tool\n" || !fileExists(filepath.Join(m.home, ".agents", "skills", "alpha")) {
		t.Errorf("links or skill links were not made: %v", m.lines)
	}
}

func TestVarlockThatAnAfterLinkStepInstallsRendersTheFirstRun(t *testing.T) {
	m := newMachine(t)
	m.withSchema()
	m.write("common/gitconfig.template", "[user]\n  email = {{ GIT_EMAIL }}\n")
	m.setModule(rigtest.Module{
		Dir:       "common",
		Generate:  rigtest.Paths{{"~/.gitconfig", "gitconfig.template"}},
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
	report, err := apply.Run(context.Background(), env, apply.Options{})
	if err != nil || len(report.Failed) > 0 || m.read(".gitconfig") != "[user]\n  email = me@example.test\n" {
		t.Errorf("%v, failed %v, gitconfig %q, printed %v", err, report.Failed, m.read(".gitconfig"), m.lines)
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

func TestATerminalAsksAboutWhatIsInTheWayBeforeTheMissingValues(t *testing.T) {
	m := newMachine(t)
	m.withSchema()
	m.write(values.Local, "")
	m.write("common/gitconfig.template", "[user]\n  email = {{ GIT_EMAIL }}\n")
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
	if len(p.asked) != 3 || !strings.Contains(p.asked[0], "~/.tool.conf") || p.asked[1] != "GIT_EMAIL: " || p.asked[2] != "NPM_AUTH_TOKEN: " {
		t.Errorf("asked %q", p.asked)
	}
	if m.read(".tool.conf") != "tool\n" || m.read(".gitconfig") != "[user]\n  email = asked@example.test\n" {
		t.Errorf("tool.conf %q, gitconfig %q", m.read(".tool.conf"), m.read(".gitconfig"))
	}
}
