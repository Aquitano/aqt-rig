package apply

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/Aquitano/aqt-rig/internal/command"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/engine"
	"github.com/Aquitano/aqt-rig/internal/generated"
	"github.com/Aquitano/aqt-rig/internal/git"
	"github.com/Aquitano/aqt-rig/internal/links"
	"github.com/Aquitano/aqt-rig/internal/names"
	"github.com/Aquitano/aqt-rig/internal/state"
	"github.com/Aquitano/aqt-rig/internal/steps"
	"github.com/Aquitano/aqt-rig/internal/values"
)

// stepResult prints what became of a step, with why it runs.
func (r *run) stepResult(result steps.Result) {
	r.item(stepItem(result))
	name := result.Step.Name
	switch result.Outcome {
	case steps.Present:
		r.print(OK, "step", name+": present")
	case steps.Installed:
		r.print(OK, "step", name+": installed, since "+result.Why)
		r.stepRan(result, state.StepInstalled)
	case steps.WouldRun:
		line := name + ": would run, since " + result.Why
		if result.Step.Interactive {
			line += "; it needs a terminal"
		}
		r.print(Warn, "step", line)
		r.printCommand(result.Step.Run)
	case steps.WaitsForTerminal:
		r.print(Warn, "step", name+": waits for a terminal; run aqt-rig apply at one")
		r.report.StepsWaiting = append(r.report.StepsWaiting, name)
	case steps.Unchecked:
		r.gap(GapChecksNotRun)
		r.print(Warn, "step", name+": unchecked, since its check runs a command of a repo aqt-rig only found in the current folder; it runs this when the check fails:")
		r.printCommand(result.Step.Run)
	case steps.Failed:
		r.print(Fail, "step", fmt.Sprintf("%s: failed: %v", name, result.Err))
		r.fail(name)
		if result.Started {
			r.stepRan(result, state.StepFailed)
		}
	}
}

// printCommand prints a command as written, and the names it gets in its environment.
func (r *run) printCommand(command steps.Action) {
	switch command.Kind {
	case config.Shell, config.Pwsh:
		for line := range strings.Lines(command.Arg) {
			r.print(Info, "", "  "+strings.TrimRight(line, "\r\n"))
		}
	case config.Script, config.Installer, config.Download:
		r.print(Info, "", fmt.Sprintf("  %s(%s)", command.Kind, command.Arg))
	case config.IsLink, config.Exists, config.OnPath, config.Unchanged:
	}
	if len(command.Env) > 0 {
		r.print(Info, "", "  with "+strings.Join(slices.Sorted(maps.Keys(command.Env)), ", ")+" in its environment")
	}
}

func (r *run) stepRan(result steps.Result, outcome state.StepOutcome) {
	r.changes.Steps = append(r.changes.Steps, state.StepChange{Name: result.Step.Name, Outcome: outcome, DurationMS: result.Took.Milliseconds()})
}

func (r *run) generatedEnv() generated.Env {
	env := generated.Env{
		Repo: r.env.Repo, Home: r.env.Home, Store: r.store, Profile: r.plan.Profile, Overwrite: r.overwrite,
		Replace: r.replace, Known: r.known,
	}
	return env.Agree(r.agreed)
}

// generated writes one file to its target, or gives back what the plan no longer declares there,
// and says whether it failed.
func (r *run) generated(file generated.File) (failed bool) {
	env := r.generatedEnv()
	decide := generated.Apply
	if r.opts.DryRun {
		decide = generated.Plan
		env.AfterRelease = r.afterRelease
	}
	for _, o := range decide(env, []generated.File{file}) {
		level, text := describeFile(o, r.opts.DryRun, r.values)
		if (o.Found.Kind == links.Replaceable || o.Found.Kind == links.OtherLink) && (o.Written || r.opts.DryRun && o.State != generated.InTheWay) {
			text += "; " + would(r.opts.DryRun, "would replace", "replaced") + " the link to " + o.Found.Target
		}
		if o.Moved != "" {
			text += "; the folder in the way moved to " + links.Display(o.Moved, r.env.Home)
		}
		if o.Copy != "" {
			text += "; " + would(r.opts.DryRun, "would copy the old file to ", "the old file is copied to ") + links.Display(o.Copy, r.env.Home) + would(r.opts.DryRun, " first", "")
		}
		if o.Restore != "" {
			text += "; " + r.restored(o.Restore, false, o.Restored, o.CopyGone)
		}
		if o.Err != nil {
			level, text = Fail, failText(text, o.Err)
		}
		r.reportWaiting(o)
		r.item(r.fileItem(o))
		r.printFile(level, o.Target, text)
		if level == Fail {
			r.fail(o.Target)
			failed = true
		}
		if change, ok := o.Change(r.env.Home); ok {
			r.changes.Files = append(r.changes.Files, change)
		}
	}
	return failed
}

