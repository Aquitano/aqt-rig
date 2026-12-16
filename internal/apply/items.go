package apply

import (
	"slices"

	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/engine"
	"github.com/Aquitano/aqt-rig/internal/generated"
	"github.com/Aquitano/aqt-rig/internal/links"
	"github.com/Aquitano/aqt-rig/internal/steps"
)

// Item is what a run decided for one file, link, skill link, step or clean call: the action it
// takes, or would take in a dry run, and why when that is not a plain write. It names paths, keys
// and value names, never a value.
type Item struct {
	Kind ItemKind `json:"kind"`
	// Target is the path as rig.ts writes it, such as ~/.gitconfig, or the name of a step.
	Target string `json:"target"`
	// Path is the absolute path of a file, link or skill link.
	Path string `json:"path,omitempty"`
	// Agent is the agent whose skills folder holds a skill link.
	Agent string `json:"agent,omitempty"`
	// Folders are the folders a clean call names, as rig.ts writes them.
	Folders []string `json:"folders,omitempty"`
	Action  Action   `json:"action"`
	Reason  Reason   `json:"reason,omitempty"`
	// Missing names the values the target waits for.
	Missing []string `json:"missing,omitempty"`
	// Keys are the leaves of a file written key by key, or its whole content with an empty path,
	// that are not quietly in step.
	Keys []Key `json:"keys,omitempty"`
}

// Key is what the rule decided for one address of a file.
type Key struct {
	Path     string     `json:"path"`
	Segments []string   `json:"segments,omitempty"`
	Outcome  KeyOutcome `json:"outcome"`
	// Reason is why a key the plan no longer declares is given back, or reset for a write that
	// puts the declared value back over an app's change.
	Reason Reason `json:"reason,omitempty"`
}

type ItemKind string

const (
	KindFile  ItemKind = "file"
	KindLink  ItemKind = "link"
	KindSkill ItemKind = "skill"
	// KindSkillsFolder is a skills folder as a whole, which fails before any of its skill links.
	KindSkillsFolder ItemKind = "skills-folder"
	KindStep         ItemKind = "step"
	KindClean        ItemKind = "clean"
)

// Action is what a run does, or would do, with one target.
type Action string

const (
	ActionNone     Action = "none"
	ActionCreate   Action = "create"
	ActionUpdate   Action = "update"
	ActionKeep     Action = "keep"
	ActionGiveBack Action = "give-back"
	ActionRemove   Action = "remove"
	ActionForget   Action = "forget"
	ActionRun      Action = "run"
	ActionUndo     Action = "undo"
	ActionSkip     Action = "skip"
	ActionWait     Action = "wait"
	ActionFail     Action = "fail"
)

// Reason is why a run keeps, skips, waits for, gives back, removes or fails at a target.
type Reason string

const (
	ReasonChangedOutside   Reason = "changed-outside"
	ReasonReset            Reason = "reset"
	ReasonConflict         Reason = "conflict"
	ReasonOwnValue         Reason = "own-value"
	ReasonBlocked          Reason = "blocked"
	ReasonInTheWay         Reason = "in-the-way"
	ReasonOverwrite        Reason = "overwrite"
	ReasonWaitsForValues   Reason = "waits-for-values"
	ReasonConditionFalse   Reason = "condition-false"
	ReasonExposesValue     Reason = "exposes-value"
	ReasonCheckFailed      Reason = "check-failed"
	ReasonCheckNotRun      Reason = "check-not-run"
	ReasonUndoByHand       Reason = "undo-by-hand"
	ReasonWaitsForTerminal Reason = "waits-for-terminal"
	ReasonSourceMissing    Reason = "source-missing"
	ReasonCannotRender     Reason = "cannot-render"
	ReasonUnreadable       Reason = "unreadable"
	ReasonRaced            Reason = "raced"
	ReasonNotApplied       Reason = "not-applied"
	ReasonLineGone         Reason = "line-gone"
	ReasonOtherProfile     Reason = "other-profile"
	ReasonNotDeclared      Reason = "not-declared"
	ReasonDeadLink         Reason = "dead-link"
	ReasonOutsideHome      Reason = "outside-home"
	ReasonKindUnsettled    Reason = "kind-unsettled"
	ReasonCommandMissing   Reason = "command-missing"
	ReasonFolderIsLink     Reason = "folder-is-link"
	ReasonError            Reason = "error"
)

// KeyOutcome is what the rule decided for one address of a file, as diff --json's then_code also
// names it.
type KeyOutcome string

