package worker

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/gofrs/flock"
	"github.com/google/uuid"

	"github.com/Aquitano/aqt-rig/internal/command"
	"github.com/Aquitano/aqt-rig/internal/lock"
	"github.com/Aquitano/aqt-rig/internal/state"
)

type activeJob struct {
	cancel   context.CancelFunc
	watchdog *time.Timer
}

type worker struct {
	file, home  string
	cfg         settings
	raw         []byte
	api         client
	info        heartbeat
	metrics     collector
	scanAt      time.Time
	requestID   string
	replayUntil time.Time
	active      map[string]activeJob
	started     []string
	done        chan string
	busy, drain *flock.Flock
}

// Run keeps a single worker per config. Missing credentials and a released config
// leave an enrolled service idle until a subsequent apply or explicit uninstall.
func Run(ctx context.Context, file, home, version string, run command.Runner) error {
	held, err := lock.Take(file + ".lock")
	if err != nil {
		return err
	}
	defer func() { _ = held.Release() }()
	binary, err := os.Executable()
	if err != nil {
		return fmt.Errorf("locate running worker: %w", err)
	}
	if err := state.WriteFile(file+".running", []byte(version+"\n"+binary)); err != nil {
		return fmt.Errorf("record running worker: %w", err)
	}
	defer func() { _ = os.Remove(file + ".running") }()
	w := &worker{
		file: file, home: home, info: heartbeat{Version: version, Active: []string{}},
		metrics: collector{run: run}, active: make(map[string]activeJob), done: make(chan string, 64),
		busy: flock.New(file + ".busy"), drain: flock.New(file + ".drain"),
	}
	defer func() { _ = w.busy.Unlock() }()
	next := time.NewTimer(0)
	defer next.Stop()
	lastError := ""
	for {
		select {
		case <-ctx.Done():
			for len(w.active) != 0 {
				w.completed(<-w.done)
			}
			return nil
		case id := <-w.done:
			w.completed(id)
		case <-next.C:
			if err := w.pass(ctx); err != nil {
				if err.Error() != lastError {
					log.Print(err)
					lastError = err.Error()
				}
			} else {
				lastError = ""
			}
			next.Reset(5 * time.Second)
		}
	}
}

func (w *worker) completed(id string) {
	job := w.active[id]
	job.watchdog.Stop()
	job.cancel()
	delete(w.active, id)
	w.releaseIfIdle()
}

func (w *worker) releaseIfIdle() {
	if len(w.active) == 0 && w.requestID == "" {
		_ = w.busy.Unlock()
	}
}

func (w *worker) reload() error {
	if w.requestID != "" && time.Now().After(w.replayUntil) {
		w.requestID = ""
		w.releaseIfIdle()
	}
	raw, err := os.ReadFile(w.file)
	if err != nil {
		return fmt.Errorf("waiting for worker configuration: %w", err)
	}
	cfg := w.cfg
	changed := !bytes.Equal(raw, w.raw) || w.raw == nil
	if changed {
		cfg, err = parse(raw, w.file, w.home)
		if err != nil {
			return err
		}
	}
	token, err := readToken(cfg.TokenFile)
	if err != nil {
		return err
	}
	api := client{url: cfg.URL, token: token}
	if api != w.api {
		if len(w.active) != 0 || w.requestID != "" {
			return errors.New("waiting for jobs to finish before changing the hub connection")
		}
		w.api = api
		changed = true
	}
	if changed {
		w.cfg, w.raw, w.scanAt = cfg, raw, time.Time{}
	}
	return nil
}

const leaseLimit = 70 * time.Second

