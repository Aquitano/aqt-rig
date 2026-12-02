package apply_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/apply"
	"github.com/Aquitano/aqt-rig/internal/secrets"
	"github.com/Aquitano/aqt-rig/internal/state"
)

// withSharedToken stores NPM_AUTH_TOKEN in the repo's encrypted file, readable by this machine.
func (m *machine) withSharedToken() {
	m.t.Helper()
	for _, tool := range []string{"sops", "varlock"} {
		if _, err := exec.LookPath(tool); err != nil {
			if os.Getenv("CI") != "" {
				m.t.Fatalf("%s is not installed", tool)
			}
			m.t.Skipf("%s is not installed", tool)
		}
	}
	m.write(secrets.Schema, "# @setValuesBulk(exec(\"sops -d --output-type json secrets.sops.json\"), format=json)\n# ---\nNPM_AUTH_TOKEN=\nNOT_SET_TOKEN=\n")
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

func TestASharedSecretRendersAndIsMarkedSecret(t *testing.T) {
	m := newMachine(t)
	m.withSharedToken()
	report := m.apply(apply.Options{})
	if len(report.Failed) > 0 || m.read(".gitconfig") != "[npm]\n  token = fake-shared-token\n" {
		t.Fatalf("failed %v, gitconfig %q, printed %v", report.Failed, m.read(".gitconfig"), m.lines)
	}
	if !state.Open(m.home).BaseHeldSecret("gitconfig") {
		t.Error("the base is not marked as holding a secret")
	}
}

func TestAMachineThatCannotDecryptWaitsAndNeverAsks(t *testing.T) {
	m := newMachine(t)
	m.withSharedToken()
	if err := os.Remove(secrets.KeyFile(m.home)); err != nil {
		t.Fatal(err)
	}
	env := m.env("main")
	env.Prompter = refuse{t}
	report, err := apply.Run(context.Background(), env, apply.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(report.Failed, "gitconfig") || !m.printed("secrets cannot decrypt") || !m.printed("aqt-rig secret allow") {
		t.Errorf("failed %v, printed %v", report.Failed, m.lines)
	}
	if _, err := os.Stat(filepath.Join(m.repo, "secrets.yaml")); !os.IsNotExist(err) {
		t.Error("secrets.yaml was written")
	}
	if strings.Contains(m.read(".gitconfig"), "token =") {
		t.Error("gitconfig rendered its default without the token")
	}
}

func TestADeclaredSecretIsNeverAskedFor(t *testing.T) {
	m := newMachine(t)
	m.withSharedToken()
	m.write("common/gitconfig.template", "[npm]\n  token = {{ NOT_SET_TOKEN|fallback }}\n")
	env := m.env("main")
	env.Prompter = refuse{t}
	report, err := apply.Run(context.Background(), env, apply.Options{})
	if err != nil || !slices.Contains(report.Failed, "gitconfig") || !m.printed("aqt-rig secret set") {
		t.Errorf("failed %v, printed %v: %v", report.Failed, m.lines, err)
	}
}
