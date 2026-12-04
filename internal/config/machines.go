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

// readAssignments reads machines.yaml entry by entry. A file that cannot be read or parsed is a
// problem in list, which stops every machine; an entry keeps its own problems.
func readAssignments(repo string, list *Errors) []assignment {
	path := filepath.Join(repo, MachinesFile)
	if !isFile(path) {
		return nil
	}
	top, p := readFile(path, list)
	repeated := repeatedKeys(path)
	var found []assignment
	for _, e := range p.pairs(top) {
		a := assignment{id: e.key, line: e.keyNode.Line}
		own := problems{path: path, list: &a.problems}
		if err := CheckID(e.key); err != nil {
			own.add(e.keyNode, "%v", err)
		}
		if first, ok := repeated[e.key]; ok {
			own.add(e.keyNode, "%s is assigned again; line %d assigns it too", e.key, first)
		}
		profile, ok := own.in(e.key).text(e.value)
		if !ok && len(a.problems) == 0 {
			continue
		}
		a.profile = profile
		found = append(found, a)
	}
	return found
}

// repeatedKeys maps each key the top of a YAML file writes more than once to the line that writes
// it first. readFile keeps only the last of them.
func repeatedKeys(path string) map[string]int {
	data, err := readSource(path)
	var doc yaml.Node
	if err != nil || yaml.Unmarshal(data, &doc) != nil || len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return nil
	}
	first, repeated := map[string]int{}, map[string]int{}
	top := doc.Content[0]
	for i := 0; i+1 < len(top.Content); i += 2 {
		key := top.Content[i]
		if line, ok := first[key.Value]; ok {
			repeated[key.Value] = line
		} else {
			first[key.Value] = key.Line
		}
	}
	return repeated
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

// ChooseProfile picks, first match wins: the profile machines.yaml assigns id, the one
// machine.yaml remembers, the one the Python installer remembered in profile.local, and
// rig.yaml's default for os. Only a machines.yaml that does not parse and the entry for id can
// stop it, since a bad entry for another machine is not this machine's. An assigned profile the
// repo does not declare is an error that wraps ErrUnknownProfile, never a reason to fall back.
func ChooseProfile(machine Machine, id, repo string, os OS) (Choice, error) {
	if id != "" {
		var list Errors
		assignments := readAssignments(repo, &list)
		if len(list) > 0 {
			return Choice{}, list
		}
		if i := slices.IndexFunc(assignments, func(a assignment) bool { return a.id == id }); i >= 0 {
			if problems := assignments[i].problems; len(problems) > 0 {
				return Choice{}, problems
			}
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