const (
	KeyWrote          KeyOutcome = "wrote"
	KeyFound          KeyOutcome = "found"
	KeySettled        KeyOutcome = "settled"
	KeyGaveBack       KeyOutcome = "gave-back"
	KeyReleased       KeyOutcome = "released"
	KeyOwnValue       KeyOutcome = "own-value"
	KeyChangedOutside KeyOutcome = "changed-outside"
	KeyConflict       KeyOutcome = "conflict"
	KeyChangedSince   KeyOutcome = "changed-since"
	KeyFailed         KeyOutcome = "failed"
	KeyRaced          KeyOutcome = "raced"
	KeyBlocked        KeyOutcome = "blocked"
)

// Gap is a part of the run that was not evaluated, so its items do not say all a run would do.
type Gap string

const (
	// GapValuesUnread: Varlock did not run or gave no values, so what waits for values may not.
	GapValuesUnread Gap = "values-unread"
	// GapChecksNotRun: a step's check did not run in a repo the user did not choose.
	GapChecksNotRun Gap = "checks-not-run"
	// GapHeldBack: an unattended run held back and linked skills only.
	GapHeldBack      Gap = "held-back"
	GapRecordsUnread Gap = "records-unread"
	// GapSkillsUnread: the skills of the profile could not be read.
	GapSkillsUnread Gap = "skills-unread"
	// GapStopped: the run stopped with an error before it finished.
	GapStopped Gap = "stopped"
)

// KeyOutcomeOf names what the rule decided for an address, which blocked overrides.
func KeyOutcomeOf(outcome engine.Outcome, blocked bool) KeyOutcome {
	if blocked {
		return KeyBlocked
	}
	switch outcome {
	case engine.Wrote:
		return KeyWrote
	case engine.FoundAsDeclared:
		return KeyFound
	case engine.Settled:
		return KeySettled
	case engine.GaveBack:
		return KeyGaveBack
	case engine.Released:
		return KeyReleased
	case engine.InTheWay:
		return KeyOwnValue
	case engine.ChangedOutside:
		return KeyChangedOutside
	case engine.Conflict:
		return KeyConflict
	case engine.ChangedSince:
		return KeyChangedSince
	case engine.Failed:
		return KeyFailed
	case engine.Raced:
		return KeyRaced
	}
	return KeyFailed
}

func reasonOfWhy(why generated.Why) Reason {
	switch why {
	case generated.LineGone:
		return ReasonLineGone
	case generated.WhenFalse:
		return ReasonConditionFalse
	case generated.OtherProfile:
		return ReasonOtherProfile
	}
	return ""
}

func (r *run) item(item Item) {
	r.report.Items = append(r.report.Items, item)
}

func (r *run) gap(gap Gap) {
	if !slices.Contains(r.report.Incomplete, gap) {
		r.report.Incomplete = append(r.report.Incomplete, gap)
	}
}

func (r *run) absolute(target string) string {
	return config.ExpandHome(target, r.env.Home)
}

// fileItem is what the outcome of one generated file says.
func (r *run) fileItem(o generated.Outcome) Item {
	item := Item{Kind: KindFile, Target: o.Target, Path: r.absolute(o.Target), Missing: o.Missing}
	item.Action, item.Reason = fileAction(o)
	if o.State == generated.KeptLeaves && (o.Written || r.opts.DryRun && o.Changes) {
		item.Action = ActionUpdate
	}
	if o.Removed || r.opts.DryRun && o.Removes {
		item.Action, item.Reason = ActionRemove, givenWhy(o)
	}
	for _, a := range o.Addresses {
		key := Key{Path: a.Path.String(), Segments: a.Path, Outcome: KeyOutcomeOf(a.Outcome, a.Blocked), Reason: reasonOfWhy(a.Why)}
		if a.Reset {
			key.Reason = ReasonReset
		}
		// A release is done only once the records without it are saved.
		if o.Err != nil && a.Outcome == engine.Released && !r.opts.DryRun {
			key.Outcome = KeyFailed
		}
		item.Keys = append(item.Keys, key)
	}
	if o.Err != nil && item.Action != ActionFail {
		item.Action, item.Reason = ActionFail, ReasonError
	}
	return item
}

