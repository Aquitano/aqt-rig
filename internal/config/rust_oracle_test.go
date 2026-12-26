package config_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/rigtest"
)

type oracleBuildError struct {
	Path, Message, Text string
	Line                int
}

type oracleRepo struct {
	Root       string
	Plan       json.RawMessage
	Files      []string
	BuildError *oracleBuildError
	Commit     []config.CommitFile
	Machines   []config.Machine
}

type oracleProblem struct {
	Path, Message string
	Line          int
}

type oracleLeaf struct {
	Path        []string
	Value, Mode string
}

type oracleCall struct {
	What, Content string
	Leaves        []oracleLeaf
}

type oraclePlan struct {
	OS     config.OS
	Inputs []string
	Calls  []oracleCall
}

type oracleSkills struct {
	Error   string
	Folders []config.SkillAgent
	Gets    [][]string
}

type oracleRepoAnswer struct {
	Problems, CommitProblems []oracleProblem
	Plans                    map[string]oraclePlan
	Load, DescribeError      map[string]string
	Described                map[string]config.ProfilePlan
	Compared                 map[string]config.PlanComparison
	Skills                   map[string]oracleSkills
	Dirs, Marks              []string
	ScopeError               string
	Choices                  []string
	List                     string
}

type oracleQuestion struct {
	Repos     []oracleRepo
	Compare   []struct{ Before, After json.RawMessage }
	Rigs      []string
	Machines  []string
	Save      []config.Machine
	Pins      []struct{ Pin, Line string }
	SetPins   []struct{ Data, Pin string }
	Finds     []oracleFind
	Suggest   []struct{ Name, Known string }
	ReportURL []string
	Encode    []struct {
		Target, Value string
		Key           []string
	}
	Home string
}

type oracleFind struct {
	Flag, Env, Dir, Home string
	Machine              config.Machine
}

type oracleRig struct {
	Pin, Branch, Period string
	Every               int64
	Managers            []config.Manager
	Named               bool
	Problems            []oracleProblem
	PinOf, PinError     string
}

type oraclePin struct {
	Verdict                                config.PinVerdict
	Holds, Met                             bool
	Newer, Held, Warning, Install, Problem string
}

type oracleAnswers struct {
	Repos     []oracleRepoAnswer
	Compare   []json.RawMessage
	Rigs      []oracleRig
	Machines  []oracleMachine
	Save      []string
	Pins      []oraclePin
	SetPins   []string
	Finds     []oracleFound
	Suggest   []string
	ReportURL []string
	Encode    [][2]string
}

type oracleMachine struct {
	Machine config.Machine
	Error   string
}

type oracleFound struct {
	Path, Skipped, Error string
	Source               config.RepoSource
	Chosen               bool
}

