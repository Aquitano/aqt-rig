package config

import (
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v4"
)

// Rig is the repo-wide rig.yaml: the settings aqt-rig reads before or without a build of rig.ts.
// Every key is optional.
type Rig struct {
	Pin     Pin
	Hooks   HookSettings
	Sync    SyncSettings
	Upgrade UpgradeSettings
	// SkillSource is skills.source: the folder whose folders with a SKILL.md are the shared
	// skills. It is in rig.yaml, so the types rig.ts imports can name them.
	SkillSource string

	skillSourceLine int
}

// HookSettings are the git hooks aqt-rig keeps in the clone.
type HookSettings struct {
	// PrePush refuses a push whose rig.ts does not build.
	PrePush bool
}

type SyncSettings struct {
	Branch string
	Every  time.Duration
	// Commit lists the slash paths sync may commit by itself.
	Commit []string
	// Manifest lists skills copied from other repos, which sync never commits.
	Manifest string
	// Quiet is how long a skill must stay unchanged before sync commits it.
	Quiet time.Duration
}

type UpgradeSettings struct {
	Every    Period
	Managers []Manager
}

// Period is how long an upgrade stays current before the timer's sync runs the next one.
type Period string

const (
	Daily  Period = "daily"
	Weekly Period = "weekly"
)

func (p Period) Duration() time.Duration {
	switch p {
	case Daily:
		return 24 * time.Hour
	case Weekly:
		return 7 * 24 * time.Hour
	}
	return 0
}

// Manager is a package manager `aqt-rig upgrade` runs.
type Manager string

const (
	Mise         Manager = "mise"
	BrewFormulae Manager = "brew-formulae"
)

// DefaultRig is what a repo without rig.yaml gets.
func DefaultRig() Rig {
	return Rig{
		SkillSource: DefaultSkillSource,
		Sync: SyncSettings{
			Branch:   "main",
			Every:    time.Hour,
			Commit:   []string{"common/agents/skills"},
			Manifest: "common/agents/upstream-skills.json",
			Quiet:    10 * time.Minute,
		},
		Upgrade: UpgradeSettings{Every: Weekly, Managers: []Manager{Mise, BrewFormulae}},
	}
}

const rigFile = "rig.yaml"

// rigKeys are the keys rig.yaml may hold.
var rigKeys = []string{"rig", "hooks", "sync", "upgrade", "skills"}

// movedToEntry are keys an earlier rig.yaml held, and where each belongs now.
var movedToEntry = map[string]string{
	"config":   "is not read any more, since every repo writes its config in " + EntryFile + "; remove this key",
	"profiles": "belongs in " + EntryFile + " now: write it in rig({ profiles })",
	"default":  "belongs in " + EntryFile + " now: write it in rig({ default })",
	"modules":  "belongs in " + EntryFile + " now: declare each with module() in a file " + EntryFile + " imports",
}

// LoadRig reads the settings in rig.yaml at the repo root, filling in the default for each
// missing key. With problems it returns what it read besides them, as ParseRig does.
func LoadRig(repo string) (Rig, error) {
	var list Errors
	rig := readRig(repo, &list)
	if len(list) > 0 {
		return rig, list.InRepo(repo)
	}
	return rig, nil
}

func readRig(repo string, list *Errors) Rig {
	path := filepath.Join(repo, rigFile)
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return DefaultRig()
	}
	top, p := readOneDocument(path, list)
	return rigFrom(top, p)
}

// ParseRig reads the settings of a rig.yaml from its bytes, such as a commit has them, filling
// in the default for each missing key. No bytes are the defaults.
func ParseRig(data []byte) (Rig, error) {
	if data == nil {
		return DefaultRig(), nil
	}
	var list Errors
	top, p := parsePlain(rigFile, data, &list)
	p.oneDocument(data)
	rig := rigFrom(top, p)
	if len(list) > 0 {
		return rig, list
	}
	return rig, nil
}

