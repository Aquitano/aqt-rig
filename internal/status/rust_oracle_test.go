package status_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Aquitano/aqt-rig/internal/command"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/rigtest"
	"github.com/Aquitano/aqt-rig/internal/status"
)

// oracleBuild is what rig.ts of a repo gave the Rust test.
type oracleBuild struct {
	Plan                 json.RawMessage
	Files                []string
	Failed, Path, Reason string
	Line                 int
}

type oracleBuildError struct {
	text  string
	cause error
}

func (e *oracleBuildError) Error() string { return e.text }
func (e *oracleBuildError) Unwrap() error { return e.cause }

func (b oracleBuild) built(t *testing.T, repo string) config.Built {
	t.Helper()
	switch {
	case b.Failed == "":
		return config.Built{Plan: b.Plan, Files: rigtest.Read(t, repo, b.Files...)}
	case b.Path == "":
		return config.Built{Err: errors.New(b.Failed)}
	}
	return config.Built{Err: &oracleBuildError{b.Failed, &config.Error{Path: b.Path, Line: b.Line, Message: b.Reason}}}
}

// oracleCase is a home folder and a repo the Rust test made.
type oracleCase struct {
	Home, Repo, Path, Version string
	OS                        config.OS
	Machine                   config.Machine
	Build                     oracleBuild
	Timer                     *oracleTimer
	NotChosen                 bool
	Now                       time.Time
}

type oracleTimer struct {
	On     status.TimerState
	Starts *bool
	Absent bool
	Failed string
}

func (o oracleTimer) State(context.Context) (status.TimerState, error) {
	switch {
	case o.Absent:
		return "", command.ErrNotFound
	case o.Failed != "":
		return "", errors.New(o.Failed)
	}
	return o.On, nil
}

func (o oracleTimer) Linger() *bool { return o.Starts }

type oracleAnswer struct {
	Error, JSON, Text string
}

func (c oracleCase) answer(t *testing.T) oracleAnswer {
	t.Helper()
	// A command runs rig.ts only when rig.yaml has no problem.
	if _, err := config.LoadRig(c.Repo); err == nil {
		defer config.UsePlan(c.Repo, c.Build.built(t, c.Repo))()
	}
	environ := []string{"PATH=" + c.Path, "HOME=" + c.Home, "USER=me", "LOGNAME=me"}
	env := status.Env{
		Home: c.Home, Repo: c.Repo, OS: c.OS, Machine: "box", ID: c.Machine.ID, ExtensionsOff: c.Machine.ExtensionsOff, Version: c.Version,
		Profile: c.Machine.Profile, Environ: environ, Now: func() time.Time { return c.Now }, NotChosen: c.NotChosen,
		Getenv: func(name string) string {
			for _, entry := range environ {
				if value, ok := bytes.CutPrefix([]byte(entry), []byte(name+"=")); ok {
					return string(value)
				}
			}
			return ""
		},
	}
	if choice, err := config.ChooseProfile(c.Machine, c.Repo, c.OS); err != nil {
		env.ProfileError = err.Error()
	} else {
		env.Profile, env.ProfileSource = choice.Profile, choice.Source
	}
	if c.Timer != nil {
		env.Scheduler = *c.Timer
	}
	s, err := status.Collect(t.Context(), env)
	if err != nil {
		return oracleAnswer{Error: err.Error()}
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	var text bytes.Buffer
	status.Text(&text, s, c.Home, "me", "aqt-rig timer on", c.Now)
	return oracleAnswer{JSON: string(data), Text: text.String()}
}

// TestOracleStatus collects the status of the machines crates/rig-status made.
func TestOracleStatus(t *testing.T) {
	dir := os.Getenv("AQT_RIG_ORACLE")
	if dir == "" {
		t.Skip("cargo test runs this")
	}
	in, err := os.ReadFile(filepath.Join(dir, "in"))
	if err != nil {
		t.Fatal(err)
	}
	var cases []oracleCase
	if err := json.Unmarshal(in, &cases); err != nil {
		t.Fatal(err)
	}
	answers := make([]oracleAnswer, 0, len(cases))
	for _, c := range cases {
		answers = append(answers, c.answer(t))
	}
	out, err := json.Marshal(answers)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "out"), out, 0o600); err != nil {
		t.Fatal(err)
	}
}
