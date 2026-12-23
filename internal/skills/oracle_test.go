package skills_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/links"
	"github.com/Aquitano/aqt-rig/internal/skills"
	"github.com/Aquitano/aqt-rig/internal/state"
)

// oracleCase is a home folder and a repo the Rust test made, with what to plan in them.
type oracleCase struct {
	Home, Repo string
	Settings   config.Skills
	Commands   []string
	Records    []state.Link
	Layout     *state.SkillLayout
}

type oracleAnswer struct {
	Error               string
	Plan, HeldPlan      skills.Plan
	Wants, HeldWants    []links.Want
	Decided, Held, Made []state.Link
	Outside             []string
}

// TestOracleSkills plans the skill links in the trees the Rust test made.
func TestOracleSkills(t *testing.T) {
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
		var answer oracleAnswer
		plan, err := skills.MakePlan(c.Home, c.Repo, c.Settings, func(command string) bool {
			for _, known := range c.Commands {
				if known == command {
					return true
				}
			}
			return false
		})
		if err != nil {
			answer.Error = err.Error()
		}
		answer.Plan, answer.Wants = plan, plan.Wants(c.Home)
		answer.Decided, answer.Held, answer.Outside = plan.Hold(c.Records, c.Home)
		answer.HeldPlan = skills.Held(c.Records, c.Home, c.Repo)
		answer.HeldWants = answer.HeldPlan.Wants(c.Home)
		answer.Made = skills.Records(state.State{SkillLinks: c.Records, Skills: c.Layout}, c.Home)
		answers = append(answers, answer)
	}
	out, err := json.Marshal(answers)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "out"), out, 0o600); err != nil {
		t.Fatal(err)
	}
}
