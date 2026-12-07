package status

import (
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/Aquitano/aqt-rig/internal/names"
	"github.com/Aquitano/aqt-rig/internal/state"
)

// Health is aqt-rig's own verdict on the machine, so a hub need not derive it from the rest.
type Health struct {
	Verdict Verdict `json:"verdict"`
	// Findings are worst first, then in the order of the codes.
	Findings []Finding `json:"findings"`
}

type Verdict string

const (
	VerdictOK        Verdict = "ok"
	VerdictAttention Verdict = "attention"
	VerdictFailing   Verdict = "failing"
)

type Severity string

const (
	Attention Severity = "attention"
	Failing   Severity = "failing"
)

// Finding is one thing that needs a person. Code never changes its meaning; Message is for
// people and may change between releases.
type Finding struct {
	Severity Severity    `json:"severity"`
	Code     FindingCode `json:"code"`
	Message  string      `json:"message"`
}

// FindingCode names a finding. The failing codes come first.
type FindingCode string

const (
	SyncStopped      FindingCode = "sync-stopped"
	ApplyFailing     FindingCode = "apply-failed"
	RepoUnreadable   FindingCode = "repo-unreadable"
	SkillsUnreadable FindingCode = "skills-unreadable"
	PushFailing      FindingCode = "push-failing"
	PushHeld         FindingCode = "push-held"
	SyncOverdue      FindingCode = "sync-overdue"
	PathsInTheWay    FindingCode = "in-the-way"
	ValuesMissing    FindingCode = "waiting-for-values"
	FilesUnchecked   FindingCode = "files-unchecked"
	TimerIsOff       FindingCode = "timer-off"
	TimerIsOutdated  FindingCode = "timer-outdated"
	TimerIsUnknown   FindingCode = "timer-unknown"
	LingerOff        FindingCode = "linger-off"
	ExtensionFailed  FindingCode = "extension-failed"
	UpgradeFailing   FindingCode = "upgrade-failed"
	JobFailed        FindingCode = "job-failed"
	JobOverdue       FindingCode = "job-overdue"
	ReportFailed     FindingCode = "report-failed"
)

func (c FindingCode) severity() Severity {
	switch c {
	case SyncStopped, ApplyFailing, RepoUnreadable, SkillsUnreadable:
		return Failing
	case PushFailing, PushHeld, SyncOverdue, PathsInTheWay, ValuesMissing, FilesUnchecked, TimerIsOff, TimerIsOutdated, TimerIsUnknown,
		LingerOff, ExtensionFailed, UpgradeFailing, JobFailed, JobOverdue, ReportFailed:
	}
	return Attention
}

// HealthOf judges s at now. The checks run in the order of the codes, so the findings come out
// worst first without sorting.
func HealthOf(s Status, now time.Time) Health {
	h := Health{Verdict: VerdictOK, Findings: []Finding{}}
	for _, check := range checks {
		message := check.message(s, now)
		if message == "" {
			continue
		}
		f := Finding{Severity: check.code.severity(), Code: check.code, Message: message}
		h.Findings = append(h.Findings, f)
		if f.Severity == Failing || h.Verdict == VerdictOK {
			h.Verdict = Verdict(f.Severity)
		}
	}
	return h
}

