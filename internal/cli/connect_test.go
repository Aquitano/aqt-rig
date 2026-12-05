package cli_test

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/cli"
	"github.com/Aquitano/aqt-rig/internal/command"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/secrets"
)

const sampleReference = "op://Rig/Test/token"

func TestNewOffersOnePasswordWithoutStoringCredentials(t *testing.T) {
	f := setup(t)
	f.expect(2, "new", f.dir, "--secrets=1password", "--yes")
	if exists(f.dir, "rig.yaml") {
		t.Fatal("an incomplete preset wrote a repo")
	}
	f.expect(0, "new", f.dir, "--secrets=1password", "--onepassword-probe", sampleReference, "--yes")
	schema := mustRead(t, filepath.Join(f.dir, secrets.Schema))
	lock, err := config.CheckLock(f.dir)
	if !strings.Contains(schema, sampleReference) || !strings.Contains(schema, "OP_SERVICE_ACCOUNT_TOKEN=\n") || strings.Contains(schema, "sops -d") || err != nil || lock.State != config.LockFresh {
		t.Error("new did not produce a ready-to-connect 1Password preset")
	}
}

type setupAnswers struct {
	questions []string
	reads     int
	token     string
}

func (*setupAnswers) ReadLine(context.Context, string) (string, error) {
	return "", errors.New("unexpected ordinary input prompt")
}

func (p *setupAnswers) Confirm(_ context.Context, question string) (bool, error) {
	p.questions = append(p.questions, question)
	return true, nil
}

func (p *setupAnswers) ReadSecret(context.Context, string) (string, error) {
	p.reads++
	return p.token, nil
}

const fakeVarlock = `package main
import("encoding/json"; "fmt"; "os"; "strings")
func main(){
 if len(os.Args)>1 && os.Args[1]=="--version" {
  if _,given:=os.LookupEnv("OP_SERVICE_ACCOUNT_TOKEN"); given { os.Exit(1) }
  fmt.Println("1.25.0"); return
 }
 schema,err:=os.ReadFile(".env.schema")
 if err!=nil { os.Exit(1) }
 token:=os.Getenv("OP_SERVICE_ACCOUNT_TOKEN")
 config:=map[string]any{"OP_SERVICE_ACCOUNT_TOKEN":map[string]any{"value":token,"isInternal":true,"isSensitive":true}}
 doc:=map[string]any{"config":config}
 if strings.Contains(string(schema), "AQT_RIG_ONEPASSWORD_PROBE=op(") {
  if token!="fixture-connect" || !strings.Contains(string(schema), "op://Rig/Test/token") { os.Exit(1) }
  config["AQT_RIG_ONEPASSWORD_PROBE"]=map[string]any{"value":"fixture-probe", "isSensitive":true}
 } else if token=="fixture-connect" {
  config["API_TOKEN"]=map[string]any{"value":"fixture-render", "isSensitive":true}
 }
 _=json.NewEncoder(os.Stdout).Encode(doc)
}
`

func TestInitConnectsAndTheScheduledRunChecksAccessSeparately(t *testing.T) {
	f := setup(t)
	provider, err := secrets.OnePasswordReference(sampleReference)
	if err != nil {
		t.Fatal(err)
	}
	f.write(f.repo, secrets.Schema, provider.Header()+"# @sensitive\nAPI_TOKEN=op(\""+sampleReference+"\")\n")
	f.write(f.repo, "base/gitconfig.template", "value={{ API_TOKEN }}\nbootstrap={{ OP_SERVICE_ACCOUNT_TOKEN|not available }}\n")
	f.committed()
	f.machine = newFakeMachine()
	toolDir := t.TempDir()
	// Keep the fixture independent of any Varlock/mise installs on the host.
	f.env["PATH"] = toolDir
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	f.env["PATH"] += string(os.PathListSeparator) + filepath.Dir(gitPath)
	fixtureDir := t.TempDir()
	f.write(fixtureDir, "main.go", fakeVarlock)
	name := "varlock"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	built := filepath.Join(fixtureDir, name)
	if out, err := exec.CommandContext(t.Context(), "go", "build", "-o", built, filepath.Join(fixtureDir, "main.go")).CombinedOutput(); err != nil {
		t.Fatalf("build fake Varlock: %v\n%s", err, out)
	}
	answers := &setupAnswers{token: "fixture-connect"}
	var stdin io.Reader
	f.configure = func(sys *cli.System) {
		if stdin != nil {
			sys.Stdin = stdin
		}
		sys.Prompter = answers
		sys.Environ = command.WithEnv(sys.Environ, map[string]string{secrets.OnePasswordToken: "", "MISE_DATA_DIR": filepath.Join(f.home, ".mise-test")})
		sys.Runner = func(string) command.Runner {
			return func(ctx context.Context, name string, args ...string) ([]byte, error) {
				if name == "mise" && slices.Equal(args, []string{"install", secrets.VarlockTool}) {
					return nil, os.Rename(built, filepath.Join(toolDir, filepath.Base(built)))
				}
				return f.machine.run(ctx, name, args...)
			}
		}
	}
	f.terminal = false
	out := f.expect(0, "--repo", f.repo, "init", "--no-timer")
	if len(answers.questions) != 0 || answers.reads != 0 || !strings.Contains(out, "run aqt-rig secret connect") || exists(toolDir, name) {
		t.Fatalf("unattended init installed or prompted: %s %v", out, answers.questions)
	}
	f.terminal = true
	out = f.expect(0, "--repo", f.repo, "init", "--no-timer")
	if len(answers.questions) != 2 || !strings.Contains(answers.questions[0], "Install Varlock") || !strings.Contains(answers.questions[1], "Connect this machine") {
		t.Fatalf("unexpected prompts: %v", answers.questions)
	}
	if !strings.Contains(out, "scheduled access is checked on the next timer run") || strings.Contains(out, "fixture-connect") || strings.Contains(out, "fixture-probe") {
		t.Fatalf("init leaked a credential or claimed scheduler success: %s", out)
	}
	if got := mustRead(t, filepath.Join(f.home, ".gitconfig")); got != "value=fixture-render\nbootstrap=not available\n" {
		t.Error("apply failed to render the provider value without the bootstrap token")
	}
	f.expect(0, "--repo", f.repo, "init", "--no-timer")
	if len(answers.questions) != 2 || answers.reads != 1 {
		t.Fatalf("init prompted again despite a working credential: %v", answers.questions)
	}
	f.terminal = false
	stdin = strings.NewReader("fixture-rejected\n")
	f.expect(1, "--repo", f.repo, "secret", "connect", "--stdin")
	if strings.Contains(f.err.String(), "fixture-rejected") || !strings.Contains(f.err.String(), "did not return the configured field") {
		t.Fatal("an unsuccessful connection did not fail safely")
	}
	out = f.expect(0, "--repo", f.repo, "sync", "--scheduled")
	if !strings.Contains(out, "1Password access verified by scheduled sync") || strings.Contains(out, "fixture-connect") {
		t.Fatalf("scheduled verification did not succeed safely: %s", out)
	}
	if out = f.expect(0, "--repo", f.repo, "sync", "--scheduled"); strings.Contains(out, "access verified by scheduled sync") {
		t.Fatalf("a verified connection was checked twice: %s", out)
	}
}
