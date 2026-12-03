package cli_test

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/config"
)

func TestTheCurrentFolderWinsOverTheRememberedRepoAndSaysSo(t *testing.T) {
	f := setup(t)
	other := t.TempDir()
	f.write(other, "rig.yaml", "profiles: {elsewhere: {os: linux}}\n")
	f.write(f.home, ".config/aqt-rig/machine.yaml", "repo: "+filepath.ToSlash(other)+"\nprofile: elsewhere\n")
	f.dir = filepath.Join(f.repo, "base")
	note := "repo     " + f.repo + " from the current folder, not " + other + " that machine.yaml remembers\n"

	if out := f.expect(0, "apply", "--dry-run"); !strings.HasPrefix(out, note) {
		t.Errorf("apply --dry-run printed:\n%s", out)
	}
	f.expect(0, "status", "--json")
	if !json.Valid(f.out.Bytes()) || !strings.HasPrefix(f.err.String(), note) {
		t.Errorf("status --json printed:\n%s\nstderr:\n%s", f.out.String(), f.err.String())
	}
}

func TestWithoutARepoACommandSaysWhereItLookedAndHowToGoOn(t *testing.T) {
	f := setup(t)
	want := "error    found no config repository: no rig.yaml in " + f.dir + " or a folder above it, and none in " + filepath.Join(f.home, ".dotfiles") + "\n" +
		"         create one with aqt-rig new <dir>, or name one with --repo <dir>\n"
	for _, command := range []string{"validate", "apply"} {
		if f.expect(1, command); f.err.String() != want {
			t.Errorf("%s printed:\n%s", command, f.err.String())
		}
	}
	f.expect(1, "--repo", f.dir, "validate")
	if want := "error    --repo names " + f.dir + ", which has no rig.yaml\n"; f.err.String() != want {
		t.Errorf("--repo without rig.yaml printed:\n%s", f.err.String())
	}
}

func TestNewAndInitWithAURLIgnoreTheCurrentFolder(t *testing.T) {
	f := setup(t)
	f.dir = f.repo
	dotfiles := filepath.Join(f.home, ".dotfiles")
	f.expect(0, "new", "--config", "yaml")
	if !config.HasRig(dotfiles) {
		t.Errorf("new wrote no %s", filepath.Join(dotfiles, "rig.yaml"))
	}

	f = setup(t)
	remote := f.withRemote()
	f.dir = f.repo
	f.expect(0, "init", remote, "--no-timer")
	if got, err := config.LoadMachine(f.home); err != nil || got.Repo != filepath.Join(f.home, ".dotfiles") {
		t.Errorf("init <git-url> remembered %+v, %v", got, err)
	}
}
