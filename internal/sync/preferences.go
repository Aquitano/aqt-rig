package sync

import (
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/Aquitano/aqt-rig/internal/apply"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/doc"
	"github.com/Aquitano/aqt-rig/internal/generated"
	"github.com/Aquitano/aqt-rig/internal/git"
	"github.com/Aquitano/aqt-rig/internal/links"
	"github.com/Aquitano/aqt-rig/internal/state"
)

func (r *run) onlyPreferences(previous string) bool {
	if previous == "" {
		return false
	}
	changed, err := r.repo.ChangedPaths(r.ctx, previous, r.target)
	if err != nil || len(changed) == 0 {
		return false
	}
	for _, name := range changed {
		hash, ok := strings.CutPrefix(name, config.PreferencesDir+"/")
		if !ok || !strings.HasSuffix(hash, ".json") {
			return false
		}
		id, err := hex.DecodeString(strings.TrimSuffix(hash, ".json"))
		if err != nil || len(id) != 32 {
			return false
		}
	}
	return true
}

func canReconcileOffline(st *state.State, checkout, head string) bool {
	last := st.Apply
	if head == "" || last == nil || last.Repo != checkout || last.Error != "" || len(last.Failed)+len(last.HeldBack) > 0 {
		return false
	}
	if head == last.Head || head == last.SettingsHead {
		return true
	}
	pending := st.PendingPreferences
	return pending != nil && pending.Repo == checkout && pending.Commit == head
}

func (r *run) offlineSettings() error {
	st, err := r.store.Load()
	if err != nil {
		return err
	}
	checkout, err := links.Real(r.repo.Dir)
	if err != nil {
		return err
	}
	r.target = git.Head(r.ctx, r.repo.Dir)
	if !canReconcileOffline(&st, checkout, r.target) {
		return nil
	}
	// The remote may still require an upgrade even when the local pin permits this run.
	remoteHold := r.result.WantedRelease
	defer func() { r.result.WantedRelease = remoteHold }()
	if err := r.holdForPinAt(r.target); err != nil {
		return err
	}
	return r.reconcile(true)
}

func (r *run) reconcile(offline bool) error {
	r.print(apply.Info, "settings", "checking JSON and TOML settings without running steps")
	return r.applyAndCapture(true, offline)
}

func (r *run) applyAndCapture(settingsOnly, offline bool) error {
	opts := apply.Options{Unattended: true, SettingsOnly: settingsOnly, DryRun: r.opts.DryRun}
	report, err := apply.Run(r.ctx, r.env.Apply, opts)
	if saved := report.Saved; saved != nil && (!settingsOnly || len(saved.Changes.Files)+len(saved.Failed)+len(saved.Waiting)+len(saved.HeldBack) > 0 || saved.Error != "") {
		withoutChanges := *saved
		withoutChanges.Changes = state.Changes{}
		if settingsOnly {
			r.result.Settings = saved
		} else {
			r.result.Apply = &withoutChanges
		}
	}
	if saved := report.Saved; err == nil && settingsOnly && !offline && saved != nil && len(saved.Failed)+len(saved.HeldBack)+len(saved.Waiting) == 0 {
		err = r.rememberSettings(saved.Head, saved.Repo)
	}
	if err != nil || len(report.Preferences) == 0 {
		return err
	}
	return r.capture(report.Preferences, r.holdReason(report, offline))
}

func (r *run) holdReason(report apply.Report, offline bool) state.PreferenceReason {
	switch {
	case offline:
		return state.PreferenceOffline
	case r.opts.NoPush:
		return state.PreferenceNoPush
	case r.result.Held > 0:
		return state.PreferenceOutgoingConfig
	case r.result.State == state.SyncPushFailed:
		return state.PreferencePushFailed
	case r.env.Apply.Machine.Signers != "":
		return state.PreferenceSigned
	case len(report.Failed)+len(report.HeldBack)+len(report.Waiting) > 0:
		return state.PreferenceIncomplete
	case slices.ContainsFunc(report.Preferences, func(e generated.Edit) bool { return e.Reason == state.PreferenceConflict }):
		return state.PreferenceConflict
	}
	return ""
}

