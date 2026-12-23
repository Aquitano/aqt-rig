package status

import (
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/names"
	"github.com/Aquitano/aqt-rig/internal/state"
	"github.com/Aquitano/aqt-rig/internal/sync"
)

// Text writes the status for people, one labelled line per part. user is the account the
// timer's advice names, and timerAdvice is what to do about a job that is off or outdated.
func Text(w io.Writer, s Status, home, user, timerAdvice string, now time.Time) {
	t := text{w: w, home: home, user: user, timerAdvice: timerAdvice, repoPath: s.Repo.Path, now: now}
	t.line("machine", fmt.Sprintf("%s (profile %s, %s)", s.Machine.Name, s.Machine.Profile, s.Machine.OS))
	t.pin(s.Machine)
	if failed := s.SelfUpgrade; failed != nil {
		t.more(fmt.Sprintf("the timer's sync could not install %s, %s, and tries again a day after that: %s", failed.Release, t.ago(&failed.At), failed.Error))
	}
	t.line("repo", t.repo(s.Repo))
	t.syncLines(s.Sync)
	t.waiting(s.Waiting, s.Repo.Head == "")
	t.line("apply", t.apply(s.Apply))
	t.files(s.Files)
	t.skills(s.Skills)
	t.line("upgrade", t.upgrade(s.Upgrade))
	t.line("timer", t.timer(s.Timer))
	if s.Report.Error != "" {
		t.line("report", fmt.Sprintf("failed, %s: %s", t.ago(s.Report.At), s.Report.Error))
	}
	if s.Extensions.Off {
		t.line("extension", "off in machine.yaml")
	}
	if line := t.extensions(s.Extensions.Failed); line != "" {
		t.line("extension", line)
	}
	t.line("logs", t.path(s.Logs.Sync))
}

type text struct {
	w           io.Writer
	home        string
	user        string
	timerAdvice string
	repoPath    string
	now         time.Time
}

func (t text) line(label, text string) {
	fmt.Fprintf(t.w, "%-10s%s\n", label, strings.ReplaceAll(text, "\n", "\n"+strings.Repeat(" ", 10)))
}

func (t text) pin(m Machine) {
	switch m.AqtRigPinVerdict {
	case config.Unpinned:
	case config.PinMatches:
		t.line("aqt-rig", m.AqtRigVersion+", the release the repo pins")
	case config.PinSatisfied:
		t.line("aqt-rig", m.AqtRigVersion+", which meets the minimum the repo pins, "+string(m.AqtRigPin))
	case config.PinDev:
		t.line("aqt-rig", m.AqtRigVersion+", a dev build, and the repo pins "+string(m.AqtRigPin))
	case config.PinMismatch, config.PinTooOld:
		t.line("aqt-rig", m.AqtRigVersion+", and the repo pins "+string(m.AqtRigPin)+", so sync and apply hold back")
		if install := m.AqtRigPin.Install(); install != "" {
			t.more(install)
		}
	}
}

func (t text) more(text string) {
	t.line("", text)
}

// path shows a path under the home folder with ~.
func (t text) path(p string) string {
	if rel, err := filepath.Rel(t.home, p); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return filepath.ToSlash(filepath.Join("~", rel))
	}
	return p
}

func (t text) ago(at *time.Time) string {
	if at == nil {
		return "never"
	}
	d := t.now.Sub(*at)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return count(int(d/time.Minute), "minute") + " ago"
	case d < 48*time.Hour:
		return count(int(d/time.Hour), "hour") + " ago"
	}
	return count(int(d/(24*time.Hour)), "day") + " ago"
}

func count(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return fmt.Sprintf("%d %ss", n, word)
}

func (t text) repo(r Repo) string {
	where := t.path(r.Path)
	switch {
	case r.Error != "":
		return where + ": " + r.Error
	case r.Head == "" && r.LocalOnly:
		return where + ": no commit, local only, no remote"
	case r.Head == "":
		return where + ": no commit"
	case r.Branch == "":
		return where + ", HEAD detached"
	case r.LocalOnly:
		return fmt.Sprintf("%s on %s, local only, no remote", where, r.Branch)
	case r.Upstream == "":
		return fmt.Sprintf("%s on %s, no upstream", where, r.Branch)
	}
	text := fmt.Sprintf("%s on %s", where, r.Branch)
	switch {
	case r.Unpushed == 0:
		text += ", nothing to push"
	case r.UnpushedOwnSkillsOnly:
		text += fmt.Sprintf(", %s not pushed (all skills, the next sync pushes them)", count(r.Unpushed, "commit"))
	default:
		text += fmt.Sprintf(", %s not pushed (they change files outside own skills, push them yourself)", count(r.Unpushed, "commit"))
	}
	if r.Behind > 0 {
		text += fmt.Sprintf(", %s to take in as of the last fetch", count(r.Behind, "commit"))
	}
	return text
}

