package values

import (
	"encoding/json"
	"encoding/json/jsontext"
	"os"
	"path/filepath"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/secrets"
)

// oracleCall is a call as the plan holds it: a file with a doc, or a step with its env.
type oracleCall struct {
	When [][2]json.RawMessage
	Doc  json.RawMessage
	Env  map[string]json.RawMessage
}

type oracleItem struct {
	Name                          string
	Raw                           jsontext.Value
	Text                          string
	Sensitive, Unset, Unavailable bool
}

type oracleQuestion struct {
	Calls  []oracleCall
	Items  []oracleItem
	Facts  map[config.Fact]string
	Values []json.RawMessage
	// OS asks for the facts of this machine too.
	OS config.OS
}

type oracleResolved struct {
	JSON, Text         string
	Missing, Sensitive []string
}

type oracleDecision struct {
	Decision config.Decision
	Failed   string
	Names    []string
	Exposed  string
}

type oracleAnswer struct {
	Values                []oracleResolved
	Decisions             []oracleDecision
	Names, Public, Waited []string
	Facts                 map[config.Fact]string
}

func (c oracleCall) call(t *testing.T) config.Call {
	t.Helper()
	parse := func(raw json.RawMessage) config.Value {
		value, err := config.ParseValue(raw)
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	call := config.Call{Kind: config.StepCall, Env: map[string]config.Value{}}
	if c.Doc != nil {
		call.Kind, call.Doc = config.FileCall, parse(c.Doc)
	}
	for name, raw := range c.Env {
		call.Env[name] = parse(raw)
	}
	for _, when := range c.When {
		call.When = append(call.When, config.Condition{Ref: *parse(when[0]).Ref, Is: parse(when[1])})
	}
	return call
}

func (q oracleQuestion) answer(t *testing.T) oracleAnswer {
	t.Helper()
	known := config.Known{Values: map[string]string{}, Raw: map[string]jsontext.Value{}, Facts: q.Facts}
	items := map[string]secrets.Value{}
	for _, item := range q.Items {
		items[item.Name] = secrets.Value{}
		if item.Sensitive {
			known.Sensitive = append(known.Sensitive, item.Name)
		}
		switch {
		case item.Unavailable:
			known.Unavailable = append(known.Unavailable, item.Name)
		case item.Unset:
			known.Unset = append(known.Unset, item.Name)
		default:
			known.Values[item.Name] = item.Text
			if len(item.Raw) > 0 {
				known.Raw[item.Name] = item.Raw
			}
		}
	}
	var out oracleAnswer
	if q.OS != "" {
		out.Facts = Facts(q.Facts[config.FactHome], q.Facts[config.FactUser], q.OS)
	}
	for _, raw := range q.Values {
		value, err := config.ParseValue(raw)
		if err != nil {
			t.Fatal(err)
		}
		r := known.Resolve(value)
		out.Values = append(out.Values, oracleResolved{r.Value.JSON(), r.Plain(), r.Missing, r.Sensitive})
	}
	var plan config.Plan
	for _, c := range q.Calls {
		call := c.call(t)
		plan.Calls = append(plan.Calls, call)
		decision, failed, names := known.Decide(call.When)
		answer := oracleDecision{Decision: decision, Names: names}
		switch decision {
		case config.DoesNotHold:
			answer.Failed = failed.String()
		case config.Exposes:
			answer.Exposed = config.ExposedError(names).Error()
		case config.Holds, config.Undecided:
		}
		out.Decisions = append(out.Decisions, answer)
	}
	out.Names, out.Public = Names(plan), namesIn(plan, config.Call.OutsideContent)
	out.Waited = Machine{Known: known, loaded: secrets.Values{Items: items}}.waitedFor(plan)
	return out
}

// TestOracleResolve fills in the values the tests of crates/rig-config made.
func TestOracleResolve(t *testing.T) {
	dir := os.Getenv("AQT_RIG_ORACLE")
	if dir == "" {
		t.Skip("cargo test runs this")
	}
	in, err := os.ReadFile(filepath.Join(dir, "in"))
	if err != nil {
		t.Fatal(err)
	}
	var questions []oracleQuestion
	if err := json.Unmarshal(in, &questions); err != nil {
		t.Fatal(err)
	}
	if len(questions) == 0 {
		t.Fatal("nothing to resolve")
	}
	answers := make([]oracleAnswer, 0, len(questions))
	for _, q := range questions {
		answers = append(answers, q.answer(t))
	}
	out, err := json.Marshal(answers)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "out"), out, 0o600); err != nil {
		t.Fatal(err)
	}
}
