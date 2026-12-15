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

func TestPlanChangesPairsEditedFilePartsByTheirKeys(t *testing.T) {
	plan := func(parts string) config.Built {
		return config.Built{Plan: []byte(`{"profiles":{"lin":{"os":"linux","calls":[` + parts + `]}}}`)}
	}
	part := func(doc string) string {
		return `{"kind":"file","target":"~/.gitconfig","format":"gitconfig","doc":` + doc + `}`
	}
	link := `{"kind":"link","target":"~/.editorconfig","source":"editorconfig"}`
	before := plan(link + "," + part(`{"includeIf":{"gitdir:~/work/":true}}`))
	after := plan(part(`{"core":{"autocrlf":true}}`) + "," + link + "," + part(`{"includeIf":{"gitdir/i:~/work/":true}}`))
	got, err := config.PlanChanges(before, after)
	want := []config.ProfileChanges{{Profile: "lin", Calls: []config.CallChange{
		{Change: config.CallAdded, Call: `file ~/.gitconfig, gitconfig: {"core": {"autocrlf": true}}`},
		{
			Change: config.CallChanged, Call: `file ~/.gitconfig, gitconfig: {"includeIf": {"gitdir/i:~/work/": true}}`,
			Was: `file ~/.gitconfig, gitconfig: {"includeIf": {"gitdir:~/work/": true}}`,
		},
	}}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("PlanChanges = %+v, %v; want %+v", got, err, want)
	}
}

func TestPlanChangesComparesSkillsCalls(t *testing.T) {
	plan := func(skills string) config.Built {
		return config.Built{Plan: []byte(`{"at": "rig.ts:1:1", "profiles": {"lin": {"os": "linux", "at": "rig.ts:2:1", "calls": [], "skills": [` + skills + `]}}}`)}
	}
	before := plan(`{"at": "lib/agents/index.ts:5:3", "dir": "~/.claude/skills", "from": "common/agents/skills", "options": {"exclude": ["a"]}},
		{"at": "lib/agents/index.ts:6:3", "dir": "~/.codex/skills", "from": "common/agents/skills", "options": {}}`)
	after := plan(`{"at": "lib/agents/index.ts:8:3", "dir": "~/.claude/skills", "from": "shared", "options": {"exclude": ["a"]}},
		{"at": "lib/agents/index.ts:9:3", "dir": "~/.agents/skills", "from": "shared", "options": {}}`)
	got, err := config.PlanChanges(before, after)
	want := []config.ProfileChanges{{Profile: "lin", Calls: []config.CallChange{
		{Change: config.CallAdded, Call: "skills ~/.agents/skills from shared: {}"},
		{Change: config.CallChanged, Call: `skills ~/.claude/skills from shared: {"exclude":["a"]}`, Was: `skills ~/.claude/skills from common/agents/skills: {"exclude":["a"]}`},
		{Change: config.CallRemoved, Call: "skills ~/.codex/skills from common/agents/skills: {}"},
	}}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("PlanChanges = %+v, %v; want %+v", got, err, want)
	}
}

func TestPlanChangesNamesACallThatMovedButNotOnesAnInsertionShifted(t *testing.T) {
	plan := func(calls string) config.Built {
		return config.Built{Plan: []byte(`{"at": "rig.ts:1:1", "profiles": {"lin": {"os": "linux", "at": "rig.ts:2:1", "calls": [` + calls + `]}}}`)}
	}
	step := func(name string) string {
		return `{"id": "step:` + name + `", "kind": "step", "at": "lib/agents/index.ts:1:1", "name": "` + name + `", "check": {"shell": "false"}, "run": {"shell": "` + name + `"}}`
	}
	link := `{"id": "link:~/.d", "kind": "link", "at": "lib/agents/index.ts:2:1", "target": "~/.d", "source": "d"}`
	before := plan(step("mise") + "," + step("tools") + "," + step("last"))
	after := plan(link + "," + step("tools") + "," + step("mise") + "," + step("last"))
	got, err := config.PlanChanges(before, after)
	want := []config.ProfileChanges{{Profile: "lin", Calls: []config.CallChange{
		{Change: config.CallAdded, Call: "link ~/.d to d"},
		{Change: config.CallMoved, Call: `step mise: check shell "false", run shell "mise"`, After: "step tools"},
	}}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("PlanChanges = %+v, %v; want %+v", got, err, want)
	}
	got, err = config.PlanChanges(before, plan(step("tools")+","+step("last")+","+step("mise")))
	if err != nil || len(got) != 1 || len(got[0].Calls) != 1 || got[0].Calls[0].After != "step last" {
		t.Errorf("PlanChanges = %+v, %v; want mise moved to after step last", got, err)
	}
}

func TestPlanChangesTellsACommandFromTheNextOneInItsText(t *testing.T) {
	plan := func(step string) config.Built {
		return config.Built{Plan: []byte(`{"at": "rig.ts:1:1", "profiles": {"lin": {"os": "linux", "at": "rig.ts:2:1", "calls": [{"id": "step:s", "kind": "step", "at": "lib/agents/index.ts:1:1", "name": "s", "check": {"shell": "false"}, ` + step + `}]}}}`)}
	}
	got, err := config.PlanChanges(plan(`"run": {"shell": "echo ok"}, "undo": {"shell": "echo bye"}`), plan(`"run": {"shell": "echo ok, undo shell echo bye"}`))
	if err != nil || len(got) != 1 || got[0].Calls[0].Change != config.CallChanged {
		t.Errorf("PlanChanges = %+v, %v; want the step changed", got, err)
	}
}

func TestPlanChangesKeepsMatchingPartsOfOneFileTogether(t *testing.T) {
	plan := func(parts string) config.Built {
		return config.Built{Plan: []byte(`{"profiles":{"lin":{"os":"linux","calls":[` + parts + `]}}}`)}
	}
	part := func(key string) string {
		return `{"kind":"file","target":"~/.gitconfig","format":"gitconfig","doc":{"` + key + `":true}}`
	}
	before := plan(part("user") + "," + part("sign"))
	after := plan(part("user") + "," + part("autocrlf") + "," + part("sign"))
	got, err := config.PlanChanges(before, after)
	want := []config.ProfileChanges{{Profile: "lin", Calls: []config.CallChange{
		{Change: config.CallAdded, Call: `file ~/.gitconfig, gitconfig: {"autocrlf": true}`},
	}}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("PlanChanges = %+v, %v; want %+v", got, err, want)
	}
}
