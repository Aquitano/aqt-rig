package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// ExtensionsDir holds a repo's extensions, one folder each, at the repo root.
const ExtensionsDir = "extensions"

// RepoSource is what named the repo a command works on.
type RepoSource int

const (
	FromFlag RepoSource = iota
	FromEnv
	// FromFolder is a repo found from the current folder that is not the remembered checkout.
	FromFolder
	FromMachine
	FromDotfiles
)

// ErrNoRepo is FindRepo's error when nothing named a repo and no folder it looked in holds one.
var ErrNoRepo = errors.New("found no config repository")

// Repo is the config repo a command works on, and what named it.
type Repo struct {
	Path   string
	Source RepoSource
	// Skipped names the nearest config folder passed over during the ownership check.
	Skipped string
}

// Chosen says whether the user chose the repo: --repo or $AQT_RIG_REPO named it, or it is the
// checkout machine.yaml remembers, else ~/.dotfiles. A repo only found from the current folder
// was not chosen, so aqt-rig starts none of the programs it names.
func (r Repo) Chosen() bool {
	switch r.Source {
	case FromFlag, FromEnv, FromMachine, FromDotfiles:
		return true
	case FromFolder:
	}
	return false
}

// FindRepo picks the repo a command reads: the flag, then the environment, then dir or the
// nearest folder above it that holds a rig.yaml and that the user owns, then machine.yaml, then
// ~/.dotfiles when it holds one. A folder the flag, the environment or machine.yaml names must
// hold a rig.yaml. A folder found from dir that is the remembered checkout counts as remembered.
func FindRepo(flag, env, dir string, machine Machine, home string) (Repo, error) {
	named := []struct {
		path   string
		source RepoSource
		by     string
	}{{flag, FromFlag, "--repo"}, {env, FromEnv, "AQT_RIG_REPO"}}
	for _, n := range named {
		if n.path != "" {
			return explicitRepo(n.path, n.source, n.by, home)
		}
	}
	var skipped string
	if dir != "" {
		for d := dir; ; d = filepath.Dir(d) {
			if HasRig(d) {
				if ownedByUser(d) {
					return Repo{Path: d, Source: folderSource(d, machine, home), Skipped: skipped}, nil
				}
				if skipped == "" {
					skipped = d
				}
			}
			if filepath.Dir(d) == d {
				break
			}
		}
	}
	if machine.Repo != "" {
		found, err := explicitRepo(machine.Repo, FromMachine, MachineFile(home), home)
		found.Skipped = skipped
		return found, err
	}
	dotfiles := filepath.Join(home, ".dotfiles")
	if HasRig(dotfiles) {
		return Repo{Path: dotfiles, Source: FromDotfiles, Skipped: skipped}, nil
	}
	if skipped != "" {
		return Repo{Skipped: skipped}, errors.New("found no config repository: skipped a folder because ownership could not be confirmed")
	}
	looked := "no " + rigFile + " in " + dotfiles
	if dir != "" {
		looked = fmt.Sprintf("no %s in %s or a folder above it, and none in %s", rigFile, dir, dotfiles)
	}
	return Repo{}, fmt.Errorf("%w: %s\ncreate one with aqt-rig new <dir>, or name one with --repo <dir>", ErrNoRepo, looked)
}

// folderSource is what named dir, a repo found from the current folder: machine.yaml or
// ~/.dotfiles when dir is the remembered checkout, else the folder alone.
func folderSource(dir string, machine Machine, home string) RepoSource {
	switch {
	case machine.Repo != "" && SameFolder(dir, ExpandHome(machine.Repo, home)):
		return FromMachine
	case machine.Repo == "" && SameFolder(dir, filepath.Join(home, ".dotfiles")):
		return FromDotfiles
	}
	return FromFolder
}

// MissingRigError means an explicitly named checkout has no rig.yaml.
// ErrNoRepo is reserved for discovery, where module list can still use the bundled library.
type MissingRigError struct{ error }

func explicitRepo(path string, source RepoSource, by, home string) (Repo, error) {
	abs, err := filepath.Abs(ExpandHome(path, home))
	if err != nil {
		return Repo{}, err
	}
	if !HasRig(abs) {
		return Repo{}, MissingRigError{fmt.Errorf("%s names %s, which has no %s", by, abs, rigFile)}
	}
	return Repo{Path: abs, Source: source}, nil
}

// HasRig says whether dir holds a rig.yaml, which every config repo has at its root.
func HasRig(dir string) bool {
	return isFile(filepath.Join(dir, rigFile))
}

// SameFolder says whether a and b are one folder that exists, however each is spelt.
func SameFolder(a, b string) bool {
	first, err := os.Stat(a)
	if err != nil {
		return false
	}
	second, err := os.Stat(b)
	return err == nil && os.SameFile(first, second)
}
