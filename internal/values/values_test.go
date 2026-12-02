package values_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/values"
)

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

func TestProfileVarsWinOverMachineValues(t *testing.T) {
	got := values.Variables(config.Linux, "me", nil, map[string]string{"key": "machine", "other": "machine", "os": "x"}, map[string]string{"key": "profile"})
	want := map[string]string{"os": "x", "user": "me", "key": "profile", "other": "machine"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("variables = %v, want %v", got, want)
	}
}

func TestAskSavesAnswersPrivatelyAndHidesSecretsWhileTyping(t *testing.T) {
	repo := t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, values.Example), []byte("# Your email\ngit_email: x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, values.File), []byte("git_name: me"), 0o600); err != nil {
		t.Fatal(err)
	}
	p := &prompter{answers: []string{"me@example.test", "token value"}}
	var out bytes.Buffer
	answers, err := values.Ask(context.Background(), repo, []string{"git_email", "npm_auth_token"}, p, &out)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"git_email": "me@example.test", "npm_auth_token": "token value"}
	if !reflect.DeepEqual(answers, want) {
		t.Errorf("answers = %v", answers)
	}
	if out.String() != "Your email\n" {
		t.Errorf("hint output = %q", out.String())
	}
	if !reflect.DeepEqual(p.secret, []string{"npm_auth_token: "}) {
		t.Errorf("hidden prompts = %v", p.secret)
	}
	saved, err := values.Load(repo)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(saved, map[string]string{"git_name": "me", "git_email": "me@example.test", "npm_auth_token": "token value"}) {
		t.Errorf("saved = %v", saved)
	}
	if runtime.GOOS != "windows" {
		info, _ := os.Stat(filepath.Join(repo, values.File))
		if info.Mode().Perm() != 0o600 {
			t.Errorf("mode = %v, want 0600", info.Mode().Perm())
		}
	}
}

func TestCancellingSavesNothing(t *testing.T) {
	repo := t.TempDir()
	_, err := values.Ask(context.Background(), repo, []string{"git_email", "git_name"}, &prompter{answers: []string{"first"}}, io.Discard)
	if !errors.Is(err, values.ErrCancelled) {
		t.Fatalf("error = %v, want ErrCancelled", err)
	}
	if _, err := os.Stat(filepath.Join(repo, values.File)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("secrets.yaml was written")
	}
}

func TestWhichValuesAreSecret(t *testing.T) {
	for name, secret := range map[string]bool{"npm_auth_token": true, "db_password": true, "client_secret": true, "git_email": false} {
		if values.IsSecret(name) != secret {
			t.Errorf("IsSecret(%s) = %v", name, !secret)
		}
	}
	hidden := values.Hidden(map[string]string{"api_token": "abc123", "git_email": "me@example.test"})
	if !values.HoldsSecret(hidden, "x", "key=abc123") || values.HoldsSecret(hidden, "me@example.test") {
		t.Error("HoldsSecret looks at the wrong values")
	}
}

func TestUserReadsTheEnvironmentInPythonsOrder(t *testing.T) {
	env := map[string]string{"USER": "second", "USERNAME": "fourth"}
	if got := values.User(func(k string) string { return env[k] }); got != "second" {
		t.Errorf("user = %s", got)
	}
}
