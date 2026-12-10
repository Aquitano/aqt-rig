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
	CallMoved   CallChangeKind = "moved"
)

// CallChange is a call that one build of rig.ts makes and the other does not, makes otherwise, or
// makes at another place in the order apply runs the calls in.
// Call describes it as the later build makes it, or as the earlier one did for a removed call, and
// Was as the earlier one did for a changed call. A moved call has the call it runs right after
// among those both builds make, in After and in WasAfter before, empty when it runs first.
type CallChange struct {
	Change   CallChangeKind `json:"change"`
	Call     string         `json:"call"`
	Was      string         `json:"was,omitempty"`
	After    string         `json:"after,omitempty"`
	WasAfter string         `json:"was_after,omitempty"`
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
		old, now := was[profile], is[profile]
		var calls []CallChange
		for _, key := range slices.Sorted(maps.Keys(now.described)) {
			before, found := old.described[key]
			switch {
			case !found:
				calls = append(calls, CallChange{Change: CallAdded, Call: now.described[key]})
			case before != now.described[key]:
				calls = append(calls, CallChange{Change: CallChanged, Call: now.described[key], Was: before})
			}
		}
		for _, key := range slices.Sorted(maps.Keys(old.described)) {
			if _, kept := now.described[key]; !kept {
				calls = append(calls, CallChange{Change: CallRemoved, Call: old.described[key]})
			}
		}
		calls = append(calls, moved(old, now)...)
		if len(calls) > 0 {
			changes = append(changes, ProfileChanges{Profile: profile, Calls: calls})
		}
	}
	return changes, nil
}

// describedProfile describes each call of a profile, keyed by what it names and how many calls
// before it in the profile name the same, since one file takes several parts. Order holds the
// keys of the m.* calls in the order apply runs them.
type describedProfile struct {
	described map[string]string
	order     []string
}

// moved are the calls both builds make whose place among the calls they share changed: those
// outside the longest run of shared calls that keeps its order. A call added or removed
// between two others moves neither of them.
func moved(old, now describedProfile) []CallChange {
	shared := func(order []string, other describedProfile) []string {
		return slices.DeleteFunc(slices.Clone(order), func(key string) bool {
			_, found := other.described[key]
			return !found
		})
	}
	a, b := shared(old.order, now), shared(now.order, old)
	kept := make([][]int, len(a)+1)
	for i := range kept {
		kept[i] = make([]int, len(b)+1)
	}
	for i := len(a) - 1; i >= 0; i-- {
		for j := len(b) - 1; j >= 0; j-- {
			if a[i] == b[j] {
				kept[i][j] = kept[i+1][j+1] + 1
			} else {
				kept[i][j] = max(kept[i+1][j], kept[i][j+1])
			}
		}
	}
	var changes []CallChange
	for i, j := 0, 0; j < len(b); {
		switch {
		case i < len(a) && a[i] == b[j]:
			i++
			j++
		case i < len(a) && kept[i+1][j] >= kept[i][j+1]:
			i++
		default:
			changes = append(changes, CallChange{Change: CallMoved, Call: now.described[b[j]], After: callBefore(b, b[j]), WasAfter: callBefore(a, b[j])})
			j++
		}
	}
	return changes
}

// callBefore names the call right before key in order, as what it names, or "" for the first.
func callBefore(order []string, key string) string {
	i := slices.Index(order, key)
	if i <= 0 {
		return ""
	}
	before := order[i-1]
	return before[:strings.LastIndex(before, "#")]
}

func describedCalls(b Built) (map[string]describedProfile, error) {
	var raw rawPlan
	if err := json.Unmarshal(b.Plan, &raw); err != nil {
		return nil, fmt.Errorf("read what rig.ts built: %w", err)
	}
	profiles := map[string]describedProfile{}
	for name, profile := range raw.Profiles {
		calls := describedProfile{described: map[string]string{}}
		seen := map[string]int{}
		for _, rc := range profile.Calls {
			c, err := rc.call()
			if err != nil {
				return nil, fmt.Errorf("profile %s: %w", name, err)
			}
			what := c.What()
			key := fmt.Sprintf("%s#%d", what, seen[what])
			calls.described[key] = c.Describe()
			calls.order = append(calls.order, key)
			seen[what]++
		}
		for _, s := range profile.Skills {
			what := "skills " + s.Dir
			options, err := json.Marshal(s.Options)
			if err != nil {
				return nil, fmt.Errorf("profile %s: %s: %w", name, what, err)
			}
			calls.described[fmt.Sprintf("%s#%d", what, seen[what])] = what + ": " + string(options)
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
	return fmt.Sprintf("%s %q", a.Kind, a.Arg)
}
