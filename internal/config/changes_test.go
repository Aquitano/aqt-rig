package config_test

import (
	"reflect"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/config"
)

func TestPlanChangesMatchesCallsByWhatTheyNameNotWhereTheyAreMade(t *testing.T) {
	plan := func(calls string) config.Built {
		return config.Built{Plan: []byte(`{"at": "rig.ts:1:1", "profiles": {"lin": {"os": "linux", "at": "rig.ts:2:1", "calls": [` + calls + `]}}}`)}
	}
	before := plan(`{"id": "link:~/.a", "kind": "link", "at": "lib/agents/index.ts:5:3", "target": "~/.a", "source": "old"},
		{"id": "link:~/.b", "kind": "link", "at": "lib/agents/index.ts:9:3", "target": "~/.b", "source": "b"},
		{"id": "link:~/.c", "kind": "link", "at": "lib/agents/index.ts:12:3", "target": "~/.c", "source": "c"}`)
	after := plan(`{"id": "link:~/.a", "kind": "link", "at": "lib/agents/index.ts:7:3", "target": "~/.a", "source": "new"},
		{"id": "link:~/.b", "kind": "link", "at": "lib/agents/index.ts:11:3", "target": "~/.b", "source": "b"},
		{"id": "link:~/.d", "kind": "link", "at": "lib/agents/index.ts:14:3", "target": "~/.d", "source": "d"}`)
	got, err := config.PlanChanges(before, after)
	want := []config.ProfileChanges{{Profile: "lin", Calls: []config.CallChange{
		{Change: config.CallChanged, Call: "link ~/.a to new", Was: "link ~/.a to old"},
		{Change: config.CallAdded, Call: "link ~/.d to d"},
		{Change: config.CallRemoved, Call: "link ~/.c to c"},
	}}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("PlanChanges = %+v, %v; want %+v", got, err, want)
	}
}

func TestPlanChangesComparesSkillsCalls(t *testing.T) {
	plan := func(skills string) config.Built {
		return config.Built{Plan: []byte(`{"at": "rig.ts:1:1", "profiles": {"lin": {"os": "linux", "at": "rig.ts:2:1", "calls": [], "skills": [` + skills + `]}}}`)}
	}
	before := plan(`{"at": "lib/agents/index.ts:5:3", "dir": "~/.claude/skills", "options": {"exclude": ["a"]}},
		{"at": "lib/agents/index.ts:6:3", "dir": "~/.codex/skills", "options": {}}`)
	after := plan(`{"at": "lib/agents/index.ts:8:3", "dir": "~/.claude/skills", "options": {"exclude": ["b"]}},
		{"at": "lib/agents/index.ts:9:3", "dir": "~/.agents/skills", "options": {}}`)
	got, err := config.PlanChanges(before, after)
	want := []config.ProfileChanges{{Profile: "lin", Calls: []config.CallChange{
		{Change: config.CallAdded, Call: "skills ~/.agents/skills: {}"},
		{Change: config.CallChanged, Call: `skills ~/.claude/skills: {"exclude":["b"]}`, Was: `skills ~/.claude/skills: {"exclude":["a"]}`},
		{Change: config.CallRemoved, Call: "skills ~/.codex/skills: {}"},
	}}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("PlanChanges = %+v, %v; want %+v", got, err, want)
	}
}