func text(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func problemList(list config.Errors) []oracleProblem {
	out := make([]oracleProblem, 0, len(list))
	for _, e := range list {
		out = append(out, oracleProblem{e.Path, e.Message, e.Line})
	}
	return out
}

func callsOf(plan config.Plan) []oracleCall {
	calls := make([]oracleCall, 0, len(plan.Calls))
	for _, c := range plan.Calls {
		call := oracleCall{What: c.What(), Leaves: []oracleLeaf{}}
		if c.Kind == config.FileCall {
			call.Content = c.Doc.JSON()
			for _, leaf := range c.Doc.Leaves() {
				call.Leaves = append(call.Leaves, oracleLeaf{append([]string{}, leaf.Path...), leaf.Value.String(), string(leaf.Mode)})
			}
		}
		calls = append(calls, call)
	}
	return calls
}

func (r oracleRepo) answer(t *testing.T) oracleRepoAnswer {
	t.Helper()
	// A command runs rig.ts only when rig.yaml has no problem.
	if _, err := config.LoadRig(r.Root); err == nil {
		built := config.Built{Plan: r.Plan, Files: rigtest.Read(t, r.Root, r.Files...)}
		if e := r.BuildError; e != nil {
			built = config.Built{Err: errors.New(e.Text)}
			if e.Path != "" {
				built.Err = &oracleRefusedError{e.Text, &config.Error{Path: e.Path, Line: e.Line, Message: e.Message}}
			}
		}
		defer config.UsePlan(r.Root, built)()
	}
	plans, list := config.Check(r.Root)
	out := oracleRepoAnswer{
		Problems: problemList(list), Plans: map[string]oraclePlan{}, Load: map[string]string{}, DescribeError: map[string]string{},
		Described: map[string]config.ProfilePlan{}, Compared: map[string]config.PlanComparison{}, Skills: map[string]oracleSkills{},
		CommitProblems: []oracleProblem{}, Dirs: []string{}, Marks: []string{}, Choices: []string{},
	}
	if r.Commit != nil {
		out.CommitProblems = problemList(config.CheckCommit(r.Root, r.Commit, false))
	}
	for name, plan := range plans {
		out.Plans[name] = oraclePlan{plan.OS, plan.Inputs, callsOf(plan)}
	}
	profiles, err := config.LoadProfiles(r.Root)
	if err == nil {
		out.List = profiles.Describe()
	}
	names := []string{"none"}
	var raw struct{ Profiles map[string]json.RawMessage }
	if json.Unmarshal(r.Plan, &raw) == nil {
		for name := range raw.Profiles {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	var before *config.ProfilePlan
	for _, name := range names {
		_, err := config.Load(r.Root, name, config.Linux)
		out.Load[name] = text(err)
		if loaded, err := config.LoadProfiles(r.Root); err != nil {
			out.DescribeError[name] = err.Error()
		} else if plan, err := loaded.DescribePlan(r.Root, name); err != nil {
			out.DescribeError[name] = err.Error()
		} else {
			out.Described[name] = plan
			if before != nil {
				out.Compared[name] = plan.Compare(*before)
			}
			before = &plan
		}
		out.Skills[name] = skillsOf(r.Root, name)
	}
	if scope, err := config.NewScope(r.Root); err != nil {
		out.ScopeError = err.Error()
	} else {
		out.Dirs = append(out.Dirs, scope.Dirs...)
		for _, mark := range scope.Marks {
			out.Marks = append(out.Marks, mark.Path)
		}
	}
	for _, machine := range r.Machines {
		for _, system := range []config.OS{config.Linux, config.Mac, config.Windows} {
			choice, err := config.ChooseProfile(machine, r.Root, system)
			answer := string(choice.Source) + " " + choice.Profile
			switch {
			case err != nil:
				answer = "error " + err.Error()
			case choice.Profile == "":
				_, err := config.Load(r.Root, "", system)
				answer = "none " + text(err)
			}
			if errors.Is(err, config.ErrUnknownProfile) {
				answer = "unknown " + answer
			}
			out.Choices = append(out.Choices, answer)
		}
	}
	return out
}

func skillsOf(root, profile string) oracleSkills {
	settings, err := config.LoadSkills(root, profile)
	out := oracleSkills{Error: text(err), Folders: append([]config.SkillAgent{}, settings.Agents...), Gets: [][]string{}}
	for _, agent := range settings.Agents {
		gets := []string{}
		for _, skill := range []string{"review", "tstack/lint", "pstack/Review", "a-b", "é"} {
			if agent.Gets(skill) {
				gets = append(gets, skill)
			}
		}
		out.Gets = append(out.Gets, gets)
	}
	return out
}

// oracleRefusedError is an error of a build whose text says more than the problem in it.
type oracleRefusedError struct {
	text    string
	problem *config.Error
}

func (e *oracleRefusedError) Error() string { return e.text }
func (e *oracleRefusedError) Unwrap() error { return e.problem }

func rigOf(t *testing.T, data string) oracleRig {
	t.Helper()
	rig, err := config.ParseRig([]byte(data))
	out := oracleRig{
		Pin: string(rig.Pin), Branch: rig.Sync.Branch, Period: string(rig.Upgrade.Every), Every: int64(rig.Sync.Every),
		Managers: append([]config.Manager{}, rig.Upgrade.ByHand()...), Named: rig.Upgrade.Managers != nil, Problems: []oracleProblem{},
	}
	var list config.Errors
	if errors.As(err, &list) {
		out.Problems = problemList(list)
	}
	root := t.TempDir()
	write(t, root, "rig.yaml", data)
	pin, err := config.PinOf(root)
	out.PinOf, out.PinError = string(pin), text(err)
	return out
}

func pinOf(pin, line string) oraclePin {
	c := config.CheckPin(config.Pin(pin), line)
	_, err := config.ParsePin(pin)
	out := oraclePin{Verdict: c.Verdict, Holds: c.Verdict.Holds(), Met: c.Verdict.Met(), Newer: c.Newer(), Install: c.Want.Install(), Problem: text(err)}
	if out.Holds {
		out.Held = c.Held()
	}
	if c.Verdict == config.PinDev {
		out.Warning = c.DevWarning()
	}
	return out
}

func (q oracleQuestion) answer(t *testing.T) oracleAnswers {
	t.Helper()
	var out oracleAnswers
	for _, r := range q.Repos {
		out.Repos = append(out.Repos, r.answer(t))
	}
	for _, c := range q.Compare {
		changes, err := config.PlanChanges(config.Built{Plan: c.Before}, config.Built{Plan: c.After})
		data, marshalErr := json.Marshal(struct {
			Error   string
			Changes []config.ProfileChanges
		}{text(err), append([]config.ProfileChanges{}, changes...)})
		if marshalErr != nil {
			t.Fatal(marshalErr)
		}
		out.Compare = append(out.Compare, data)
	}
	for _, data := range q.Rigs {
		out.Rigs = append(out.Rigs, rigOf(t, data))
	}
	for _, data := range q.Machines {
		write(t, q.Home, ".config/aqt-rig/machine.yaml", data)
		machine, err := config.LoadMachine(q.Home)
		out.Machines = append(out.Machines, oracleMachine{machine, text(err)})
	}
	for _, machine := range q.Save {
		home := t.TempDir()
		if _, err := config.SaveMachine(home, machine); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(config.MachineFile(home))
		if err != nil {
			t.Fatal(err)
		}
		out.Save = append(out.Save, string(data))
	}
	for _, p := range q.Pins {
		out.Pins = append(out.Pins, pinOf(p.Pin, p.Line))
	}
	for _, s := range q.SetPins {
		data, err := config.WithPin([]byte(s.Data), config.Pin(s.Pin))
		if err != nil {
			data = []byte("error " + err.Error())
		}
		out.SetPins = append(out.SetPins, string(data))
	}
	for _, f := range q.Finds {
		repo, err := config.FindRepo(f.Flag, f.Env, f.Dir, f.Machine, f.Home)
		out.Finds = append(out.Finds, oracleFound{repo.Path, repo.Skipped, text(err), repo.Source, repo.Chosen()})
	}
	for _, s := range q.Suggest {
		out.Suggest = append(out.Suggest, config.Suggest(s.Name, []string{s.Known, "zzzzzzzzz"}))
	}
	for _, raw := range q.ReportURL {
		out.ReportURL = append(out.ReportURL, text(config.CheckReportURL(raw)))
	}
	for _, e := range q.Encode {
		data, err := config.Preference{Target: e.Target, Key: e.Key, Value: []byte(e.Value)}.Encode()
		if err != nil {
			data = []byte("error " + err.Error())
		}
		out.Encode = append(out.Encode, [2]string{config.PreferenceFile(e.Target, e.Key), string(data)})
	}
	return out
}

// TestOracleConfig reads the repos and files the tests of crates/rig-config made.
func TestOracleConfig(t *testing.T) {
	dir := os.Getenv("AQT_RIG_ORACLE")
	if dir == "" {
		t.Skip("cargo test runs this")
	}
	in, err := os.ReadFile(filepath.Join(dir, "in"))
	if err != nil {
		t.Fatal(err)
	}
	var question oracleQuestion
	if err := json.Unmarshal(in, &question); err != nil {
		t.Fatal(err)
	}
	out, err := json.Marshal(question.answer(t))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "out"), out, 0o600); err != nil {
		t.Fatal(err)
	}
}
