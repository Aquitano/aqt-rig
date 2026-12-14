package config_test

import (
	"path/filepath"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/config"
)

func TestFindRepoTakesTheFirstSourceThatApplies(t *testing.T) {
	home := t.TempDir()
	repoAt := func(name string) string {
		dir := filepath.Join(home, name)
		write(t, dir, "rig.yaml", "")
		return dir
	}
	flag, env, here, remembered, dotfiles := repoAt("flag"), repoAt("env"), repoAt("here"), repoAt("remembered"), repoAt(".dotfiles")
	below := filepath.Join(here, "base", "deeper")
	write(t, below, "file", "")
	plain := filepath.Join(home, "plain")
	write(t, plain, "file", "")
	machine := config.Machine{Repo: remembered}
	tests := []struct {
		name           string
		flag, env, dir string
		machine        config.Machine
		want           config.Repo
	}{
		{"--repo", flag, env, here, machine, config.Repo{Path: flag, Source: config.FromFlag}},
		{"AQT_RIG_REPO", "", env, here, machine, config.Repo{Path: env, Source: config.FromEnv}},
		{"the current folder", "", "", here, machine, config.Repo{Path: here, Source: config.FromFolder}},
		{"a folder above the current one", "", "", below, machine, config.Repo{Path: here, Source: config.FromFolder}},
		{"machine.yaml", "", "", plain, machine, config.Repo{Path: remembered, Source: config.FromMachine}},
		{"~/.dotfiles", "", "", plain, config.Machine{}, config.Repo{Path: dotfiles, Source: config.FromDotfiles}},
		{"the current folder that machine.yaml remembers", "", "", remembered, machine, config.Repo{Path: remembered, Source: config.FromMachine}},
		{"the current folder that is ~/.dotfiles", "", "", dotfiles, config.Machine{}, config.Repo{Path: dotfiles, Source: config.FromDotfiles}},
		{"the current folder without machine.yaml", "", "", here, config.Machine{}, config.Repo{Path: here, Source: config.FromFolder}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := config.FindRepo(test.flag, test.env, test.dir, test.machine, home)
			if err != nil || got != test.want {
				t.Errorf("FindRepo = %+v, %v, want %+v", got, err, test.want)
			}
		})
	}
}

func TestFindRepoSaysWhoNamedAFolderWithoutRigYAML(t *testing.T) {
	home := t.TempDir()
	plain := filepath.Join(home, "plain")
	write(t, plain, "file", "")
	tests := []struct {
		name      string
		flag, env string
		machine   config.Machine
		want      string
	}{
		{"--repo", plain, "", config.Machine{}, "--repo names " + plain + ", which has no rig.yaml"},
		{"AQT_RIG_REPO", "", plain, config.Machine{}, "AQT_RIG_REPO names " + plain + ", which has no rig.yaml"},
		{"machine.yaml", "", "", config.Machine{Repo: plain}, config.MachineFile(home) + " names " + plain + ", which has no rig.yaml"},
		{"nothing", "", "", config.Machine{}, "found no config repository: no rig.yaml in " + plain + " or a folder above it, and none in " +
			filepath.Join(home, ".dotfiles") + "\ncreate one with aqt-rig new <dir>, or name one with --repo <dir>"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := config.FindRepo(test.flag, test.env, plain, test.machine, home)
			if err == nil || err.Error() != test.want {
				t.Errorf("error = %v\nwant %s", err, test.want)
			}
		})
	}
}
