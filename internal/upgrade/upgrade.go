// Package upgrade upgrades the tools mise and Homebrew installed, within the versions their
// own files allow. It reads the installed versions before and after, so what it reports is
// what changed, whatever the package manager printed.
package upgrade

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Aquitano/aqt-rig/internal/apply"
	"github.com/Aquitano/aqt-rig/internal/command"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/lock"
	"github.com/Aquitano/aqt-rig/internal/state"
)

// Outdated is a tool a manager would upgrade. Pinned tools are held where they are.
type Outdated struct {
	Tool    string
	Current string
	Latest  string
	Pinned  bool
}

// manager is how aqt-rig talks to one package manager. Every listing is the manager's JSON.
type manager struct {
	program string
	// installed lists the installed version of each tool.
	installed     []string
	readInstalled func([]byte) (map[string]string, error)
	outdated      []string
	readOutdated  func([]byte) ([]Outdated, error)
	// upgrade upgrades every tool the manager's own files leave free to move.
	upgrade []string
}

// managers are the package managers rig.yaml can name. `mise upgrade` keeps each tool within
// the version its mise file asks for, so a full version there holds the tool; it never runs
// with --bump. `brew upgrade` skips pinned formulae.
var managers = map[config.Manager]manager{
	config.Mise: {
		program:       "mise",
		installed:     []string{"ls", "--current", "--json"},
		readInstalled: readMiseInstalled,
		outdated:      []string{"outdated", "--json"},
		readOutdated:  readMiseOutdated,
		upgrade:       []string{"upgrade", "--yes"},
	},
	config.BrewFormulae: {
		program:       "brew",
		installed:     []string{"info", "--json=v2", "--installed"},
		readInstalled: readBrewInstalled,
		outdated:      []string{"outdated", "--formula", "--json=v2"},
		readOutdated:  readBrewOutdated,
		upgrade:       []string{"upgrade", "--formula"},
	},
}

// Env is what an upgrade run needs. Run runs the package managers.
type Env struct {
	Run      command.Runner
	Managers []config.Manager
	Store    state.Store
	Print    apply.Printer
	Now      func() time.Time
	// Limit is how long each package manager call may take; zero is no limit.
	Limit time.Duration
}

// UnattendedLimit is the Limit of a run nobody watches, such as the timer's.
const UnattendedLimit = time.Hour

// ErrBusy is another upgrade holding the lock.
var ErrBusy = lock.ErrHeld

// lockFile is where a home folder's upgrade lock lives, which an install of aqt-rig takes too.
func lockFile(store state.Store) string {
	return filepath.Join(store.Dir(), "upgrade.lock")
}

func takeUpgradeLock(store state.Store) (*lock.Lock, error) {
	held, err := lock.Take(lockFile(store))
	if err != nil {
		return nil, err
	}
	if err := store.EnsureNoRollbackHold(); err != nil {
		_ = held.Release()
		return nil, err
	}
	return held, nil
}

// Run upgrades each manager in turn and saves the result. A dry run lists what is outdated,
// changes nothing and saves nothing. A manager that is not installed is skipped.
func Run(ctx context.Context, env Env, dryRun bool) (state.UpgradeResult, error) {
	result := state.UpgradeResult{At: env.Now()}
	if env.Limit > 0 {
		env.Run = bounded(env.Run, env.Limit)
	}
	if dryRun {
		for _, name := range env.Managers {
			result.Managers = append(result.Managers, preview(ctx, env, name))
		}
		return result, nil
	}
	held, err := takeUpgradeLock(env.Store)
	if err != nil {
		return result, err
	}
	defer func() { _ = held.Release() }()
	for _, name := range env.Managers {
		result.Managers = append(result.Managers, upgrade(ctx, env, name))
	}
	if err := env.Store.Update(func(st *state.State) { st.Upgrade = &result }); err != nil {
		return result, fmt.Errorf("save the state: %w", err)
	}
	return result, nil
}

// bounded stops each call of run after limit.
func bounded(run command.Runner, limit time.Duration) command.Runner {
	return func(ctx context.Context, name string, args ...string) ([]byte, error) {
		ctx, cancel := context.WithTimeout(ctx, limit)
		defer cancel()
		out, err := run(ctx, name, args...)
		if err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
			err = fmt.Errorf("%s stopped after %s: %w", name, limit, err)
		}
		return out, err
	}
}

