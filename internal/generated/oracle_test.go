package generated_test

import (
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/doc"
	"github.com/Aquitano/aqt-rig/internal/engine"
	"github.com/Aquitano/aqt-rig/internal/generated"
	"github.com/Aquitano/aqt-rig/internal/links"
	"github.com/Aquitano/aqt-rig/internal/state"
)

// oracleRun is one run on one home folder, as the tests of crates/rig-files describe it.
type oracleRun struct {
	Home, Repo, Profile string
	Calls               []oracleCall
	Values              map[string]string
	Raw                 map[string]jsontext.Value
	Sensitive, Unset    []string
	Links, Overwrite    []string
	// Copies are the links a dry run would remove, with what moves back in their place.
	Copies map[string]string
	// Agree says yes to every question, and Dry writes nothing.
	Agree, Dry bool
	// Cut is the point the run ends at, 0 for none.
	Cut engine.Point
}

type oracleCall struct {
	Target string
	Format config.FileFormat
	When   [][2]json.RawMessage
	Doc    json.RawMessage
}

type oracleAddress struct {
	Path            []string
	Outcome         engine.Outcome
	Reset, Blocked  bool
	Why             generated.Why
	Recorded        bool            `json:",omitempty"`
	Hidden          bool            `json:",omitempty"`
	Want, Holds     json.RawMessage `json:",omitempty"`
	Allowed, Synced bool            `json:",omitempty"`
}

type oracleComparison struct {
	Target     string
	Difference generated.Difference
	Diff       string
	Hidden     bool
	Leaves     []oracleAddress
	Missing    []string
	Found      string
}

type oracleOutcome struct {
	Target                             string
	State                              generated.State
	Addresses                          []oracleAddress
	Written, Removed, Removes, Changes bool
	Missing                            []string
	Found, Moved, Copy, Restore        string
	Restored, CopyGone, Failed         bool
	IfReplaced                         *oracleOutcome
	Action                             state.FileAction
}

type oracleQuestion struct {
	Target string
	Place  string
	Path   []string
}

type oracleAnswer struct {
	Compared  []oracleComparison
	Questions []oracleQuestion
	Released  []string
	Unread    bool
	Outcomes  []oracleOutcome
	Cut       bool
}

