package cli_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// withJobs makes module base declare two daily jobs: stamp, which adds a line to ~/stamps, and
// broken, which exits 3.
func (f *fixture) withJobs() {
	f.t.Helper()
	f.write(f.repo, "base/rig.ts", "import { shell, type Machine } from \"aqt-rig\";\n\nexport function base(m: Machine) {\n"+
		"  m.job(\"stamp\", { run: shell`echo ran >> \"$HOME/stamps\"`, every: \"daily\" });\n"+
		"  m.job(\"broken\", { run: shell`exit 3`, every: \"daily\", limit: \"1m\" });\n}\n")
}

type jobsJSON struct {
	Jobs struct {
		Declared []struct {
			Name      string  `json:"name"`
			LastStart *string `json:"last_start"`
			Error     string  `json:"error"`
			DueAt     *string `json:"due_at"`
		} `json:"declared"`
		HeldBack []string `json:"held_back"`
	} `json:"jobs"`
	Health struct {
		Findings []finding `json:"findings"`
	} `json:"health"`
}

type finding struct {
	Code string `json:"code"`
}

func (f *fixture) jobsStatus() jobsJSON {
	f.t.Helper()
	var s jobsJSON
	if err := json.Unmarshal([]byte(f.expect(0, "--repo", f.repo, "status", "--json")), &s); err != nil {
		f.t.Fatal(err)
	}
	return s
}

func (f *fixture) stamps() int {
	data, err := os.ReadFile(filepath.Join(f.home, "stamps"))
	if err != nil {
		return 0
	}
	return strings.Count(string(data), "ran\n")
}

func TestTheTimersJobsRunRunsEachDueJobOnceAndStatusShowsTheOneThatFailed(t *testing.T) {
	f := setup(t)
	f.withJobs()
	f.committed()
	out := f.expect(1, "--repo", f.repo, "jobs", "run", "--scheduled")
	if f.stamps() != 1 || !strings.Contains(out, "stamp: done in") || !strings.Contains(out, "broken: failed after 0s: exit status 3") {
		t.Errorf("the first run, %d stamps:\n%s", f.stamps(), out)
	}
	if out := f.expect(0, "--repo", f.repo, "jobs", "run", "--scheduled"); f.stamps() != 1 || !strings.Contains(out, "no job was due") {
		t.Errorf("the second run in the same interval, %d stamps:\n%s", f.stamps(), out)
	}

	s := f.jobsStatus()
	if len(s.Jobs.Declared) != 2 || s.Jobs.Declared[0].Error != "" || s.Jobs.Declared[0].DueAt == nil || s.Jobs.Declared[1].Error != "exit status 3" {
		t.Errorf("status --json jobs: %+v", s.Jobs)
	}
	if !slices.Contains(s.Health.Findings, finding{"job-failed"}) {
		t.Errorf("health: %+v", s.Health)
	}
	if out := f.expect(0, "--repo", f.repo, "status"); !strings.Contains(out, "job       broken failed, just now: exit status 3\n") {
		t.Errorf("status:\n%s", out)
	}
}

// The timer's run holds every job back while a config file has uncommitted changes, as sync's
// apply does, and a job named by hand runs what the working tree says.
func TestTheTimersJobsRunHoldsBackOnAnUncommittedConfigEdit(t *testing.T) {
	f := setup(t)
	f.committed()
	f.withJobs()
	out := f.expect(0, "--repo", f.repo, "jobs", "run", "--scheduled")
	if f.stamps() != 0 || !strings.Contains(out, "base/rig.ts differs from HEAD; no job runs, the next run catches up") || strings.Contains(out, "no job was due") {
		t.Errorf("a held run, %d stamps:\n%s", f.stamps(), out)
	}
	if s := f.jobsStatus(); !slices.Equal(s.Jobs.HeldBack, []string{filepath.Join(f.repo, "base", "rig.ts")}) {
		t.Errorf("status --json jobs: %+v", s.Jobs)
	}
	if f.expect(0, "--repo", f.repo, "jobs", "run", "stamp"); f.stamps() != 1 {
		t.Errorf("a job named by hand did not run")
	}
}
