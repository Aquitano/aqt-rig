package config

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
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

// ProfilePlan describes a profile before apply resolves any machine values.
type ProfilePlan struct {
	Profile string        `json:"profile"`
	OS      OS            `json:"os"`
	Calls   []PlannedCall `json:"calls"`
}

type PlanComparison struct {
	Profile string       `json:"profile"`
	OS      OS           `json:"os"`
	From    string       `json:"from"`
	FromOS  OS           `json:"from_os"`
	Changes []CallChange `json:"changes"`
}

func (p ProfilePlan) Compare(from ProfilePlan) PlanComparison {
	return PlanComparison{Profile: p.Profile, OS: p.OS, From: from.Profile, FromOS: from.OS, Changes: compareCalls(from.Calls, p.Calls)}
}

// PlanChanges compares the plans two builds of rig.ts gave, profile by profile, by what each call
// does: where a call is made in the TypeScript is not part of it. It runs nothing.
func PlanChanges(before, after Built) ([]ProfileChanges, error) {
	was, err := describePlans(before)
	if err != nil {
		return nil, err
	}
	is, err := describePlans(after)
	if err != nil {
		return nil, err
	}
	profiles := slices.Concat(slices.Collect(maps.Keys(was)), slices.Collect(maps.Keys(is)))
	slices.Sort(profiles)
	var changes []ProfileChanges
	for _, profile := range slices.Compact(profiles) {
		calls := compareCalls(was[profile].Calls, is[profile].Calls)
		if len(calls) > 0 {
			changes = append(changes, ProfileChanges{Profile: profile, Calls: calls})
		}
	}
	return changes, nil
}

func compareCalls(before, after []PlannedCall) []CallChange {
	to, from := pairCalls(before, after)
	changes := []CallChange{}
	for _, j := range byTarget(after) {
		i := from[j]
		if i < 0 {
			changes = append(changes, CallChange{Change: CallAdded, Call: after[j].Call})
		} else if before[i].args != after[j].args {
			changes = append(changes, CallChange{Change: CallChanged, Call: after[j].Call, Was: before[i].Call})
		}
	}
	for _, i := range byTarget(before) {
		if to[i] < 0 {
			changes = append(changes, CallChange{Change: CallRemoved, Call: before[i].Call})
		}
	}
	return append(changes, moved(before, after, to, from)...)
}

func byTarget(calls []PlannedCall) []int {
	order := make([]int, len(calls))
	for i := range calls {
		order[i] = i
	}
	slices.SortStableFunc(order, func(a, b int) int {
		return strings.Compare(calls[a].what, calls[b].what)
	})
	return order
}

// A file may have several parts. Reserve exact matches before pairing edits to the
// same keys, then match the remaining calls for each target in declaration order.
func pairCalls(before, after []PlannedCall) (to, from []int) {
	to = slices.Repeat([]int{-1}, len(before))
	from = slices.Repeat([]int{-1}, len(after))
	type key struct{ what, part string }
	match := func(part func(PlannedCall) string) {
		pending := map[key][]int{}
		for i, c := range before {
			if to[i] < 0 {
				k := key{c.what, part(c)}
				pending[k] = append(pending[k], i)
			}
		}
		for j, c := range after {
			if from[j] >= 0 {
				continue
			}
			k := key{c.what, part(c)}
			if candidates := pending[k]; len(candidates) > 0 {
				i := candidates[0]
				to[i], from[j] = j, i
				pending[k] = candidates[1:]
			}
		}
	}
	match(func(c PlannedCall) string { return c.args })
	match(func(c PlannedCall) string { return c.keys })
	match(func(PlannedCall) string { return "" })
	return to, from
}

func moved(before, after []PlannedCall, to, from []int) []CallChange {
	var order []int
	wasAfter := make([]string, len(after))
	previous := ""
	for i, j := range to {
		if j >= 0 && before[i].Kind != PlannedSkills {
			order = append(order, j)
			wasAfter[j] = previous
			previous = before[i].what
		}
	}
	if slices.IsSorted(order) {
		return nil
	}
	kept := inOrder(order, len(after))
	var changes []CallChange
	previous = ""
	for j, i := range from {
		if i < 0 || after[j].Kind == PlannedSkills {
			continue
		}
		if !kept[j] {
			changes = append(changes, CallChange{Change: CallMoved, Call: after[j].Call, After: previous, WasAfter: wasAfter[j]})
		}
		previous = after[j].what
	}
	return changes
}

// The longest increasing subsequence of new positions keeps the most shared
// calls in place. Keep the earliest end for each length and follow it back.
func inOrder(order []int, size int) []bool {
	var ends []int
	previous := make([]int, size)
	for _, pos := range order {
		i, _ := slices.BinarySearch(ends, pos)
		previous[pos] = -1
		if i > 0 {
			previous[pos] = ends[i-1]
		}
		if i == len(ends) {
			ends = append(ends, pos)
		} else {
			ends[i] = pos
		}
	}
	kept := make([]bool, size)
	for i := ends[len(ends)-1]; i >= 0; i = previous[i] {
		kept[i] = true
	}
	return kept
}

// PlanKind includes the skill folders, which apply handles separately from ordered calls.
type PlanKind string

const (
	PlannedLink   PlanKind = "link"
	PlannedFile   PlanKind = "file"
	PlannedStep   PlanKind = "step"
	PlannedClean  PlanKind = "clean"
	PlannedSkills PlanKind = "skills"
)

