package worker

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/lock"
)

// Read the actual documents written by TestRigDesignWorkerPolicy. The only
// project is a disposable local clone with a readable HEAD.
func TestRigDesignOffers(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	repo, _ := gitRepo(t, 0)
	for _, mode := range []string{"keys", "whole", "legacy"} {
		path := filepath.Join(os.Getenv("RIG_PROBE"), mode+".json")
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		cfg, err := parse(raw, path, t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		if project, exists := cfg.Projects["aqt-rig"]; exists {
			project.Repo = repo
			cfg.Projects["aqt-rig"] = project
		}
		var beat heartbeat
		beat.scan(t.Context(), cfg)
		want := 3
		if mode == "whole" {
			want = 0
		}
		if len(beat.Offers) != want {
			t.Fatalf("%s gave %d offers, expected %d", mode, len(beat.Offers), want)
		}
		t.Logf("%s after monitoring-only apply: %d offers", mode, want)
	}
}

// Include combinations Go can encode even though the Hub must reject them.
func TestRigDesignCompletions(t *testing.T) {
	var rows []completion
	for _, state := range []outcome{succeeded, failed, cancelled, timedOut} {
		for _, exit := range []int{0, -1, 1} {
			rows = append(rows, completion{State: state, ExitCode: exit})
		}
	}
	data, err := json.Marshal(rows)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(os.Getenv("RIG_PROBE"), "completions.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
}

// An experiment at the last decision before starting a command. The worker
// already validated w.raw at heartbeat time. Any change requires a new offer.
func stillOffered(w *worker, job assignment) bool {
	raw, err := os.ReadFile(w.file)
	if err != nil || !bytes.Equal(raw, w.raw) {
		return false
	}
	token, err := readToken(w.cfg.TokenFile)
	if err != nil || token != w.api.token {
		return false
	}
	_, ok := w.cfg.Projects[job.Project].Jobs[job.Task]
	return ok
}

func sampleWorker(t testing.TB, count int) *worker {
	t.Helper()
	home := t.TempDir()
	w := &worker{file: filepath.Join(home, "worker.json"), home: home}
	jobs := map[string]recipe{}
	for i := range count {
		jobs[fmt.Sprintf("task-%d", i)] = recipe{Command: []string{"go", "test", "./..."}}
	}
	data, err := json.Marshal(settings{URL: "https://hub.example.org", TokenFile: "token", Slots: 1, Volume: ".",
		Projects: map[string]project{"demo": {Repo: "repo", Jobs: jobs}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(w.file, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "token"), []byte("example"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := w.reload(); err != nil {
		t.Fatal(err)
	}
	return w
}

func TestRigDesignAdmission(t *testing.T) {
	job := assignment{Project: "demo", Task: "task-0"}
	for _, change := range []string{"omitted", "empty", "invalid", "rotated", "missing"} {
		t.Run(change, func(t *testing.T) {
			w := sampleWorker(t, 3)
			if !stillOffered(w, job) || stillOffered(w, assignment{Project: "demo", Task: "unknown"}) {
				t.Fatal("wrong initial offers")
			}
			file, data := w.file, `{"url":"https://hub.example.org","tokenFile":"token"}`
			switch change {
			case "empty":
				data = `{"url":"https://hub.example.org","tokenFile":"token","projects":{}}`
			case "invalid":
				data = "{"
			case "rotated":
				file, data = w.cfg.TokenFile, "replacement"
			case "missing":
				w.file = filepath.Join(w.home, "missing")
			}
			if err := os.WriteFile(file, []byte(data), 0600); err != nil {
				t.Fatal(err)
			}
			if stillOffered(w, job) {
				t.Fatal("stale claim allowed")
			}
		})
	}
}

// Model only the last check and handoff. The marker is a synthetic generation
// name. A real activation must also bind the validated policy and executable.
func admit(w *worker, job assignment, offered string, start func() error) (bool, error) {
	held, err := lock.Take(w.file + ".admission")
	if err != nil {
		return false, err
	}
	defer func() { _ = held.Release() }()
	active, err := os.ReadFile(w.file + ".generation")
	if err != nil || offered == "" || string(active) != offered || !stillOffered(w, job) {
		return false, err
	}
	err = start()
	return err == nil, err
}

func TestRigDesignGeneration(t *testing.T) {
	// A second process models a writer attempting withdrawal during handoff.
	if os.Getenv("RIG_PROBE_WRITER") == "1" {
		if held, err := lock.Take("worker.json.admission"); !errors.Is(err, lock.ErrHeld) {
			if held != nil {
				_ = held.Release()
			}
			t.Fatalf("expected contention at launch, got %v", err)
		}
		return
	}
	w := sampleWorker(t, 3)
	job := assignment{Project: "demo", Task: "task-0"}
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	starts := 0
	launch := func() error {
		starts++
		writer := exec.CommandContext(t.Context(), binary, "-test.run=^TestRigDesignGeneration$")
		writer.Dir = w.home
		writer.Env = append(os.Environ(), "RIG_PROBE_WRITER=1")
		return writer.Run()
	}
	publish := func(generation string) {
		t.Helper()
		held, err := lock.Take(w.file + ".admission")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(w.file+".generation", []byte(generation), 0600); err != nil {
			t.Fatal(err)
		}
		ok, err := admit(w, job, generation, launch)
		if ok || !errors.Is(err, lock.ErrHeld) {
			t.Fatalf("admission during replacement: %v, %v", ok, err)
		}
		if err := held.Release(); err != nil {
			t.Fatal(err)
		}
	}
	check := func(generation string, want bool) {
		t.Helper()
		if ok, err := admit(w, job, generation, launch); err != nil || ok != want {
			t.Fatalf("offer %q got %v, %v, want %v", generation, ok, err, want)
		}
	}
	if ok, err := admit(w, job, "first", launch); ok || !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a missing marker must prevent admission")
	}
	publish("first")
	check("first", true)
	publish("")
	check("first", false)
	check("", false)
	publish("second")
	if !stillOffered(w, job) {
		t.Fatal("the policy bytes and token should still match")
	}
	check("first", false)
	check("second", true)
	if starts != 2 {
		t.Fatalf("got %d launches", starts)
	}
}

func BenchmarkRigDesignAdmission(b *testing.B) {
	for _, count := range []int{3, 256} {
		w := sampleWorker(b, count)
		job := assignment{Project: "demo", Task: "task-0"}
		b.Run(fmt.Sprintf("%d/check", count), func(b *testing.B) {
			for b.Loop() {
				if err := Check(w.file, w.home); err != nil {
					b.Fatal(err)
				}
			}
		})
		b.Run(fmt.Sprintf("%d/unchanged", count), func(b *testing.B) {
			for b.Loop() {
				if !stillOffered(w, job) {
					b.Fatal("unexpected refusal")
				}
			}
		})
	}
}
