package state_test

import (
	"encoding/json"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/Aquitano/aqt-rig/internal/report"
	"github.com/Aquitano/aqt-rig/internal/state"
)

// oracleRun is a state.json, a run that ends, and the state.json it leaves.
type oracleRun struct {
	Before, After string
	Kind          string
	At            *time.Time
	Apply         *state.ApplyResult
	Sync          *state.SyncResult
	Repo, Wanted  string
}

// dice draws every value the types of this package can hold.
type dice struct{ *rand.Rand }

func one[T any](d dice, from ...T) T { return from[d.IntN(len(from))] }

func some[T any](d dice, draw func() T) []T {
	var list []T
	for range max(0, d.IntN(5)-2) {
		list = append(list, draw())
	}
	return list
}

func maybe[T any](d dice, draw func() T) (none T) {
	if d.IntN(2) == 0 {
		return none
	}
	return draw()
}

func (d dice) text() string {
	return one(d, "a", "~/.config/<x> & y", "two\nlines \"quoted\"", "ü \u2028 \\", "{\"json\":1}")
}

func (d dice) path() string { return one(d, "/r/a", "/r/b", "/home/me/<x> y", "/home/me/ü") }

func (d dice) time() time.Time {
	zone := one(d, time.UTC, time.FixedZone("", 3600), time.FixedZone("", -12600), time.FixedZone("", 20700))
	return time.Unix(1_790_000_000+d.Int64N(1e7), one(d, 0, 120_000_000, 1000, d.Int64N(1e9))).In(zone)
}

func (d dice) hash() string { return one(d, "0a1b2c3d4e5f60718293a4b5c6d7e8f901234567", "ffff") }

func (d dice) command(kinds ...string) state.Command {
	return state.Command{Kind: one(d, kinds...), Arg: d.text()}
}

func (d dice) apply() *state.ApplyResult {
	return &state.ApplyResult{
		StartedAt: maybe(d, d.time), At: d.time(), Unattended: d.IntN(2) == 0, Head: maybe(d, d.hash), Repo: maybe(d, d.path),
		Changes: state.Changes{
			Steps: some(d, func() state.StepChange {
				return state.StepChange{Name: d.text(), Outcome: one(d, state.StepInstalled, state.StepFailed, state.StepUndone), DurationMS: d.Int64N(1e6)}
			}),
			Links: some(d, func() state.LinkChange {
				return state.LinkChange{Action: one(d, state.LinkMade, state.LinkRemoved), Path: d.path(), Source: maybe(d, d.path), MovedTo: maybe(d, d.path)}
			}),
			Skills: some(d, func() state.SkillChange {
				return state.SkillChange{Action: one(d, state.SkillLinked, state.SkillUnlinked), Agent: maybe(d, d.text), Skill: d.text(), Path: d.path(), MovedTo: maybe(d, d.path)}
			}),
			Files: some(d, func() state.FileChange {
				action := one(d, state.FileCreated, state.FileUpdated, state.FileMerged, state.FileOverwritten, state.FileLinkReplaced,
					state.FileGaveBack, state.FileRemoved, state.FileSetAside)
				return state.FileChange{Action: action, Name: d.text(), Path: d.path(), MovedTo: maybe(d, d.path)}
			}),
		},
		Failed: some(d, d.text), HeldBack: some(d, d.text), HeldBackSince: maybe(d, d.time), Waiting: some(d, d.text),
		InTheWay: some(d, d.path), UndoWaiting: some(d, d.text), Error: maybe(d, d.text),
	}
}

func (d dice) sync() state.SyncResult {
	result := state.SyncResult{
		State: one(d, state.SyncOK, state.SyncOffline, state.SyncConflict, state.SyncBlocked, state.SyncPushFailed, state.SyncError),
		At:    d.time(),
		Reason: maybe(d, func() *state.Reason {
			code := one(d, state.ReasonNotOnBranch, state.ReasonDetached, state.ReasonNoUpstream, state.ReasonInProgress, state.ReasonFetchFailed,
				state.ReasonConflict, state.ReasonRefused, state.ReasonRigVersion, state.ReasonPushFailed, state.ReasonUnfinished,
				state.ReasonConfigInvalid, state.ReasonProfileUnknown, state.ReasonUnexpected)
			return &state.Reason{Code: code, Message: d.text(), Files: some(d, d.text)}
		}),
		Committed: some(d, func() state.Commit {
			return one(d, state.Commit{Skill: d.text(), Hash: d.hash()}, state.Commit{File: d.text()})
		}),
		Waiting: some(d, func() state.Waiting {
			return state.Waiting{Path: d.text(), Why: one(d, state.WaitCopied, state.WaitQuiet, state.WaitStaged, state.WaitOutside, state.WaitNestedRepo)}
		}),
		Update:   one(d, "", state.FastForward, state.MergeCommit),
		Incoming: d.IntN(3), Pushed: d.IntN(3), Held: d.IntN(2), HeldBy: some(d, d.text), LocalOnly: d.IntN(3) == 0,
		Apply: maybe(d, d.apply),
		Shared: some(d, func() state.SharedSetting {
			setting := state.SharedSetting{File: d.text(), Key: d.text(), State: one(d, state.Shared, state.SharedConflict, state.SharedHeld)}
			if setting.State == state.SharedHeld {
				setting.Reason = one(d, state.HeldByUnpushed, state.HeldByNoPush, state.HeldByPush, state.HeldNotAllowed, state.HeldNoCommit,
					state.HeldBySigning, state.HeldForSigningByHand)
			}
			return setting
		}),
	}
	if d.IntN(2) == 0 {
		result.WantedRelease, result.WantedRepo = "v0.10.0", maybe(d, d.path)
	}
	return result
}

