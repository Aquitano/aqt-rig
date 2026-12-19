package sync

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/Aquitano/aqt-rig/internal/apply"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/generated"
	"github.com/Aquitano/aqt-rig/internal/git"
	"github.com/Aquitano/aqt-rig/internal/names"
	"github.com/Aquitano/aqt-rig/internal/state"
)

// share is the last step: it commits each value an app changed at a key sync() wraps to the
// key's file in preferences/, all in one commit, and pushes that commit before the checkout moves
// to it, so a refused push leaves nothing behind and the next run tries again. A key the repo
// changed too keeps the app's value on this machine. A run that fails before the values are
// published records none of them as shared.
func (r *run) share() (err error) {
	report := cmp.Or(r.result.Report, r.result.Settings)
	if report == nil || len(report.AppChanged) == 0 {
		return nil
	}
	files, shared, err := r.sharedFiles(report.AppChanged)
	if err != nil || len(shared) == 0 {
		return err
	}
	if r.opts.DryRun {
		r.print(apply.OK, "shared", "would share "+names.List(shared))
		return nil
	}
	published := false
	defer func() {
		if err != nil && !published {
			r.result.Shared = slices.DeleteFunc(r.result.Shared, func(s state.SharedSetting) bool { return s.State == state.Shared })
		}
	}()
	message := fmt.Sprintf("chore(settings): sync %s from %s", names.List(shared), r.env.Machine)
	commit, err := r.shareCommit(message, files)
	if err != nil || commit == "" {
		return err
	}
	if !r.result.LocalOnly {
		if err := r.repo.Push(r.ctx, r.upstream.Remote, commit, r.upstream.Merge); err != nil {
			r.sharePushFailed(oneLine(git.Message(err)))
			return nil
		}
		published = true
	}
	if err := r.moveTo(r.target, commit); err != nil {
		return err
	}
	published = true
	r.target = commit
	r.print(apply.OK, "shared", "shared "+names.List(shared))
	// The records still hold the value from before the app's change, so a second change before
	// the next run would read as a conflict until they hold the shared one.
	after, err := apply.Run(r.ctx, r.env.Apply, apply.Options{Unattended: true, SettingsOnly: true})
	r.result.AfterShare = &after
	return err
}

// shareCommit makes the commit of files, signed as git config says. It holds the values and
// returns no commit when the timer would sign where a program could ask for a passphrase or the
// key needs one, or when the signature fails, since the values never go out unsigned instead.
func (r *run) shareCommit(message string, files map[string][]byte) (string, error) {
	var commit string
	format, err := r.repo.SigningFormat(r.ctx)
	quiet := false
	if err == nil && format != "" && r.opts.Scheduled {
		quiet, err = r.repo.SignsWithoutPrompt(r.ctx, format)
	}
	switch {
	case err != nil:
		err = fmt.Errorf("%w: read the signing config: %w", git.ErrNotSigned, err)
	case format != "" && r.opts.Scheduled && !quiet:
		r.holdShared(state.HeldForSigningByHand)
		r.print(apply.Info, "shared", "not shared, "+HeldText(state.HeldForSigningByHand))
		return "", nil
	default:
		commit, err = r.repo.CommitFiles(r.ctx, r.target, message, files, r.sign(format))
		if errors.Is(err, git.ErrNotSigned) && r.opts.Scheduled {
			r.holdShared(state.HeldForSigningByHand)
			r.print(apply.Info, "shared", "not shared, "+HeldText(state.HeldForSigningByHand)+": "+oneLine(git.Message(err)))
			return "", nil
		}
	}
	if errors.Is(err, git.ErrNotSigned) {
		r.holdShared(state.HeldBySigning)
		r.print(apply.Warn, "shared", "not shared, "+HeldText(state.HeldBySigning)+"; retried next run: "+oneLine(git.Message(err)))
		return "", nil
	}
	return commit, err
}

