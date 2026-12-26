package config

import (
	"errors"
	"fmt"
	"iter"
	"maps"
	"path/filepath"
	"regexp"
	"slices"

	"go.yaml.in/yaml/v4"

	"github.com/Aquitano/aqt-rig/internal/command"
)

// MachinesFile assigns profiles to machines by id. Go reads it in every repo format; it is no part
// of what rig.ts builds.
const MachinesFile = "machines.yaml"

// ErrUnknownProfile is a profile a machine should use that the repo does not declare.
var ErrUnknownProfile = errors.New("unknown profile")

var machineID = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

// ProfileSource says where the profile a machine uses came from.
type ProfileSource string

const (
	ProfileAssigned   ProfileSource = "assigned"
	ProfileRemembered ProfileSource = "remembered"
	ProfileDefault    ProfileSource = "default"
	// ProfileNone is no profile, since none could be chosen.
	ProfileNone ProfileSource = ""
)

// Choice is the profile a machine uses and where it came from. It is empty when the repo has no
// default for the OS, and Load then says so. Read is what machines.yaml held for a machine with an
// id, nil when it was not there.
type Choice struct {
	Profile string
	Source  ProfileSource
	Read    map[string][]byte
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
// It also gives the bytes of the file, nil without one.
func readAssignments(repo string, list *Errors) ([]assignment, []byte) {
	path := filepath.Join(repo, MachinesFile)
	if !isFile(path) {
		return nil, nil
	}
	top, data, p := readPlain(path, list)
	return assignments(top, p), data
}

// AssignedProfiles gives the editor the same profile spellings as ChooseProfile,
// including YAML scalars such as 001 that an ordinary data import reads as numbers.
func AssignedProfiles(top *yaml.Node) iter.Seq2[int, string] {
	return func(yield func(int, string) bool) {
		var list Errors
		for _, a := range assignments(top, problems{path: MachinesFile, list: &list}) {
			if len(a.problems) == 0 && !yield(a.line, a.profile) {
				return
			}
		}
	}
}

func assignments(top *yaml.Node, p problems) []assignment {
	path := p.path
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
	assigned, _ := readAssignments(repo, list)
	for _, a := range assigned {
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
// one machine.yaml remembers, and rig.yaml's default for os. Only a machines.yaml that does not
// parse, the entry for the id and the remembered profile can stop it, since a bad entry for another
// machine is not this machine's. An assigned or remembered profile the repo does not declare is an
// error that wraps ErrUnknownProfile, never a reason to fall back.
func ChooseProfile(machine Machine, repo string, os OS) (Choice, error) {
	var read map[string][]byte
	if id := machine.ID; id != "" {
		var list Errors
		assignments, data := readAssignments(repo, &list)
		read = map[string][]byte{MachinesFile: data}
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
			return Choice{assignments[i].profile, ProfileAssigned, read}, nil
		}
	}
	if name := machine.Profile; name != "" {
		// A folder without rig.yaml, or whose profiles do not load, is left to Load.
		profiles, _ := LoadProfiles(repo)
		_, declared := profiles.Named[name]
		switch {
		case declared || !profiles.built:
			return Choice{name, ProfileRemembered, read}, nil
		case len(profiles.Named) == 0:
			return Choice{}, profiles.noDefault(os)
		}
		return Choice{}, &Error{Path: EntryFile, Cause: ErrUnknownProfile, Message: fmt.Sprintf(
			"no profile is called %s, the profile machine.yaml remembers for this machine; run aqt-rig init --repo %s --profile <name> to give this machine one of these:\n%s",
			name, command.PathArg(repo), profiles.Describe())}
	}
	profiles, err := LoadProfiles(repo)
	if err != nil {
		return Choice{}, err
	}
	if name := profiles.Default[os]; name != "" {
		return Choice{name, ProfileDefault, read}, nil
	}
	return Choice{Read: read}, nil
}
