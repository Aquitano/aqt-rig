package status

import (
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Aquitano/aqt-rig/internal/names"
	"github.com/Aquitano/aqt-rig/internal/state"
)

// Text writes the status for people, one labelled line per part. user is the account the
// timer's advice names, and timerAdvice is what to do about a job that is off or outdated.
func Text(w io.Writer, s Status, home, user, timerAdvice string, now time.Time) {
	t := text{w: w, home: home, user: user, timerAdvice: timerAdvice, repoPath: s.Repo.Path, now: now}
	t.line("machine", fmt.Sprintf("%s (profile %s, %s)", s.Machine.Name, s.Machine.Profile, s.Machine.OS))
	t.line("repo", t.repo(s.Repo))
	t.syncLines(s.Sync)
	t.waiting(s.Waiting, s.Repo.Head == "")
	t.line("apply", t.apply(s.Apply))
	t.files(s.Files)
	t.skills(s.Skills)
	t.line("upgrade", t.upgrade(s.Upgrade))
	t.jobs(s.Jobs)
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
	fmt.Fprintf(t.w, "%-10s%s\n", label, text)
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
	when := t.ago(a.At)
	switch a.State {
	case ApplyNever:
		return "never ran here"
	case ApplyOK:
		return "ok, " + when
	case ApplyFailed:
		return fmt.Sprintf("failed, %s: %s", when, names.List(a.Failed))
	case ApplyHeldBack:
		return fmt.Sprintf("held back, %s: %s not as HEAD holds; the next sync catches up", when, names.List(inRepo(t.repoPath, a.HeldBack)))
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

// jobs says why the last jobs run ran none, and gives each job that failed or is overdue a line.
func (t text) jobs(j Jobs) {
	switch {
	case j.Error != "":
		t.line("jobs", "ran none: "+j.Error)
	case len(j.HeldBack) > 0:
		t.line("jobs", fmt.Sprintf("held back: %s not as HEAD holds; the next run catches up", names.List(inRepo(t.repoPath, j.HeldBack))))
	}
	for _, job := range j.Declared {
		switch {
		case job.Error != "":
			t.line("job", fmt.Sprintf("%s failed, %s: %s", job.Name, t.ago(job.LastStart), job.Error))
		case job.Overdue(t.now):
			t.line("job", fmt.Sprintf("%s overdue, last started %s", job.Name, t.ago(job.LastStart)))
		}
	}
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

// intervals is how many sync intervals make a problem worth a login message.
const intervals = 3

// Brief is one line for a login message, or "" when nothing needs the owner: sync stopped, an
// apply failed, a push has failed or been held for three intervals, or no sync succeeded for
// three.
func Brief(s Status, now time.Time) string {
	const suffix = "; run aqt-rig status"
	switch {
	case s.Sync.State == state.SyncConflict || s.Sync.State == state.SyncBlocked:
		text := "aqt-rig: sync stopped, " + string(s.Sync.State)
		if r := s.Sync.Reason; r != nil && len(r.Files) > 0 {
			text += " in " + names.List(inRepo(s.Repo.Path, r.Files))
		} else if r != nil {
			text += ": " + r.Message
		}
		return text + suffix
	case s.Apply.State == ApplyFailed:
		return "aqt-rig: apply failed: " + names.List(s.Apply.Failed) + suffix
	case s.Apply.State == ApplyError:
		return "aqt-rig: apply stopped: " + s.Apply.Error + suffix
	}
	if text := overdue(s, now); text != "" {
		return text + suffix
	}
	return ""
}

// overdue describes a sync problem that has lasted three intervals, or is "".
func overdue(s Status, now time.Time) string {
	lasted := func(since *time.Time) bool { return s.Sync.lastedIntervals(since, now) }
	switch {
	case lasted(s.Sync.PushFailingSince):
		return "aqt-rig: pushing own skills has failed since " + s.Sync.PushFailingSince.Format("2006-01-02 15:04")
	case s.Repo.Unpushed > 0 && lasted(s.Sync.HeldSince):
		return fmt.Sprintf("aqt-rig: sync has held %s for your push since %s, so this machine's skills are not shared until you push",
			count(s.Repo.Unpushed, "commit"), s.Sync.HeldSince.Format("2006-01-02 15:04"))
	}
	since := lastGoodSync(s.Sync)
	if !lasted(since) {
		return ""
	}
	text := "aqt-rig: no successful sync since " + since.Format("2006-01-02 15:04")
	if s.Sync.State != state.SyncOK && s.Sync.State != state.SyncNever {
		text += " (" + string(s.Sync.State) + ")"
	}
	return text
}