func rigFrom(node *yaml.Node, p problems) Rig {
	rig := DefaultRig()
	p.writtenOnce(node)
	if node != nil && node.Kind == yaml.MappingNode {
		for _, e := range p.pairs(node) {
			if where, moved := movedToEntry[e.key]; moved {
				p.in(e.key).add(e.keyNode, "%s", where)
			}
		}
	}
	top := p.mapping(node, slices.Concat(rigKeys, slices.Collect(maps.Keys(movedToEntry)))...)
	for _, e := range p.in("skills").pairs(top["skills"]) {
		if e.key != "source" {
			p.in("skills").in(e.key).add(e.keyNode, "belongs in %s now: call m.skills(dir, { only, exclude, requires }) in each profile that links them; rig.yaml holds only skills.source", EntryFile)
		}
	}
	if source, ok := p.in("skills").in("source").text(lookupOrNil(top["skills"], "source")); ok {
		rig.SkillSource = strings.TrimSuffix(filepath.ToSlash(filepath.Clean(filepath.FromSlash(source))), "/")
		rig.skillSourceLine = lookup(top["skills"], "source").Line
	}
	if node := p.in("hooks").mapping(top["hooks"], "pre-push")["pre-push"]; node != nil {
		if err := node.Decode(&rig.Hooks.PrePush); err != nil {
			p.in("hooks").in("pre-push").add(node, "%s is neither true nor false", node.Value)
		}
	}
	rig.Pin = readPin(p.in("rig"), top["rig"])
	readSync(p.in("sync"), top["sync"], &rig.Sync)
	readUpgrade(p.in("upgrade"), top["upgrade"], &rig.Upgrade)
	return rig
}

// readPin keeps a value this release cannot read as the pin, beside its problem, since a newer
// release may have written it.
func readPin(p problems, node *yaml.Node) Pin {
	switch {
	case node == nil:
		return ""
	case absent(node):
		p.add(node, "needs a release, such as 0.6.1")
		return ""
	case node.Kind != yaml.ScalarNode:
		p.add(node, "needs one release, such as 0.6.1")
		written, err := yaml.Marshal(node)
		if err != nil {
			return Pin(node.ShortTag())
		}
		return Pin(strings.TrimSpace(string(written)))
	}
	text, ok := p.text(node)
	if !ok {
		return ""
	}
	if _, err := ParsePin(text); err != nil {
		p.add(node, "%v", err)
	}
	return Pin(text)
}

func readSync(p problems, node *yaml.Node, sync *SyncSettings) {
	m := p.mapping(node, "branch", "every", "commit", "manifest", "quiet")
	if branch, ok := p.in("branch").text(m["branch"]); ok {
		sync.Branch = branch
	}
	if m["commit"] != nil {
		sync.Commit = p.in("commit").texts(m["commit"])
	}
	if manifest, ok := p.in("manifest").text(m["manifest"]); ok {
		sync.Manifest = manifest
	}
	readDuration(p.in("every"), m["every"], &sync.Every)
	if sync.Every < time.Minute {
		p.in("every").add(m["every"], "%s is shorter than a minute", sync.Every)
	}
	readDuration(p.in("quiet"), m["quiet"], &sync.Quiet)
}

func readUpgrade(p problems, node *yaml.Node, upgrade *UpgradeSettings) {
	m := p.mapping(node, "every", "managers")
	if every, ok := p.in("every").text(m["every"]); ok {
		upgrade.Every = Period(every)
		if upgrade.Every != Daily && upgrade.Every != Weekly {
			p.in("every").add(m["every"], "%s is neither %s nor %s%s", every, Daily, Weekly, Suggest(every, []string{string(Daily), string(Weekly)}))
		}
	}
	if m["managers"] == nil {
		return
	}
	known := []string{string(Mise), string(BrewFormulae)}
	upgrade.Managers = nil
	for _, item := range p.in("managers").items(m["managers"]) {
		manager := Manager(item.text)
		if manager != Mise && manager != BrewFormulae {
			p.in("managers").add(item.node, "unknown manager %s (known: %s, %s)%s", item.text, Mise, BrewFormulae, Suggest(item.text, known))
			continue
		}
		upgrade.Managers = append(upgrade.Managers, manager)
	}
}

func readDuration(p problems, node *yaml.Node, target *time.Duration) {
	text, ok := p.text(node)
	if !ok || text == "" {
		return
	}
	d, err := time.ParseDuration(text)
	if err != nil {
		p.add(node, "%s is not a duration such as 10m or 1h", text)
		return
	}
	*target = d
}

// RepoPath is where new and init <git-url> write a repo that need not exist yet: the flag, then
// the environment, then machine.yaml, then ~/.dotfiles. Every other command uses FindRepo.
func RepoPath(flag, env string, machine Machine, home string) string {
	for _, candidate := range []string{flag, env, machine.Repo} {
		if candidate != "" {
			return ExpandHome(candidate, home)
		}
	}
	return filepath.Join(home, ".dotfiles")
}

// ExpandHome turns a leading ~ into the home folder.
func ExpandHome(path, home string) string {
	if path == "~" {
		return home
	}
	if rest, ok := strings.CutPrefix(path, "~/"); ok {
		return filepath.Join(home, filepath.FromSlash(rest))
	}
	return path
}
