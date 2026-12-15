package config

import (
	"maps"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

func (t tree) siblings(base, written string) []string {
	parent := path.Dir(strings.TrimSuffix(written, "/"))
	names := t.names(filepath.Join(base, filepath.FromSlash(parent)))
	for i, name := range names {
		names[i] = path.Join(parent, name)
	}
	return names
}

// missing says that a path of the repo rig.ts names does not exist, and suggests a close name
// beside it.
func (t tree) missing(repo, written string) string {
	slashed := filepath.ToSlash(written)
	return written + " does not exist" + Suggest(slashed, t.siblings(repo, slashed))
}

// Check reads rig.yaml and every profile. It returns the plan of each profile whose OS is known,
// and every problem it found.
func Check(repo string) (map[string]Plan, Errors) {
	return check(tree{repo: repo}, true)
}

// CheckCommit is Check for a folder that holds only the build's inputs of a commit, as the
// pre-push hook writes it, with files everything the commit holds. It finds link sources,
// scripts and skills in that listing, following links as a clone would, and so leaves out the
// file the folder does not hold: machines.yaml. Without skillNames it leaves out the skill names
// of only, exclude and requires, which a push that only deletes a skill leaves stale.
func CheckCommit(dir string, files []CommitFile, skillNames bool) Errors {
	_, list := check(listedTree(dir, files), skillNames)
	return list
}

func check(files tree, skillNames bool) (map[string]Plan, Errors) {
	repo := files.repo
	var list Errors
	profiles := readProfiles(repo, files, &list)
	switch {
	case !HasRig(repo):
		list = append(list, &Error{Path: filepath.Join(repo, rigFile), Message: "does not exist, and every config repository has one at its root"})
	case len(profiles.Named) == 0 && profiles.built:
		list = append(list, &Error{Path: filepath.Join(repo, EntryFile), Message: "declares no profile; add one under profiles in " + EntryFile})
	}
	plans := map[string]Plan{}
	for _, name := range slices.Sorted(maps.Keys(profiles.Named)) {
		profile := profiles.Named[name]
		checkCalls(files, profile, &list)
		checkSources(files, profile, &list)
		if profile.OS != "" {
			plan := planOf(repo, name, profile, profiles.files)
			if problem := plan.loadPreferences(files); problem != nil {
				problem.Path = filepath.Join(repo, filepath.FromSlash(problem.Path))
				list = append(list, problem)
			}
			plans[name] = plan
		}
	}
	checkMarks(repo, profiles, &list)
	checkSkills(files, profiles, plans, &list)
	if skillNames {
		checkSkillNames(files, profiles, &list)
	}
	checkMachinesFile(repo, profiles, profiles.built, &list)
	return plans, list.InRepo(repo)
}
