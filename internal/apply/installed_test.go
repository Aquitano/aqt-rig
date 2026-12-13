package apply_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/apply"
	"github.com/Aquitano/aqt-rig/internal/engine"
	"github.com/Aquitano/aqt-rig/internal/rigtest"
	"github.com/Aquitano/aqt-rig/internal/state"
	"github.com/Aquitano/aqt-rig/internal/values"
)

// tool is a step that installs a file into the home folder and whose undo removes it.
var tool = rigtest.Step{Name: "tool", Check: `test -e "$HOME/tool"`, Run: `touch "$HOME/tool"`, Undo: `rm "$HOME/tool"`}

func (m *machine) setSteps(dir string, install ...rigtest.Step) {
	m.t.Helper()
	i := slices.IndexFunc(m.config.Modules, func(module rigtest.Module) bool { return module.Dir == dir })
	module := m.config.Modules[i]
	module.Install, module.AfterLink = install, nil
	m.setModule(module)
}

func (m *machine) installed() []string {
	m.t.Helper()
	st, err := state.Open(m.home).Load()
	if err != nil {
		m.t.Fatal(err)
	}
	var names []string
	for _, step := range st.Installed {
		names = append(names, step.Name+": "+step.Undo.Arg)
	}
	return names
}

func (m *machine) hasTool() bool { return fileExists(filepath.Join(m.home, "tool")) }

func TestAStepAqtRigRanIsUndoneWhenItsLineGoes(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.setSteps("common", tool)
	m.apply(apply.Options{})
	if !m.hasTool() || !slices.Equal(m.installed(), []string{`tool: rm "$HOME/tool"`}) {
		t.Fatalf("installed %v, tool there %v", m.installed(), m.hasTool())
	}
	m.setSteps("common")
	report := m.apply(apply.Options{})
	if m.hasTool() || len(m.installed()) > 0 || len(report.Failed) > 0 || !m.printed("step tool: undone, since the line that set it is gone") {
		t.Errorf("tool there %v, installed %v, failed %v\n%s", m.hasTool(), m.installed(), report.Failed, strings.Join(m.lines, "\n"))
	}
	if changes := report.Saved.Changes.Steps; len(changes) != 1 || changes[0].Outcome != state.StepUndone {
		t.Errorf("changes %+v", changes)
	}
}