func rawValue(t *testing.T, v *doc.Value) json.RawMessage {
	t.Helper()
	if v == nil {
		return nil
	}
	data, err := doc.MarshalTyped(v)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func (r oracleRun) plan(t *testing.T) config.Plan {
	t.Helper()
	parse := func(raw json.RawMessage) config.Value {
		value, err := config.ParseValue(raw)
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	plan := config.Plan{Profile: r.Profile}
	for _, c := range r.Calls {
		call := config.Call{ID: "file:" + c.Target, Kind: config.FileCall, Target: c.Target, Format: c.Format, Doc: parse(c.Doc)}
		for _, when := range c.When {
			call.When = append(call.When, config.Condition{Ref: *parse(when[0]).Ref, Is: parse(when[1])})
		}
		plan.Calls = append(plan.Calls, call)
	}
	return plan
}

func (r oracleRun) env() generated.Env {
	for name, raw := range r.Raw {
		r.Values[name] = string(raw)
	}
	env := generated.Env{
		Repo: r.Repo, Home: r.Home, Store: state.Open(r.Home), Profile: r.Profile, Overwrite: map[string]bool{}, Recorded: map[string]bool{},
		Replace: map[string]links.Entry{},
		Known:   config.Known{Values: r.Values, Raw: r.Raw, Sensitive: r.Sensitive, Unset: r.Unset},
	}
	for _, name := range r.Overwrite {
		env.Overwrite[name] = true
	}
	for _, path := range r.Links {
		env.Recorded[path] = true
	}
	return env
}

func outcomeOf(t *testing.T, o generated.Outcome, home string) oracleOutcome {
	t.Helper()
	out := oracleOutcome{
		Target: o.Target, State: o.State, Written: o.Written, Removed: o.Removed, Removes: o.Removes, Changes: o.Changes, Missing: o.Missing,
		Found: o.Found.String(), Moved: o.Moved, Copy: o.Copy, Restore: o.Restore, Restored: o.Restored, CopyGone: o.CopyGone, Failed: o.Err != nil,
	}
	for _, a := range o.Addresses {
		out.Addresses = append(out.Addresses, oracleAddress{
			Path: a.Path, Outcome: a.Outcome, Reset: a.Reset, Blocked: a.Blocked, Why: a.Why, Holds: rawValue(t, a.Live), Allowed: a.Allowed, Synced: a.Live != nil,
		})
	}
	if o.IfReplaced != nil {
		replaced := outcomeOf(t, *o.IfReplaced, home)
		out.IfReplaced = &replaced
	}
	if change, ok := o.Change(home); ok {
		out.Action = change.Action
	}
	return out
}

func (r oracleRun) answer(t *testing.T) (out oracleAnswer) {
	t.Helper()
	env := r.env()
	files := generated.Files(r.plan(t))
	released, err := generated.Released(env, files)
	out.Unread = err != nil
	for _, file := range released {
		out.Released = append(out.Released, file.Target+" "+string(file.Format))
	}
	var hidden []string
	for _, name := range r.Sensitive {
		if value := r.Values[name]; value != "" {
			hidden = append(hidden, value)
		}
	}
	for _, c := range generated.Compare(env, append(released, files...), hidden) {
		compared := oracleComparison{Target: c.Target, Difference: c.Difference, Diff: c.Diff, Hidden: c.Hidden, Missing: c.Missing, Found: c.Found.String()}
		for _, l := range c.Leaves {
			compared.Leaves = append(compared.Leaves, oracleAddress{
				Path: l.Path, Outcome: l.Outcome, Reset: l.Reset, Blocked: l.Blocked, Why: l.Why, Recorded: l.Recorded, Hidden: l.Hidden,
				Want: rawValue(t, l.Want), Holds: rawValue(t, l.Holds),
			})
		}
		out.Compared = append(out.Compared, compared)
	}
	places, values := generated.InTheWayOf(env, files), generated.ValuesInTheWay(env, files)
	for _, e := range places {
		out.Questions = append(out.Questions, oracleQuestion{Target: e.Target, Place: e.Found.String()})
	}
	for _, q := range values {
		out.Questions = append(out.Questions, oracleQuestion{Target: q.Target, Path: q.Path})
	}
	if r.Agree {
		for _, e := range places {
			env.Replace[e.Path] = e
		}
		env = env.Agree(values)
	}
	decide := generated.Apply
	if r.Dry {
		env.AfterRelease = map[string]generated.Restoration{}
		for path, copied := range r.Copies {
			env.AfterRelease[path] = generated.Restoration{Copy: copied}
		}
		decide = generated.Plan
	}
	if r.Cut != 0 {
		generated.CutAt(t, r.Cut)
	}
	defer func() {
		if cut := recover(); cut != nil {
			if err, ok := cut.(error); !ok || !errors.Is(err, generated.ErrCut) {
				panic(cut)
			}
			out.Cut = true
		}
	}()
	for _, file := range append(released, files...) {
		out.Outcomes = append(out.Outcomes, outcomeOf(t, decide(env, []generated.File{file})[0], r.Home))
	}
	return out
}

// TestOracleGenerated makes the runs the tests of crates/rig-files describe, each on a home folder
// they made.
func TestOracleGenerated(t *testing.T) {
	dir := os.Getenv("AQT_RIG_ORACLE")
	if dir == "" {
		t.Skip("cargo test runs this")
	}
	in, err := os.ReadFile(filepath.Join(dir, "in"))
	if err != nil {
		t.Fatal(err)
	}
	var runs []oracleRun
	if err := json.Unmarshal(in, &runs); err != nil {
		t.Fatal(err)
	}
	if len(runs) == 0 {
		t.Fatal("nothing to run")
	}
	answers := make([]oracleAnswer, 0, len(runs))
	for _, run := range runs {
		// A cut the run never reached must not end the next one.
		t.Run("run", func(t *testing.T) { answers = append(answers, run.answer(t)) })
	}
	out, err := json.Marshal(answers)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "out"), out, 0o600); err != nil {
		t.Fatal(err)
	}
}