func preview(ctx context.Context, env Env, name config.Manager) state.ManagerUpgrade {
	m := managers[name]
	out, err := env.Run(ctx, m.program, m.outdated...)
	if err != nil {
		return ended(env, name, err)
	}
	outdated, err := m.readOutdated(out)
	if err != nil {
		return ended(env, name, err)
	}
	for _, o := range outdated {
		if o.Pinned {
			env.Print(apply.Info, string(name), fmt.Sprintf("%s %s is pinned and stays; %s is available", o.Tool, o.Current, o.Latest))
		} else {
			env.Print(apply.Warn, string(name), fmt.Sprintf("%s %s would become %s", o.Tool, o.Current, o.Latest))
		}
	}
	if len(outdated) == 0 {
		env.Print(apply.OK, string(name), "everything is up to date")
	}
	return state.ManagerUpgrade{Manager: string(name), Outcome: state.UpgradeRan}
}

func upgrade(ctx context.Context, env Env, name config.Manager) state.ManagerUpgrade {
	m := managers[name]
	before, err := installed(ctx, env, m)
	if err != nil {
		return ended(env, name, err)
	}
	env.Print(apply.Info, string(name), "upgrading")
	_, upgradeErr := env.Run(ctx, m.program, m.upgrade...)
	after, err := installed(ctx, env, m)
	if err != nil {
		return ended(env, name, errors.Join(upgradeErr, err))
	}
	result := state.ManagerUpgrade{Manager: string(name), Outcome: state.UpgradeRan, Changed: changes(before, after)}
	for _, c := range result.Changed {
		env.Print(apply.OK, string(name), describe(c))
	}
	if upgradeErr != nil {
		failed := ended(env, name, upgradeErr)
		failed.Changed = result.Changed
		return failed
	}
	if len(result.Changed) == 0 {
		env.Print(apply.OK, string(name), "nothing changed")
	}
	return result
}

func installed(ctx context.Context, env Env, m manager) (map[string]string, error) {
	out, err := env.Run(ctx, m.program, m.installed...)
	if err != nil {
		return nil, err
	}
	return m.readInstalled(out)
}

// ended is a manager that was skipped because it is not installed, or failed.
func ended(env Env, name config.Manager, err error) state.ManagerUpgrade {
	if errors.Is(err, command.ErrNotFound) {
		message := managers[name].program + " is not installed"
		env.Print(apply.Info, string(name), "skipped, "+message)
		return state.ManagerUpgrade{Manager: string(name), Outcome: state.UpgradeSkipped, Message: message}
	}
	message := failureMessage(err)
	env.Print(apply.Fail, string(name), "failed: "+message)
	return state.ManagerUpgrade{Manager: string(name), Outcome: state.UpgradeFailed, Message: message}
}

func changes(before, after map[string]string) []state.ToolChange {
	var found []state.ToolChange
	for _, tool := range slices.Sorted(maps.Keys(merged(before, after))) {
		if before[tool] != after[tool] {
			found = append(found, state.ToolChange{Tool: tool, From: before[tool], To: after[tool]})
		}
	}
	return found
}

func merged(a, b map[string]string) map[string]string {
	all := maps.Clone(a)
	maps.Copy(all, b)
	return all
}

func describe(c state.ToolChange) string {
	switch {
	case c.From == "":
		return fmt.Sprintf("%s %s installed", c.Tool, c.To)
	case c.To == "":
		return fmt.Sprintf("%s %s removed", c.Tool, c.From)
	}
	return fmt.Sprintf("%s %s to %s", c.Tool, c.From, c.To)
}

// failureMessage keeps the end of a failed manager's stderr so the cause shows in the terminal,
// status --json, the log and the report, without mise's footer lines.
func failureMessage(err error) string {
	var joined interface{ Unwrap() []error }
	if errors.As(err, &joined) {
		var parts []string
		for _, e := range joined.Unwrap() {
			if e != nil {
				parts = append(parts, failureMessage(e))
			}
		}
		return strings.Join(parts, "\n")
	}
	var failed *command.Error
	if errors.As(err, &failed) {
		head := strings.TrimSpace(failed.Name + " " + strings.Join(failed.Args, " "))
		stopped := errors.Is(err, context.DeadlineExceeded)
		if stopped {
			head = strings.TrimSuffix(err.Error(), ": "+failed.Stderr)
		}
		if body := meaningful(failed.Stderr); body != "" {
			return head + ": " + body
		}
		if stopped {
			return head
		}
	}
	return strings.TrimSpace(err.Error())
}

const (
	tailLines = 12
	tailBytes = 2000
)

// meaningful is the last lines of stderr, where a manager prints why it failed, without empty
// lines and the footer lines every mise failure ends with. It drops the progress lines before
// them, which can run to hundreds.
func meaningful(stderr string) string {
	var kept []string
	for line := range strings.SplitSeq(stderr, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "mise ERROR Version:") || strings.HasPrefix(line, "mise ERROR Run with --verbose") {
			continue
		}
		kept = append(kept, line)
	}
	kept = kept[max(0, len(kept)-tailLines):]
	for len(kept) > 1 && len(strings.Join(kept, "\n")) > tailBytes {
		kept = kept[1:]
	}
	text := strings.Join(kept, "\n")
	if len(text) <= tailBytes {
		return text
	}
	start := len(text) - tailBytes
	for start < len(text) && !utf8.RuneStart(text[start]) {
		start++
	}
	return "..." + text[start:]
}

