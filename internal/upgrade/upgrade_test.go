package upgrade_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Aquitano/aqt-rig/internal/apply"
	"github.com/Aquitano/aqt-rig/internal/command"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/state"
	"github.com/Aquitano/aqt-rig/internal/upgrade"
)

// managers answers each command with the next of its answers, and records what ran. A program
// without answers is not installed.
type managers struct {
	answers map[string][]answer
	ran     []string
}

type answer struct {
	out string
	err error
}

func (m *managers) run(_ context.Context, name string, args ...string) ([]byte, error) {
	line := strings.Join(append([]string{name}, args...), " ")
	m.ran = append(m.ran, line)
	if !slices.ContainsFunc(keys(m.answers), func(k string) bool { return strings.HasPrefix(k, name+" ") }) {
		return nil, &command.Error{Name: name, Args: args, Code: -1, Err: fmt.Errorf("%s: %w", name, command.ErrNotFound)}
	}
	queue := m.answers[line]
	if len(queue) == 0 {
		return nil, fmt.Errorf("unexpected command %s", line)
	}
	m.answers[line] = queue[1:]
	return []byte(queue[0].out), queue[0].err
}

func keys(m map[string][]answer) []string {
	found := make([]string, 0, len(m))
	for k := range m {
		found = append(found, k)
	}
	return found
}

const (
	miseList     = "mise ls --current --json"
	miseUpgrade  = "mise upgrade --yes"
	miseOutdated = "mise outdated --json"
	brewList     = "brew info --json=v2 --installed"
	brewOutdated = "brew outdated --formula --json=v2"
)

func miseTools(goVersion string) string {
	return `{
  "go": [{"version": "` + goVersion + `", "requested_version": "1.27", "installed": true, "active": true}],
  "gh": [{"version": "2.102.0", "requested_version": "2.102.0", "installed": true, "active": true}],
  "jq": [{"version": "1.8.1", "requested_version": "latest", "installed": false, "active": true}]
}`
}

type run struct {
	env   upgrade.Env
	store state.Store
	lines []string
}

func newRun(t *testing.T, m *managers, names ...config.Manager) *run {
	t.Helper()
	r := &run{store: state.Open(t.TempDir())}
	r.env = upgrade.Env{
		Run: m.run, Managers: names, Store: r.store, Now: func() time.Time { return time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC) },
		Print: func(_ apply.Level, label, text string) { r.lines = append(r.lines, label+" "+text) },
	}
	return r
}

