package status_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/report"
	"github.com/Aquitano/aqt-rig/internal/state"
	"github.com/Aquitano/aqt-rig/internal/status"
)

var now = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

func ago(d time.Duration) *time.Time {
	t := now.Add(-d)
	return &t
}

// full has every field set, so its JSON shows every key.
func full() status.Status {
	return status.Status{
		SchemaVersion: status.SchemaVersion,
		Machine:       status.Machine{Name: "pc", ID: "m-7f3a", Profile: "win", ProfileSource: config.ProfileAssigned, OS: "windows", AqtRigVersion: "0.3.0"},
		Repo: status.Repo{
			Path: "/home/me/.dotfiles", Branch: "main", Upstream: "refs/remotes/origin/main", Head: strings.Repeat("a", 40),
			Unpushed: 5, Behind: 1, UnpushedOwnSkillsOnly: true, Error: "e",
		},
		Sync: status.Sync{
			State: state.SyncConflict, LastAttemptAt: ago(time.Hour), LastOKAt: ago(2 * time.Hour), FirstAttemptAt: ago(9 * time.Hour),
			PushFailingSince: ago(time.Hour), HeldSince: ago(time.Hour), IntervalSeconds: 3600, Reason: &state.Reason{Code: state.ReasonConflict, Message: "m", Files: []string{"f"}},
			Committed: []status.Commit{{Skill: "own-a", Hash: strings.Repeat("b", 40)}, {File: "git/gitconfig", Hash: strings.Repeat("c", 40)}}, Pushed: 1, Held: 1, Hint: "h",
		},
		Waiting: status.Waiting{
			CopiedSkills: 1, OwnSkillsQuiet: 1, OwnSkillsStaged: 1, OutsideSkills: 1, OwnSkillsReady: []string{"own-b"},
			Files: []status.WaitingFile{{Path: "/home/me/.dotfiles/zshrc", Why: state.WaitOutside}}, Hint: "h", Error: "e",
		},
		Apply: status.Apply{
			State: status.ApplyFailed, StartedAt: ago(time.Hour), At: ago(time.Hour), Unattended: true, Head: strings.Repeat("c", 40),
			Failed: []string{"mise"}, HeldBack: []string{"x"}, InTheWay: []string{"/home/me/.toolrc"}, Error: "e",
			Changes: state.Changes{
				Steps:  []state.StepChange{{Name: "mise", Outcome: state.StepFailed, DurationMS: 1200}},
				Links:  []state.LinkChange{{Action: state.LinkMade, Path: "/home/me/.toolrc", Source: "/home/me/.dotfiles/toolrc", MovedTo: "/home/me/.toolrc.pre-aqt-rig"}},
				Skills: []state.SkillChange{{Action: state.SkillLinked, Agent: "claude", Skill: "atlas", Path: "/d/atlas", MovedTo: "/d.pre-aqt-rig/atlas"}},
				Files:  []state.FileChange{{Action: state.FileUpdated, Name: "npmrc", Path: "/home/me/.npmrc", MovedTo: "/home/me/.npmrc.pre-aqt-rig"}},
			},
		},
		Files:  status.Files{Differ: []status.FileDifference{{Name: "npmrc", Path: "/home/me/.npmrc", Difference: status.Differs}}, Error: "e"},
		Skills: status.Skills{Agents: []status.Agent{{Name: "claude", Dir: "/d", Linked: 1, NotLinked: []status.NotLinked{{Skill: "atlas", Why: status.CommandMissing, Command: "atlas"}}, Blocked: true}}, Error: "e"},
		Upgrade: status.Upgrade{
			State: status.UpgradeFailed, At: ago(time.Hour), Failed: []string{"brew-formulae"}, Error: "e",
			Managers: []state.ManagerUpgrade{{Manager: "mise", Outcome: state.UpgradeRan, Message: "m", Changed: []state.ToolChange{{Tool: "go", From: "1.27.1", To: "1.27.2"}}}},
		},
		Jobs: status.Jobs{
			Declared: []status.Job{{Name: "backup", Every: config.Daily, LastStart: ago(time.Hour), LastEnd: ago(time.Minute), Error: "exit status 1", DueAt: ago(-23 * time.Hour)}},
			HeldBack: []string{"/home/me/.dotfiles/rig.ts"}, Error: "e",
		},
		Timer:      status.Timer{State: status.TimerOn, Linger: new(false), Error: "e"},
		Report:     status.Report{At: ago(time.Hour), Error: "e"},
		Extensions: status.Extensions{Commit: "1a2b", Failed: []status.ExtensionFailure{{Name: "changelog", Event: report.Upgrade, Error: "exit status 1", At: *ago(time.Hour)}}},
		Logs:       status.Logs{Sync: "/home/me/.local/state/aqt-rig/sync.log"},
		Health:     status.Health{Verdict: status.VerdictFailing, Findings: []status.Finding{{Severity: status.Failing, Code: status.SyncStopped, Message: "m"}}},
	}
}

