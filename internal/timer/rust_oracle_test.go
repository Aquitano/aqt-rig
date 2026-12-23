package timer_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Aquitano/aqt-rig/internal/command"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/timer"
)

type oracleJob struct {
	Binary, Home, Repo string
	Seconds            int
}

func (j oracleJob) spec() timer.Spec {
	return timer.Spec{Binary: j.Binary, Home: j.Home, Repo: j.Repo, SyncEvery: time.Duration(j.Seconds) * time.Second}
}

// oracleTimer is a machine and what happens to its timer, one step after the other. Codes are the
// exit codes of the programs, in the order they start; -1 is a program that is not there.
type oracleTimer struct {
	OS         config.OS
	Name       string
	UID        int
	SystemRoot string
	User       string
	OtherHome  bool
	JobID      string
	Jobs       []oracleJob
	Codes      []int
	Shown      string
	Steps      []struct {
		Do  string
		Job int
	}
}

type oracleStep struct {
	Answer string
	Ran    [][]string
	Files  map[string][]byte
}

// TestOracleTimers plays each machine and says what every step answered, ran and left on disk.
func TestOracleTimers(t *testing.T) {
	dir := os.Getenv("AQT_RIG_ORACLE")
	if dir == "" {
		t.Skip("cargo test runs this")
	}
	in, err := os.ReadFile(filepath.Join(dir, "in"))
	if err != nil {
		t.Fatal(err)
	}
	var machines []oracleTimer
	if err := json.Unmarshal(in, &machines); err != nil {
		t.Fatal(err)
	}
	answers := make([][]oracleStep, 0, len(machines))
	for _, m := range machines {
		answers = append(answers, m.play(t))
	}
	out, err := json.Marshal(answers)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "out"), out, 0o600); err != nil {
		t.Fatal(err)
	}
}

func (m oracleTimer) play(t *testing.T) []oracleStep {
	t.Helper()
	home := t.TempDir()
	hide := func(text string) string { return strings.ReplaceAll(text, home, "$HOME") }
	if m.JobID != "" {
		file := filepath.Join(home, "state", "timer", "job-id")
		if err := errors.Join(os.MkdirAll(filepath.Dir(file), 0o700), os.WriteFile(file, []byte(m.JobID), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	var ran [][]string
	started := 0
	run := func(_ context.Context, name string, args ...string) ([]byte, error) {
		call := []string{name}
		for _, arg := range args {
			call = append(call, hide(arg))
		}
		ran = append(ran, call)
		code := m.Codes[started%len(m.Codes)]
		started++
		switch {
		case code == -1:
			return nil, command.NewError(name, args, "", fmt.Errorf("%s is not on the tool path", name))
		case code != 0:
			return nil, &command.Error{Name: name, Args: args, Code: code, Stderr: "no", Err: fmt.Errorf("exit status %d", code)}
		}
		return []byte(m.Shown), nil
	}
	host := timer.Host{
		OS: m.OS, Home: home, UID: m.UID, SystemRoot: m.SystemRoot, StateDir: filepath.Join(home, "state"),
		LingerDir: filepath.Join(home, "linger"), User: m.User, OtherHome: m.OtherHome,
	}
	scheduler, err := timer.New(m.Name, host, run)
	if err != nil {
		return []oracleStep{{Answer: hide("error: " + err.Error())}}
	}
	ctx := context.Background()
	steps := make([]oracleStep, 0, len(m.Steps))
	for _, step := range m.Steps {
		ran = nil
		spec := m.Jobs[step.Job].spec()
		var answer any
		var err error
		switch step.Do {
		case "on":
			answer, err = "", scheduler.On(ctx, spec)
		case "off":
			answer, err = scheduler.Off(ctx)
		case "state":
			answer, err = scheduler.State(ctx, &spec)
		case "any":
			answer, err = scheduler.State(ctx, nil)
		case "binary":
			answer, err = scheduler.OtherBinary(ctx, spec)
		case "overridden":
			answer, err = scheduler.Overridden(ctx, spec)
		case "linger":
			lingers := scheduler.Linger()
			answer = lingers != nil && *lingers
		case "edit":
			for _, file := range definitions(t, home) {
				err = errors.Join(err, os.WriteFile(file, []byte("edited"), 0o600))
			}
			answer = ""
		}
		text := fmt.Sprint(answer)
		if err != nil {
			text = hide("error: " + err.Error())
		}
		files := map[string][]byte{}
		for _, file := range definitions(t, home) {
			data, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			files[hide(file)] = data
		}
		steps = append(steps, oracleStep{Answer: text + " " + scheduler.Job(), Ran: ran, Files: files})
	}
	return steps
}

func definitions(t *testing.T, home string) []string {
	t.Helper()
	var files []string
	for _, pattern := range []string{".config/systemd/user/*", "Library/LaunchAgents/*", "state/timer/*.xml"} {
		found, err := filepath.Glob(filepath.Join(home, pattern))
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, found...)
	}
	return files
}
