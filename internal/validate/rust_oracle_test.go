package validate_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/command"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/rigtest"
	"github.com/Aquitano/aqt-rig/internal/secrets"
	"github.com/Aquitano/aqt-rig/internal/validate"
)

// oracleRepo is a repo the Rust test made, with what its rig.ts gave.
type oracleRepo struct {
	Home, Repo, Path     string
	Plan                 json.RawMessage
	Files                []string
	Failed, File, Reason string
	Line                 int
	NotChosen            bool
	Untyped              string
	UntypedAbsent        bool
}

type oracleRefusedError struct {
	text  string
	cause error
}

func (e *oracleRefusedError) Error() string { return e.text }
func (e *oracleRefusedError) Unwrap() error { return e.cause }

type oracleReport struct {
	Error, Unchecked, TypesUnchecked string
	Problems                         []validate.Problem
}

func (r oracleRepo) check(t *testing.T) oracleReport {
	t.Helper()
	// A command runs rig.ts only when rig.yaml has no problem.
	if _, err := config.LoadRig(r.Repo); err == nil {
		built := config.Built{Plan: r.Plan, Files: rigtest.Read(t, r.Repo, r.Files...)}
		switch {
		case r.File != "":
			built = config.Built{Err: &oracleRefusedError{r.Failed, &config.Error{Path: r.File, Line: r.Line, Message: r.Reason}}}
		case r.Failed != "":
			built = config.Built{Err: errors.New(r.Failed)}
		}
		defer config.UsePlan(r.Repo, built)()
	}
	environ := []string{"PATH=" + r.Path, "HOME=" + r.Home}
	tools := secrets.Tools{Home: r.Home, Repo: r.Repo, Environ: environ, NotChosen: r.NotChosen, Getenv: func(name string) string {
		for _, entry := range environ {
			if value, ok := strings.CutPrefix(entry, name+"="); ok {
				return value
			}
		}
		return ""
	}}
	var untyped error
	switch {
	case r.UntypedAbsent:
		untyped = &oracleRefusedError{r.Untyped, command.ErrNotFound}
	case r.Untyped != "":
		untyped = errors.New(r.Untyped)
	}
	report, err := validate.Run(t.Context(), tools, untyped)
	if err != nil {
		return oracleReport{Error: err.Error()}
	}
	return oracleReport{Unchecked: report.Unchecked, TypesUnchecked: report.TypesUnchecked, Problems: append([]validate.Problem{}, report.Problems...)}
}

// TestOracleValidate checks the repos crates/rig-status made.
func TestOracleValidate(t *testing.T) { //nolint:paralleltest // UsePlan holds the plan of one repo at a time.
	dir := os.Getenv("AQT_RIG_ORACLE")
	if dir == "" {
		t.Skip("cargo test runs this")
	}
	in, err := os.ReadFile(filepath.Join(dir, "in"))
	if err != nil {
		t.Fatal(err)
	}
	var repos []oracleRepo
	if err := json.Unmarshal(in, &repos); err != nil {
		t.Fatal(err)
	}
	reports := make([]oracleReport, 0, len(repos))
	for _, r := range repos {
		reports = append(reports, r.check(t))
	}
	out, err := json.Marshal(reports)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "out"), out, 0o600); err != nil {
		t.Fatal(err)
	}
}
