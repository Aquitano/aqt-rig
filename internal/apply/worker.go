package apply

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"

	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/links"
	"github.com/Aquitano/aqt-rig/internal/lock"
	"github.com/Aquitano/aqt-rig/internal/worker"
)

const (
	workerPolicy  = "~/.config/argus/rig-worker.json"
	workerService = "argus-service"
	managedWorker = "ARGUS_MANAGED"
)

// The Go bridge can close admission. Only a managed Rust worker can publish a new generation.
func (r *run) prepareWorker() error {
	if r.opts.DryRun {
		return nil
	}
	path := config.ExpandHome(workerPolicy, r.env.Home)
	installed := r.installedWorker()
	at := r.stepAt(workerService)
	declared := at >= 0 && at < len(r.verdicts) && r.verdicts[at].decision == config.Holds
	if declared {
		_, declared = r.plan.Calls[at].Env[managedWorker]
	}
	if !declared && installed == nil {
		// Installation can finish just before an interrupt stops the step record being saved.
		if _, err := os.Lstat(path + ".activation"); errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if _, owned, err := r.store.Records(workerPolicy); err != nil || !owned {
			return err
		}
	}
	if err := links.Reach(path, r.env.Home, r.env.Repo); err != nil {
		return err
	}
	if declared {
		same, err := r.sameWorker(path, r.plan.Calls[at], installed)
		if same {
			return nil
		}
		if err != nil {
			return errors.Join(err, suspendWorker(path))
		}
	}
	return suspendWorker(path)
}

func (r *run) installedWorker() map[string]string {
	for _, step := range r.installed {
		if step.Name == workerService && step.Env[managedWorker] != "" && !step.Released {
			return step.Env
		}
	}
	return nil
}

func (r *run) sameWorker(path string, call config.Call, installed map[string]string) (bool, error) {
	step, missing, exposed := r.step(call)
	if len(exposed) != 0 {
		return false, fmt.Errorf("%s: %w", workerService, config.ExposedError(exposed))
	}
	if len(missing) != 0 {
		return false, nil
	}
	env := step.Run.Env
	text := env["ARGUS_POLICY"]
	if err := worker.ValidatePolicy([]byte(text), path, r.env.Home); err != nil {
		return false, fmt.Errorf("%s: %w", workerService, err)
	}
	if !maps.Equal(installed, env) {
		return false, nil
	}
	if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() {
		return false, nil //nolint:nilerr // A missing or unreadable file also requires suspension.
	}
	live, err := os.ReadFile(path)
	return err == nil && string(live) == text, nil
}

func suspendWorker(path string) error {
	held, err := lock.Wait(path + ".admission")
	if err != nil {
		return fmt.Errorf("suspend the Argus worker: %w", err)
	}
	defer func() { _ = held.Release() }()
	if err := writeSuspension(path + ".activation"); err != nil {
		return fmt.Errorf("suspend the Argus worker: write the activation: %w", err)
	}
	return nil
}

// Write in place under the worker's admission lock. A torn record denies grants. The reserved
// generation can never match a pending Rust publish, which always needs a fresh UUID.
func writeSuspension(path string) error {
	const suspended = `{"version":1,"state":{"suspended":{"generation":"rig"}}}`
	before, err := os.Lstat(path)
	flags := os.O_WRONLY
	switch {
	case errors.Is(err, fs.ErrNotExist):
		flags |= os.O_CREATE | os.O_EXCL
	case err != nil:
		return err
	case !before.Mode().IsRegular() || links.IsLink(before):
		return errors.New("the activation is not a regular file")
	}
	file, err := os.OpenFile(path, flags, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if before != nil && !os.SameFile(before, info) {
		return errors.New("the activation changed during suspension")
	}
	if _, err := file.WriteString(suspended); err != nil {
		return err
	}
	if err := file.Truncate(int64(len(suspended))); err != nil {
		return err
	}
	return file.Sync()
}
