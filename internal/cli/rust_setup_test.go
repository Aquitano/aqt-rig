package cli_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/cli"
	"github.com/Aquitano/aqt-rig/internal/lock"
	"github.com/Aquitano/aqt-rig/internal/state"
)

func skipWithoutRust(t *testing.T) {
	t.Helper()
	if rustCLI == "" {
		t.Skip("cargo test runs it with the Rust program")
	}
}

// What the tests of init, timer and upgrade leave out: how each refuses and fails.
func TestRustSetupThatFails(t *testing.T) {
	t.Parallel()
	skipWithoutRust(t)
	f := setup(t)
	f.machine = newFakeMachine()
	remote := f.withRemote()
	f.write(f.dir, "token", "secret\n")
	in := func(args ...string) {
		f.run(append([]string{"--repo", f.repo}, args...)...)
	}
	f.run("init", filepath.Join(f.home, "no-remote.git"), "--no-timer")
	f.run("--repo", filepath.Join(f.home, "a", "b"), "init", remote, "--no-timer", "--json")
	for _, args := range [][]string{
		{"--install-tools=maybe"},
		{"--install-tools="},
		{"--id", "two words"},
		{"--id", ""},
		{"--report-url", "http://example.test"},
		{"--profile="},
		{"--profile", "--json"},
		{"--profile", "--nope"},
		{"--profile", "wok", "--json"},
		{"--report-token-file", "nothing-here"},
	} {
		in(append([]string{"init", "--no-timer"}, args...)...)
	}
	in("init", "--profile")
	in("init", "--json", "--profile")
	f.env["AQT_RIG_TIMER_NAME"] = "no name"
	in("init")
	in("init", "--json")
	in("timer", "on")
	in("timer", "off")
	delete(f.env, "AQT_RIG_TIMER_NAME")
	in("timer", "off", "--json")

	held, err := lock.Take(filepath.Join(state.Open(f.home).Dir(), "upgrade.lock"))
	if err != nil {
		t.Fatal(err)
	}
	in("upgrade")
	in("upgrade", "--json")
	_ = held.Release()
	f.machine.tools = []string{"no JSON"}
	in("upgrade", "--json")
	in("upgrade", "--dry-run", "--json")
	f.machine.noScheduler = true
	in("timer", "on", "--json")
	in("timer", "off")
	in("init")
	f.write(f.repo, "rig.yaml", "nope: 1\n")
	in("timer", "on", "--json")
	in("upgrade")
	f.write(f.repo, "rig.yaml", "rig: 0.1.0\n")
	in("init", "--json")
	in("timer", "on")
}

func TestRustUpgradesOfItselfThatFail(t *testing.T) {
	t.Parallel()
	skipWithoutRust(t)
	f := withRig(t)
	in := func(args ...string) {
		f.run(append([]string{"--repo", f.repo}, args...)...)
	}
	remote := f.withRemote()
	in("self-upgrade", "")
	in("self-upgrade", "0.10.0", "0.11.0")
	in("self-upgrade", "0.9.0", "--json")
	in("self-upgrade", "0.8.0", "--json")
	in("self-upgrade", "--dry-run", "--json")
	in("timer", "on")
	in("self-upgrade", "0.9.0")
	f.machine.noScheduler = true
	in("self-upgrade", "0.10.0", "--dry-run")
	f.machine.noScheduler = false
	f.machine.refuse = true
	in("self-upgrade")
	f.machine.refuse = false
	f.write(f.repo, "rig.yaml", "sync: {every: never}\n")
	in("self-upgrade", "0.9.0")
	f.write(f.repo, "rig.yaml", "")
	released := f.version
	f.version = "dev"
	in("self-upgrade", "--dry-run")
	in("self-upgrade", "0.8.0", "--dry-run", "--json")
	f.version = released

	f.pinned(remote, ">=0.10.0")
	f.write(f.home, ".config/aqt-rig/machine.yaml", "self_upgrade: on\n")
	github := f.configure
	f.configure = func(sys *cli.System) {
		github(sys)
		sys.HandOver = func(_ context.Context, path string, _ []string) (int, error) {
			return 0, errors.New("no such program: " + filepath.Base(path))
		}
	}
	in("sync", "--dry-run", "--json")
	in("sync", "--scheduled")
	in("sync", "--scheduled", "--json")
	f.configure = github
	handed := f.handOvers(3)
	in("sync", "--scheduled", "--json")
	if len(*handed) != 1 || strings.Contains(f.out.String(), "{") {
		t.Errorf("handed over %q and printed a document of its own:\n%s", *handed, f.out.String())
	}
	held, err := lock.Take(filepath.Join(state.Open(f.home).Dir(), "upgrade.lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = held.Release() }()
	in("sync", "--scheduled")
}

// The timer's sync upgrades when an upgrade is due, and one that fails changes no exit code.
func TestRustScheduledUpgrades(t *testing.T) {
	t.Parallel()
	skipWithoutRust(t)
	f := setup(t)
	f.machine = newFakeMachine()
	f.committed()
	f.write(f.repo, "rig.yaml", "upgrade: {every: daily, managers: [mise, brew-formulae]}\n")
	in := func(args ...string) {
		f.run(append([]string{"--repo", f.repo, "sync"}, args...)...)
	}
	in("--dry-run")
	in("--scheduled", "--dry-run", "--json")
	in()
	f.machine.tools = []string{"no JSON"}
	in("--scheduled")
	in("--scheduled", "--json")
	in("--dry-run")
	if err := os.Remove(filepath.Join(state.Open(f.home).Dir(), "state.json")); err != nil {
		t.Fatal(err)
	}
	f.machine.tools = []string{"{}"}
	in("--scheduled", "--json")
	f.write(f.repo, "rig.yaml", "upgrade: {every: hourly}\n")
	in("--scheduled")
	f.write(f.repo, "rig.yaml", "rig: 0.1.0\nupgrade: {managers: [mise]}\n")
	in("--scheduled")
}
