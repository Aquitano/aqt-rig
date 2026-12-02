package config

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"go.yaml.in/yaml/v4"
)

// Rig is the repo-wide rig.yaml. Every key is optional.
type Rig struct {
	Sync    SyncSettings
	Upgrade UpgradeSettings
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

// rigKeys are the keys rig.yaml may hold. LoadRig leaves profiles and default to LoadProfiles,
// so a broken profile stops only what needs a profile.
var rigKeys = []string{"sync", "upgrade", "profiles", "default"}

// LoadRig reads the settings in rig.yaml at the repo root, filling in the default for each
// missing key.
func LoadRig(repo string) (Rig, error) {
	rig := DefaultRig()
	path := filepath.Join(repo, rigFile)
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return rig, nil
	}
	top, err := readMapping(path, rigKeys...)
	if err != nil {
		return Rig{}, err
	}
	if err := readSync(top["sync"], &rig.Sync); err != nil {
		return Rig{}, &Error{path, fmt.Errorf("sync: %w", err)}
	}
	if err := readUpgrade(top["upgrade"], &rig.Upgrade); err != nil {
		return Rig{}, &Error{path, fmt.Errorf("upgrade: %w", err)}
	}
	return rig, nil
}

func readSync(node *yaml.Node, sync *SyncSettings) error {
	if node == nil {
		return nil
	}
	m, err := sub(node, "branch", "every", "commit", "manifest", "quiet")
	if err != nil {
		return err
	}
	if err := set(m["branch"], &sync.Branch); err != nil {
		return err
	}
	if err := set(m["commit"], &sync.Commit); err != nil {
		return err
	}
	if err := set(m["manifest"], &sync.Manifest); err != nil {
		return err
	}
	if err := setDuration(m["every"], &sync.Every); err != nil {
		return fmt.Errorf("every: %w", err)
	}
	if sync.Every < time.Minute {
		return fmt.Errorf("every: %s is shorter than a minute", sync.Every)
	}
	if err := setDuration(m["quiet"], &sync.Quiet); err != nil {
		return fmt.Errorf("quiet: %w", err)
	}
	return nil
}

func readUpgrade(node *yaml.Node, upgrade *UpgradeSettings) error {
	if node == nil {
		return nil
	}
	m, err := sub(node, "every", "managers")
	if err != nil {
		return err
	}
	if err := set(m["every"], &upgrade.Every); err != nil {
		return err
	}
	if upgrade.Every != Daily && upgrade.Every != Weekly {
		return fmt.Errorf("every: %s is neither %s nor %s", upgrade.Every, Daily, Weekly)
	}
	if err := set(m["managers"], &upgrade.Managers); err != nil {
		return err
	}
	for _, manager := range upgrade.Managers {
		if manager != Mise && manager != BrewFormulae {
			return fmt.Errorf("unknown manager %s (known: %s, %s)", manager, Mise, BrewFormulae)
		}
	}
	return nil
}

func set[T any](node *yaml.Node, target *T) error {
	if node == nil {
		return nil
	}
	value, err := decode[T](node)
	if err != nil {
		return err
	}
	*target = value
	return nil
}

func setDuration(node *yaml.Node, target *time.Duration) error {
	var text string
	if err := set(node, &text); err != nil || text == "" {
		return err
	}
	d, err := time.ParseDuration(text)
	if err != nil {
		return err
	}
	*target = d
	return nil
}

// Machine is this machine's machine.yaml: where its repo is and which profile it uses.
type Machine struct {
	Repo    string
	Profile string
}

// MachineFile is where a home folder keeps its machine.yaml.
func MachineFile(home string) string {
	return filepath.Join(home, ".config", "aqt-rig", "machine.yaml")
}

// LoadMachine reads machine.yaml. A missing file is an empty Machine.
func LoadMachine(home string) (Machine, error) {
	path := MachineFile(home)
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return Machine{}, nil
	}
	m, err := readMapping(path, "repo", "profile")
	if err != nil {
		return Machine{}, err
	}
	var machine Machine
	if err := set(m["repo"], &machine.Repo); err != nil {
		return Machine{}, &Error{path, fmt.Errorf("repo: %w", err)}
	}
	if err := set(m["profile"], &machine.Profile); err != nil {
		return Machine{}, &Error{path, fmt.Errorf("profile: %w", err)}
	}
	machine.Repo = ExpandHome(machine.Repo, home)
	return machine, nil
}

// SaveMachine writes machine.yaml and reports whether it changed. An unchanged file is not
// rewritten.
func SaveMachine(home string, machine Machine) (bool, error) {
	data, err := yaml.Marshal(map[string]string{"repo": machine.Repo, "profile": machine.Profile})
	if err != nil {
		return false, err
	}
	path := MachineFile(home)
	if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, data) {
		return false, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return false, err
	}
	return true, os.WriteFile(path, data, 0o600)
}

// RepoPath picks the repo: the flag, then the environment, then machine.yaml, then ~/.dotfiles.
func RepoPath(flag, env string, machine Machine, home string) string {
	for _, candidate := range []string{flag, env, machine.Repo} {
		if candidate != "" {
			return ExpandHome(candidate, home)
		}
	}
	return filepath.Join(home, ".dotfiles")
}

// ChooseProfile picks the profile machine.yaml remembers, else the one the Python
// installer remembered in profile.local, else rig.yaml's default for os. It is empty when
// rig.yaml names none, and Load then says so.
func ChooseProfile(machine Machine, repo string, os OS) (string, error) {
	if machine.Profile != "" {
		return machine.Profile, nil
	}
	data, err := readIfExists(filepath.Join(repo, "profile.local"))
	if err != nil {
		return "", err
	}
	if remembered := strings.TrimSpace(data); remembered != "" {
		return remembered, nil
	}
	profiles, err := LoadProfiles(repo)
	if err != nil {
		return "", err
	}
	return profiles.Default[os], nil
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

func readIfExists(path string) (string, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	return string(data), err
}