func (d dice) state() state.State {
	link := func() state.Link {
		return state.Link{Path: d.path(), Source: d.path(), MovedTo: maybe(d, d.path)}
	}
	shell := []string{"shell", "pwsh"}
	st := state.State{
		Links: some(d, link), SkillLinks: some(d, link), Apply: maybe(d, d.apply),
		Sync: maybe(d, func() *state.SyncRecord {
			return &state.SyncRecord{Last: d.sync(), FirstAttemptAt: d.time(), LastOKAt: maybe(d, d.time), PushFailingSince: maybe(d, d.time), HeldSince: maybe(d, d.time)}
		}),
		Upgrade: maybe(d, func() *state.UpgradeResult {
			return &state.UpgradeResult{At: d.time(), Managers: some(d, func() state.ManagerUpgrade {
				return state.ManagerUpgrade{
					Manager: one(d, "mise", "brew-formulae"), Outcome: one(d, state.UpgradeRan, state.UpgradeSkipped, state.UpgradeFailed),
					Message: maybe(d, d.text), Changed: some(d, func() state.ToolChange {
						return state.ToolChange{Tool: d.text(), From: maybe(d, d.text), To: maybe(d, d.text)}
					}),
				}
			})}
		}),
		SelfUpgrade: maybe(d, func() *state.SelfUpgradeFailure {
			return &state.SelfUpgradeFailure{Release: "v0.10.0", At: d.time(), Error: d.text()}
		}),
		Skills: maybe(d, func() *state.SkillLayout {
			return &state.SkillLayout{Source: d.path(), Dirs: append([]string{d.path()}, some(d, d.path)...)}
		}),
		Report: maybe(d, func() *state.ReportResult { return &state.ReportResult{At: d.time(), Error: maybe(d, d.text)} }),
		Extensions: maybe(d, func() *state.Extensions {
			return &state.Extensions{Commit: d.hash(), Folder: d.text(), Failed: some(d, func() state.ExtensionFailure {
				return state.ExtensionFailure{Name: d.text(), Event: one(d, report.Init, report.Sync, report.Apply, report.Upgrade), Error: d.text(), At: d.time()}
			})}
		}),
		Installed: some(d, func() state.InstalledStep {
			return state.InstalledStep{
				Name: d.text(), Profile: d.text(), Run: d.command("shell", "pwsh", "script", "installer", "download"), Undo: d.command(shell...),
				Check: maybe(d, func() *state.Command {
					check := d.command(slices.Concat(shell, []string{"isLink", "exists", "onPath"})...)
					return &check
				}),
				Env: maybe(d, func() map[string]string { return map[string]string{"B": d.text(), "A": d.text()} }), Released: d.IntN(2) == 0,
			}
		}),
	}
	for _, name := range some(d, d.text) {
		if st.Unchanged == nil {
			st.Unchanged = map[string]string{}
		}
		st.Unchanged[name] = d.hash()
	}
	return st
}

// TestOracleHistory saves random states and lets runs end on them. The Rust test reads each file and
// lets the same run end on it.
func TestOracleHistory(t *testing.T) {
	dir := os.Getenv("AQT_RIG_ORACLE")
	if dir == "" {
		t.Skip("cargo test runs this")
	}
	in, err := os.ReadFile(filepath.Join(dir, "in"))
	if err != nil {
		t.Fatal(err)
	}
	var ask struct {
		Seed  uint64
		Cases int
	}
	if err := json.Unmarshal(in, &ask); err != nil {
		t.Fatal(err)
	}
	d := dice{rand.New(rand.NewPCG(ask.Seed, 0))}
	home := t.TempDir()
	store := state.Open(home)
	save := func(st state.State) string {
		if err := store.Save(st); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(filepath.Join(store.Dir(), "state.json"))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	var runs []oracleRun
	for range ask.Cases {
		st := d.state()
		for range 3 {
			run := oracleRun{Before: save(st), Kind: one(d, "apply", "start", "record"), Repo: d.path()}
			if st.Sync == nil && run.Kind != "apply" {
				st.Sync = &state.SyncRecord{}
			}
			switch run.Kind {
			case "apply":
				result := *d.apply()
				result.HeldBackSince = time.Time{}
				run.Apply = &result
				after := result
				st.SaveApply(&after)
			case "start":
				at := d.time()
				run.At = &at
				st.Sync.Start(at)
			case "record":
				result := d.sync()
				run.Sync = &result
				st.Sync.Record(result)
			}
			run.After = save(st)
			run.Wanted = st.Sync.WantedFor(run.Repo, func(a, b string) bool { return a == b })
			runs = append(runs, run)
		}
	}
	out, err := json.Marshal(runs)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "out"), out, 0o600); err != nil {
		t.Fatal(err)
	}
}
