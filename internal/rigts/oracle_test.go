package rigts

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Aquitano/aqt-rig/internal/config"
)

type oracleProblem struct {
	File    string `json:"file"`
	Line    int    `json:"line"`
	Message string `json:"message"`
}

type oracleAnswer struct {
	Plan    json.RawMessage `json:"plan,omitempty"`
	Files   []string        `json:"files"`
	Missing []string        `json:"missing"`
	Printed string          `json:"printed"`
	Error   string          `json:"error"`
	Problem *oracleProblem  `json:"problem"`
}

// oracleEvaluate is Runtime.Evaluate without the child process, whose memory and time limits need one.
func oracleEvaluate(repo, home string) oracleAnswer {
	repo, err := filepath.EvalSymlinks(repo)
	if err != nil {
		return oracleAnswer{Error: err.Error()}
	}
	var printed bytes.Buffer
	result, err := evaluate(repo, &printed)
	answer := oracleAnswer{Printed: relative(repo, home, printed.String())}
	if err == nil {
		if leak := machinePath(result.Config, repo, home); leak != "" {
			answer.Error = fmt.Sprintf("rig.ts put %q, a path of this machine, into its result; write paths relative to the module, or under ~/", leak)
			return answer
		}
		err = evaluatedFiles(repo, result.Files, result.Missing)
	}
	if err != nil {
		answer.Error = relative(repo, home, readable(err.Error()))
		var problem *config.Error
		if errors.As(err, &problem) {
			answer.Problem = &oracleProblem{problem.Path, problem.Line, relative(repo, home, problem.Message)}
		}
		return answer
	}
	answer.Plan = result.Config
	answer.Missing = result.Missing
	for file := range result.Files {
		answer.Files = append(answer.Files, file)
	}
	return answer
}

// TestOracleEvaluate evaluates the repo folders that crates/rig-script names, whose engine has to match.
func TestOracleEvaluate(t *testing.T) { //nolint:paralleltest // It sets the time zone, as Child does.
	dir := os.Getenv("AQT_RIG_ORACLE")
	if dir == "" {
		t.Skip("cargo test runs this")
	}
	local := time.Local
	time.Local = time.UTC
	defer func() { time.Local = local }()
	in, err := os.ReadFile(filepath.Join(dir, "in"))
	if err != nil {
		t.Fatal(err)
	}
	var question struct {
		Home  string   `json:"home"`
		Repos []string `json:"repos"`
	}
	if err := json.Unmarshal(in, &question); err != nil {
		t.Fatal(err)
	}
	answers := make([]oracleAnswer, 0, len(question.Repos))
	for _, repo := range question.Repos {
		answers = append(answers, oracleEvaluate(repo, question.Home))
	}
	out, err := json.Marshal(answers)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "out"), out, 0o600); err != nil {
		t.Fatal(err)
	}
}
