//! The loop of the worker: a heartbeat every few seconds, and claims while there is room for a job.

use std::collections::{BTreeMap, BTreeSet, VecDeque};
use std::fs;
use std::io;
use std::path::{Path, PathBuf};
use std::sync::mpsc::{Receiver, RecvTimeoutError, Sender, channel};
use std::thread;
use std::time::{Duration, Instant};

use rig_native::atomic::{make_private_folder, private_draft, with_suffix};
use rig_native::if_there;
use rig_native::lock::{Lock, LockError};
use rig_system::Programs;
use rig_tools::{Http, Interrupt};
use rig_worker::protocol::{
    Assignment, Heartbeat, Inventory, ProtocolError, Reply, Sample, inventory_digest, label,
};
use rig_worker::{Authority, Claim, Denied, Gate, Grant, Policy, Refused};

use crate::checkout;
use crate::host::{Allowed, Host};
use crate::hub::{Hub, HubError, REQUEST, pause};
use crate::inventory;
use crate::job::{Attempt, perform};
use crate::telemetry::{Collector, TelemetryError};
use crate::{Lasting, Log};

/// The scan of repositories and agent files.
const SCAN_LIMIT: Duration = Duration::from_secs(10);
/// A claim the Hub holds open ends this long before the next heartbeat is due.
const HOLD_MARGIN: Duration = Duration::from_millis(500);

/// When the worker does what. Only a test needs another one than the default, which the Hub expects.
#[derive(Clone, Copy, Debug)]
pub struct Timing {
    pub beat: Duration,
    pub scan: Duration,
    /// A job ends when no heartbeat arrived for this long, before the Hub gives it up.
    pub lease: Duration,
    /// How long a claim without an answer is sent again.
    pub replay: Duration,
}

impl Default for Timing {
    fn default() -> Self {
        Self {
            beat: Duration::from_secs(5),
            scan: Duration::from_mins(1),
            lease: Duration::from_secs(70),
            replay: Duration::from_secs(90),
        }
    }
}

/// Everything a worker needs of the machine.
pub struct Setup {
    pub config: PathBuf,
    pub authority: Authority,
    pub host: Host,
    pub http: Http,
    pub programs: Box<dyn Programs + Send>,
    /// What the heartbeat calls this build.
    pub version: String,
    /// This program. Once another file takes its place, the worker finishes its jobs and ends.
    pub binary: PathBuf,
    pub timing: Timing,
    pub log: Log,
    /// Ends the programs the worker itself runs. [`Stop`] raises it.
    pub interrupt: Interrupt,
}

