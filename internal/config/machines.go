package config

import (
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// MachinesFile assigns profiles to machines by id. Go reads it in every repo format; it is part
// of neither rig.ts nor the lock file.
const MachinesFile = "machines.yaml"

// ErrUnknownProfile is a profile a machine should use that the repo does not declare.
var ErrUnknownProfile = errors.New("unknown profile")

var machineID = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

func validID(id string) bool {
	return machineID.MatchString(id)
}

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

type assignment struct {
	id, profile string
	line        int
}

func readAssignments(repo string, list *Errors) []assignment {
	path := filepath.Join(repo, MachinesFile)
	if !isFile(path) {
		return nil
	}
	top, p := readFile(path, list)
	var found []assignment
	for _, e := range p.pairs(top) {
		profile, ok := p.in(e.key).text(e.value)
		switch {
		case !validID(e.key):
			p.add(e.keyNode, "%s is not a machine id: 1 to 64 letters, digits, dots, dashes or underscores", e.key)
		case ok:
			found = append(found, assignment{id: e.key, profile: profile, line: e.keyNode.Line})
		}
	}
	return found
}

// checkMachinesFile adds the problems of machines.yaml, and its entries that name a profile the
// repo does not declare when the profiles could be read.
func checkMachinesFile(repo string, profiles Profiles, profilesRead bool, list *Errors) {
	assignments := readAssignments(repo, list)
	if profilesRead {
		checkAssignments(repo, assignments, profiles, list)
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
// rig.yaml's default for os. An assigned profile the repo does not declare is an error that
// wraps ErrUnknownProfile, never a reason to fall back.
func ChooseProfile(machine Machine, repo string, os OS) (Choice, error) {
	if machine.ID != "" {
		var list Errors
		assignments := readAssignments(repo, &list)
		if len(list) > 0 {
			return Choice{}, list
		}
		if i := slices.IndexFunc(assignments, func(a assignment) bool { return a.id == machine.ID }); i >= 0 {
			profiles, err := LoadProfiles(repo)
			if err != nil {
				return Choice{}, err
			}
			checkAssignments(repo, assignments[i:i+1], profiles, &list)
			if len(list) > 0 {
				return Choice{}, list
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
