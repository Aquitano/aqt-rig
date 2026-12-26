package config

import (
	"errors"
	"io/fs"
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
	Sync    SyncSettings
	Upgrade UpgradeSettings
}

type SyncSettings struct {
	Branch string
	Every  time.Duration
}

type UpgradeSettings struct {
	Every Period
	// Managers are what the timer's sync upgrades. Nil is a rig.yaml without the key, and empty is
	// `managers: []`, which ByHand tells apart.
	Managers []Manager
}

// ByHand are the managers `aqt-rig upgrade` run by hand upgrades: those rig.yaml names, or every
// one when it leaves the key out.
func (u UpgradeSettings) ByHand() []Manager {
	if u.Managers == nil {
		return Managers()
	}
	return u.Managers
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

// Managers are every package manager aqt-rig upgrades, in the order it runs them.
func Managers() []Manager {
	return []Manager{Mise, BrewFormulae}
}

// DefaultRig is what a repo without rig.yaml gets.
func DefaultRig() Rig {
	return Rig{
		Sync:    SyncSettings{Branch: "main", Every: time.Hour},
		Upgrade: UpgradeSettings{Every: Weekly},
	}
}

const rigFile = "rig.yaml"

// rigKeys are the keys rig.yaml may hold.
var rigKeys = []string{"rig", "sync", "upgrade"}

// retiredKeys are keys an earlier rig.yaml held, and what became of each.
var retiredKeys = map[string]string{
	"config":   "is not read any more, since every repo writes its config in " + EntryFile + "; remove this key",
	"hooks":    "is not read any more, since aqt-rig always installs its pre-push hook; remove this key",
	"profiles": "belongs in " + EntryFile + " now: write it in rig({ profiles })",
	"default":  "belongs in " + EntryFile + " now: write it in rig({ default })",
	"modules":  "belongs in " + EntryFile + " now: call each module from a profile in rig({ profiles })",
	"skills":   "belongs in " + EntryFile + " now: pass skills: { from } to agents(), or call m.skills(dir, from, options)",
}

// LoadRig reads the settings in rig.yaml at the repo root, filling in the default for each
// missing key. With problems it returns what it read besides them, as ParseRig does.
func LoadRig(repo string) (Rig, error) {
	var list Errors
	rig, _ := readRig(repo, &list)
	if len(list) > 0 {
		return rig, list.InRepo(repo)
	}
	return rig, nil
}

// readRig also gives the bytes the settings came from, nil without a file.
func readRig(repo string, list *Errors) (Rig, []byte) {
	path := filepath.Join(repo, rigFile)
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return DefaultRig(), nil
	}
	top, data, p := readOneDocument(path, list)
	return rigFrom(top, p), data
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
	top := p.settings(node, retiredKeys, rigKeys...)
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

// settings reads a mapping of rig.yaml that may hold the allowed keys, says for each retired key
// what became of it, and suggests only allowed keys for an unknown one.
func (p problems) settings(node *yaml.Node, retired map[string]string, allowed ...string) mapping {
	m := mapping{}
	for _, e := range p.pairs(node) {
		switch why, ok := retired[e.key]; {
		case ok:
			p.in(e.key).add(e.keyNode, "%s", why)
		case slices.Contains(allowed, e.key):
			m[e.key] = e.value
		default:
			p.add(e.keyNode, "unknown key %s%s", e.key, Suggest(e.key, allowed))
		}
	}
	return m
}

// retiredSyncKeys are keys an earlier sync: of rig.yaml held, and what became of each.
var retiredSyncKeys = map[string]string{
	"commit":   "is not read any more, since sync commits the skills in each skills: { from } of " + EntryFile + " and the files a link marks with sync: true; remove this key",
	"manifest": "is not read any more, since the manifest of copied skills is always " + ManifestFile + "; move it there and remove this key",
	"quiet":    "is not read any more, since sync commits a skill or a marked file once it has not changed for 10 minutes; remove this key",
}

func readSync(p problems, node *yaml.Node, sync *SyncSettings) {
	m := p.settings(node, retiredSyncKeys, "branch", "every")
	if branch, ok := p.in("branch").text(m["branch"]); ok {
		sync.Branch = branch
	}
	readDuration(p.in("every"), m["every"], &sync.Every)
	if sync.Every < time.Minute {
		p.in("every").add(m["every"], "%s is shorter than a minute", sync.Every)
	}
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
	upgrade.Managers = []Manager{}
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
