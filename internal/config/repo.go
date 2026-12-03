package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// RepoSource is what named the repo a command works on.
type RepoSource int

const (
	FromFlag RepoSource = iota
	FromEnv
	FromFolder
	FromMachine
	FromDotfiles
)

// Repo is the config repo a command works on, and what named it.
type Repo struct {
	Path   string
	Source RepoSource
}

// FindRepo picks the repo a command reads: the flag, then the environment, then dir or the
// nearest folder above it that holds a rig.yaml, then machine.yaml, then ~/.dotfiles when it
// holds one. A folder the flag, the environment or machine.yaml names must hold a rig.yaml.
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
	if dir != "" {
		for d := dir; ; d = filepath.Dir(d) {
			if HasRig(d) {
				return Repo{Path: d, Source: FromFolder}, nil
			}
			if filepath.Dir(d) == d {
				break
			}
		}
	}
	if machine.Repo != "" {
		return explicitRepo(machine.Repo, FromMachine, MachineFile(home), home)
	}
	dotfiles := filepath.Join(home, ".dotfiles")
	if HasRig(dotfiles) {
		return Repo{Path: dotfiles, Source: FromDotfiles}, nil
	}
	looked := "no " + rigFile + " in " + dotfiles
	if dir != "" {
		looked = fmt.Sprintf("no %s in %s or a folder above it, and none in %s", rigFile, dir, dotfiles)
	}
	return Repo{}, errors.New("found no config repository: " + looked + "\ncreate one with aqt-rig new <dir>, or name one with --repo <dir>")
}

func explicitRepo(path string, source RepoSource, by, home string) (Repo, error) {
	abs, err := filepath.Abs(ExpandHome(path, home))
	if err != nil {
		return Repo{}, err
	}
	if !HasRig(abs) {
		return Repo{}, fmt.Errorf("%s names %s, which has no %s", by, abs, rigFile)
	}
	return Repo{Path: abs, Source: source}, nil
}

// HasRig says whether dir holds a rig.yaml, which every config repo has at its root.
func HasRig(dir string) bool {
	return isFile(filepath.Join(dir, rigFile))
}

// SameFolder says whether a and b are one folder, however each is spelt. A folder that does not
// exist yet is compared by its path, without regard to case where the file system has none.
func SameFolder(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	first, errA := os.Stat(a)
	second, errB := os.Stat(b)
	if errA != nil || errB != nil {
		a, b = filepath.Clean(a), filepath.Clean(b)
		if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
			return strings.EqualFold(a, b)
		}
		return a == b
	}
	return os.SameFile(first, second)
}