func (r *run) capture(edits []generated.Edit, hold state.PreferenceReason) error {
	files := map[string][]byte{}
	var pending []config.Preference
	for _, edit := range edits {
		pref := edit.Preference
		reason := edit.Reason
		if reason == "" {
			reason = hold
		}
		if reason != "" {
			r.describePreference(pref, state.PreferenceKeep, reason)
			continue
		}
		name := pref.File()
		ignored, err := r.repo.Ignores(r.ctx, name)
		if err != nil {
			return err
		}
		if ignored {
			r.describePreference(pref, state.PreferenceKeep, state.PreferenceIgnored)
			continue
		}
		data, err := json.Marshal(pref)
		if err != nil || len(data) >= 65536 {
			return errors.New("cannot encode preference within 64 KiB")
		}
		files[name] = append(data, '\n')
		pending = append(pending, pref)
	}
	if len(files) == 0 {
		return nil
	}
	changes, err := r.repo.Status(r.ctx)
	if err != nil {
		return err
	}
	if len(changes) != 0 || git.Head(r.ctx, r.repo.Dir) != r.target {
		for _, pref := range pending {
			r.describePreference(pref, state.PreferenceKeep, state.PreferenceDirty)
		}
		return nil
	}
	if r.opts.DryRun {
		for _, pref := range pending {
			r.describePreference(pref, state.PreferenceWouldCapture, "")
		}
		return nil
	}
	return r.publish(files, pending)
}

func (r *run) describePreference(pref config.Preference, action state.PreferenceDecision, reason state.PreferenceReason) {
	r.result.Preferences = append(r.result.Preferences, state.PreferenceAction{Target: pref.Target, Key: pref.Key, Action: action, Reason: reason})
	text := fmt.Sprintf("%s %s: %s", pref.Target, pref.Key, action)
	if reason != "" {
		r.print(apply.Warn, "preference", text+" ("+string(reason)+")")
		return
	}
	r.print(apply.OK, "preference", text)
}

func (r *run) publish(files map[string][]byte, pending []config.Preference) error {
	commit, err := r.repo.CommitFiles(r.ctx, r.target, "chore: sync preferences", files)
	if err != nil {
		return err
	}
	checkpoint, err := r.preparePreferences(commit, pending)
	if err != nil {
		return err
	}
	// Publish exactly this child. A rejected push must leave no local config
	// commit that could hold back the next sync or cause a merge conflict.
	if !r.result.LocalOnly {
		if err := r.repo.Push(r.ctx, r.upstream.Remote, commit, r.upstream.Merge); err != nil {
			for _, pref := range pending {
				r.describePreference(pref, state.PreferenceKeep, state.PreferencePushFailed)
			}
			return stop(state.SyncPushFailed, state.ReasonPushFailed, oneLine(git.Message(err)))
		}
		r.result.Pushed++
	}
	if git.Head(r.ctx, r.repo.Dir) != r.target {
		return errors.New("checkout moved during preference capture")
	}
	if err := r.moveTo(r.target, commit); err != nil {
		return err
	}
	// The app may have changed again during the push, even back to the old base.
	// Only update the accepted revision. A second apply could overwrite that edit.
	if err := r.store.AcceptPreferences(checkpoint); err != nil {
		return err
	}
	for _, pref := range pending {
		r.describePreference(pref, state.PreferenceCaptured, "")
	}
	return nil
}

func (r *run) preparePreferences(commit string, prefs []config.Preference) (*state.PreferenceCommit, error) {
	checkout, err := links.Real(r.repo.Dir)
	if err != nil {
		return nil, err
	}
	c := &state.PreferenceCommit{Repo: checkout, Commit: commit}
	for _, pref := range prefs {
		value, err := doc.FromJSON(pref.Value)
		if err != nil {
			return nil, err
		}
		base, err := doc.MarshalTyped(value)
		if err != nil {
			return nil, err
		}
		c.Bases = append(c.Bases, state.PreferenceBase{Target: pref.Target, Key: pref.Key, Base: base})
	}
	return c, r.store.Update(func(st *state.State) { st.PendingPreferences = c })
}

// A preference-only fast-forward may be used offline after its settings have applied.
// Preserve the full apply's commit and step history.
func (r *run) rememberSettings(head, checkout string) error {
	st, err := r.store.Load()
	if err != nil {
		return err
	}
	if st.Apply == nil || head == "" || head == st.Apply.Head || head == st.Apply.SettingsHead {
		return nil
	}
	return r.store.Update(func(current *state.State) {
		if current.Apply != nil && current.Apply.Head == st.Apply.Head && current.Apply.Repo == checkout {
			current.Apply.SettingsHead = head
		}
	})
}
