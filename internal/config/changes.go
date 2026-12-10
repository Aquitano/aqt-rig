package config

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// CallChangeKind says how a call of a profile differs between two builds of rig.ts.
type CallChangeKind string

const (
	CallAdded   CallChangeKind = "added"
	CallChanged CallChangeKind = "changed"
	CallRemoved CallChangeKind = "removed"
)

// CallChange is a call that one build of rig.ts makes and the other does not, or makes otherwise.
// Call describes it as the later build makes it, or as the earlier one did for a removed call, and
// Was as the earlier one did for a changed call.
type CallChange struct {
	Change CallChangeKind `json:"change"`
	Call   string         `json:"call"`
	Was    string         `json:"was,omitempty"`
}

// ProfileChanges are the calls of one profile that differ between two builds of rig.ts.
type ProfileChanges struct {
	Profile string       `json:"profile"`
	Calls   []CallChange `json:"calls"`
}

// PlanChanges compares the plans two builds of rig.ts gave, profile by profile, by what each call
// does: where a call is made in the TypeScript is not part of it. It runs nothing.
func PlanChanges(before, after Built) ([]ProfileChanges, error) {
	was, err := describedCalls(before)
	if err != nil {
		return nil, err
	}
	is, err := describedCalls(after)
	if err != nil {
		return nil, err
	}
	profiles := slices.Concat(slices.Collect(maps.Keys(was)), slices.Collect(maps.Keys(is)))
	slices.Sort(profiles)
	var changes []ProfileChanges
	for _, profile := range slices.Compact(profiles) {
		var calls []CallChange
		for _, key := range slices.Sorted(maps.Keys(is[profile])) {
			old, found := was[profile][key]
			switch {
			case !found:
				calls = append(calls, CallChange{Change: CallAdded, Call: is[profile][key]})
			case old != is[profile][key]:
				calls = append(calls, CallChange{Change: CallChanged, Call: is[profile][key], Was: old})
			}
		}
		for _, key := range slices.Sorted(maps.Keys(was[profile])) {
			if _, kept := is[profile][key]; !kept {
				calls = append(calls, CallChange{Change: CallRemoved, Call: was[profile][key]})
			}
		}
		if len(calls) > 0 {
			changes = append(changes, ProfileChanges{Profile: profile, Calls: calls})
		}
	}
	return changes, nil
}

// describedCalls describes each call of each profile a build gave, keyed by what it names and
// how many calls before it in the profile name the same, since one file takes several parts.
func describedCalls(b Built) (map[string]map[string]string, error) {
	var raw rawPlan
	if err := json.Unmarshal(b.Plan, &raw); err != nil {
		return nil, fmt.Errorf("read what rig.ts built: %w", err)
	}
	profiles := map[string]map[string]string{}
	for name, profile := range raw.Profiles {
		calls := map[string]string{}
		seen := map[string]int{}
		for _, rc := range profile.Calls {
			c, err := rc.call()
			if err != nil {
				return nil, fmt.Errorf("profile %s: %w", name, err)
			}
			what := c.What()
			calls[fmt.Sprintf("%s#%d", what, seen[what])] = c.Describe()
			seen[what]++
		}
		for _, s := range profile.Skills {
			what := "skills " + s.Dir
			options, err := json.Marshal(s.Options)
			if err != nil {
				return nil, fmt.Errorf("profile %s: %s: %w", name, what, err)
			}
			calls[fmt.Sprintf("%s#%d", what, seen[what])] = what + ": " + string(options)
			seen[what]++
		}
		profiles[name] = calls
	}
	return profiles, nil
}

// Describe is the call as one line, with everything it does: its target and source, the content
// of a file part, a step's check and commands as written, and the conditions it holds under.
func (c Call) Describe() string {
	var text string
	switch c.Kind {
	case LinkCall:
		text = "link " + c.Target + " to " + c.Source
		if c.Sync {
			text += ", sync: true"
		}
	case FileCall:
		text = fmt.Sprintf("file %s, %s: %s", c.Target, c.Format, c.Doc)
	case StepCall:
		parts := []string{"check " + c.Check.describe(), "run " + c.Run.describe()}
		if c.Undo != nil {
			parts = append(parts, "undo "+c.Undo.describe())
		}
		for _, name := range slices.Sorted(maps.Keys(c.Env)) {
			parts = append(parts, "env "+name+"="+c.Env[name].String())
		}
		text = "step " + c.Name + ": " + strings.Join(parts, ", ")
	case CleanCall:
		text = c.What()
	}
	if len(c.When) > 0 {
		conditions := make([]string, len(c.When))
		for i, condition := range c.When {
			conditions[i] = condition.String()
		}
		text += ", when " + strings.Join(conditions, " and ")
	}
	return text
}

func (a Action) describe() string {
	return string(a.Kind) + " " + a.Arg
}