func (t text) syncLines(s Sync) {
	if s.State == state.SyncNever {
		t.line("sync", "never ran here")
		return
	}
	text := fmt.Sprintf("%s, %s", s.State, t.ago(s.LastAttemptAt))
	if s.Reason != nil {
		text += ": " + s.Reason.Message
		if len(s.Reason.Files) > 0 {
			text += " (" + names.List(inRepo(t.repoPath, s.Reason.Files)) + ")"
		}
	}
	t.line("sync", text)
	if s.State != state.SyncOK {
		t.more("last ok: " + t.ago(s.LastOKAt))
	}
	if s.Hint != "" {
		t.more(s.Hint)
	}
	t.shared(s.Shared)
}

// shared names the keys sync() wraps that the last sync did not share, and why, without values.
func (t text) shared(settings []state.SharedSetting) {
	var conflicts []string
	held := map[state.HeldReason][]string{}
	var reasons []state.HeldReason
	for _, s := range settings {
		name := s.Key + " in " + s.File
		switch s.State {
		case state.SharedConflict:
			conflicts = append(conflicts, name)
		case state.SharedHeld:
			if _, seen := held[s.Reason]; !seen {
				reasons = append(reasons, s.Reason)
			}
			held[s.Reason] = append(held[s.Reason], name)
		case state.Shared:
		}
	}
	if len(conflicts) > 0 {
		t.line("shared", names.List(conflicts)+": kept here, the repo's value changed too; aqt-rig apply --overwrite <file> takes the repo's")
	}
	for _, reason := range reasons {
		t.line("shared", names.List(held[reason])+": not shared yet, "+sync.HeldText(reason))
	}
}

func (t text) waiting(w Waiting, noCommit bool) {
	if w.Error != "" {
		t.line("waiting", "unknown: "+w.Error)
		return
	}
	var parts []string
	add := func(n int, what string) {
		if n > 0 {
			parts = append(parts, count(n, "file")+" "+what)
		}
	}
	add(w.CopiedSkills, "in skills copied from other repos")
	add(w.OutsideSkills, "outside skills")
	add(w.OwnSkillsStaged, "in own skills with staged changes")
	add(w.MarkedFilesStaged, "marked sync: true with staged changes")
	if noCommit {
		add(w.OwnSkillsNestedRepo, "in own skills that hold a git repository of their own")
		add(w.OwnSkillsQuiet, "in own skills changed within the quiet period")
		add(w.MarkedFilesNestedRepo, "marked sync: true in a folder that holds a git repository of its own")
		add(w.MarkedFilesQuiet, "marked sync: true and changed within the quiet period")
	} else {
		add(w.OwnSkillsNestedRepo, "in own skills that hold a git repository of their own, which sync commits once its .git is removed")
		add(w.OwnSkillsQuiet, "in own skills changed within the quiet period, the next sync after it commits them")
		add(w.MarkedFilesNestedRepo, "marked sync: true in a folder that holds a git repository of its own, which sync commits once its .git is removed")
		add(w.MarkedFilesQuiet, "marked sync: true and changed within the quiet period, the next sync after it commits them")
	}
	if n := len(w.OwnSkillsReady); n > 0 {
		ready := names.List(w.OwnSkillsReady) + " ready"
		if !noCommit {
			ready += ", the next sync commits " + pick(n == 1, "it", "them")
		}
		parts = append(parts, ready)
	}
	if len(parts) == 0 {
		t.line("waiting", "nothing")
		return
	}
	t.line("waiting", strings.Join(parts, ", "))
	if w.CopiedSkills+w.OutsideSkills+w.OwnSkillsStaged > 0 {
		t.more("sync never commits these, commit them yourself")
	}
	if noCommit {
		t.more("sync commits nothing before the first commit, which is yours")
	}
}

// extensions says which extensions failed in their last run, and why when only one did.
func (t text) extensions(failed []ExtensionFailure) string {
	switch len(failed) {
	case 0:
		return ""
	case 1:
		f := failed[0]
		return fmt.Sprintf("%s failed after %s, %s: %s", f.Name, f.Event, t.ago(&f.At), f.Error)
	}
	var failedNames []string
	after := " after " + string(failed[0].Event)
	for _, f := range failed {
		failedNames = append(failedNames, f.Name)
		if f.Event != failed[0].Event {
			after = ""
		}
	}
	return fmt.Sprintf("%s failed%s, %s; status --json says why", names.List(failedNames), after, t.ago(&failed[0].At))
}

func pick[T any](first bool, a, b T) T {
	if first {
		return a
	}
	return b
}

func (t text) apply(a Apply) string {
	line := t.applyState(a)
	if n := len(a.UndoWaiting); n > 0 {
		line += fmt.Sprintf("; %s %s for aqt-rig apply run by hand", count(n, "undo"), pick(n == 1, "waits", "wait"))
	}
	return line
}

