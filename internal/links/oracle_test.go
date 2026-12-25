package links_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/links"
	"github.com/Aquitano/aqt-rig/internal/state"
)

// oracleCase is a tree the Rust test made, with what to plan in it and which paths to look at.
type oracleCase struct {
	Home, Repo string
	Look       []string
	Want       []links.Want
	Clean      []string
	Recorded   []state.Link
	Skills     bool
	Replace    bool
	// Swap is renamed over the other between the plan and its execution, as an app might.
	Swap *struct{ From, To string }
}

type oracleLook struct {
	Canonical, Located, Target, Found, Display string
	InHome, InRepo, OnTheWay                   bool
}

type oracleEntry struct {
	Target                                           string
	Action                                           links.Action
	Found                                            string
	Refused, Replaced, Removed, Restored, Gone, Fail bool
	Moved                                            string
}

type oracleAnswer struct {
	Looks   []oracleLook
	Plan    []oracleEntry
	Results []oracleEntry
	Records []state.Link
	// Errors and Swapped only explain a case that differs.
	Errors  []string
	Swapped string
}

// said is err with the number the system gave it.
func said(err error) string {
	var code syscall.Errno
	if errors.As(err, &code) {
		return fmt.Sprintf("%v (os error %d)", err, uint(code))
	}
	return err.Error()
}

func (c oracleCase) answer(t *testing.T) oracleAnswer {
	t.Helper()
	out := oracleAnswer{Looks: []oracleLook{}, Plan: []oracleEntry{}, Results: []oracleEntry{}, Records: []state.Link{}, Errors: []string{}}
	for _, path := range c.Look {
		target, _ := links.Target(path)
		var way *links.LinkOnTheWayError
		out.Looks = append(out.Looks, oracleLook{
			Canonical: links.Canonical(path), Located: links.Located(path), Target: target,
			Found: links.Inspect(path, c.Repo, nil).String(), Display: links.Display(path, c.Home),
			InHome: links.InHome(path, c.Home), InRepo: links.InRepo(path, c.Repo),
			OnTheWay: errors.As(links.OnTheWay(path, c.Home), &way),
		})
	}
	entries := links.Plan(links.Input{Home: c.Home, Repo: c.Repo, Want: c.Want, Clean: c.Clean, Recorded: c.Recorded, Skills: c.Skills})
	for _, e := range entries {
		out.Plan = append(out.Plan, oracleEntry{Target: e.Target, Action: e.Action, Found: found(e), Refused: links.Refused(e) != nil})
	}
	if c.Swap != nil {
		out.Swapped = "done"
		if err := os.Rename(c.Swap.From, c.Swap.To); err != nil {
			out.Swapped = said(err)
		}
	}
	results := links.Execute(entries, c.Replace)
	for _, r := range results {
		for _, err := range []error{r.Err, r.Cleanup} {
			if err != nil {
				out.Errors = append(out.Errors, r.Target+": "+said(err))
			}
		}
		out.Results = append(out.Results, oracleEntry{
			Target: r.Target, Action: r.Action, Found: found(r.Entry), Replaced: r.Replaced && r.Err == nil,
			Removed: r.Removed, Restored: r.Restored, Gone: r.CopyGone, Fail: r.Failed(), Moved: r.Moved,
		})
	}
	out.Records = append(out.Records, links.Made(results, c.Recorded)...)
	return out
}

func found(e links.Entry) string {
	if e.Action != links.InTheWay {
		return ""
	}
	return e.Found.String()
}

// TestOracleLinks plans and carries out links in the trees the Rust test made.
func TestOracleLinks(t *testing.T) {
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
