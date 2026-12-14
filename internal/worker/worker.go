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
	"runtime"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/Aquitano/aqt-rig/internal/command"
	"github.com/Aquitano/aqt-rig/internal/lock"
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
	reported    *[]inventory
	reportedAt  time.Time
	metrics     collector
	scanAt      time.Time
	requestID   string
	replayUntil time.Time
	active      map[string]activeJob
	started     []string
	done        chan string
	binary      string
	identity    os.FileInfo
	draining    bool
}

// Run keeps a single worker per config. Missing credentials and a released config
// leave an enrolled service idle until a subsequent apply or explicit uninstall.
// Once binary, the worker's own executable, is replaced on Linux or macOS, Run claims nothing
// new and returns nil when its jobs have finished.
func Run(ctx context.Context, file, home, version, binary string, run command.Runner) error {
	held, err := lock.Take(file + ".lock")
	if err != nil {
		return err
	}
	defer func() { _ = held.Release() }()
	identity, err := os.Stat(binary)
	if err != nil {
		return fmt.Errorf("inspect the running worker: %w", err)
	}
	w := &worker{
		file: file, home: home, info: heartbeat{Version: version, Active: []string{}},
		metrics: collector{run: run}, active: make(map[string]activeJob), done: make(chan string, 64),
		binary: binary, identity: identity,
	}
	next := time.NewTimer(0)
	defer next.Stop()
	lastError := ""
	for {
		if w.draining && len(w.active) == 0 && w.requestID == "" {
			return nil
		}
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
}

func (w *worker) checkReplaced() {
	// Task Scheduler does not start a task again after exit 0, and install on Windows stops the
	// worker before it replaces the file.
	if runtime.GOOS == "windows" || w.draining {
		return
	}
	if info, err := os.Stat(w.binary); err == nil && !os.SameFile(info, w.identity) {
		log.Printf("%s was replaced: finishing current jobs, then exiting", w.binary)
		w.draining = true
	}
}

func (w *worker) reload() error {
	if w.requestID != "" && time.Now().After(w.replayUntil) {
		w.requestID = ""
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
		w.cfg, w.raw, w.scanAt, w.reported = cfg, raw, time.Time{}, nil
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
	w.checkReplaced()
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
	if w.draining {
		// With every slot in use the hub's scheduler stops counting on this worker, without a new protocol field.
		update.Slots = max(1, len(w.active))
	}
	if issue != nil {
		// Renew existing leases with the last sample, but offer no new work.
		update.Offers = []offer{}
	}
	w.skipKnownInventory(&update)
	var reply reply
	if err := w.api.post(ctx, "heartbeat", update, &reply, 0); err != nil {
		return err
	}
	w.delivered(update)
	for _, job := range w.active {
		job.watchdog.Reset(leaseLimit)
	}
	for _, id := range reply.Cancel {
		if job, ok := w.active[id]; ok {
			job.cancel()
		}
	}
	if issue != nil || len(w.active) >= w.cfg.Slots || (w.requestID == "" && (reply.idle() || len(info.Offers) == 0)) {
		return issue
	}
	return w.claim(ctx, reply.idle())
}

// The hub keeps the inventory it last received. An unchanged one goes again only hourly, which repairs a hub
// restored from a backup.
func (w *worker) skipKnownInventory(update *heartbeat) {
	if update.Inventory != nil && w.reported != nil && time.Since(w.reportedAt) < time.Hour &&
		slices.EqualFunc(*update.Inventory, *w.reported, sameInventory) {
		update.Inventory = nil
	}
}

func (w *worker) delivered(update heartbeat) {
	// After an error the next inventory is sent even if unchanged, because only an inventory clears it.
	if update.Inventory != nil || update.InventoryError != "" {
		w.reported, w.reportedAt = update.Inventory, time.Now()
	}
	w.info.Inventory, w.info.InventoryError = nil, ""
}

func (w *worker) claim(ctx context.Context, idle bool) error {
	until := time.Now().Add(4 * time.Second)
	for len(w.active) < w.cfg.Slots && time.Now().Before(until) {
		started, err := w.start(ctx)
		if err != nil || !started || idle {
			return err
		}
	}
	return nil
}

func (w *worker) start(ctx context.Context) (bool, error) {
	if w.requestID == "" {
		// A pending request still settles: its lost reply may already have assigned work.
		if w.draining {
			return false, nil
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