// readMiseInstalled reads `mise ls --current --json`: per tool, the versions the config asks
// for, with whether each is installed and active.
func readMiseInstalled(data []byte) (map[string]string, error) {
	var tools map[string][]struct {
		Version   string `json:"version"`
		Installed bool   `json:"installed"`
		Active    bool   `json:"active"`
	}
	if err := json.Unmarshal(data, &tools); err != nil {
		return nil, fmt.Errorf("read mise ls: %w", err)
	}
	found := map[string]string{}
	for tool, versions := range tools {
		var active []string
		for _, v := range versions {
			if v.Installed && v.Active {
				active = append(active, v.Version)
			}
		}
		if len(active) > 0 {
			found[tool] = strings.Join(active, ", ")
		}
	}
	return found, nil
}

func readMiseOutdated(data []byte) ([]Outdated, error) {
	var tools map[string]struct {
		Current string `json:"current"`
		Latest  string `json:"latest"`
	}
	if err := json.Unmarshal(data, &tools); err != nil {
		return nil, fmt.Errorf("read mise outdated: %w", err)
	}
	var found []Outdated
	for _, tool := range slices.Sorted(maps.Keys(tools)) {
		found = append(found, Outdated{Tool: tool, Current: tools[tool].Current, Latest: tools[tool].Latest})
	}
	return found, nil
}

// readBrewInstalled reads `brew info --json=v2 --installed`: the linked version of each
// formula, or the newest installed one when none is linked. Casks are left out.
func readBrewInstalled(data []byte) (map[string]string, error) {
	var info struct {
		Formulae []struct {
			Name      string  `json:"name"`
			LinkedKeg *string `json:"linked_keg"`
			Installed []struct {
				Version string `json:"version"`
			} `json:"installed"`
		} `json:"formulae"`
	}
	if err := json.Unmarshal(data, &info); err != nil {
		return nil, fmt.Errorf("read brew info: %w", err)
	}
	found := map[string]string{}
	for _, f := range info.Formulae {
		switch {
		case f.LinkedKeg != nil:
			found[f.Name] = *f.LinkedKeg
		case len(f.Installed) > 0:
			found[f.Name] = f.Installed[len(f.Installed)-1].Version
		}
	}
	return found, nil
}

func readBrewOutdated(data []byte) ([]Outdated, error) {
	var outdated struct {
		Formulae []struct {
			Name      string   `json:"name"`
			Installed []string `json:"installed_versions"`
			Current   string   `json:"current_version"`
			Pinned    bool     `json:"pinned"`
		} `json:"formulae"`
	}
	if err := json.Unmarshal(data, &outdated); err != nil {
		return nil, fmt.Errorf("read brew outdated: %w", err)
	}
	found := make([]Outdated, 0, len(outdated.Formulae))
	for _, f := range outdated.Formulae {
		found = append(found, Outdated{Tool: f.Name, Current: strings.Join(f.Installed, ", "), Latest: f.Current, Pinned: f.Pinned})
	}
	return found, nil
}

// History is the upgrade results in a state store.
type History struct {
	Store state.Store
}

// Last is the last upgrade run; ok is false when none ran.
func (h History) Last() (run state.UpgradeResult, ok bool, err error) {
	st, err := h.Store.Load()
	if err != nil || st.Upgrade == nil {
		return state.UpgradeResult{}, false, err
	}
	return *st.Upgrade, true, nil
}

// Due says whether an upgrade is owed: none ran here, or the last one is at least a period old.
// After a run in which a manager failed, for example offline, the next one is owed a day later.
// syncEvery is how often the timer fires.
func (h History) Due(every config.Period, syncEvery time.Duration, now time.Time) (bool, error) {
	last, ok, err := h.Last()
	if err != nil {
		return false, err
	}
	wait := every.Duration()
	if slices.ContainsFunc(last.Managers, func(m state.ManagerUpgrade) bool { return m.Outcome == state.UpgradeFailed }) {
		wait = min(wait, 24*time.Hour)
	}
	// The timer fires on a fixed beat on macOS and Windows, and the start an upgrade saves lands a
	// few seconds after its firing, more or fewer than the last time. Without the allowance, a
	// firing a few seconds short of the period would wait a whole interval, and every upgrade
	// after it would start that much later. Half an interval at most, so an upgrade never runs more
	// than half an interval early.
	early := min(5*time.Minute, syncEvery/2)
	return !ok || now.Sub(last.At) >= wait-early, nil
}
