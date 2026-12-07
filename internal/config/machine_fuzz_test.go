package config_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/config"
)

// FuzzMachine reads any machine.yaml, and what it reads, or any machine it could hold, is read back
// the same after SaveMachine, which a second save leaves unchanged.
func FuzzMachine(f *testing.F) {
	f.Add([]byte("repo: ~/dotfiles\nprofile: work\nid: m-1\nreport:\n  url: https://hub.example/r\nextensions: off\n"), "/r", "p", "id.1", "http://127.0.0.1:8/x", false)
	f.Add([]byte("repo: [x]\nid:\n"), "C:\\Users\\a b", "#: x\n", "", "", true)
	f.Fuzz(func(t *testing.T, data []byte, repo, profile, id, report string, off bool) {
		home := t.TempDir()
		path := config.MachineFile(home)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		read, err := config.LoadMachine(home)
		if err == nil {
			roundTrip(t, home, read)
		}
		if strings.HasPrefix(repo, "~") || id != "" && config.CheckID(id) != nil || report != "" && config.CheckReportURL(report) != nil {
			return
		}
		roundTrip(t, home, config.Machine{Repo: repo, Profile: profile, ID: id, ReportURL: report, ExtensionsOff: off})
	})
}

func roundTrip(t *testing.T, home string, machine config.Machine) {
	t.Helper()
	if _, err := config.SaveMachine(home, machine); err != nil {
		t.Fatalf("SaveMachine(%+v): %v", machine, err)
	}
	got, err := config.LoadMachine(home)
	if err != nil || got != machine {
		data, _ := os.ReadFile(config.MachineFile(home))
		t.Fatalf("saved %+v, read back %+v, %v\n%q", machine, got, err, data)
	}
	if changed, err := config.SaveMachine(home, machine); err != nil || changed {
		t.Fatalf("a second SaveMachine changed the file: %v", err)
	}
}