#[derive(Debug, thiserror::Error)]
pub enum StartError {
    #[error(transparent)]
    Lock(#[from] LockError),
    #[error("inspect the running worker: {0}")]
    Binary(io::Error),
}

/// Ends a worker from anywhere. Its jobs are cancelled, and the Hub is told so.
#[derive(Clone)]
pub struct Stop {
    interrupt: Interrupt,
    events: Sender<Event>,
}

impl Stop {
    pub fn stop(&self) {
        self.interrupt.raise();
        // A worker that is gone needs no stop.
        let _ = self.events.send(Event::Stop);
    }
}

enum Event {
    Stop,
    Finished(String),
    Answered { request: u64, answer: Result<Vec<u8>, HubError> },
}

/// Why a pass of the loop did not do all it could. The next one tries again.
#[derive(Debug, thiserror::Error)]
enum Trouble {
    #[error("stopping")]
    Stopped,
    #[error(transparent)]
    Denied(#[from] Denied),
    #[error("waiting for jobs to finish before changing the hub connection")]
    OtherHub,
    #[error("volume {path} cannot hold job folders: {source}")]
    Volume { path: PathBuf, source: io::Error },
    #[error(transparent)]
    Telemetry(#[from] TelemetryError),
    #[error(transparent)]
    Hub(#[from] HubError),
    #[error(transparent)]
    Protocol(#[from] ProtocolError),
    #[error("encode a request: {0}")]
    Encode(#[from] serde_json::Error),
    #[error(transparent)]
    Refused(Box<Refused>),
    #[error("start a thread: {0}")]
    Thread(io::Error),
}

struct ActiveJob {
    interrupt: Interrupt,
    /// Each message starts the lease anew.
    lease: Sender<()>,
}

/// A claim whose answer may have been lost. It keeps the Hub and the grant it was made under.
struct Pending {
    claim: Claim,
    hub: Hub,
    until: Instant,
}

/// What the last scan of the disk found and the Hub does not have yet.
#[derive(Default)]
struct Scanned {
    heads: BTreeMap<String, String>,
    config_head: Option<String>,
    inventory: Option<Vec<Inventory>>,
    inventory_error: Option<String>,
}

pub struct Worker {
    setup: Setup,
    gate: Gate,
    version: String,
    file: FileId,
    /// Keeps a second worker with this config away.
    _lock: Lock,
    sender: Sender<Event>,
    events: Receiver<Event>,
    finished: VecDeque<String>,
    requests: u64,
    is_stopped: bool,
    is_draining: bool,
    grant: Option<Grant>,
    hub: Option<Hub>,
    collector: Collector,
    sample: Option<Sample>,
    scanned: Scanned,
    /// What the Hub last said it holds.
    hub_inventory: Option<String>,
    next_scan: Option<Instant>,
    is_volume_bad: bool,
    swept: Vec<PathBuf>,
    next_beat: Instant,
    reply: Reply,
    is_offering: bool,
    pending: Option<Pending>,
    active: BTreeMap<String, ActiveJob>,
    trouble: Lasting,
    scan_troubles: Lasting,
}

/// The Windows installer briefly takes this lock to see whether its task has started.
fn scheduled_lock(path: &Path, mut wait: impl FnMut(Duration)) -> Result<Lock, LockError> {
    for delay in [10, 25, 50] {
        match Lock::take(path) {
            Err(LockError::Held(_)) => wait(Duration::from_millis(delay)),
            result => return result,
        }
    }
    Lock::take(path)
}

impl Worker {
    /// Takes the config's lock, so only one worker runs for it.
    pub fn new(setup: Setup) -> Result<(Self, Stop), StartError> {
        let lock = Lock::take(&with_suffix(&setup.config, ".lock"))?;
        Self::with_lock(setup, lock)
    }

    /// The task launched by the Windows service installer.
    pub fn scheduled(setup: Setup) -> Result<(Self, Stop), StartError> {
        let lock = scheduled_lock(&with_suffix(&setup.config, ".lock"), thread::sleep)?;
        Self::with_lock(setup, lock)
    }

    fn with_lock(setup: Setup, lock: Lock) -> Result<(Self, Stop), StartError> {
        let file = FileId::of(&setup.binary).map_err(StartError::Binary)?;
        let (sender, events) = channel();
        let stop = Stop { interrupt: setup.interrupt.clone(), events: sender.clone() };
        let worker = Self {
            gate: Gate::new(setup.authority.clone(), setup.host.home.clone()),
            version: label(&setup.version).text.into(),
            file,
            _lock: lock,
            sender,
            events,
            finished: VecDeque::new(),
            requests: 0,
            is_stopped: false,
            is_draining: false,
            grant: None,
            hub: None,
            collector: Collector::new(),
            sample: None,
            scanned: Scanned::default(),
            hub_inventory: None,
            next_scan: None,
            is_volume_bad: false,
            swept: Vec::new(),
            next_beat: Instant::now(),
            reply: Reply::default(),
            is_offering: false,
            pending: None,
            active: BTreeMap::new(),
            trouble: Lasting::default(),
            scan_troubles: Lasting::default(),
            setup,
        };
        Ok((worker, stop))
    }

    /// Works until it is stopped, or its program was replaced and its jobs are done. Without a config
    /// or a token it waits for them, since an apply may be about to bring them.
    pub fn run(mut self) {
        while !(self.is_stopped
            || self.is_draining && self.active.is_empty() && self.pending.is_none())
        {
            // `Stop` raises the shared interrupt before it queues the event. A finished job can be
            // waiting at the same time, so inspect the flag before giving the slot to another job.
            if self.setup.interrupt.is_raised() {
                self.is_stopped = true;
                break;
            }
            let next = match self.finished.pop_front() {
                Some(id) => Ok(Event::Finished(id)),
                None => self.events.recv_timeout(left_until(self.next_beat)),
            };
            let done = match next {
                Ok(Event::Stop) => Err(Trouble::Stopped),
                Ok(Event::Finished(id)) => {
                    self.active.remove(&id);
                    self.refill()
                }
                // Nobody waits for this answer any more.
                Ok(Event::Answered { .. }) => Ok(()),
                Err(RecvTimeoutError::Timeout | RecvTimeoutError::Disconnected) => self.pass(),
            };
            self.note(done);
        }
        self.active.values().for_each(|job| job.interrupt.raise());
        for id in std::mem::take(&mut self.finished) {
            self.active.remove(&id);
        }
        while !self.active.is_empty() {
            if let Ok(Event::Finished(id)) = self.events.recv() {
                self.active.remove(&id);
            }
        }
    }

    /// Logs a trouble once, however many passes it lasts.
    fn note(&mut self, done: Result<(), Trouble>) {
        match done {
            Err(Trouble::Stopped) => self.is_stopped = true,
            done => {
                self.trouble.now(done.err().map(|trouble| trouble.to_string()), &self.setup.log)
            }
        }
    }

    /// Sends a heartbeat and then claims work. The next pass starts a beat after this one started,
    /// also when a claim waited for a job.
    fn pass(&mut self) -> Result<(), Trouble> {
        self.next_beat = Instant::now() + self.setup.timing.beat;
        self.reply = Reply::default();
        self.is_offering = false;
        self.notice_replacement();
        let trouble = self.prepare().err();
        // Without offers a heartbeat still renews leases, and shows a suspended machine as online.
        let still_beats = match &trouble {
            None | Some(Trouble::Volume { .. } | Trouble::Denied(Denied::Inactive(_))) => true,
            Some(_) => !self.active.is_empty(),
        };
        let (Some(grant), Some(hub), Some(sample), true) =
            (self.grant.clone(), self.hub.clone(), self.sample.clone(), still_beats)
        else {
            return trouble.map_or(Ok(()), Err);
        };
        let offers = grant.offer(|id, _| self.scanned.heads.get(id).cloned());
        let has_offers = trouble.is_none() && !offers.offers().is_empty();
        let mut beat = self.heartbeat(grant.policy(), sample);
        if has_offers {
            beat.offers = offers.offers().into();
        }
        let answer = self.ask(&hub, "heartbeat", serde_json::to_vec(&beat)?, REQUEST)?;
        let reply = Reply::decode(&answer)?;
        self.delivered(&beat, &reply);
        for job in self.active.values() {
            // A job whose lease ran out is ending already.
            let _ = job.lease.send(());
        }
        for id in &reply.cancel {
            if let Some(job) = self.active.get(id) {
                job.interrupt.raise();
            }
        }
        self.is_offering = has_offers;
        self.reply = reply;
        if let Some(trouble) = trouble {
            // The Hub may have answered a lost claim with a job. It has to hear that it was refused.
            let is_suspended = matches!(trouble, Trouble::Denied(_));
            if is_suspended && self.pending.is_some() && self.has_room() {
                self.start_one(0)?;
            }
            return Err(trouble);
        }
        let has_reason = self.pending.is_some() || has_offers && !self.reply.idle();
        if has_reason && self.has_room() { self.claim() } else { Ok(()) }
    }

    fn has_room(&self) -> bool {
        self.grant
            .as_ref()
            .is_some_and(|grant| self.active.len() < usize::from(grant.policy().slots))
    }

    fn notice_replacement(&mut self) {
        // The Task Scheduler of Windows starts no task again that ended well.
        if cfg!(windows) || self.is_draining {
            return;
        }
        if FileId::of(&self.setup.binary).is_ok_and(|now| now != self.file) {
            let binary = self.setup.binary.display();
            (self.setup.log)(&format!(
                "{binary} was replaced: finishing current jobs, then exiting"
            ));
            self.is_draining = true;
        }
    }

    /// Reads what the machine allows and how it is doing.
    fn prepare(&mut self) -> Result<(), Trouble> {
        let suspended = match self.reload() {
            Err(trouble @ Trouble::Denied(Denied::Inactive(_))) => Some(trouble),
            reloaded => reloaded.map(|()| None)?,
        };
        let Some(grant) = self.grant.clone() else { return suspended.map_or(Ok(()), Err) };
        let policy = grant.policy();
        let is_due = self.next_scan.is_none_or(|next| Instant::now() > next);
        let usable = if self.is_volume_bad || is_due { check_volume(policy) } else { Ok(()) };
        if std::mem::replace(&mut self.is_volume_bad, usable.is_err()) && usable.is_ok() {
            self.next_scan = None;
        }
        if self.next_scan.is_none_or(|next| Instant::now() > next) {
            self.scan(policy);
            self.next_scan = Some(Instant::now() + self.setup.timing.scan);
        }
        let needs_power = !policy.on_battery && !self.scanned.heads.is_empty();
        let programs = &*self.setup.programs;
        let mut sample = self.collector.collect(&policy.volume, needs_power, programs)?;
        if policy.volume == self.setup.host.home {
            sample.volume = "Home".into();
        }
        self.sample = Some(sample);
        suspended.map_or(usable, Err)
    }

    fn reload(&mut self) -> Result<(), Trouble> {
        self.pending.take_if(|pending| Instant::now() > pending.until);
        let grant = self.gate.grant()?;
        let hub = Hub::of(self.setup.http.clone(), &grant);
        if !self.hub.as_ref().is_some_and(|current| current.is_same(&hub)) {
            // The jobs and the claim belong to the Hub that gave them.
            if !self.active.is_empty() || self.pending.is_some() {
                return Err(Trouble::OtherHub);
            }
            self.hub = Some(hub);
            self.hub_inventory = None;
            self.next_scan = None;
        }
        let before = self.grant.replace(grant.clone());
        let digest = grant.policy().digest();
        if before.is_none_or(|before| before.policy().digest() != digest) {
            self.next_scan = None;
            // Whoever changed the config and still has it wrong sees the reason again.
            self.scan_troubles = Lasting::default();
            self.sweep(&grant.policy().job_folders);
        }
        Ok(())
    }

    /// Removes the job folders a previous run left, the first time this run uses the folder. The lock
    /// of the config keeps away every other worker that uses it.
    fn sweep(&mut self, folders: &Path) {
        if self.swept.iter().any(|swept| swept == folders) {
            return;
        }
        self.swept.push(folders.into());
        let left = if_there(fs::read_dir(folders))
            .and_then(|left| left.into_iter().flatten().collect::<io::Result<Vec<_>>>());
        let left = match left {
            Ok(left) => left,
            Err(error) => return (self.setup.log)(&format!("clean up job folders: {error}")),
        };
        for entry in left {
            let path = entry.path();
            if checkout::JobFolder::is_active(&path) {
                (self.setup.log)(&format!(
                    "leave unconfirmed job folder {} in place",
                    path.display()
                ));
                continue;
            }
            let removed = entry.file_type().and_then(|kind| {
                if kind.is_dir() { checkout::remove(&path) } else { fs::remove_file(&path) }
            });
            if let Err(error) = removed {
                (self.setup.log)(&format!("clean up job folder {}: {error}", path.display()));
            }
        }
    }

    fn scan(&mut self, policy: &Policy) {
        let host = &self.setup.host;
        let mut troubles = BTreeSet::new();
        let allowed = Allowed::within(SCAN_LIMIT, &self.setup.interrupt);
        self.scanned.config_head =
            policy.config_repo.as_ref().and_then(|repo| host.head(repo, &allowed));
        self.scanned.heads.clear();
        for (id, project) in &policy.projects {
            match host.head(&project.repo, &allowed) {
                Some(head) => {
                    self.scanned.heads.insert(id.clone(), head);
                }
                None => {
                    troubles.insert(format!("skip project {id}: no readable HEAD"));
                }
            }
        }
        match inventory::observe(&policy.agents, &allowed, &mut troubles) {
            Ok(inventory) => {
                self.scanned.inventory = Some(inventory);
                self.scanned.inventory_error = None;
            }
            Err(error) => {
                troubles.insert(error.to_string());
                let what =
                    "Could not read agent files. Check the worker log and directory permissions.";
                self.scanned.inventory = None;
                self.scanned.inventory_error = Some(what.into());
            }
        }
        self.scan_troubles.now(troubles, &self.setup.log);
    }

    /// A heartbeat without offers.
    fn heartbeat(&self, policy: &Policy, sample: Sample) -> Heartbeat {
        let inventory = self.scanned.inventory.clone();
        let digest = inventory.as_ref().and_then(|items| inventory_digest(items).ok());
        let is_known = digest.is_some() && digest == self.hub_inventory;
        let jobs = u32::try_from(self.active.len()).unwrap_or(u32::MAX);
        Heartbeat {
            // The Hub gives nothing to a worker whose slots are all taken.
            slots: if self.is_draining { jobs.max(1) } else { policy.slots.into() },
            reserve: policy.reserve_gib,
            on_battery: policy.on_battery,
            sample,
            turnstash_id: policy.turnstash_id.clone(),
            active: self.active.keys().cloned().collect(),
            offers: Vec::new(),
            config_head: self.scanned.config_head.clone(),
            inventory: inventory.filter(|_| !is_known),
            inventory_error: self.scanned.inventory_error.clone(),
            inventory_digest: digest,
            version: Some(self.version.clone()),
        }
    }

    /// Forgets what the Hub now has.
    fn delivered(&mut self, beat: &Heartbeat, reply: &Reply) {
        if beat.inventory_digest.is_some() {
            self.hub_inventory.clone_from(&reply.inventory_digest);
            // A Hub that has another inventory gets this one in full with the next heartbeat.
            if beat.inventory.is_none() && reply.inventory_digest != beat.inventory_digest {
                return;
            }
        }
        self.scanned.inventory = None;
        self.scanned.inventory_error = None;
    }

    /// Claims for the slot a finished job freed, so a job that came since the last heartbeat does not
    /// wait for the next one. Only a Hub that holds claims open expects that.
    fn refill(&mut self) -> Result<(), Trouble> {
        if self.setup.interrupt.is_raised() {
            return Err(Trouble::Stopped);
        }
        self.notice_replacement();
        let holds = self.reply.claim_wait > 0 && !self.reply.reserved;
        let has_time = Instant::now() < self.claims_end();
        if holds && self.is_offering && !self.is_draining && has_time && self.has_room() {
            self.claim()
        } else {
            Ok(())
        }
    }

    fn claims_end(&self) -> Instant {
        self.next_beat - HOLD_MARGIN.min(self.setup.timing.beat)
    }

    /// Fills free slots. A Hub that holds claims open gets the whole seconds until shortly before the
    /// next heartbeat to find a job.
    fn claim(&mut self) -> Result<(), Trouble> {
        loop {
            let seconds = left_until(self.claims_end()).as_secs();
            let wait = seconds.min(u64::try_from(self.reply.claim_wait).unwrap_or(0));
            let wait = if self.reply.idle() { 0 } else { u32::try_from(wait).unwrap_or(0) };
            let is_started = self.start_one(wait)?;
            let is_over = Instant::now() >= self.claims_end();
            if !is_started || self.reply.idle() || is_over || !self.has_room() {
                return Ok(());
            }
        }
    }

    /// Asks for one job and starts it. After a refused one nothing is claimed until the next heartbeat
    /// says what the machine allows by then, or the Hub would hand out one job after the other to have
    /// each refused. The answer to a claim that got none is still asked for while
    /// the worker drains, since the Hub may have given it a job.
    fn start_one(&mut self, wait: u32) -> Result<bool, Trouble> {
        if self.setup.interrupt.is_raised() {
            return Ok(false);
        }
        let pending = match self.pending.take() {
            Some(pending) => pending,
            None if self.is_draining => return Ok(false),
            None => {
                let (Some(grant), Some(hub)) = (&self.grant, &self.hub) else { return Ok(false) };
                let offers = grant.offer(|id, _| self.scanned.heads.get(id).cloned());
                let until = Instant::now() + self.setup.timing.replay;
                Pending { claim: offers.claim(), hub: hub.clone(), until }
            }
        };
        // Toward a Hub that holds claims, one that stalls never delays the heartbeat.
        let holds = self.reply.claim_wait > 0;
        let end = if holds { pending.until.min(self.next_beat) } else { pending.until };
        let answer = self.ask_until(&pending, wait, end);
        let assignment = match answer {
            Ok(assignment) => assignment,
            Err(trouble) => {
                // A replacement must finish even when the claim cannot be answered. The Hub can
                // expire this claim after the worker drops it, and retaining it would keep the
                // draining loop alive forever.
                if !self.is_draining {
                    self.pending = Some(pending).filter(|pending| Instant::now() < pending.until);
                }
                return Err(trouble);
            }
        };
        let Some(assignment) = assignment else { return Ok(false) };
        // A journal intentionally forgets old completed jobs. The active map is the stronger
        // invariant for a job that is still running, including a draining refusal, and prevents a
        // duplicate assignment from replacing that map entry or sending a second finish report.
        if self.active.contains_key(assignment.id()) {
            return Err(Trouble::Refused(
                pending.claim.assigned(assignment).refuse(Denied::AlreadyStarted),
            ));
        }
        let attempt = if self.is_draining {
            Attempt::of(Err(pending.claim.assigned(assignment).refuse(Denied::Draining)))
        } else {
            Attempt::of(pending.claim.assigned(assignment).admit())
        };
        let attempt = attempt.map_err(Trouble::Refused)?;
        let is_admitted = matches!(attempt, Attempt::Admitted(_));
        self.is_offering &= is_admitted;
        self.start(attempt, pending.hub)?;
        Ok(is_admitted)
    }

    fn ask_until(
        &mut self,
        pending: &Pending,
        wait: u32,
        end: Instant,
    ) -> Result<Option<Assignment>, Trouble> {
        const RETRIES: u32 = 2;
        let body = serde_json::to_vec(&pending.claim.request(wait))?;
        let mut sent = 0;
        loop {
            let limit = left_until(end).min(REQUEST);
            let error = match self.ask(&pending.hub, "claim", body.clone(), limit) {
                Ok(answer) => return Ok(Assignment::decode(&answer)?),
                Err(Trouble::Hub(error)) if error.may_pass() && sent < RETRIES => error,
                Err(trouble) => return Err(trouble),
            };
            sent += 1;
            let resume = Instant::now() + pause(sent);
            if resume >= end {
                return Err(error.into());
            }
            self.wait_until(resume)?;
        }
    }

    fn start(&mut self, attempt: Attempt, hub: Hub) -> Result<(), Trouble> {
        let (id, interrupt) = (attempt.id().to_owned(), Interrupt::default());
        let lease = watch_lease(self.setup.timing.lease, interrupt.clone())?;
        let (host, log) = (self.setup.host.clone(), self.setup.log.clone());
        let (events, job, stop) = (self.sender.clone(), id.clone(), interrupt.clone());
        let work = move || {
            perform(attempt, &hub, &host, &stop, &log);
            // Without a worker nobody counts its jobs.
            let _ = events.send(Event::Finished(job));
        };
        thread::Builder::new().name("job".into()).spawn(work).map_err(Trouble::Thread)?;
        self.active.insert(id, ActiveJob { interrupt, lease });
        Ok(())
    }

    /// Posts once from a thread of its own, so a stop does not wait for the Hub.
    fn ask(
        &mut self,
        hub: &Hub,
        path: &'static str,
        body: Vec<u8>,
        limit: Duration,
    ) -> Result<Vec<u8>, Trouble> {
        self.requests += 1;
        let request = self.requests;
        let (hub, events) = (hub.clone(), self.sender.clone());
        let send = move || {
            let answer = hub.post(path, &body, limit);
            let _ = events.send(Event::Answered { request, answer });
        };
        thread::Builder::new().name("request".into()).spawn(send).map_err(Trouble::Thread)?;
        loop {
            match self.events.recv() {
                Ok(Event::Answered { request: answered, answer }) if answered == request => {
                    return Ok(answer?);
                }
                Ok(Event::Answered { .. }) => {}
                Ok(Event::Finished(id)) => self.finished.push_back(id),
                Ok(Event::Stop) | Err(_) => return Err(Trouble::Stopped),
            }
        }
    }

    fn wait_until(&mut self, end: Instant) -> Result<(), Trouble> {
        loop {
            match self.events.recv_timeout(left_until(end)) {
                Ok(Event::Finished(id)) => self.finished.push_back(id),
                Ok(Event::Answered { .. }) => {}
                Err(RecvTimeoutError::Timeout) => return Ok(()),
                Ok(Event::Stop) | Err(RecvTimeoutError::Disconnected) => {
                    return Err(Trouble::Stopped);
                }
            }
        }
    }
}

fn left_until(end: Instant) -> Duration {
    end.saturating_duration_since(Instant::now())
}

/// Ends a job once nothing renewed its lease for `lease`, whatever the loop is busy with.
fn watch_lease(lease: Duration, interrupt: Interrupt) -> Result<Sender<()>, Trouble> {
    let (renew, renewed) = channel();
    let watch = move || {
        loop {
            match renewed.recv_timeout(lease) {
                Ok(()) => {}
                Err(RecvTimeoutError::Timeout) => return interrupt.raise(),
                Err(RecvTimeoutError::Disconnected) => return,
            }
        }
    };
    thread::Builder::new().name("lease".into()).spawn(watch).map_err(Trouble::Thread)?;
    Ok(renew)
}

/// Makes sure a job folder can be written before a job is offered. It creates no volume, so a missing
/// drive is an error rather than a folder on another one.
fn check_volume(policy: &Policy) -> Result<(), Trouble> {
    let check = || {
        if !fs::metadata(&policy.volume)?.is_dir() {
            return Err(io::ErrorKind::NotADirectory.into());
        }
        make_private_folder(&policy.job_folders)?;
        private_draft("probe-", &policy.job_folders)?.close()
    };
    check().map_err(|source| Trouble::Volume { path: policy.volume.clone(), source })
}

/// Tells a file from another one that took its place.
#[derive(PartialEq, Eq)]
struct FileId(u64, u64);

impl FileId {
    #[cfg(unix)]
    fn of(path: &Path) -> io::Result<Self> {
        use std::os::unix::fs::MetadataExt;
        fs::metadata(path).map(|info| Self(info.dev(), info.ino()))
    }

    #[cfg(windows)]
    fn of(path: &Path) -> io::Result<Self> {
        fs::metadata(path).map(|_| Self(0, 0))
    }
}

#[cfg(test)]
mod tests {
    #![allow(clippy::unwrap_used)]

    use super::{Lock, LockError, scheduled_lock};

    #[test]
    fn a_scheduled_worker_outlasts_a_startup_probe_but_still_excludes_duplicates() {
        let folder = tempfile::tempdir().unwrap();
        let path = folder.path().join("worker.json.lock");
        let mut probe = Some(Lock::take(&path).unwrap());
        let worker = scheduled_lock(&path, |_| drop(probe.take())).unwrap();
        assert!(probe.is_none());
        let mut delays = 0;
        let other = scheduled_lock(&path, |_| delays += 1);
        assert!(matches!(other, Err(LockError::Held(_))));
        assert_eq!(delays, 3);
        drop(worker);
        let bad = scheduled_lock(&path.join("child"), |_| delays += 1);
        assert!(matches!(bad, Err(LockError::Io { .. })));
        assert_eq!(delays, 3);
    }
}