func (t text) applyState(a Apply) string {
	when := t.ago(a.At)
	switch a.State {
	case ApplyNever:
		return "never ran here"
	case ApplyOK:
		return "ok, " + when
	case ApplyFailed:
		return fmt.Sprintf("failed, %s: %s", when, names.List(a.Failed))
	case ApplyHeldBack:
		return fmt.Sprintf("held back, %s: %s not as HEAD holds; sync applies again once each matches HEAD", when, names.List(inRepo(t.repoPath, a.HeldBack)))
	case ApplyError:
		return fmt.Sprintf("stopped, %s: %s", when, a.Error)
	}
	return string(a.State)
}

func (t text) files(f Files) {
	switch {
	case f.Error != "":
		t.line("files", "unknown: "+f.Error)
	case len(f.Differ) == 0:
		t.line("files", "all generated files hold what the profile wants")
		return
	}
	var waiting, differ []string
	for _, d := range f.Differ {
		if d.Difference == WaitsForValues {
			waiting = append(waiting, d.Name)
		} else {
			differ = append(differ, fmt.Sprintf("%s (%s)", d.Name, d.Difference))
		}
	}
	label := "files"
	if len(differ) > 0 {
		t.line(label, fmt.Sprintf("%d differ from what the profile wants: %s", len(differ), names.List(differ)))
		t.more("aqt-rig diff shows how")
		label = ""
	}
	if len(waiting) > 0 {
		t.line(label, fmt.Sprintf("%d wait for values: %s", len(waiting), names.List(waiting)))
	}
}

func (t text) skills(s Skills) {
	if s.Error != "" {
		t.line("skills", "unknown: "+s.Error)
		return
	}
	if len(s.Agents) == 0 {
		t.line("skills", "no agents")
		return
	}
	var counts, notLinked []string
	for i, a := range s.Agents {
		into := "into "
		if i == 0 {
			into = "linked into "
		}
		if a.Blocked {
			counts = append(counts, fmt.Sprintf("none %s%s (its folder links somewhere else)", into, a.Name))
		} else {
			counts = append(counts, fmt.Sprintf("%d %s%s", a.Linked, into, a.Name))
		}
		for _, n := range a.NotLinked {
			if text := describeNotLinked(a.Name, n); !slices.Contains(notLinked, text) {
				notLinked = append(notLinked, text)
			}
		}
	}
	t.line("skills", strings.Join(counts, ", "))
	if len(notLinked) > 0 {
		t.more("not linked: " + names.List(notLinked))
	}
}

func describeNotLinked(agent string, n NotLinked) string {
	switch n.Why {
	case CommandMissing:
		return fmt.Sprintf("%s (command %s not on PATH)", n.Skill, n.Command)
	case InTheWay:
		return fmt.Sprintf("%s for %s (something else is in the way)", n.Skill, agent)
	case NotYet:
		return fmt.Sprintf("%s for %s (the next apply links it)", n.Skill, agent)
	}
	return n.Skill
}

func (t text) upgrade(u Upgrade) string {
	var text string
	switch u.State {
	case UpgradeNever:
		if u.Error != "" {
			return "unknown: " + u.Error
		}
		return "never ran here"
	case UpgradeOK:
		text = "ok, " + t.ago(u.At)
	case UpgradeFailed:
		text = fmt.Sprintf("failed, %s: %s", t.ago(u.At), strings.Join(u.Failed, ", "))
	}
	changed := 0
	var skipped []string
	for _, m := range u.Managers {
		changed += len(m.Changed)
		if m.Outcome == state.UpgradeSkipped {
			skipped = append(skipped, fmt.Sprintf("%s skipped (%s)", m.Manager, m.Message))
		}
	}
	return strings.Join(append([]string{text, count(changed, "tool") + " changed"}, skipped...), "; ")
}

func (t text) timer(timer Timer) string {
	text := "unknown"
	switch timer.State {
	case TimerOn:
		text = "on"
	case TimerOutdated:
		text = "outdated: " + t.timerAdvice
	case TimerOff:
		text = "off: " + t.timerAdvice
	case TimerUnknown:
		if timer.Error != "" {
			text = "unknown: " + timer.Error
		}
	}
	if timer.Linger != nil && !*timer.Linger {
		text += "; " + LingerHint(t.user)
	}
	return text
}

// LingerHint is what to do when the timer runs only while user is logged in.
func LingerHint(user string) string {
	return "runs only while you are logged in; to run it at boot: sudo loginctl enable-linger " + user
}

// inRepo shows paths in the repo as slash paths relative to it.
func inRepo(repo string, paths []string) []string {
	shown := make([]string, 0, len(paths))
	for _, p := range paths {
		if rel, err := filepath.Rel(repo, p); err == nil && !strings.HasPrefix(rel, "..") {
			p = filepath.ToSlash(rel)
		}
		shown = append(shown, p)
	}
	return shown
}