// checks say, in the order of the codes, what a finding's message is, or "" when it does not apply.
var checks = []struct {
	code    FindingCode
	message func(s Status, now time.Time) string
}{
	{SyncStopped, func(s Status, _ time.Time) string {
		switch s.Sync.State {
		case state.SyncConflict, state.SyncBlocked, state.SyncError:
			return fmt.Sprintf("sync stopped, %s, so this machine takes in nothing new", s.Sync.State)
		case state.SyncOK, state.SyncOffline, state.SyncPushFailed, state.SyncNever:
		}
		return ""
	}},
	{ApplyFailing, func(s Status, _ time.Time) string {
		switch s.Apply.State {
		case ApplyFailed:
			return pick(len(s.Apply.Failed) == 0, "the last apply failed", "the last apply failed for "+count(len(s.Apply.Failed), "thing")+", which apply.failed lists")
		case ApplyError:
			return "the last apply stopped before it finished"
		case ApplyOK, ApplyHeldBack, ApplyNever:
		}
		return ""
	}},
	{RepoUnreadable, when(func(s Status) bool { return s.Repo.Error != "" || s.Waiting.Error != "" }, "the repo could not be read")},
	{SkillsUnreadable, when(func(s Status) bool { return s.Skills.Error != "" }, "the skills could not be read")},
	{PushFailing, func(s Status, now time.Time) string {
		return pick(s.Sync.lastedIntervals(s.Sync.PushFailingSince, now), "pushing own skills has failed for three sync intervals", "")
	}},
	{PushHeld, func(s Status, now time.Time) string {
		if s.Repo.Unpushed == 0 || !s.Sync.lastedIntervals(s.Sync.HeldSince, now) {
			return ""
		}
		return "sync has held " + count(s.Repo.Unpushed, "commit") + " for a person to push for three sync intervals"
	}},
	{SyncOverdue, func(s Status, now time.Time) string {
		return pick(s.Sync.lastedIntervals(lastGoodSync(s.Sync), now), "no sync has succeeded for three sync intervals", "")
	}},
	{PathsInTheWay, when(inTheWay, "something is in the way of a link or a generated file, which only a person at a terminal replaces")},
	{ValuesMissing, func(s Status, _ time.Time) string {
		n := 0
		for _, d := range s.Files.Differ {
			if d.Difference == WaitsForValues {
				n++
			}
		}
		return pick(n == 0, "", pick(n == 1, "1 generated file waits", strconv.Itoa(n)+" generated files wait")+" for values")
	}},
	{FilesUnchecked, when(func(s Status) bool { return s.Files.Error != "" }, "the status could not compare this machine's files with its config")},
	{TimerIsOff, when(func(s Status) bool { return s.Timer.State == TimerOff }, "the timer is off, so nothing syncs this machine")},
	{TimerIsOutdated, when(func(s Status) bool { return s.Timer.State == TimerOutdated }, "the timer runs another job than aqt-rig timer on would schedule now")},
	{TimerIsUnknown, when(func(s Status) bool { return s.Timer.State == TimerUnknown && s.Timer.Error != "" }, "the scheduler could not say whether the timer is on")},
	{LingerOff, when(func(s Status) bool { return s.Timer.Linger != nil && !*s.Timer.Linger }, "the timer runs only while the user is logged in")},
	{ExtensionFailed, func(s Status, _ time.Time) string {
		var failed []string
		for _, f := range s.Extensions.Failed {
			failed = append(failed, f.Name)
		}
		return pick(len(failed) == 0, "", "extensions failed in their last run: "+names.List(failed))
	}},
	{UpgradeFailing, when(func(s Status) bool { return s.Upgrade.State == UpgradeFailed }, "the last upgrade failed")},
	{JobFailed, func(s Status, _ time.Time) string {
		failed := jobNames(s.Jobs, func(j Job) bool { return j.Error != "" })
		return pick(len(failed) == 0, "", "jobs failed in their last run: "+names.List(failed))
	}},
	{JobOverdue, func(s Status, now time.Time) string {
		overdue := jobNames(s.Jobs, func(j Job) bool { return j.Overdue(now) })
		return pick(len(overdue) == 0, "", "jobs have not started for twice their interval: "+names.List(overdue))
	}},
	{ReportFailed, when(func(s Status) bool { return s.Report.Error != "" }, "the last report did not arrive")},
}

func jobNames(jobs Jobs, matches func(Job) bool) []string {
	var found []string
	for _, j := range jobs.Declared {
		if matches(j) {
			found = append(found, j.Name)
		}
	}
	return found
}

// when is a check whose message does not depend on the status.
func when(applies func(Status) bool, message string) func(Status, time.Time) string {
	return func(s Status, _ time.Time) string { return pick(applies(s), message, "") }
}

// lastGoodSync is when the last sync succeeded, or the first attempt when none did.
func lastGoodSync(s Sync) *time.Time {
	if s.LastOKAt != nil {
		return s.LastOKAt
	}
	return s.FirstAttemptAt
}

// lastedIntervals says whether since is at least three sync intervals before now.
func (s Sync) lastedIntervals(since *time.Time, now time.Time) bool {
	return since != nil && now.Sub(*since) >= intervals*time.Duration(s.IntervalSeconds)*time.Second
}

func inTheWay(s Status) bool {
	for _, a := range s.Skills.Agents {
		if a.Blocked || slices.ContainsFunc(a.NotLinked, func(l NotLinked) bool { return l.Why == InTheWay }) {
			return true
		}
	}
	return len(s.Apply.InTheWay) > 0 || slices.ContainsFunc(s.Files.Differ, func(f FileDifference) bool { return f.Difference == Obstructed })
}