// sign is how the run signs a share commit in format, which is "" when git config does not sign.
func (r *run) sign(format string) git.Sign {
	switch {
	case format == "":
		return git.Unsigned
	case r.opts.Terminal && !r.opts.Scheduled:
		return git.SignAtTerminal
	default:
		return git.SignQuietly
	}
}

// sharedFiles records what the run does with each key an app changed, and returns the content of
// the files of the keys it shares, by path, with their names.
func (r *run) sharedFiles(changes []generated.AppChanged) (map[string][]byte, []string, error) {
	held := r.sharingHeld()
	files := map[string][]byte{}
	var shared, kept []string
	for _, changed := range changes {
		setting := state.SharedSetting{File: changed.Target, Key: changed.Path.String(), State: state.Shared}
		name := setting.Key + " in " + setting.File
		switch {
		case changed.Conflict:
			setting.State = state.SharedConflict
			kept = append(kept, name)
		case !changed.Allowed:
			setting.State, setting.Reason = state.SharedHeld, state.HeldNotAllowed
			r.print(apply.Warn, "shared", name+": not shared, the app's value is not one sync() allows there")
		case held != "":
			setting.State, setting.Reason = state.SharedHeld, held
		default:
			value, err := json.Marshal(changed.Value)
			if err != nil {
				return nil, nil, err
			}
			data, err := config.Preference{Target: changed.Target, Key: changed.Path, Value: value}.Encode()
			if err != nil {
				setting.State, setting.Reason = state.SharedHeld, state.HeldNotAllowed
				r.print(apply.Warn, "shared", name+": not shared, its file "+err.Error())
				break
			}
			files[config.PreferenceFile(changed.Target, changed.Path)] = data
			shared = append(shared, name)
		}
		r.result.Shared = append(r.result.Shared, setting)
	}
	if len(kept) > 0 {
		r.print(apply.Warn, "shared", names.List(kept)+": kept here, the repo's value changed too")
	}
	if held != "" && len(r.result.Shared) > len(kept) {
		r.print(apply.Info, "shared", "nothing shared: "+HeldText(held))
	}
	return files, shared, nil
}

// sharePushFailed holds the values the push of the share commit would have shared.
func (r *run) sharePushFailed(message string) {
	r.result.State = state.SyncPushFailed
	r.result.Reason = &state.Reason{Code: state.ReasonPushFailed, Message: message}
	r.holdShared(state.HeldByPush)
	r.print(apply.Fail, "shared", "push failed, retried next run: "+message)
}

// holdShared holds, for reason, the values this run was about to share.
func (r *run) holdShared(reason state.HeldReason) {
	for i := range r.result.Shared {
		if r.result.Shared[i].State == state.Shared {
			r.result.Shared[i].State, r.result.Shared[i].Reason = state.SharedHeld, reason
		}
	}
}

// sharingHeld says why this run shares nothing, or "" when it may: a shared value goes out only
// after every config commit of this machine, which sync does not push.
func (r *run) sharingHeld() state.HeldReason {
	switch {
	case r.target == "":
		return state.HeldNoCommit
	case r.result.Held > 0:
		return state.HeldByUnpushed
	case r.result.LocalOnly:
		return ""
	case r.opts.NoPush:
		return state.HeldByNoPush
	case r.result.State == state.SyncPushFailed:
		return state.HeldByPush
	}
	return ""
}

// HeldText says for people why sync did not share a value an app changed.
func HeldText(reason state.HeldReason) string {
	switch reason {
	case state.HeldByUnpushed:
		return "this machine has config commits that sync does not push, and a shared value goes out after them"
	case state.HeldByNoPush:
		return "--no-push"
	case state.HeldByPush:
		return "the push failed"
	case state.HeldNoCommit:
		return "the repo has no commit yet"
	case state.HeldNotAllowed:
		return "the app's value is not one sync() allows"
	case state.HeldBySigning:
		return "git could not sign the commit, which commit.gpgSign asks for"
	case state.HeldForSigningByHand:
		return "the timer signs only with an SSH key file that needs no passphrase or agent; a sync you start at a terminal signs it"
	}
	return string(reason)
}
