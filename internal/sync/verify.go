package sync

import (
	"fmt"
	"os"
	"slices"

	"github.com/Aquitano/aqt-rig/internal/apply"
	"github.com/Aquitano/aqt-rig/internal/command"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/git"
	"github.com/Aquitano/aqt-rig/internal/names"
	"github.com/Aquitano/aqt-rig/internal/state"
)

// verify stops the update from head to target, when machine.yaml names signers, unless every
// file outside skill folders that it changes is as a trusted key signed it. That holds when
// target has the same files outside skill folders as head, or when upstream has the same ones as
// each newest incoming commit a trusted key signed. Only the newest count, so an unsigned commit
// cannot bring back the config of a signed commit that a later signed commit replaced.
func (r *run) verify(head, upstream, target string) error {
	signers := r.env.Apply.Machine.Signers
	if signers == "" {
		return nil
	}
	keygen, err := r.canVerify(signers)
	if err != nil {
		return err
	}
	incoming, err := r.repo.Incoming(r.ctx, head, upstream, signers, keygen)
	if err != nil {
		return err
	}
	newest := newestSigned(incoming)
	scope, err := ScopeAt(r.ctx, r.repo, r.rig, append([]string{head, upstream}, newest...)...)
	if err != nil {
		return err
	}
	changed, err := r.configChanges(scope, head, target)
	if err != nil || len(changed) == 0 {
		return err
	}
	trusted := len(newest) > 0
	for _, signed := range newest {
		differ, err := r.configChanges(scope, signed, upstream)
		if err != nil {
			return err
		}
		trusted = trusted && len(differ) == 0
	}
	if trusted {
		return nil
	}
	return r.unverified(scope, incoming, upstream, changed)
}

// canVerify fails closed: without a readable signers file, a git that checks SSH signatures and
// ssh-keygen, sync takes in nothing. It returns the ssh-keygen to check with.
func (r *run) canVerify(signers string) (string, error) {
	if _, err := os.ReadFile(signers); err != nil {
		return "", r.blockUnverified(fmt.Sprintf("the allowed signers file machine.yaml names cannot be read: %v; sync takes in no commits until it can check their signatures", err))
	}
	ok, version, err := r.repo.ChecksSSHSignatures(r.ctx)
	switch {
	case err != nil:
		return "", err
	case !ok:
		return "", r.blockUnverified(version + " cannot check SSH signatures, which needs git 2.34 or later; sync takes in no commits until it can check their signatures")
	}
	keygen, found := command.Find("ssh-keygen", command.ToolPath(r.env.Apply.Home, r.env.Apply.Getenv), r.env.Apply.Getenv)
	if !found {
		return "", r.blockUnverified("ssh-keygen is not on the tool path; sync takes in no commits until it can check their signatures")
	}
	return keygen, nil
}

// newestSigned lists the signed incoming commits that no other signed incoming commit descends
// from. incoming lists each commit before its parents.
func newestSigned(incoming []git.Incoming) []string {
	below := map[string]bool{}
	var newest []string
	for _, c := range incoming {
		if c.Signed && !below[c.Hash] {
			newest = append(newest, c.Hash)
		}
		if c.Signed || below[c.Hash] {
			for _, parent := range c.Parents {
				below[parent] = true
			}
		}
	}
	return newest
}

// configChanges lists the files outside skill folders, own or copied, that differ between two
// commits or trees. Unlike for the push, a file marked sync: true counts as config: it lives in
// the home folder, where a program may read it as code.
func (r *run) configChanges(scope config.Scope, from, to string) ([]string, error) {
	changed, err := r.repo.ChangedPaths(r.ctx, from, to)
	return slices.DeleteFunc(changed, func(path string) bool {
		_, skill := scope.SkillOf(path)
		return skill
	}), err
}

// unverified stops the run, naming the oldest incoming commit that is not signed and changes
// config that none of its parents has, or else upstream.
func (r *run) unverified(scope config.Scope, incoming []git.Incoming, upstream string, changed []string) error {
	signers := r.env.Apply.Machine.Signers
	for _, c := range slices.Backward(incoming) {
		if c.Signed {
			continue
		}
		files, err := r.introduced(scope, c)
		if err != nil {
			return err
		}
		if len(files) > 0 {
			return r.blockUnverified(fmt.Sprintf("%s %q changes %s, and no key in %s signed it; %s", short(c.Hash), c.Subject, names.List(files), signers, remedy), files...)
		}
	}
	return r.blockUnverified(fmt.Sprintf("%s holds config that the newest commits a key in %s signed do not hold; %s", short(upstream), signers, remedy), changed...)
}

const remedy = "sync takes it in once a commit a trusted key signed holds the same config, such as an empty one signed on top, or take it in yourself with git pull"

// introduced lists the files outside skill folders in which c differs from each of its
// parents, so a merge that keeps one side's config introduces nothing.
func (r *run) introduced(scope config.Scope, c git.Incoming) ([]string, error) {
	var first []string
	for i, parent := range c.Parents {
		files, err := r.configChanges(scope, parent, c.Hash)
		if err != nil || len(files) == 0 {
			return nil, err
		}
		if i == 0 {
			first = files
		}
	}
	return first, nil
}

func (r *run) blockUnverified(message string, files ...string) error {
	r.print(apply.Fail, "blocked", message)
	return stop(state.SyncBlocked, state.ReasonUnverified, message, files...)
}

func short(hash string) string {
	return hash[:min(len(hash), 12)]
}
