package config

import (
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v4"
)

// MachinesFile assigns profiles to machines by id. Go reads it in every repo format; it is part
// of neither rig.ts nor the lock file.
const MachinesFile = "machines.yaml"

// ErrUnknownProfile is a profile a machine should use that the repo does not declare.
var ErrUnknownProfile = errors.New("unknown profile")

var machineID = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

// ProfileSource says where the profile a machine uses came from.
type ProfileSource string

const (
	ProfileAssigned   ProfileSource = "assigned"
	ProfileRemembered ProfileSource = "remembered"
	ProfileLegacy     ProfileSource = "legacy"
	ProfileDefault    ProfileSource = "default"
	// ProfileNone is no profile, since none could be chosen.
	ProfileNone ProfileSource = ""
)

// Choice is the profile a machine uses and where it came from. It is empty when the repo has no
// default for the OS, and Load then says so.
type Choice struct {
	Profile string
	Source  ProfileSource
}

// assignment is one entry of machines.yaml. Its problems stop only the machine it names.
type assignment struct {
	id, profile string
	line        int
	problems    Errors
}

// readAssignments reads machines.yaml entry by entry, as written: it takes no anchors or merge
// keys, so an alias or a << is a problem of the entry that holds it. A file that cannot be read
// or parsed is a problem in list, which stops every machine; an entry keeps its own problems.
func readAssignments(repo string, list *Errors) []assignment {
	path := filepath.Join(repo, MachinesFile)
	if !isFile(path) {
		return nil
	}
	top, p := readPlain(path, list)
	seen := map[string]int{}
	var found []assignment
	for _, e := range p.pairs(top) {
		if e.keyNode.Kind != yaml.ScalarNode || e.keyNode.Anchor != "" {
			a := assignment{line: e.keyNode.Line}
			problems{path: path, list: &a.problems}.add(e.keyNode, "%s: an entry is a machine id and a profile, with no anchor or alias", e.key)
			found = append(found, a)
			continue
		}
		if i, ok := seen[e.key]; ok {
			first := &found[i]
			problems{path: path, list: &first.problems}.add(e.keyNode, "%s is assigned again; line %d assigns it too", e.key, first.line)
			continue
		}
		a := assignment{id: e.key, line: e.keyNode.Line}
		own := problems{path: path, list: &a.problems}
		if err := CheckID(e.key); err != nil {
			own.add(e.keyNode, "%v", err)
		}
		if e.value.Anchor != "" {
			own.add(e.keyNode, "%s: an entry is a machine id and a profile, with no anchor or alias", e.key)
		} else if a.profile, _ = own.in(e.key).text(e.value); a.profile == "" && len(a.problems) == 0 {
			own.in(e.key).add(e.keyNode, "names no profile")
		}
		seen[e.key] = len(found)
		found = append(found, a)
	}
	return found
}

// checkMachinesFile adds the problems of machines.yaml, and its entries that name a profile the
// repo does not declare when the profiles could be read.
func checkMachinesFile(repo string, profiles Profiles, profilesRead bool, list *Errors) {
	var valid []assignment
	for _, a := range readAssignments(repo, list) {
		*list = append(*list, a.problems...)
		if len(a.problems) == 0 {
			valid = append(valid, a)
		}
	}
	if profilesRead {
		checkAssignments(repo, valid, profiles, list)
	}
}

// checkAssignments adds an entry of machines.yaml that names a profile the repo does not declare.
func checkAssignments(repo string, assignments []assignment, profiles Profiles, list *Errors) {
	names := slices.Sorted(maps.Keys(profiles.Named))
	for _, a := range assignments {
		if _, ok := profiles.Named[a.profile]; !ok {
			*list = append(*list, &Error{
				Path: filepath.Join(repo, MachinesFile), Line: a.line, Cause: ErrUnknownProfile,
				Message: fmt.Sprintf("%s: no profile is called %s%s", a.id, a.profile, Suggest(a.profile, names)),
			})
		}
	}
}

// ChooseProfile picks, first match wins: the profile machines.yaml assigns the machine's id, the
// one machine.yaml remembers, the one the Python installer remembered in profile.local, and
// rig.yaml's default for os. Only a machines.yaml that does not parse and the entry for the id can
// stop it, since a bad entry for another machine is not this machine's. An assigned profile the
// repo does not declare is an error that wraps ErrUnknownProfile, never a reason to fall back.
func ChooseProfile(machine Machine, repo string, os OS) (Choice, error) {
	if id := machine.ID; id != "" {
		var list Errors
		assignments := readAssignments(repo, &list)
		if len(list) > 0 {
			return Choice{}, list.InRepo(repo)
		}
		if i := slices.IndexFunc(assignments, func(a assignment) bool { return a.id == id }); i >= 0 {
			if problems := assignments[i].problems; len(problems) > 0 {
				return Choice{}, problems.InRepo(repo)
			}
			profiles, err := LoadProfiles(repo)
			if err != nil {
				return Choice{}, err
			}
			checkAssignments(repo, assignments[i:i+1], profiles, &list)
			if len(list) > 0 {
				return Choice{}, list.InRepo(repo)
			}
			return Choice{assignments[i].profile, ProfileAssigned}, nil
		}
	}
	if machine.Profile != "" {
		return Choice{machine.Profile, ProfileRemembered}, nil
	}
	data, err := readIfExists(filepath.Join(repo, "profile.local"))
	if err != nil {
		return Choice{}, err
	}
	if remembered := strings.TrimSpace(data); remembered != "" {
		return Choice{remembered, ProfileLegacy}, nil
	}
	profiles, err := LoadProfiles(repo)
	if err != nil {
		return Choice{}, err
	}
	if name := profiles.Default[os]; name != "" {
		return Choice{name, ProfileDefault}, nil
	}
	return Choice{}, nil
}
