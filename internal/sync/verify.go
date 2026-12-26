package sync

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/Aquitano/aqt-rig/internal/apply"
	"github.com/Aquitano/aqt-rig/internal/command"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/git"
	"github.com/Aquitano/aqt-rig/internal/names"
	"github.com/Aquitano/aqt-rig/internal/state"
)

// verify stops the update from head to target, the upstream or the tested merge's tree, when
// machine.yaml names signers, unless every file outside skill folders that it changes is in
// target as it is in each newest incoming commit a trusted key signed. Only the newest count, so
// an unsigned commit cannot bring back the config of a signed commit that a later signed commit
// replaced.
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
	newest, stray := newestSigned(incoming)
	if stray != nil {
		return r.blockUnverified(fmt.Sprintf("%s %q comes from a history that shares no commit with this checkout, and no commit a key in %s signed here merges it; %s", short(stray.Hash), stray.Subject, signers, remedy))
	}
	scope, err := r.trustedScope(head, upstream, newest)
	if err != nil {
		return err
	}
	changed, err := r.configChanges(scope, head, target)
	if err != nil || len(changed) == 0 {
		return err
	}
	if len(newest) == 0 {
		return r.unverified(scope, incoming, upstream, changed)
	}
	var unsigned []string
	for _, signed := range newest {
		differ, err := r.repo.ChangedPaths(r.ctx, signed, target)
		if err != nil {
			return err
		}
		for _, path := range changed {
			if slices.Contains(differ, path) && !slices.Contains(unsigned, path) {
				unsigned = append(unsigned, path)
			}
		}
	}
	if len(unsigned) == 0 {
		return nil
	}
	return r.unverified(scope, incoming, upstream, unsigned)
}

// trustedScope is the scope that decides which incoming files are skills. A folder is a skill
// when it holds SKILL.md in the working tree, in head or in a newest signed commit, or when it
// holds SKILL.md in upstream and is in none of them, so an unsigned commit can add a skill but
// cannot turn a folder that holds config into one.
func (r *run) trustedScope(head, upstream string, newest []string) (config.Scope, error) {
	trusted := append([]string{head}, newest...)
	scope, err := ScopeAt(r.ctx, r.repo, trusted...)
	if err != nil {
		return config.Scope{}, err
	}
	var existing []string
	for _, rev := range trusted {
		folders, err := r.repo.Folders(r.ctx, rev, scope.Dirs)
		if err != nil {
			return config.Scope{}, err
		}
		existing = append(existing, folders...)
	}
	added, err := r.repo.FoldersWith(r.ctx, upstream, config.SkillFile, scope.Dirs)
	if err != nil {
		return config.Scope{}, err
	}
	for _, folder := range added {
		if slices.Contains(existing, folder) {
			continue
		}
		info, err := os.Lstat(r.localPath(folder))
		if errors.Is(err, fs.ErrNotExist) || err == nil && r.isTrustedSkill(scope, existing, info) {
			scope.AddSkills([]string{folder})
		}
	}
	return scope, nil
}

// isTrustedSkill says whether info, a folder the working tree holds under another spelling, is
// the very directory of a skill folder a trusted revision holds. On a file system that ignores
// case, a skill renamed only in case is found under its old name.
func (r *run) isTrustedSkill(scope config.Scope, existing []string, info fs.FileInfo) bool {
	if !info.IsDir() {
		return false
	}
	return slices.ContainsFunc(existing, func(folder string) bool {
		if !scope.Skills[folder] {
			return false
		}
		old, err := os.Lstat(r.localPath(folder))
		return err == nil && old.IsDir() && os.SameFile(info, old)
	})
}

func (r *run) localPath(folder string) string {
	return filepath.Join(r.repo.Dir, filepath.FromSlash(folder))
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
// from. incoming lists each commit before its parents. The key may have signed commits of other
// repositories too, so one counts only when a chain of its parents leads to a commit the checkout
// has. stray is a commit without such a chain that no counted commit descends from: once the
// checkout had it, the signed commits that follow it in its own repository would count.
func newestSigned(incoming []git.Incoming) (newest []string, stray *git.Incoming) {
	foreign := map[string]bool{}
	for _, c := range slices.Backward(incoming) {
		foreign[c.Hash] = !slices.ContainsFunc(c.Parents, func(parent string) bool { return !foreign[parent] })
	}
	below := map[string]bool{}
	for i, c := range incoming {
		counts := c.Signed && !foreign[c.Hash]
		if counts && !below[c.Hash] {
			newest = append(newest, c.Hash)
		}
		if foreign[c.Hash] && !below[c.Hash] && stray == nil {
			stray = &incoming[i]
		}
		if counts || below[c.Hash] {
			for _, parent := range c.Parents {
				below[parent] = true
			}
		}
	}
	return newest, stray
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

// unverified stops the run, naming the oldest incoming commit that is not signed and changes one
// of the unsigned files in a way none of its parents has, or else the files alone.
func (r *run) unverified(scope config.Scope, incoming []git.Incoming, upstream string, unsigned []string) error {
	signers := r.env.Apply.Machine.Signers
	for _, c := range slices.Backward(incoming) {
		if c.Signed {
			continue
		}
		files, err := r.introduced(scope, c)
		if err != nil {
			return err
		}
		files = slices.DeleteFunc(files, func(path string) bool { return !slices.Contains(unsigned, path) })
		if len(files) > 0 {
			return r.blockUnverified(fmt.Sprintf("%s %q changes %s, and no key in %s signed it; %s", short(c.Hash), c.Subject, names.List(files), signers, remedy), files...)
		}
	}
	return r.blockUnverified(fmt.Sprintf("taking in %s would change %s to what the newest commits a key in %s signed do not hold; %s", short(upstream), names.List(unsigned), signers, remedy), unsigned...)
}

const remedy = "sync takes it in once a trusted key signs a commit that holds the config the update would give, merged with this checkout's own commits if it has any, or take it in yourself with git pull"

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
	return stop(state.SyncBlocked, state.ReasonRefused, message, files...)
}

func short(hash string) string {
	return hash[:min(len(hash), 12)]
}