// printFile prints what became of a file, unless a settings-only run found it up to date.
func (r *run) printFile(level Level, target, text string) {
	if r.opts.SettingsOnly && text == upToDate {
		return
	}
	r.print(level, "file", target+": "+text)
}

// reportWaiting names in the report a file that waits for values or is in the way, and one that
// keeps values of its own.
func (r *run) reportWaiting(o generated.Outcome) {
	switch o.State {
	case generated.NeedsValues:
		r.report.Waiting = append(r.report.Waiting, o.Target)
	case generated.InTheWay:
		r.report.InTheWay = append(r.report.InTheWay, config.ExpandHome(o.Target, r.env.Home))
	case generated.Waiting, generated.AppEdited, generated.KeptLeaves:
		r.report.Kept = append(r.report.Kept, o.Target)
	case generated.Created, generated.InStep, generated.Updated, generated.GaveBack, generated.Raced, generated.NotApplied,
		generated.Overwritten, generated.BrokenLive, generated.Unreadable, generated.BrokenRendering:
	}
}

const upToDate = "up to date"

func describeFile(o generated.Outcome, dryRun bool, machine values.Machine) (Level, string) {
	level, text := describeState(o, dryRun, machine)
	text = withPutBack(o, dryRun, text)
	if given := o.Given(); len(given) > 0 && o.State != generated.GaveBack {
		text += "; " + givenBack(given, dryRun)
	}
	if o.Removed || dryRun && o.Removes {
		text += "; " + would(dryRun, "would remove the file, which aqt-rig created", "removed the file, which aqt-rig created")
	}
	var since, released []string
	for _, a := range o.Addresses {
		if a.Outcome == engine.Released && len(a.Path) > 0 {
			released = append(released, addressName(a))
		}
		if a.Outcome == engine.ChangedSince {
			since = append(since, addressName(a))
		}
	}
	// A release is done only once the records without it are saved.
	if len(released) > 0 && (dryRun || o.Err == nil) {
		text += "; " + would(dryRun, "would stop managing ", "stopped managing ") + names.List(released) + ", kept in place"
	}
	if len(since) > 0 {
		text += fmt.Sprintf("; %s %s, changed since aqt-rig wrote it, which is the app's from now on", would(dryRun, "would keep", "kept"), names.List(since))
	}
	return level, text
}

// withPutBack names the keys apply puts back after an app changed them, in place of "updated"
// when that is all the run writes.
func withPutBack(o generated.Outcome, dryRun bool, text string) string {
	var reset []string
	for _, a := range o.Addresses {
		if a.Reset {
			reset = append(reset, addressName(a))
		}
	}
	if len(reset) == 0 {
		return text
	}
	putBack := would(dryRun, "would put back ", "put back ") + names.List(reset) + ", which changed outside aqt-rig"
	if o.State == generated.Updated && !slices.ContainsFunc(o.Addresses, func(a generated.Address) bool { return a.Writes && !a.Reset }) {
		return putBack
	}
	return text + "; " + putBack
}

func describeState(o generated.Outcome, dryRun bool, machine values.Machine) (Level, string) {
	switch o.State {
	case generated.Created:
		return OK, would(dryRun, "would be created", "created")
	case generated.InStep:
		return OK, upToDate
	case generated.Updated:
		return OK, would(dryRun, "would be updated", "updated")
	case generated.GaveBack:
		return OK, givenBack(o.Given(), dryRun)
	case generated.AppEdited:
		return Info, "changed by an app, kept"
	case generated.KeptLeaves:
		return keptLeaves(o, dryRun)
	case generated.Waiting:
		return Warn, waitingText(o)
	case generated.Overwritten:
		return OK, would(dryRun, "would take the profile's version", "took the profile's version")
	case generated.BrokenLive, generated.Unreadable, generated.NotApplied:
		return Fail, map[generated.State]string{
			generated.BrokenLive: "does not parse, kept; retried next run",
			generated.Unreadable: "cannot be read, kept; retried next run",
			generated.NotApplied: "not applied, nothing of it changed; retried next run",
		}[o.State]
	case generated.NeedsValues:
		return Warn, "waits for " + names.List(o.Missing) + "; " + machine.Hint(o.Missing)
	case generated.BrokenRendering:
		return Fail, "what its parts want cannot be written into it"
	case generated.InTheWay:
		return Warn, inTheWay(o, machine)
	case generated.Raced:
		return Warn, "changed while apply ran, so nothing of it was written; the next run decides it again"
	}
	return Fail, "unknown state"
}

// waitingText says why a text file keeps its content.
func waitingText(o generated.Outcome) string {
	for _, a := range o.Kept() {
		if a.Outcome == engine.InTheWay {
			return "holds content aqt-rig did not write, kept; apply in a terminal asks to replace it, and keeps the old content to give back"
		}
	}
	return "changed outside aqt-rig, kept; an update waits (aqt-rig diff, apply --overwrite " + command.ShellArg(o.Target) + ")"
}