func keys(prefix string, value any) []string {
	var found []string
	switch v := value.(type) {
	case map[string]any:
		for key, child := range v {
			found = append(found, prefix+key)
			found = append(found, keys(prefix+key+".", child)...)
		}
	case []any:
		for _, child := range v {
			for _, key := range keys(prefix, child) {
				if !slices.Contains(found, key) {
					found = append(found, key)
				}
			}
		}
	}
	return found
}

// The JSON keys are a contract with other programs. Changing one means a new schema_version.
func TestTheJSONSchemaKeepsItsKeys(t *testing.T) {
	data, err := json.Marshal(full())
	if err != nil {
		t.Fatal(err)
	}
	var decoded any
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	got := keys("", decoded)
	slices.Sort(got)
	want := []string{
		"apply", "apply.at", "apply.error", "apply.failed", "apply.head", "apply.held_back", "apply.in_the_way", "apply.state", "apply.unattended",
		"apply.started_at", "apply.changes",
		"apply.changes.steps", "apply.changes.steps.name", "apply.changes.steps.outcome", "apply.changes.steps.duration_ms",
		"apply.changes.links", "apply.changes.links.action", "apply.changes.links.path", "apply.changes.links.source", "apply.changes.links.moved_to",
		"apply.changes.skills", "apply.changes.skills.action", "apply.changes.skills.agent", "apply.changes.skills.skill", "apply.changes.skills.path",
		"apply.changes.skills.moved_to",
		"apply.changes.files", "apply.changes.files.action", "apply.changes.files.name", "apply.changes.files.path", "apply.changes.files.moved_to",
		"extensions", "extensions.commit", "extensions.failed", "extensions.failed.at", "extensions.failed.error", "extensions.failed.event", "extensions.failed.name", "extensions.off",
		"health", "health.verdict", "health.findings", "health.findings.severity", "health.findings.code", "health.findings.message",
		"jobs", "jobs.declared", "jobs.declared.name", "jobs.declared.every", "jobs.declared.last_start", "jobs.declared.last_end", "jobs.declared.error", "jobs.declared.due_at",
		"jobs.held_back", "jobs.error",
		"files", "files.differ", "files.differ.difference", "files.differ.name", "files.differ.path", "files.error",
		"logs", "logs.sync",
		"machine", "machine.aqt_rig_version", "machine.id", "machine.name", "machine.os", "machine.profile", "machine.profile_source",
		"report", "report.at", "report.error",
		"repo", "repo.behind", "repo.branch", "repo.error", "repo.head", "repo.local_only", "repo.path", "repo.unpushed", "repo.unpushed_own_skills_only", "repo.upstream",
		"schema_version",
		"skills", "skills.agents", "skills.agents.blocked", "skills.agents.dir", "skills.agents.linked", "skills.agents.name",
		"skills.agents.not_linked", "skills.agents.not_linked.command", "skills.agents.not_linked.skill", "skills.agents.not_linked.why", "skills.error",
		"sync", "sync.committed", "sync.committed.file", "sync.committed.hash", "sync.committed.skill", "sync.first_attempt_at", "sync.held", "sync.held_since", "sync.hint",
		"sync.interval_seconds", "sync.last_attempt_at", "sync.last_ok_at", "sync.push_failing_since", "sync.pushed",
		"sync.reason", "sync.reason.code", "sync.reason.files", "sync.reason.message", "sync.state",
		"timer", "timer.error", "timer.linger", "timer.state",
		"upgrade", "upgrade.at", "upgrade.error", "upgrade.failed", "upgrade.state",
		"upgrade.managers", "upgrade.managers.changed", "upgrade.managers.changed.from", "upgrade.managers.changed.to", "upgrade.managers.changed.tool",
		"upgrade.managers.manager", "upgrade.managers.message", "upgrade.managers.outcome",
		"waiting", "waiting.copied_skills", "waiting.error", "waiting.files", "waiting.files.path", "waiting.files.why", "waiting.hint",
		"waiting.marked_files_nested_repo", "waiting.marked_files_quiet", "waiting.marked_files_staged",
		"waiting.outside_skills", "waiting.own_skills_nested_repo", "waiting.own_skills_quiet", "waiting.own_skills_ready", "waiting.own_skills_staged",
	}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("the JSON keys changed:\ngot  %v\nwant %v", got, want)
	}
}