func (w *worker) refresh(ctx context.Context) error {
	cfg := w.cfg
	info := &w.info
	if time.Now().After(w.scanAt) {
		probe, cancel := context.WithTimeout(ctx, 10*time.Second)
		info.scan(probe, cfg)
		cancel()
		w.scanAt = time.Now().Add(time.Minute)
	}
	info.Slots, info.Reserve, info.OnBattery = cfg.Slots, cfg.Reserve, cfg.OnBattery
	info.TurnstashID = cfg.TurnstashID
	checkPower := !cfg.OnBattery && len(info.Offers) > 0
	readings, err := w.metrics.collect(ctx, cfg.Volume, checkPower)
	if err != nil {
		return err
	}
	if cfg.Volume == w.home {
		readings.Volume = "Home"
	}
	info.Sample = readings
	return nil
}

func (w *worker) pass(ctx context.Context) error {
	issue := w.reload()
	if issue == nil {
		issue = w.refresh(ctx)
	}
	if issue != nil && len(w.active) == 0 {
		return issue
	}
	info := &w.info
	info.Active = slices.AppendSeq(info.Active[:0], maps.Keys(w.active))
	slices.Sort(info.Active)
	update := *info
	if issue != nil {
		// Renew existing leases with the last sample, but offer no new work.
		update.Offers = []offer{}
	}
	var reply reply
	if err := w.api.post(ctx, "heartbeat", update, &reply, 0); err != nil {
		return err
	}
	info.Inventory, info.InventoryError = nil, ""
	for _, job := range w.active {
		job.watchdog.Reset(leaseLimit)
	}
	for _, id := range reply.Cancel {
		if job, ok := w.active[id]; ok {
			job.cancel()
		}
	}
	if issue != nil || len(w.active) >= w.cfg.Slots || (w.requestID == "" && (reply.Reserved || len(info.Offers) == 0)) {
		return issue
	}
	return w.claim(ctx, reply.Reserved)
}

func (w *worker) claim(ctx context.Context, reserved bool) error {
	if !w.busy.Locked() {
		if ok, err := w.busy.TryLock(); err != nil || !ok {
			return err
		}
	}
	defer w.releaseIfIdle()
	until := time.Now().Add(4 * time.Second)
	for len(w.active) < w.cfg.Slots && time.Now().Before(until) {
		started, err := w.start(ctx)
		if err != nil || !started || reserved {
			return err
		}
	}
	return nil
}

func (w *worker) start(ctx context.Context) (bool, error) {
	if w.requestID == "" {
		// A drain blocks fresh requests. A missing reply may already have assigned work.
		if ok, err := w.drain.TryLock(); err != nil || !ok {
			return false, err
		}
		if err := w.drain.Unlock(); err != nil {
			return false, err
		}
		id, err := uuid.NewRandom()
		if err != nil {
			return false, err
		}
		w.requestID = id.String()
		// Replays share one window so repeated errors cannot prevent a drain.
		w.replayUntil = time.Now().Add(90 * time.Second)
	}
	attempt, cancel := context.WithDeadline(ctx, w.replayUntil)
	job, err := w.api.claim(attempt, w.requestID)
	cancel()
	if err != nil {
		if !time.Now().Before(w.replayUntil) {
			w.requestID = ""
		}
		return false, err
	}
	w.requestID = ""
	if job == nil {
		return false, nil
	}
	if _, running := w.active[job.ID]; running || slices.Contains(w.started, job.ID) {
		return false, fmt.Errorf("job %s was already started", job.ID)
	}
	w.started = append(w.started, job.ID)
	if len(w.started) > 1024 {
		w.started = w.started[1:]
	}
	child, cancel := context.WithCancel(ctx)
	w.active[job.ID] = activeJob{cancel: cancel, watchdog: time.AfterFunc(leaseLimit, cancel)}
	api, cfg := w.api, w.cfg
	go func() {
		if err := api.perform(child, cfg, job); err != nil {
			log.Print(err)
		}
		w.done <- job.ID
	}()
	return true, nil
}

func Check(file, home string) error {
	raw, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	cfg, err := parse(raw, filepath.Clean(file), home)
	if err != nil {
		return err
	}
	_, err = readToken(cfg.TokenFile)
	return err
}