// givenBack names what a file gives back, and why, grouped by the reason. It never names a value.
func givenBack(given []generated.Address, dryRun bool) string {
	var parts []string
	for _, why := range []generated.Why{generated.LineGone, generated.WhenFalse, generated.OtherProfile} {
		var named []string
		for _, a := range given {
			if a.Why == why {
				named = append(named, addressName(a))
			}
		}
		if len(named) > 0 {
			parts = append(parts, fmt.Sprintf("%s %s, since %s", would(dryRun, "would give back", "gave back"), names.List(named), why))
		}
	}
	return strings.Join(parts, "; ")
}

// addressName is a leaf's path, or "its content" for a text file.
func addressName(a generated.Address) string {
	if len(a.Path) == 0 {
		return "its content"
	}
	return a.Path.String()
}

// keptLeaves names the leaves a file keeps of the app, and says whether its other leaves were
// written.
func keptLeaves(o generated.Outcome, dryRun bool) (Level, string) {
	var changed, own, conflict, blocked []string
	for _, kept := range o.Kept() {
		switch {
		case kept.Blocked:
			blocked = append(blocked, kept.Path.String())
		case kept.Outcome == engine.ChangedOutside:
			changed = append(changed, kept.Path.String())
		case kept.Outcome == engine.Conflict:
			conflict = append(conflict, kept.Path.String())
		default:
			own = append(own, kept.Path.String())
		}
	}
	level, parts := Info, []string{}
	if len(changed) > 0 {
		parts = append(parts, "changed by an app, kept: "+names.List(changed))
	}
	if len(own) > 0 {
		level = Warn
		parts = append(parts, "keeps the file's own "+names.List(own)+"; apply in a terminal asks to replace "+plural(len(own), "it", "them"))
	}
	if len(conflict) > 0 {
		level = Warn
		parts = append(parts, "keeps the app's "+names.List(conflict)+", changed outside aqt-rig and in the config (aqt-rig diff, apply --overwrite "+command.ShellArg(o.Target)+")")
	}
	if len(blocked) > 0 {
		level = Warn
		parts = append(parts, "keeps what is in the way of "+names.List(blocked)+"; clear it by hand")
	}
	if slices.ContainsFunc(o.Addresses, func(a generated.Address) bool { return a.Writes && a.Outcome != engine.GaveBack && !a.Reset }) {
		parts = append(parts, would(dryRun, "would write the other keys", "wrote the other keys"))
	}
	return level, strings.Join(parts, "; ")
}

func inTheWay(o generated.Outcome, machine values.Machine) string {
	text := o.Found.String() + " is in the way, kept; apply in a terminal asks to replace it"
	switch {
	case o.IfReplaced != nil:
		text += "; " + ifReplaced(*o.IfReplaced, machine)
	case len(o.Missing) > 0:
		text += "; it also waits for " + names.List(o.Missing) + "; " + machine.Hint(o.Missing)
	}
	return text
}

// ifReplaced says what a yes to replacing a link in the way would do with what it points to.
func ifReplaced(o generated.Outcome, machine values.Machine) string {
	_, then := describeFile(o, true, machine)
	switch {
	case o.Err != nil || o.State == generated.NeedsValues || o.State == generated.BrokenLive || o.State == generated.BrokenRendering || o.State == generated.Unreadable:
		return "a yes leaves it for now: " + then
	case o.Changes:
		return "a yes makes it a real file and changes its content: " + then
	}
	return "a yes makes it a real file with the content it points to, unchanged: " + then
}

// remindOwnSkills reminds the owner of own skills with uncommitted changes, which sync commits.
// Without git or what rig.ts built, or in a repo the user did not choose, there is nothing to
// remind of.
func (r *run) remindOwnSkills() {
	if r.env.NotChosen {
		return
	}
	scope, err := config.NewScope(r.env.Repo)
	if err != nil {
		return
	}
	uncommitted, err := git.Repo{Dir: r.env.Repo}.Status(r.ctx)
	if err != nil || len(uncommitted) == 0 {
		return
	}
	committed, err := git.Repo{Dir: r.env.Repo}.FoldersWith(r.ctx, git.Head(r.ctx, r.env.Repo), config.SkillFile, scope.Dirs)
	if err != nil {
		return
	}
	scope.AddSkills(committed)
	own := map[string]bool{}
	for _, c := range uncommitted {
		if scope.Own(c.Path) {
			skill, _ := scope.SkillOf(c.Path)
			own[skill.Name] = true
		}
	}
	if len(own) > 0 {
		r.print(Info, "skills", fmt.Sprintf("%d own skills not committed; aqt-rig sync commits them", len(own)))
	}
}

func would(dryRun bool, planned, done string) string {
	if dryRun {
		return planned
	}
	return done
}