func TestAStepFoundInPlaceIsNeverUndone(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.setSteps("common", tool)
	if err := os.WriteFile(filepath.Join(m.home, "tool"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	m.apply(apply.Options{})
	m.setSteps("common")
	m.apply(apply.Options{})
	if !m.hasTool() || m.printed("undone") {
		t.Errorf("what was there before aqt-rig ran the step is gone: %v\n%s", m.hasTool(), strings.Join(m.lines, "\n"))
	}
}

func TestAFailedUndoKeepsItsRecordAndIsTriedAgain(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.setSteps("common", rigtest.Step{Name: "tool", Check: tool.Check, Run: tool.Run, Undo: `test -e "$HOME/allow" && rm "$HOME/tool"`})
	m.apply(apply.Options{})
	m.setSteps("common")
	report := m.apply(apply.Options{})
	if !slices.Equal(report.Failed, []string{"tool"}) || len(m.installed()) != 1 || !m.printed("step tool: undo failed") {
		t.Errorf("failed %v, installed %v\n%s", report.Failed, m.installed(), strings.Join(m.lines, "\n"))
	}
	if err := os.WriteFile(filepath.Join(m.home, "allow"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if report := m.apply(apply.Options{}); len(report.Failed) > 0 || m.hasTool() || len(m.installed()) > 0 {
		t.Errorf("the next run did not undo it: failed %v, installed %v", report.Failed, m.installed())
	}
}

func TestStrictUndoKeepsTheInstalledVersionWhenTheCheckPasses(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	step := tool
	step.StrictUndo = true
	step.Env = map[string]any{"PIN": "v1"}
	step.Undo = `test "$PIN" = v1 && rm "$HOME/tool"`
	m.setSteps("common", step)
	m.apply(apply.Options{})
	step.Env, step.Run, step.Undo = map[string]any{"PIN": "v2"}, "false", "false"
	m.setSteps("common", step)
	if report := m.apply(apply.Options{}); len(report.Failed) > 0 || !m.hasTool() {
		t.Fatalf("check failures %v, tool there %v", report.Failed, m.hasTool())
	}
	m.setSteps("common")
	if report := m.apply(apply.Options{}); len(report.Failed) > 0 || m.hasTool() || len(m.installed()) > 0 {
		t.Errorf("undo failures %v, installed %v, tool there %v", report.Failed, m.installed(), m.hasTool())
	}
}

func TestStrictUndoRetriesWithTheLastSuccessfulInstall(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	step := rigtest.Step{
		Name: "tool", Run: tool.Run, Env: map[string]any{"PIN": "v1"},
		Undo: `test -f "$HOME/$PIN" && rm "$HOME/tool"`,
	}
	m.setSteps("common", step)
	m.apply(apply.Options{})
	step.StrictUndo = true
	step.Run, step.Env = "false", map[string]any{"PIN": "v2"}
	m.setSteps("common", step)
	if report := m.apply(apply.Options{}); !slices.Equal(report.Failed, []string{"tool"}) {
		t.Fatalf("upgrade failures %v", report.Failed)
	}
	m.setSteps("common")
	if report := m.apply(apply.Options{}); !slices.Equal(report.Failed, []string{"tool"}) || len(m.installed()) != 1 {
		t.Fatalf("undo failures %v, installed %v", report.Failed, m.installed())
	}
	m.writeHome("v1", "")
	if report := m.apply(apply.Options{}); len(report.Failed) > 0 || m.hasTool() || len(m.installed()) > 0 {
		t.Errorf("retry failures %v, installed %v, tool there %v", report.Failed, m.installed(), m.hasTool())
	}
}

func TestAnotherProfileUndoesTheStepsOfTheOld(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.setSteps("extra", tool)
	if _, err := apply.Run(context.Background(), m.env("other"), apply.Options{}); err != nil || !m.hasTool() {
		t.Fatalf("%v, tool there %v", err, m.hasTool())
	}
	m.apply(apply.Options{})
	if m.hasTool() || !m.printed("step tool: undone, since the machine took another profile") {
		t.Errorf("tool there %v\n%s", m.hasTool(), strings.Join(m.lines, "\n"))
	}
}

func TestAConditionThatCannotBeDecidedUndoesNothing(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.setSteps("common", tool)
	m.apply(apply.Options{})
	waiting := tool
	waiting.When = &rigtest.Cond{Env: "MODE", Is: "work"}
	m.setSteps("common", waiting)
	m.apply(apply.Options{})
	if !m.hasTool() || len(m.installed()) != 1 || m.printed("undone") {
		t.Errorf("tool there %v, installed %v\n%s", m.hasTool(), m.installed(), strings.Join(m.lines, "\n"))
	}
}

func TestADryRunSaysWhatItWouldUndoAndUndoesNothing(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.setSteps("common", tool)
	m.apply(apply.Options{})
	m.setSteps("common")
	m.apply(apply.Options{DryRun: true})
	if !m.hasTool() || len(m.installed()) != 1 || !m.printed("step tool: would be undone, since the line that set it is gone") || !m.printed(`  rm "$HOME/tool"`) {
		t.Errorf("tool there %v, installed %v\n%s", m.hasTool(), m.installed(), strings.Join(m.lines, "\n"))
	}
}

func TestTheUndoTheConfigDeclaresLastIsTheOneThatRuns(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.setSteps("common", tool)
	m.apply(apply.Options{})
	corrected := tool
	corrected.Undo = `rm "$HOME/tool" && touch "$HOME/corrected"`
	m.setSteps("common", corrected)
	m.apply(apply.Options{})
	m.setSteps("common")
	m.apply(apply.Options{})
	if m.hasTool() || !fileExists(filepath.Join(m.home, "corrected")) {
		t.Errorf("the corrected undo did not run\n%s", strings.Join(m.lines, "\n"))
	}
}

// Across a profile switch a record carries over only to a step of the same name with the same
// run, as a module both profiles use declares it. A step of that name that runs something else
// is another step: the old one is undone, and the new one is recorded only if aqt-rig runs it.
func TestAnotherProfileKeepsOnlyTheStepsWithTheSameRun(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	shared := rigtest.Step{Name: "shared", Check: `test -e "$HOME/shared"`, Run: `touch "$HOME/shared"`, Undo: `rm "$HOME/shared"`}
	m.setSteps("common", shared)
	m.setSteps("extra", tool)
	if _, err := apply.Run(context.Background(), m.env("other"), apply.Options{}); err != nil || !m.hasTool() {
		t.Fatalf("%v, tool there %v", err, m.hasTool())
	}
	m.setSteps("extra")
	m.setSteps("common", shared, rigtest.Step{Name: "tool", Check: "true", Run: "exit 1", Undo: `touch "$HOME/wrong"`})
	m.apply(apply.Options{})
	if m.hasTool() || !fileExists(filepath.Join(m.home, "shared")) || !slices.Equal(m.installed(), []string{`shared: rm "$HOME/shared"`}) {
		t.Errorf("tool there %v, installed %v\n%s", m.hasTool(), m.installed(), strings.Join(m.lines, "\n"))
	}
}

// An undo that succeeded forgets the hash an unchanged() check saved, so the step installs again
// once it is declared again.
func TestAnUndoneStepWithAnUnchangedCheckInstallsAgain(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.write("common/Toolfile", "tool\n")
	hashed := rigtest.Step{Name: "tool", Unchanged: "common/Toolfile", Run: tool.Run, Undo: tool.Undo}
	m.setSteps("common", hashed)
	m.apply(apply.Options{})
	m.setSteps("common")
	m.apply(apply.Options{})
	m.setSteps("common", hashed)
	m.apply(apply.Options{})
	if !m.hasTool() || len(m.installed()) != 1 {
		t.Errorf("tool there %v, installed %v\n%s", m.hasTool(), m.installed(), strings.Join(m.lines, "\n"))
	}
}

// A step of another profile with the same run but another env is another step: its record is
// released, not moved.
func TestAnotherProfileReleasesAStepWithAnotherEnv(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	withEnv := tool
	withEnv.Env = map[string]any{"FLAVOUR": "old"}
	m.setSteps("extra", withEnv)
	if _, err := apply.Run(context.Background(), m.env("other"), apply.Options{}); err != nil || !m.hasTool() {
		t.Fatalf("%v, tool there %v", err, m.hasTool())
	}
	m.setSteps("extra")
	withEnv.Env = map[string]any{"FLAVOUR": "new"}
	m.setSteps("common", withEnv)
	m.apply(apply.Options{})
	if !m.printed("step tool: undone, since the machine took another profile") || len(m.installed()) != 1 {
		t.Errorf("installed %v\n%s", m.installed(), strings.Join(m.lines, "\n"))
	}
}

// A step of the new profile whose env waits for a value may still be the old profile's step, so
// its record waits with it and nothing is undone.
func TestAnotherProfileKeepsAStepWhoseEnvWaitsForAValue(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	withEnv := tool
	withEnv.Env = map[string]any{"MODE": "work"}
	m.setSteps("extra", withEnv)
	if _, err := apply.Run(context.Background(), m.env("other"), apply.Options{}); err != nil || !m.hasTool() {
		t.Fatalf("%v, tool there %v", err, m.hasTool())
	}
	m.setSteps("extra")
	withEnv.Env = map[string]any{"MODE": rigtest.Env("MODE")}
	m.setSteps("common", withEnv)
	m.apply(apply.Options{})
	if !m.hasTool() || m.printed("undone") || len(m.installed()) != 1 {
		t.Errorf("tool there %v, installed %v\n%s", m.hasTool(), m.installed(), strings.Join(m.lines, "\n"))
	}
}

// A record of another profile whose undo failed stays released once the current profile has its
// own record of that name, even after the current step's run is corrected to equal the old one.
func TestAFailedUndoOfAnotherProfileNeverMatchesTheCurrentStep(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	stuck := rigtest.Step{Name: "tool", Check: tool.Check, Run: tool.Run, Undo: `test -e "$HOME/allow" && rm "$HOME/tool"`}
	m.setSteps("extra", stuck)
	if _, err := apply.Run(context.Background(), m.env("other"), apply.Options{}); err != nil || !m.hasTool() {
		t.Fatalf("%v, tool there %v", err, m.hasTool())
	}
	m.setSteps("extra")
	m.setSteps("common", rigtest.Step{Name: "tool", Check: `test -e "$HOME/other-tool"`, Run: `touch "$HOME/other-tool"`, Undo: `rm "$HOME/other-tool"`})
	m.apply(apply.Options{})
	m.setSteps("common", rigtest.Step{Name: "tool", Check: tool.Check, Run: tool.Run, Undo: `rm "$HOME/other-tool"`})
	m.apply(apply.Options{})
	if !m.printed("step tool: undo failed") || len(m.installed()) != 2 {
		t.Errorf("installed %v\n%s", m.installed(), strings.Join(m.lines, "\n"))
	}
}

// A record of another profile whose undo failed is tried again and never moved, also when the
// current profile has no record of its name and its step comes to run the same command.
func TestAFailedUndoOfAnotherProfileIsTriedAgainAndNotMoved(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	stuck := rigtest.Step{Name: "tool", Check: tool.Check, Run: tool.Run, Undo: `test -e "$HOME/allow" && rm "$HOME/tool"`}
	m.setSteps("extra", stuck)
	if _, err := apply.Run(context.Background(), m.env("other"), apply.Options{}); err != nil || !m.hasTool() {
		t.Fatalf("%v, tool there %v", err, m.hasTool())
	}
	m.setSteps("extra")
	m.setSteps("common", rigtest.Step{Name: "tool", Check: "true", Run: "true"})
	m.apply(apply.Options{})
	m.setSteps("common", rigtest.Step{Name: "tool", Check: tool.Check, Run: tool.Run})
	m.lines = nil
	m.apply(apply.Options{})
	if !m.printed("step tool: undo failed") || len(m.installed()) != 1 {
		t.Errorf("installed %v\n%s", m.installed(), strings.Join(m.lines, "\n"))
	}
}

// A step of the new profile whose m.when does not hold here is not declared for the machine, so the
// old profile's record is released as its own, and a failed undo keeps it so.
func TestAnotherProfileReleasesAStepWhoseConditionDoesNotHold(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	stuck := rigtest.Step{Name: "tool", Check: tool.Check, Run: tool.Run, Undo: `test -e "$HOME/allow" && rm "$HOME/tool"`}
	m.setSteps("extra", stuck)
	if _, err := apply.Run(context.Background(), m.env("other"), apply.Options{}); err != nil || !m.hasTool() {
		t.Fatalf("%v, tool there %v", err, m.hasTool())
	}
	m.setSteps("extra")
	stuck.When = &rigtest.Cond{On: rigtest.Fact("user"), Is: "nobody"}
	m.setSteps("common", stuck)
	m.apply(apply.Options{})
	st, err := state.Open(m.home).Load()
	if err != nil {
		t.Fatal(err)
	}
	if !m.printed("step tool: undo failed") || len(st.Installed) != 1 || st.Installed[0].Profile != "other" || !st.Installed[0].Released {
		t.Errorf("records %+v\n%s", st.Installed, strings.Join(m.lines, "\n"))
	}
}

// Across a profile switch a record also moves to a step of its name that runs another command, when
// the undo and the env are the record's.
func TestAnotherProfileMovesAStepWithTheSameUndo(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.setSteps("extra", tool)
	if _, err := apply.Run(context.Background(), m.env("other"), apply.Options{}); err != nil || !m.hasTool() {
		t.Fatalf("%v, tool there %v", err, m.hasTool())
	}
	m.setSteps("extra")
	quiet := tool
	quiet.Run = `touch "$HOME/tool" "$HOME/quiet"`
	m.setSteps("common", quiet)
	m.apply(apply.Options{})
	if !m.hasTool() || m.printed("undone") || fileExists(filepath.Join(m.home, "quiet")) || len(m.installed()) != 1 {
		t.Errorf("tool there %v, installed %v\n%s", m.hasTool(), m.installed(), strings.Join(m.lines, "\n"))
	}
}

// An undo that fails because the thing is already gone counts as done: the recorded check fails
// too, so the record goes and the run does not fail.
func TestAFailedUndoOfSomethingAlreadyGoneCountsAsDone(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.setSteps("common", tool)
	m.apply(apply.Options{})
	m.setSteps("common")
	if err := os.Remove(filepath.Join(m.home, "tool")); err != nil {
		t.Fatal(err)
	}
	report := m.apply(apply.Options{})
	if len(report.Failed) > 0 || len(m.installed()) > 0 || !m.printed("step tool: undo failed, but it was already gone, so its record goes") {
		t.Errorf("failed %v, installed %v\n%s", report.Failed, m.installed(), strings.Join(m.lines, "\n"))
	}
}

// A run cut off after a step installed, while a later link replaces a real file, still leaves the
// step's record on disk, so its undo runs once its line goes.
func TestAStepsRecordIsSavedBeforeTheRunEnds(t *testing.T) {
	m := newMachine(t)
	m.setSteps("common", tool)
	m.writeHome(".tool.conf", "mine\n")
	env := m.env("main")
	env.Prompter = &transcript{}
	apply.CutAt(t, engine.Claimed)
	func() {
		defer func() {
			if r, _ := recover().(error); !errors.Is(r, apply.ErrCut) {
				t.Fatalf("the run was not cut off: %v", r)
			}
		}()
		_, _ = apply.Run(context.Background(), env, apply.Options{})
	}()
	if !m.hasTool() || !slices.Equal(m.installed(), []string{`tool: rm "$HOME/tool"`}) {
		t.Errorf("tool there %v, installed %v\n%s", m.hasTool(), m.installed(), strings.Join(m.lines, "\n"))
	}
}

// An edit of a recorded step's undo shows at the next apply, not only once the line goes.
func TestAChangedUndoIsShown(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.setSteps("common", tool)
	m.apply(apply.Options{})
	m.apply(apply.Options{})
	if m.printed("undo changed") {
		t.Errorf("an undo that stayed the same is shown as changed:\n%s", strings.Join(m.lines, "\n"))
	}
	changed := tool
	changed.Undo = `rm -f "$HOME/tool"`
	m.setSteps("common", changed)
	m.apply(apply.Options{})
	if !m.printed("step tool: undo changed") {
		t.Errorf("a changed undo is not shown:\n%s", strings.Join(m.lines, "\n"))
	}
}

// A step of another name with the same command but a known value of its env that differs is
// another step, even while a second value is missing: the record is undone, not held for it.
func TestARenameNeedsEveryKnownValueOfTheEnv(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	withEnv := tool
	withEnv.Env = map[string]any{"FLAVOUR": "old", "MODE": "work"}
	m.setSteps("common", withEnv)
	m.apply(apply.Options{})
	other := withEnv
	other.Name, other.Env = "tool2", map[string]any{"FLAVOUR": "new", "MODE": rigtest.Env("MODE")}
	m.setSteps("common", other)
	m.apply(apply.Options{})
	if !m.printed("step tool: undone, since the line that set it is gone") || len(m.installed()) > 0 {
		t.Errorf("installed %v\n%s", m.installed(), strings.Join(m.lines, "\n"))
	}
}

// A rename is saved with its unchanged() hash before the run goes on, so a run cut off later keeps
// the new name, and the renamed step does not run again.
func TestARenameIsSavedBeforeTheRunGoesOn(t *testing.T) {
	m := newMachine(t)
	m.write("common/Toolfile", "tool\n")
	hashed := rigtest.Step{Name: "tool", Unchanged: "common/Toolfile", Run: tool.Run, Undo: tool.Undo}
	m.setSteps("common", hashed)
	m.apply(apply.Options{})
	if err := os.Remove(filepath.Join(m.home, ".tool.conf")); err != nil {
		t.Fatal(err)
	}
	m.writeHome(".tool.conf", "mine\n")
	hashed.Name = "tool2"
	m.setSteps("common", hashed)
	env := m.env("main")
	env.Prompter = &transcript{}
	apply.CutAt(t, engine.Claimed)
	func() {
		defer func() {
			if r, _ := recover().(error); !errors.Is(r, apply.ErrCut) {
				t.Fatalf("the run was not cut off: %v", r)
			}
		}()
		_, _ = apply.Run(context.Background(), env, apply.Options{})
	}()
	st, err := state.Open(m.home).Load()
	if err != nil {
		t.Fatal(err)
	}
	if _, old := st.Unchanged["tool"]; old || st.Unchanged["tool2"] == "" || !slices.Equal(m.installed(), []string{`tool2: rm "$HOME/tool"`}) {
		t.Errorf("installed %v, hashes %v\n%s", m.installed(), st.Unchanged, strings.Join(m.lines, "\n"))
	}
}

// An undo that an unattended run left waiting still waits after a later run that held back and
// decided no undo, so status and the report keep naming it.
func TestAnUndoThatWaitsStaysNamedAfterARunThatHeldBack(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.setSteps("common", tool)
	m.commitAll()
	m.apply(apply.Options{})
	m.setSteps("common")
	m.commitAll()
	if report := m.apply(apply.Options{Unattended: true}); !slices.Equal(report.Saved.UndoWaiting, []string{"tool"}) {
		t.Fatalf("waiting %v\n%s", report.Saved.UndoWaiting, strings.Join(m.lines, "\n"))
	}
	m.setFile(settingsOf("draft"))
	report := m.apply(apply.Options{Unattended: true})
	if len(report.HeldBack) == 0 || !m.hasTool() || !slices.Equal(report.Saved.UndoWaiting, []string{"tool"}) {
		t.Errorf("held back %v, tool there %v, waiting %v", report.HeldBack, m.hasTool(), report.Saved.UndoWaiting)
	}
}

// An apply interrupted while it loads the values decides no undo, so it keeps naming the undo an
// unattended run left waiting.
func TestAnUndoThatWaitsStaysNamedAfterARunInterruptedWhileValuesLoad(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.setSteps("common", tool)
	m.commitAll()
	m.apply(apply.Options{})
	m.write(".env.schema", "# ---\n\n# @sensitive=false\nMODE=\n")
	m.setSteps("common", rigtest.Step{Name: "other", Check: "false", Run: "true", Env: map[string]any{"MODE": rigtest.Env("MODE")}})
	m.commitAll()
	if report := m.apply(apply.Options{Unattended: true}); !slices.Equal(report.Saved.UndoWaiting, []string{"tool"}) {
		t.Fatalf("waiting %v\n%s", report.Saved.UndoWaiting, strings.Join(m.lines, "\n"))
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	env := m.env("main")
	planned := false
	env.Print = func(_ apply.Level, label, _ string) { planned = planned || label == "profile" }
	getenv := env.Getenv
	env.Getenv = func(name string) string {
		if planned {
			cancel()
		}
		return getenv(name)
	}
	report, err := apply.Run(ctx, env, apply.Options{})
	if err == nil || !m.hasTool() || report.Saved == nil || !slices.Equal(report.Saved.UndoWaiting, []string{"tool"}) {
		t.Errorf("error %v, tool there %v, saved %+v", err, m.hasTool(), report.Saved)
	}
}

// An apply interrupted after one undo keeps naming the waiting undo it did not reach.
func TestAnUndoThatWaitsStaysNamedAfterARunInterruptedBeforeItsUndo(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	second := rigtest.Step{Name: "second", Check: `test -e "$HOME/second"`, Run: `touch "$HOME/second"`, Undo: `rm "$HOME/second"`}
	m.setSteps("common", tool, second)
	m.commitAll()
	m.apply(apply.Options{})
	m.setSteps("common")
	m.commitAll()
	if report := m.apply(apply.Options{Unattended: true}); len(report.Saved.UndoWaiting) != 2 {
		t.Fatalf("waiting %v\n%s", report.Saved.UndoWaiting, strings.Join(m.lines, "\n"))
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	env := m.env("main")
	env.Print = func(_ apply.Level, label, text string) {
		if label == "step" && strings.Contains(text, "undone") {
			cancel()
		}
	}
	report, err := apply.Run(ctx, env, apply.Options{})
	if err == nil || !m.hasTool() || report.Saved == nil || !slices.Equal(report.Saved.UndoWaiting, []string{"tool"}) {
		t.Errorf("error %v, tool there %v, saved %+v", err, m.hasTool(), report.Saved)
	}
}

// A step of the new profile whose env reads a sensitive value that differs from the
// recorded one is not the old profile's step, so the old step is undone.
func TestAnotherProfileReleasesAStepWhoseEnvReadsAnotherSensitiveValue(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.withSchema()
	m.write(values.Local, "GIT_EMAIL=me@example.test\nNPM_AUTH_TOKEN=new-token\n")
	withEnv := tool
	withEnv.Env = map[string]any{"TOKEN": "old-token"}
	m.setSteps("extra", withEnv)
	if _, err := apply.Run(context.Background(), m.env("other"), apply.Options{}); err != nil || !m.hasTool() {
		t.Fatalf("%v, tool there %v", err, m.hasTool())
	}
	m.setSteps("extra")
	withEnv.Env = map[string]any{"TOKEN": rigtest.Env("NPM_AUTH_TOKEN")}
	m.setSteps("common", withEnv)
	m.apply(apply.Options{})
	if !m.printed("step tool: undone, since the machine took another profile") {
		t.Errorf("tool there %v, installed %v\n%s", m.hasTool(), m.installed(), strings.Join(m.lines, "\n"))
	}
}

// An apply interrupted while an undo runs keeps naming that undo, since its record stays.
func TestAnUndoThatWaitsStaysNamedAfterARunInterruptedDuringItsUndo(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	slow := rigtest.Step{Name: "slow", Check: `test -e "$HOME/slow"`, Run: `touch "$HOME/slow"`, Undo: `echo undoing; exec sleep 30`}
	m.setSteps("common", slow)
	m.commitAll()
	m.apply(apply.Options{})
	m.setSteps("common")
	m.commitAll()
	if report := m.apply(apply.Options{Unattended: true}); !slices.Equal(report.Saved.UndoWaiting, []string{"slow"}) {
		t.Fatalf("waiting %v\n%s", report.Saved.UndoWaiting, strings.Join(m.lines, "\n"))
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	env := m.env("main")
	env.Stdout = writerFunc(func(p []byte) (int, error) {
		cancel()
		return len(p), nil
	})
	report, err := apply.Run(ctx, env, apply.Options{})
	if _, statErr := os.Stat(filepath.Join(m.home, "slow")); err == nil || statErr != nil || report.Saved == nil || !slices.Equal(report.Saved.UndoWaiting, []string{"slow"}) {
		t.Errorf("error %v, slow there %v, saved %+v", err, statErr == nil, report.Saved)
	}
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }
