package worker

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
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
	hubDigest   string
	metrics     collector
	scanAt      time.Time
	requestID   string
	replayUntil time.Time
	nextBeat    time.Time
	lastReply   reply
	offering    bool
	active      map[string]activeJob
	started     []string
	done        chan string
	binary      string
	identity    os.FileInfo
	draining    bool
	swept       []string
	unusable    error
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
	return Service{File: file, Home: home, Binary: binary, Run: run}.serve(ctx, version, held)
}

// RunScheduled lets the Windows installer finish probing the lock for startup.
func (s Service) RunScheduled(ctx context.Context, version string) error {
	held, err := scheduledLock(s.File+".lock", time.Sleep)
	if err != nil {
		return err
	}
	return s.serve(ctx, version, held)
}

func scheduledLock(path string, wait func(time.Duration)) (*lock.Lock, error) {
	for _, delay := range []time.Duration{10, 25, 50} {
		held, err := lock.Take(path)
		if !errors.Is(err, lock.ErrHeld) {
			return held, err
		}
		wait(delay * time.Millisecond)
	}
	return lock.Take(path)
}

func (s Service) serve(ctx context.Context, version string, held *lock.Lock) error {
	defer func() { _ = held.Release() }()
	identity, err := os.Stat(s.Binary)
	if err != nil {
		return fmt.Errorf("inspect the running worker: %w", err)
	}
	version, _ = label(version)
	w := &worker{
		file: s.File, home: s.Home, info: heartbeat{Version: version, Active: []string{}},
		metrics: collector{run: s.Run, rebootMarker: rebootMarker}, active: make(map[string]activeJob), done: make(chan string, 64),
		binary: s.Binary, identity: identity,
	}
	next := time.NewTimer(0)
	defer next.Stop()
	lastError := ""
	logged := func(err error) {
		if err == nil {
			lastError = ""
		} else if err.Error() != lastError {
			log.Print(err)
			lastError = err.Error()
		}
	}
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
			logged(w.refill(ctx))
		case <-next.C:
			logged(w.pass(ctx))
			next.Reset(time.Until(w.nextBeat))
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
	if err := standalone(w.file); err != nil {
		return err
	}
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
		w.cfg, w.raw, w.scanAt = cfg, raw, time.Time{}
		w.sweep(cfg.jobs)
	}
	return nil
}

// probe checks the job folders when the scan is due, and on every pass after a failed check until
// one works, which makes the scan due. It runs before refresh, which moves the scan on.
func (w *worker) probe() error {
	if w.unusable != nil || time.Now().After(w.scanAt) {
		failed := w.unusable != nil
		w.unusable = w.cfg.checkJobFolders()
		if failed && w.unusable == nil {
			w.scanAt = time.Time{}
		}
	}
	return w.unusable
}

// sweep removes finished job folders a previous run left in jobs, the first time this run uses it. The
// lock Run holds keeps every other worker with this config, and so with these job folders, away.
func (w *worker) sweep(jobs string) {
	if slices.Contains(w.swept, jobs) {
		return
	}
	w.swept = append(w.swept, jobs)
	entries, err := os.ReadDir(jobs)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			log.Printf("clean up job folders: %v", err)
		}
		return
	}
	for _, entry := range entries {
		folder := filepath.Join(jobs, entry.Name())
		if entry.IsDir() {
			if _, err := os.Lstat(filepath.Join(folder, activeMarker)); !errors.Is(err, fs.ErrNotExist) {
				log.Printf("leave unconfirmed job folder %s in place", folder)
				continue
			}
		}
		if err := removeJobFolder(folder); err != nil {
			log.Print(err)
		}
	}
}

const (
	leaseLimit   = 70 * time.Second
	beatInterval = 5 * time.Second
	holdMargin   = 500 * time.Millisecond
)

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

// prepare readies the next heartbeat. A volume that cannot hold job folders still lets the
// heartbeat go out, without offers.
func (w *worker) prepare(ctx context.Context) (unusable, err error) {
	if err := w.reload(); err != nil {
		return nil, err
	}
	unusable = w.probe()
	return unusable, w.refresh(ctx)
}

// pass sends a heartbeat and then claims work. The next pass starts beatInterval after this one started, also when
// a claim waited for a job.
func (w *worker) pass(ctx context.Context) error {
	w.nextBeat = time.Now().Add(beatInterval)
	w.lastReply = reply{}
	w.checkReplaced()
	unusable, issue := w.prepare(ctx)
	if issue != nil && len(w.active) == 0 {
		return issue
	}
	if issue == nil {
		issue = unusable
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
		// Renew existing leases, but offer no new work.
		update.Offers = []offer{}
	}
	w.digestInventory(&update)
	var reply reply
	if err := w.api.post(ctx, "heartbeat", update, &reply, 0); err != nil {
		return err
	}
	w.delivered(update, reply)
	w.lastReply, w.offering = reply, len(update.Offers) != 0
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
	return w.claim(ctx, reply)
}

// The hub keeps the inventory it last received and answers with that inventory's digest, so a scan that finds
// the same inventory sends only the digest.
func (w *worker) digestInventory(update *heartbeat) {
	if update.Inventory == nil {
		return
	}
	data, err := json.Marshal(update.Inventory)
	if err != nil {
		return
	}
	sum := sha256.Sum256(data)
	update.InventoryDigest = hex.EncodeToString(sum[:8])
	if update.InventoryDigest == w.hubDigest {
		update.Inventory = nil
	}
}

func (w *worker) delivered(update heartbeat, r reply) {
	if update.InventoryDigest != "" {
		w.hubDigest = r.InventoryDigest
		// A hub that holds another inventory, or names none, gets this one in full with the next heartbeat.
		if update.Inventory == nil && r.InventoryDigest != update.InventoryDigest {
			return
		}
	}
	w.info.Inventory, w.info.InventoryError = nil, ""
}

// claim fills free slots. Toward a hub that holds claims open, each claim waits for a job for the whole seconds left
// until shortly before the next heartbeat is due.
func (w *worker) claim(ctx context.Context, r reply) error {
	end := w.nextBeat.Add(-holdMargin)
	for {
		wait := 0
		if !r.idle() {
			wait = max(0, min(r.ClaimWait, int(time.Until(end)/time.Second)))
		}
		started, err := w.start(ctx, wait, r.ClaimWait > 0)
		if err != nil || !started || r.idle() || len(w.active) >= w.cfg.Slots || !time.Now().Before(end) {
			return err
		}
	}
}

// refill claims for the slot a finished job freed, toward a hub that holds claims open, so a job submitted since the
// last heartbeat does not wait for the next one.
func (w *worker) refill(ctx context.Context) error {
	w.checkReplaced()
	r := w.lastReply
	if r.ClaimWait == 0 || r.Reserved || !w.offering || w.draining || len(w.active) >= w.cfg.Slots ||
		!time.Now().Before(w.nextBeat.Add(-holdMargin)) {
		return nil
	}
	return w.claim(ctx, r)
}

func (w *worker) start(ctx context.Context, wait int, holds bool) (bool, error) {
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
	deadline := w.replayUntil
	if holds && w.nextBeat.Before(deadline) {
		// Toward a hub that holds claims, a claim and its retries end when the next heartbeat is due, so a stalled
		// claim never delays it.
		deadline = w.nextBeat
	}
	attempt, cancel := context.WithDeadline(ctx, deadline)
	job, err := w.api.claim(attempt, w.requestID, wait)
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
	if err := standalone(w.file); err != nil {
		return false, err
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
	if err := standalone(file); err != nil {
		return err
	}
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