func fileAction(o generated.Outcome) (Action, Reason) {
	switch o.State {
	case generated.Created:
		return ActionCreate, ""
	case generated.InStep:
		return ActionNone, ""
	case generated.Updated:
		return ActionUpdate, ""
	case generated.Overwritten:
		return ActionUpdate, ReasonOverwrite
	case generated.GaveBack:
		return ActionGiveBack, givenWhy(o)
	case generated.AppEdited:
		return ActionKeep, ReasonChangedOutside
	case generated.KeptLeaves, generated.Waiting:
		return ActionKeep, keptReason(o)
	case generated.InTheWay:
		return ActionKeep, ReasonInTheWay
	case generated.Raced:
		return ActionKeep, ReasonRaced
	case generated.NeedsValues:
		return ActionWait, ReasonWaitsForValues
	case generated.BrokenRendering:
		return ActionFail, ReasonCannotRender
	case generated.BrokenLive, generated.Unreadable:
		return ActionFail, ReasonUnreadable
	case generated.NotApplied:
		return ActionFail, ReasonNotApplied
	}
	return ActionFail, ReasonError
}

// givenWhy is the one reason a file gives back for, or none when its keys give back for several.
func givenWhy(o generated.Outcome) Reason {
	var why Reason
	for _, a := range o.Given() {
		switch next := reasonOfWhy(a.Why); {
		case why == "":
			why = next
		case why != next:
			return ""
		}
	}
	return why
}

// keptReason is the reason of the kept address that most needs a person: a conflict, then a
// value of the file's own, then a key blocked by the file's shape, then an app's change.
func keptReason(o generated.Outcome) Reason {
	reasons := map[Reason]bool{}
	for _, a := range o.Kept() {
		switch {
		case a.Blocked:
			reasons[ReasonBlocked] = true
		case a.Outcome == engine.Conflict:
			reasons[ReasonConflict] = true
		case a.Outcome == engine.InTheWay:
			reasons[ReasonOwnValue] = true
		default:
			reasons[ReasonChangedOutside] = true
		}
	}
	for _, reason := range []Reason{ReasonConflict, ReasonOwnValue, ReasonBlocked} {
		if reasons[reason] {
			return reason
		}
	}
	return ReasonChangedOutside
}

// linkItem is what became of one link or skill link.
func linkItem(kind ItemKind, result links.Result) Item {
	item := Item{Kind: kind, Target: result.Target, Path: result.Path}
	switch result.Action {
	case links.Create:
		item.Action = ActionCreate
	case links.InPlace:
		item.Action = ActionNone
	case links.Relink:
		item.Action = ActionUpdate
	case links.InTheWay:
		item.Action, item.Reason = ActionKeep, ReasonInTheWay
		if result.Replaced {
			item.Action = ActionUpdate
		}
	case links.SourceMissing:
		item.Action, item.Reason = ActionFail, ReasonSourceMissing
	case links.RemoveDead:
		item.Action, item.Reason = ActionRemove, ReasonDeadLink
	case links.RemoveStale:
		item.Action, item.Reason = ActionRemove, ReasonNotDeclared
	case links.MoveBack:
		item.Action, item.Reason = ActionGiveBack, ReasonNotDeclared
	case links.Forget:
		item.Action, item.Reason = ActionForget, ReasonNotDeclared
	}
	if result.Err != nil && item.Action != ActionFail {
		item.Action, item.Reason = ActionFail, ReasonError
	}
	return item
}

// stepItem is what became of a step whose check ran, or would have.
func stepItem(result steps.Result) Item {
	item := Item{Kind: KindStep, Target: result.Step.Name}
	switch result.Outcome {
	case steps.Present:
		item.Action = ActionNone
	case steps.Installed, steps.WouldRun:
		item.Action, item.Reason = ActionRun, ReasonCheckFailed
	case steps.Unchecked:
		item.Action, item.Reason = ActionSkip, ReasonCheckNotRun
	case steps.WaitsForTerminal:
		item.Action, item.Reason = ActionWait, ReasonWaitsForTerminal
	case steps.Failed:
		item.Action, item.Reason = ActionFail, ReasonError
	}
	return item
}

// callKind is the kind of item a call of the plan gives.
func callKind(c config.Call) ItemKind {
	switch c.Kind {
	case config.LinkCall:
		return KindLink
	case config.FileCall:
		return KindFile
	case config.StepCall:
		return KindStep
	case config.CleanCall:
		return KindClean
	}
	return KindStep
}

// callItem is an item of a call that never reached its link, file or step.
func (r *run) callItem(c config.Call, action Action, reason Reason, missing []string) {
	item := Item{Kind: callKind(c), Target: r.name(c), Folders: c.Folders, Action: action, Reason: reason, Missing: missing}
	if c.Kind != config.StepCall && c.Target != "" {
		item.Path = r.absolute(c.Target)
	}
	r.item(item)
}