func TestUpgradeAndSelfInstallStopAtARollbackHold(t *testing.T) {
	m := &managers{answers: map[string][]answer{}}
	r := newRun(t, m, config.Mise)
	if err := os.MkdirAll(r.store.Dir(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(r.store.Dir(), "rollback.json"), []byte(`{"version":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := upgrade.Run(context.Background(), r.env, false); !errors.Is(err, state.ErrRollbackHold) {
		t.Fatalf("upgrade error = %v, want rollback hold", err)
	}
	if len(m.ran) != 0 {
		t.Fatalf("upgrade ran commands while held: %v", m.ran)
	}
	self := upgrade.Self{Run: m.run, Executable: "/missing/aqt-rig", Running: "1.2.0", Store: r.store}
	for _, release := range []string{"1.1.0", "1.2.0"} {
		if _, err := self.Install(context.Background(), release); !errors.Is(err, state.ErrRollbackHold) {
			t.Fatalf("self-upgrade to %s: %v, want rollback hold", release, err)
		}
	}
	// The timer's sync never goes on, also not to a newer release.
	if _, _, err := self.Follow(context.Background(), "1.3.0", "1.3.0"); !errors.Is(err, state.ErrRollbackHold) {
		t.Fatalf("the timer's self-upgrade: %v, want rollback hold", err)
	}
	if len(m.ran) != 0 {
		t.Fatalf("self-upgrade ran commands while held: %v", m.ran)
	}
}

func TestAnUpgradeReportsWhatChangedAndSkipsWhatIsNotInstalled(t *testing.T) {
	m := &managers{answers: map[string][]answer{
		miseList:    {{out: miseTools("1.27.1")}, {out: miseTools("1.27.2")}},
		miseUpgrade: {{out: "mise go@1.27.2 installed, and a lot of prose"}},
	}}
	r := newRun(t, m, config.Mise, config.BrewFormulae)
	if _, err := upgrade.Run(context.Background(), r.env, false); err != nil {
		t.Fatal(err)
	}
	if want := []string{miseList, miseUpgrade, miseList, brewList}; !slices.Equal(m.ran, want) {
		t.Errorf("ran %q, want %q", m.ran, want)
	}
	for _, want := range []string{"mise go 1.27.1 to 1.27.2", "brew-formulae skipped, brew is not installed"} {
		if !slices.Contains(r.lines, want) {
			t.Errorf("no line %q in %q", want, r.lines)
		}
	}
	last, ok, err := upgrade.History{Store: r.store}.Last()
	want := []state.ManagerUpgrade{
		{Manager: "mise", Outcome: state.UpgradeRan, Changed: []state.ToolChange{{Tool: "go", From: "1.27.1", To: "1.27.2"}}},
		{Manager: "brew-formulae", Outcome: state.UpgradeSkipped, Message: "brew is not installed"},
	}
	if err != nil || !ok || fmt.Sprint(last.Managers) != fmt.Sprint(want) || last.At.IsZero() {
		t.Errorf("saved %+v, %v, %v; want %+v", last, ok, err, want)
	}
}

func TestAFailedUpgradeKeepsWhatChangedBeforeIt(t *testing.T) {
	m := &managers{answers: map[string][]answer{
		brewList: {
			{out: `{"formulae": [{"name": "git", "linked_keg": "2.55.0", "installed": [{"version": "2.55.0"}]}, {"name": "wget", "linked_keg": null, "installed": [{"version": "1.24"}]}], "casks": [{"token": "firefox"}]}`},
			{out: `{"formulae": [{"name": "git", "linked_keg": "2.56.0", "installed": [{"version": "2.56.0"}]}, {"name": "wget", "linked_keg": null, "installed": [{"version": "1.24"}]}], "casks": []}`},
		},
		"brew upgrade --formula": {{err: &command.Error{Name: "brew", Code: 1, Err: errors.New("exit status 1"), Stderr: "Error: wget: no bottle\nmore"}}},
	}}
	r := newRun(t, m, config.BrewFormulae)
	result, err := upgrade.Run(context.Background(), r.env, false)
	if err != nil {
		t.Fatal(err)
	}
	got := result.Managers[0]
	if got.Outcome != state.UpgradeFailed || !strings.Contains(got.Message, "wget: no bottle") || !strings.Contains(got.Message, "more") ||
		fmt.Sprint(got.Changed) != fmt.Sprint([]state.ToolChange{{Tool: "git", From: "2.55.0", To: "2.56.0"}}) {
		t.Errorf("result %+v", got)
	}
}

func TestAFailedUpgradeKeepsTheCauseFromStderrAndDropsBoilerplate(t *testing.T) {
	var progress []string
	for i := range 30 {
		progress = append(progress, fmt.Sprintf("mise tool%d@1.0.0 install", i))
	}
	stderr := strings.Join(append(progress,
		`mise ERROR error parsing config file: C:\home\.config\mise\conf.d\common.toml`,
		`mise ERROR Config files in C:\home\.config\mise\conf.d\common.toml are not trusted.`,
		"Trust them with `mise trust`. See https://mise.jdx.dev/cli/trust.html for more information.",
		"mise ERROR Version: 2026.9.18 windows-x64 (2026-09-30)",
		"mise ERROR Run with --verbose or MISE_VERBOSE=1 for more information",
	), "\n")
	m := &managers{answers: map[string][]answer{
		miseOutdated: {{err: &command.Error{Name: "mise", Args: []string{"outdated", "--json"}, Code: 1, Err: errors.New("exit status 1"), Stderr: stderr}}},
	}}
	r := newRun(t, m, config.Mise)
	result, err := upgrade.Run(context.Background(), r.env, true)
	if err != nil {
		t.Fatal(err)
	}
	got := result.Managers[0]
	if got.Outcome != state.UpgradeFailed {
		t.Fatalf("outcome = %v, want failed", got.Outcome)
	}
	for _, want := range []string{"mise outdated --json:", "error parsing config file", "are not trusted", "mise trust"} {
		if !strings.Contains(got.Message, want) {
			t.Errorf("message missing %q:\n%s", want, got.Message)
		}
	}
	for _, drop := range []string{"Version: 2026", "--verbose", "tool0@"} {
		if strings.Contains(got.Message, drop) {
			t.Errorf("message kept boilerplate %q:\n%s", drop, got.Message)
		}
	}
	if len(r.lines) != 1 || r.lines[0] != "mise failed: "+got.Message {
		t.Errorf("printed %q, want %q", r.lines, "mise failed: "+got.Message)
	}
}

// A manager that dumps a whole response body on one line still leaves a message of bounded size,
// since the message goes into the report a hub receives.
func TestAFailedUpgradeKeepsTheEndOfOneLongStderrLine(t *testing.T) {
	stderr := "mise ERROR " + strings.Repeat("x", 10000) + " the cause"
	m := &managers{answers: map[string][]answer{
		miseOutdated: {{err: &command.Error{Name: "mise", Args: []string{"outdated", "--json"}, Code: 1, Err: errors.New("exit status 1"), Stderr: stderr}}},
	}}
	result, err := upgrade.Run(context.Background(), newRun(t, m, config.Mise).env, true)
	if err != nil {
		t.Fatal(err)
	}
	if got := result.Managers[0].Message; len(got) > 2100 || !strings.HasSuffix(got, "the cause") {
		t.Errorf("message of %d bytes ends %q", len(got), got[max(0, len(got)-20):])
	}
}

func TestAPackageManagerThatHangsFailsAtItsDeadline(t *testing.T) {
	m := &managers{answers: map[string][]answer{miseList: {{out: miseTools("1.27.1")}, {out: miseTools("1.27.1")}}}}
	r := newRun(t, m, config.Mise)
	r.env.Run = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		if name+" "+strings.Join(args, " ") != miseUpgrade {
			return m.run(ctx, name, args...)
		}
		select {
		case <-ctx.Done():
			return nil, &command.Error{Name: name, Args: args, Code: -1, Err: ctx.Err(), Stderr: "mise ERROR Version: 2026.9.18 linux-x64"}
		case <-time.After(5 * time.Second):
			return nil, nil
		}
	}
	r.env.Limit = 50 * time.Millisecond
	result, err := upgrade.Run(context.Background(), r.env, false)
	if err != nil {
		t.Fatal(err)
	}
	if got := result.Managers[0]; got.Outcome != state.UpgradeFailed || !strings.Contains(got.Message, "stopped after 50ms") || strings.Contains(got.Message, "Version:") {
		t.Errorf("result %+v", got)
	}
}

func TestADryRunListsWhatIsOutdatedAndChangesNothing(t *testing.T) {
	m := &managers{answers: map[string][]answer{
		miseOutdated: {{out: `{"gh": {"name": "gh", "requested": "latest", "current": "2.102.0", "latest": "2.106.0"}}`}},
		brewOutdated: {{out: `{"formulae": [
			{"name": "git", "installed_versions": ["2.55.0"], "current_version": "2.56.0", "pinned": false, "pinned_version": null},
			{"name": "node", "installed_versions": ["24.1.0"], "current_version": "25.0.0", "pinned": true, "pinned_version": "24.1.0"}
		], "casks": []}`}},
	}}
	r := newRun(t, m, config.Mise, config.BrewFormulae)
	if _, err := upgrade.Run(context.Background(), r.env, true); err != nil {
		t.Fatal(err)
	}
	if want := []string{miseOutdated, brewOutdated}; !slices.Equal(m.ran, want) {
		t.Errorf("ran %q, want %q", m.ran, want)
	}
	want := []string{
		"mise gh 2.102.0 would become 2.106.0",
		"brew-formulae git 2.55.0 would become 2.56.0",
		"brew-formulae node 24.1.0 is pinned and stays; 25.0.0 is available",
	}
	if !slices.Equal(r.lines, want) {
		t.Errorf("printed %q, want %q", r.lines, want)
	}
	if _, err := os.Stat(r.store.Dir()); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a dry run created the state folder: %v", err)
	}
}

// The timer fires on a fixed beat, and each upgrade saves its start a few seconds after its
// firing, sometimes sooner than the last one did. A daily upgrade still runs once a day at the
// same firing, neither a firing late nor a firing early.
func TestADailyUpgradeRunsAtTheSameFiringEveryDay(t *testing.T) {
	syncTakes := []time.Duration{9 * time.Second, 6 * time.Second, 11 * time.Second, 5 * time.Second, 7 * time.Second}
	for _, interval := range []time.Duration{time.Hour, 5 * time.Minute} {
		t.Run(interval.String(), func(t *testing.T) {
			store := state.Open(t.TempDir())
			history := upgrade.History{Store: store}
			first := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
			var starts []time.Time
			for firing := range int(10 * 24 * time.Hour / interval) {
				now := first.Add(time.Duration(firing)*interval + syncTakes[firing%len(syncTakes)])
				due, err := history.Due(config.Period("daily"), interval, now)
				if err != nil {
					t.Fatal(err)
				}
				if !due {
					continue
				}
				starts = append(starts, now)
				if err := store.Update(func(st *state.State) { st.Upgrade = &state.UpgradeResult{At: now} }); err != nil {
					t.Fatal(err)
				}
			}
			for i, start := range starts {
				if want := first.Add(time.Duration(i) * 24 * time.Hour); start.Truncate(interval) != want {
					t.Errorf("upgrade %d started at %s, want the firing at %s", i, start.Format(time.DateTime), want.Format(time.DateTime))
				}
			}
			if len(starts) != 10 {
				t.Errorf("%d upgrades in ten days", len(starts))
			}
		})
	}
}