// PlannedCall describes one declaration before a machine supplies its values.
type PlannedCall struct {
	ID      string     `json:"id"`
	Kind    PlanKind   `json:"kind"`
	At      Site       `json:"at"`
	Via     []Site     `json:"via,omitempty"`
	Call    string     `json:"call"`
	Target  string     `json:"target,omitempty"`
	Source  string     `json:"source,omitempty"`
	Sync    bool       `json:"sync,omitempty"`
	Format  FileFormat `json:"format,omitempty"`
	Name    string     `json:"name,omitempty"`
	Folders []string   `json:"folders,omitempty"`
	Env     []string   `json:"env,omitempty"`
	When    []string   `json:"when,omitempty"`
	what    string
	keys    string
	args    string
}

func describeCall(c Call) PlannedCall {
	call := PlannedCall{ID: c.ID, At: c.At, Via: c.Via, what: c.What()}
	switch c.Kind {
	case LinkCall:
		call.Kind, call.Target, call.Source, call.Sync = PlannedLink, c.Target, c.Source, c.Sync
		call.Call = call.what + " to " + planPath(c.Source)
		if c.Sync {
			call.Call += ", sync: true"
		}
	case FileCall:
		call.Kind, call.Target, call.Format = PlannedFile, c.Target, c.Format
		call.Call = fmt.Sprintf("%s, %s: %s", call.what, c.Format, c.Doc)
	case StepCall:
		call.Kind, call.Name = PlannedStep, c.Name
		call.Call = call.what + ": " + c.describeStep()
	case CleanCall:
		call.Kind, call.Folders = PlannedClean, c.Folders
		call.Call = call.what
	}
	if len(c.Doc.Members) > 0 {
		keys := make([]string, len(c.Doc.Members))
		for i, member := range c.Doc.Members {
			keys[i] = strconv.Quote(member.Key)
		}
		slices.Sort(keys)
		call.keys = strings.Join(keys, ",")
	}
	for _, ref := range c.Refs() {
		if ref.Kind == RefEnv {
			call.Env = append(call.Env, ref.Name)
		}
	}
	slices.Sort(call.Env)
	call.Env = slices.Compact(call.Env)
	for _, condition := range c.When {
		call.When = append(call.When, condition.String())
	}
	if len(call.When) > 0 {
		call.Call += ", when " + strings.Join(call.When, " and ")
	}
	return call
}

func (p Profiles) DescribePlan(repo, name string) (ProfilePlan, error) {
	profile, err := p.checked(repo, name, "")
	if err != nil {
		return ProfilePlan{}, err
	}
	plan := planOf(repo, name, profile, p.files)
	if err := plan.loadPreferences(tree{repo: repo}); err != nil {
		return ProfilePlan{}, err
	}
	return profile.describe(name)
}

func describePlans(b Built) (map[string]ProfilePlan, error) {
	var raw rawPlan
	if err := json.Unmarshal(b.Plan, &raw); err != nil {
		return nil, fmt.Errorf("read what rig.ts built: %w", err)
	}
	profiles := map[string]ProfilePlan{}
	for name, rp := range raw.Profiles {
		profile := Profile{OS: rp.OS, skillCalls: rp.Skills, Calls: make([]Call, 0, len(rp.Calls))}
		for _, rc := range rp.Calls {
			c, err := rc.call()
			if err != nil {
				return nil, fmt.Errorf("profile %s: %w", name, err)
			}
			profile.Calls = append(profile.Calls, c)
		}
		plan, err := profile.describe(name)
		if err != nil {
			return nil, err
		}
		profiles[name] = plan
	}
	return profiles, nil
}

func (p Profile) describe(name string) (ProfilePlan, error) {
	calls := make([]PlannedCall, 0, len(p.Calls)+len(p.skillCalls))
	for _, c := range p.Calls {
		call := describeCall(c)
		// A clean call's ID includes its position, which the move check handles separately.
		c.ID, c.At, c.Via = "", "", nil
		args, err := json.Marshal(c)
		if err != nil {
			return ProfilePlan{}, fmt.Errorf("profile %s: %s: %w", name, call.what, err)
		}
		call.args = string(args)
		calls = append(calls, call)
	}
	for _, s := range p.skillCalls {
		what := "skills " + s.Dir
		if s.Options == nil {
			s.Options = map[string]any{}
		}
		options, err := json.Marshal(s.Options)
		if err != nil {
			return ProfilePlan{}, fmt.Errorf("profile %s: %s: %w", name, what, err)
		}
		calls = append(calls, PlannedCall{
			ID: "skills:" + s.Dir, Kind: PlannedSkills, At: s.At, Target: s.Dir,
			Call: what + " from " + planPath(s.From) + ": " + string(options), what: what, args: s.From + " " + string(options),
		})
	}
	return ProfilePlan{Profile: name, OS: p.OS, Calls: calls}, nil
}

func (c Call) describeStep() string {
	parts := []string{"check " + c.Check.describe(), "run " + c.Run.describe()}
	if c.Undo != nil {
		parts = append(parts, "undo "+c.Undo.describe())
		if c.StrictUndo {
			parts = append(parts, "strictUndo")
		}
	}
	for _, name := range slices.Sorted(maps.Keys(c.Env)) {
		parts = append(parts, "env "+name+"="+c.Env[name].String())
	}
	return strings.Join(parts, ", ")
}

func (a Action) describe() string {
	return fmt.Sprintf("%s %q", a.Kind, a.Arg)
}