func TestTheTextMatchesTheDesign(t *testing.T) {
	agents := []status.Agent{
		{Name: "claude", Linked: 40, NotLinked: []status.NotLinked{{Skill: "atlas", Why: status.CommandMissing, Command: "atlas"}}},
		{Name: "agents", Linked: 40, NotLinked: []status.NotLinked{{Skill: "atlas", Why: status.CommandMissing, Command: "atlas"}}},
	}
	s := status.Status{
		Machine: status.Machine{Name: "pc", Profile: "win", OS: "windows"},
		Repo:    status.Repo{Path: "/home/me/.dotfiles", Branch: "main", Upstream: "refs/remotes/origin/main", Head: "h", Unpushed: 2, UnpushedOwnSkillsOnly: true},
		Sync:    status.Sync{State: state.SyncNever},
		Waiting: status.Waiting{CopiedSkills: 12, OutsideSkills: 4},
		Apply:   status.Apply{State: status.ApplyOK, At: ago(49 * time.Hour)},
		Skills:  status.Skills{Agents: agents},
		Upgrade: status.Upgrade{State: status.UpgradeNever},
		Timer:   status.Timer{State: status.TimerOff},
		Logs:    status.Logs{Sync: "/home/me/.local/state/aqt-rig/sync.log"},
	}
	var out bytes.Buffer
	status.Text(&out, s, "/home/me", "me", "aqt-rig timer on", now)
	want := `machine   pc (profile win, windows)
repo      ~/.dotfiles on main, 2 commits not pushed (all skills, the next sync pushes them)
sync      never ran here
waiting   12 files in skills copied from other repos, 4 files outside skills
          sync never commits these, commit them yourself
apply     ok, 2 days ago
files     all generated files hold what the profile wants
skills    40 linked into claude, 40 into agents
          not linked: atlas (command atlas not on PATH)
upgrade   never ran here
timer     off: aqt-rig timer on
logs      ~/.local/state/aqt-rig/sync.log
`
	if got := strings.ReplaceAll(out.String(), `\`, "/"); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestBeforeTheFirstCommitNoLineSaysSyncCommits(t *testing.T) {
	s := status.Status{
		Repo:    status.Repo{Path: "/home/me/.dotfiles", Branch: "main", LocalOnly: true},
		Waiting: status.Waiting{OwnSkillsNestedRepo: 2, OwnSkillsQuiet: 1, OwnSkillsReady: []string{"review"}},
	}
	var out bytes.Buffer
	status.Text(&out, s, "/home/me", "me", "aqt-rig timer on", now)
	want := "waiting   2 files in own skills that hold a git repository of their own, 1 file in own skills changed within the quiet period, review ready\n" +
		"          sync commits nothing before the first commit, which is yours\n"
	if !strings.Contains(out.String(), want) {
		t.Errorf("got:\n%s\nwant a part:\n%s", out.String(), want)
	}
}

func TestTheTextOfTheMainSyncStates(t *testing.T) {
	tests := []struct {
		sync status.Sync
		want []string
	}{
		{
			status.Sync{State: state.SyncOK, LastAttemptAt: ago(5 * time.Minute), LastOKAt: ago(5 * time.Minute)},
			[]string{"sync      ok, 5 minutes ago\n"},
		},
		{
			status.Sync{
				State: state.SyncConflict, LastAttemptAt: ago(2 * time.Hour), LastOKAt: ago(26 * time.Hour),
				Reason: &state.Reason{Code: state.ReasonConflict, Message: "this machine and the remote changed the same files", Files: []string{"skills/a/SKILL.md"}}, Hint: "merge them with git",
			},
			[]string{"sync      conflict, 2 hours ago: this machine and the remote changed the same files (skills/a/SKILL.md)\n", "last ok: 26 hours ago", "merge them with git"},
		},
		{
			status.Sync{State: state.SyncOffline, LastAttemptAt: ago(time.Minute), Reason: &state.Reason{Code: state.ReasonFetchFailed, Message: "could not resolve host"}},
			[]string{"sync      offline, 1 minute ago: could not resolve host\n", "last ok: never"},
		},
	}
	for _, test := range tests {
		var out bytes.Buffer
		status.Text(&out, status.Status{Sync: test.sync}, "/home/me", "me", "aqt-rig timer on", now)
		for _, want := range test.want {
			if !strings.Contains(out.String(), want) {
				t.Errorf("%s: no %q in:\n%s", test.sync.State, want, out.String())
			}
		}
	}
}

func TestBriefSpeaksOnlyInItsFiveCases(t *testing.T) {
	ok := status.Sync{State: state.SyncOK, LastAttemptAt: ago(time.Hour), LastOKAt: ago(time.Hour), FirstAttemptAt: ago(90 * time.Hour), IntervalSeconds: 3600}
	with := func(change func(*status.Status)) status.Status {
		s := status.Status{Sync: ok, Apply: status.Apply{State: status.ApplyOK}}
		change(&s)
		return s
	}
	tests := []struct {
		name   string
		status status.Status
		want   string
	}{
		{"all well", with(func(*status.Status) {}), ""},
		{"never ran", with(func(s *status.Status) { s.Sync = status.Sync{State: state.SyncNever, IntervalSeconds: 3600} }), ""},
		{"held back", with(func(s *status.Status) { s.Apply.State = status.ApplyHeldBack }), ""},
		{"offline for one interval", with(func(s *status.Status) { s.Sync.State = state.SyncOffline }), ""},
		{"push failing for one interval", with(func(s *status.Status) {
			s.Sync.State, s.Sync.PushFailingSince, s.Sync.LastOKAt = state.SyncPushFailed, ago(time.Hour), ago(2*time.Hour)
		}), ""},
		{"sync stopped", with(func(s *status.Status) {
			s.Sync.State, s.Sync.Reason = state.SyncConflict, &state.Reason{Code: state.ReasonConflict, Files: []string{"skills/a/SKILL.md"}}
		}), "aqt-rig: sync stopped, conflict in skills/a/SKILL.md; run aqt-rig status"},
		{
			"apply failed", with(func(s *status.Status) { s.Apply = status.Apply{State: status.ApplyFailed, Failed: []string{"mise"}} }),
			"aqt-rig: apply failed: mise; run aqt-rig status",
		},
		{"push failing for three intervals", with(func(s *status.Status) {
			s.Sync.State, s.Sync.PushFailingSince, s.Sync.LastOKAt = state.SyncPushFailed, ago(3*time.Hour), ago(time.Hour)
		}), "aqt-rig: pushing own skills has failed since 2026-12-01 09:00; run aqt-rig status"},
		{"push held for one interval", with(func(s *status.Status) { s.Sync.HeldSince, s.Repo.Unpushed = ago(time.Hour), 2 }), ""},
		{
			"push held for three intervals", with(func(s *status.Status) { s.Sync.HeldSince, s.Repo.Unpushed = ago(3*time.Hour), 2 }),
			"aqt-rig: sync has held 2 commits for your push since 2026-12-01 09:00, so this machine's skills are not shared until you push; run aqt-rig status",
		},
		{"held, but pushed by hand since", with(func(s *status.Status) { s.Sync.HeldSince = ago(3 * time.Hour) }), ""},
		{
			"no successful sync for three intervals", with(func(s *status.Status) { s.Sync.State, s.Sync.LastOKAt = state.SyncOffline, ago(3*time.Hour) }),
			"aqt-rig: no successful sync since 2026-12-01 09:00 (offline); run aqt-rig status",
		},
		{"never ok since the first attempt", with(func(s *status.Status) {
			s.Sync.State, s.Sync.LastOKAt, s.Sync.FirstAttemptAt = state.SyncError, nil, ago(4*time.Hour)
		}), "aqt-rig: no successful sync since 2026-12-01 08:00 (error); run aqt-rig status"},
	}
	for _, test := range tests {
		if got := status.Brief(test.status, now); got != test.want {
			t.Errorf("%s: %q, want %q", test.name, got, test.want)
		}
	}
}

func TestTheTextOfTheUpgradeAndTimerLines(t *testing.T) {
	upgrade := status.Upgrade{State: status.UpgradeOK, At: ago(3 * time.Hour), Managers: []state.ManagerUpgrade{
		{Manager: "mise", Outcome: state.UpgradeRan, Changed: []state.ToolChange{{Tool: "go", From: "1.27.1", To: "1.27.2"}, {Tool: "gh", From: "2.1.0", To: "2.2.0"}}},
		{Manager: "brew-formulae", Outcome: state.UpgradeSkipped, Message: "brew is not installed"},
	}}
	var out bytes.Buffer
	status.Text(&out, status.Status{Upgrade: upgrade, Timer: status.Timer{State: status.TimerUnknown, Error: "Failed to connect to bus: No medium found"}}, "/home/me", "me", "aqt-rig timer on", now)
	for _, want := range []string{
		"upgrade   ok, 3 hours ago; 2 tools changed; brew-formulae skipped (brew is not installed)\n",
		"timer     unknown: Failed to connect to bus: No medium found\n",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("no %q in:\n%s", want, out.String())
		}
	}
}

func TestALongListOfSkillsStaysShort(t *testing.T) {
	var notLinked []status.NotLinked
	for i := range 113 {
		notLinked = append(notLinked, status.NotLinked{Skill: fmt.Sprintf("skill-%03d", i), Why: status.InTheWay})
	}
	s := status.Status{Skills: status.Skills{Agents: []status.Agent{{Name: "claude", NotLinked: notLinked}}}}
	var out bytes.Buffer
	status.Text(&out, s, "/home/me", "me", "aqt-rig timer on", now)
	want := "          not linked: skill-000 for claude (something else is in the way), skill-001 for claude (something else is in the way), skill-002 for claude (something else is in the way) and 110 more"
	if !slices.Contains(strings.Split(out.String(), "\n"), want) {
		t.Errorf("got:\n%s", out.String())
	}
}

func TestFilesThatWaitForValuesAreNotCalledDifferent(t *testing.T) {
	files := func(differences ...status.Difference) status.Status {
		s := status.Status{Sync: status.Sync{State: state.SyncNever}, Apply: status.Apply{State: status.ApplyNever}}
		for i, d := range differences {
			s.Files.Differ = append(s.Files.Differ, status.FileDifference{Name: fmt.Sprintf("file%d", i), Difference: d})
		}
		return s
	}
	tests := []struct {
		status status.Status
		want   string
	}{
		{files(status.WaitsForValues), "files     1 wait for values: file0\nskills"},
		{files(status.Differs, status.WaitsForValues), "files     1 differ from what the profile wants: file0 (differs)\n          aqt-rig diff shows how\n          1 wait for values: file1\n"},
	}
	for _, test := range tests {
		var out bytes.Buffer
		status.Text(&out, test.status, "/home/me", "me", "aqt-rig timer on", now)
		if !strings.Contains(out.String(), test.want) {
			t.Errorf("got:\n%s\nwant it to hold:\n%s", out.String(), test.want)
		}
	}
}

// healthy is a machine whose sync, apply and timer all run as they should.
func healthy() status.Status {
	return status.Status{
		Repo:    status.Repo{Path: "/home/me/.dotfiles", Branch: "main", Head: "h"},
		Sync:    status.Sync{State: state.SyncOK, LastAttemptAt: ago(time.Hour), LastOKAt: ago(time.Hour), FirstAttemptAt: ago(90 * time.Hour), IntervalSeconds: 3600},
		Apply:   status.Apply{State: status.ApplyOK, At: ago(time.Hour)},
		Skills:  status.Skills{Agents: []status.Agent{{Name: "claude", Linked: 40, NotLinked: []status.NotLinked{{Skill: "atlas", Why: status.CommandMissing}}}}},
		Upgrade: status.Upgrade{State: status.UpgradeOK},
		Jobs:    status.Jobs{Declared: []status.Job{{Name: "backup", Every: config.Daily, LastStart: ago(30 * time.Hour), DueAt: ago(6 * time.Hour)}}},
		Timer:   status.Timer{State: status.TimerOn, Linger: new(true)},
		Report:  status.Report{At: ago(time.Hour)},
	}
}

func TestAHealthyMachineIsOKWithNoFindings(t *testing.T) {
	data, err := json.Marshal(status.HealthOf(healthy(), now))
	if err != nil || string(data) != `{"verdict":"ok","findings":[]}` {
		t.Errorf("health of a healthy machine: %s %v", data, err)
	}
}

func TestEachFindingHasItsCodeAndSeverity(t *testing.T) {
	with := func(change func(*status.Status)) status.Status {
		s := healthy()
		change(&s)
		return s
	}
	failing, attention := status.Failing, status.Attention
	tests := []struct {
		code     status.FindingCode
		severity status.Severity
		status   status.Status
	}{
		{status.SyncStopped, failing, with(func(s *status.Status) {
			s.Sync.State, s.Sync.Reason = state.SyncConflict, &state.Reason{Code: state.ReasonConflict, Files: []string{"skills/a/SKILL.md"}}
		})},
		{status.ApplyFailing, failing, with(func(s *status.Status) {
			s.Apply = status.Apply{State: status.ApplyFailed, Failed: []string{"mise", "/home/me/.toolrc"}}
		})},
		{status.RepoUnreadable, failing, with(func(s *status.Status) { s.Repo.Error = "rig.yaml: no such file" })},
		{status.SkillsUnreadable, failing, with(func(s *status.Status) { s.Skills = status.Skills{Error: "skills.yaml does not parse"} })},
		{status.PushFailing, attention, with(func(s *status.Status) {
			s.Sync.State, s.Sync.PushFailingSince = state.SyncPushFailed, ago(3*time.Hour)
		})},
		{status.PushHeld, attention, with(func(s *status.Status) { s.Sync.HeldSince, s.Repo.Unpushed = ago(3*time.Hour), 2 })},
		{status.SyncOverdue, attention, with(func(s *status.Status) { s.Sync.State, s.Sync.LastOKAt = state.SyncOffline, ago(3*time.Hour) })},
		{status.PathsInTheWay, attention, with(func(s *status.Status) { s.Apply.InTheWay = []string{"/home/me/.toolrc"} })},
		{status.ValuesMissing, attention, with(func(s *status.Status) {
			s.Files.Differ = []status.FileDifference{{Name: "~/.npmrc", Difference: status.WaitsForValues}}
		})},
		{status.FilesUnchecked, attention, with(func(s *status.Status) {
			s.Files.Error = `machines.yaml assigns profile "gone", which rig.ts does not declare`
		})},
		{status.TimerIsOff, attention, with(func(s *status.Status) { s.Timer.State = status.TimerOff })},
		{status.TimerIsOutdated, attention, with(func(s *status.Status) { s.Timer.State = status.TimerOutdated })},
		{status.TimerIsUnknown, attention, with(func(s *status.Status) { s.Timer = status.Timer{State: status.TimerUnknown, Error: "systemctl: exit 1"} })},
		{status.LingerOff, attention, with(func(s *status.Status) { s.Timer.Linger = new(false) })},
		{status.ExtensionFailed, attention, with(func(s *status.Status) {
			s.Extensions.Failed = []status.ExtensionFailure{{Name: "changelog", Event: report.Sync, Error: "exit status 1", At: *ago(time.Hour)}}
		})},
		{status.UpgradeFailing, attention, with(func(s *status.Status) {
			s.Upgrade = status.Upgrade{State: status.UpgradeFailed, Failed: []string{"brew-formulae"}}
		})},
		{status.JobFailed, attention, with(func(s *status.Status) { s.Jobs.Declared[0].Error = "stopped after 2h0m0s" })},
		{status.JobOverdue, attention, with(func(s *status.Status) { s.Jobs.Declared[0].LastStart = ago(49 * time.Hour) })},
		{status.ReportFailed, attention, with(func(s *status.Status) { s.Report.Error = "answered 500" })},
	}
	for _, test := range tests {
		h := status.HealthOf(test.status, now)
		if len(h.Findings) != 1 || h.Findings[0].Code != test.code || h.Findings[0].Message == "" || strings.Contains(h.Findings[0].Message, "/") ||
			h.Findings[0].Severity != test.severity || string(h.Verdict) != string(test.severity) {
			t.Errorf("%s: %+v", test.code, h)
		}
	}
}

// A job is due when it never ran here, or its last start is at least its interval ago, however
// long ago, so a machine that slept runs it at the next firing and not once per missed interval.
func TestAJobIsDueWhenItNeverRanOrItsLastStartIsAnIntervalOld(t *testing.T) {
	plan := config.Plan{Calls: []config.Call{{Kind: config.JobCall, Name: "backup", Every: config.Daily}}}
	for _, c := range []struct {
		name    string
		started *time.Time
		due     bool
	}{
		{"never ran", nil, true},
		{"ran an hour ago", ago(time.Hour), false},
		{"ran a day ago", ago(24 * time.Hour), true},
		{"ran a month ago", ago(30 * 24 * time.Hour), true},
	} {
		saved := &state.Jobs{}
		if c.started != nil {
			saved.Runs = map[string]state.JobRun{"backup": {Start: *c.started, End: c.started.Add(time.Minute)}}
		}
		jobs := status.JobsOf(plan, saved, "/repo")
		if len(jobs.Declared) != 1 || jobs.Declared[0].Due(now) != c.due {
			t.Errorf("%s: %+v, want due %v", c.name, jobs, c.due)
		}
	}
}
