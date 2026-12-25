//! The checks between an offer and the start of its job.
//!
//! [`Grant`] to [`OfferSet`] to [`Claim`] to [`Assigned`] to [`Admitted`] to [`Started`]. Each step
//! takes the one before it, and all of them keep the grant the offer was made under.

use std::collections::VecDeque;
use std::io::{self, Read};
use std::path::{Path, PathBuf};
use std::process::Command;
use std::sync::{Arc, Mutex, PoisonError};

use rig_native::atomic::{with_suffix, write_private};
use rig_native::lock::{Lock, LockError};
use rig_native::process::{self, Limits, RunError, Running, Streams};

use crate::activation::{Generation, Inactive, ManagedWorker, admission_lock};
use crate::policy::{Digest, Policy, PolicyError, Project, Recipe, Token, TokenError, is_uuid};
use crate::protocol::{Assignment, ClaimRequest, Completion, Offer, Outcome};

const REMEMBERED_JOBS: usize = 1024;
// Assignment IDs are UUIDs, so this leaves room for JSON punctuation while bounding corrupted
// state before serde allocates an untrusted amount of memory.
const MAX_CLAIM_JOURNAL_BYTES: usize = 64 * 1024;

/// A worker its owner configured by hand. Nothing but its config decides what it runs.
#[derive(Clone, Debug)]
pub struct Standalone {
    config: PathBuf,
}

impl Standalone {
    pub fn new(config: PathBuf) -> Self {
        Self { config }
    }
}

/// Who decides whether a worker may start work. The service's registration names it.
#[derive(Clone, Debug)]
pub enum Authority {
    /// aqt-rig, for the program with the digest `binary`.
    Managed {
        worker: ManagedWorker,
        binary: Digest,
    },
    Standalone(Standalone),
}

/// Why a job may not start, or a worker may not offer any.
#[derive(Debug, thiserror::Error)]
pub enum Denied {
    #[error(transparent)]
    Lock(#[from] LockError),
    #[error("waiting for worker configuration: {0}")]
    Config(std::io::Error),
    #[error(transparent)]
    Policy(#[from] PolicyError),
    #[error(transparent)]
    Token(#[from] TokenError),
    #[error(transparent)]
    Inactive(#[from] Inactive),
    #[error("the worker was activated again after this job was offered")]
    NewGeneration,
    #[error("the worker config changed after this job was offered")]
    PolicyChanged,
    #[error("the worker token changed after this job was offered")]
    TokenChanged,
    #[error("the worker is stopping")]
    Draining,
    #[error("the job was not offered by this worker")]
    NotOffered,
    #[error("Job is not configured on this worker")]
    NotConfigured,
    #[error("the job was already started")]
    AlreadyStarted,
    #[error("read or save the worker's claim journal: {0}")]
    Claims(io::Error),
}

/// Reads what this machine allows, at the moment it is asked. Its clones share which jobs they have
/// already taken, so a worker makes one gate and keeps it.
#[derive(Clone, Debug)]
pub struct Gate {
    authority: Authority,
    home: PathBuf,
    taken: Arc<Mutex<VecDeque<String>>>,
}

/// What the machine allowed at one moment.
#[derive(Clone, Debug)]
pub struct Grant(Arc<Granted>);

#[derive(Debug)]
struct Granted {
    gate: Gate,
    policy: Policy,
    token: Token,
    generation: Option<Generation>,
}

impl Gate {
    pub fn new(authority: Authority, home: PathBuf) -> Self {
        Self { authority, home, taken: Arc::default() }
    }

    pub fn grant(&self) -> Result<Grant, Denied> {
        let _lock = self.lock()?;
        self.read().map(|granted| Grant(Arc::new(granted)))
    }

    fn config(&self) -> &Path {
        match &self.authority {
            Authority::Managed { worker, .. } => worker.config(),
            Authority::Standalone(standalone) => &standalone.config,
        }
    }

    fn lock(&self) -> Result<Lock, LockError> {
        admission_lock(self.config())
    }

    /// Remembers the job. A job among the last ones is refused. The journal is private and survives
    /// a worker process restart, so a replayed assignment cannot start a second time.
    fn take(&self, id: &str) -> Result<(), Denied> {
        let mut taken = self.taken.lock().unwrap_or_else(PoisonError::into_inner);
        // A different Gate may have admitted a job since this one last ran. Always reload while
        // holding the admission lock, otherwise writing this cache can lose that admission.
        let path = with_suffix(self.config(), ".claims");
        let latest = match read_claims_file(&path) {
            Ok(claims) => claims,
            Err(error) if error.kind() == io::ErrorKind::NotFound => VecDeque::new(),
            Err(error) => return Err(Denied::Claims(error)),
        };
        *taken = latest;
        if taken.iter().any(|known| known == id) {
            return Err(Denied::AlreadyStarted);
        }
        let mut next = taken.clone();
        if next.len() == REMEMBERED_JOBS {
            next.pop_front();
        }
        next.push_back(id.into());
        let data =
            serde_json::to_vec(&next).map_err(|error| Denied::Claims(io::Error::other(error)))?;
        // Publish the new cache only after the durable write succeeds. A failed write must not
        // let a retry forget that this ID was admitted.
        write_private(&path, &data).map_err(Denied::Claims)?;
        *taken = next;
        Ok(())
    }

    fn read(&self) -> Result<Granted, Denied> {
        if let Authority::Standalone(standalone) = &self.authority {
            match std::fs::symlink_metadata(with_suffix(&standalone.config, ".activation")) {
                Ok(_) => return Err(Denied::Inactive(Inactive::Managed)),
                Err(error) if error.kind() == io::ErrorKind::NotFound => {}
                Err(error) => return Err(Denied::Inactive(Inactive::Unreadable(error))),
            }
        }
        let data = std::fs::read(self.config()).map_err(Denied::Config)?;
        let policy = Policy::parse(&data, self.config(), &self.home)?;
        let generation = match &self.authority {
            Authority::Managed { worker, binary } => Some(worker.active(&policy, binary)?),
            Authority::Standalone(_) => None,
        };
        let token = policy.read_token()?;
        Ok(Granted { gate: self.clone(), policy, token, generation })
    }
}

fn read_claims_file(path: &Path) -> io::Result<VecDeque<String>> {
    let mut file = std::fs::File::open(path)?;
    let mut bytes = Vec::new();
    file.by_ref().take((MAX_CLAIM_JOURNAL_BYTES + 1) as u64).read_to_end(&mut bytes)?;
    read_claims(&bytes)
}

fn read_claims(bytes: &[u8]) -> io::Result<VecDeque<String>> {
    if bytes.len() > MAX_CLAIM_JOURNAL_BYTES {
        return Err(io::Error::new(
            io::ErrorKind::InvalidData,
            "the worker's claim journal is too large",
        ));
    }
    let claims: VecDeque<String> = serde_json::from_slice(bytes)
        .map_err(|error| io::Error::new(io::ErrorKind::InvalidData, error))?;
    if claims.len() > REMEMBERED_JOBS || claims.iter().any(|id| !is_uuid(id)) {
        return Err(io::Error::new(
            io::ErrorKind::InvalidData,
            "the worker's claim journal is invalid",
        ));
    }
    Ok(claims)
}

impl Grant {
    pub fn policy(&self) -> &Policy {
        &self.0.policy
    }

    /// The credential the offers went out with. What became of a job is reported with it as well.
    pub fn token(&self) -> &Token {
        &self.0.token
    }

    /// The jobs of every project whose checkout `head` can name the commit of.
    pub fn offer(&self, mut head: impl FnMut(&str, &Project) -> Option<String>) -> OfferSet {
        let mut offers = Vec::new();
        for (id, project) in &self.policy().projects {
            let Some(head) = head(id, project) else { continue };
            offers.extend(project.jobs.iter().map(|(task, recipe)| Offer {
                project: id.clone(),
                task: task.clone(),
                head: head.clone(),
                timeout: recipe.timeout_seconds,
                fetch: project.fetch,
            }));
        }
        OfferSet { grant: self.clone(), offers }
    }

    /// Whether the machine still allows what it did. The caller holds the lock.
    fn recheck(&self) -> Result<(), Denied> {
        let now = self.0.gate.read()?;
        if now.generation != self.0.generation {
            return Err(Denied::NewGeneration);
        }
        if now.policy.digest() != self.policy().digest() {
            return Err(Denied::PolicyChanged);
        }
        if now.token != self.0.token {
            return Err(Denied::TokenChanged);
        }
        Ok(())
    }
}

/// The offers of one heartbeat, tied to the grant they were made under.
#[derive(Clone, Debug)]
pub struct OfferSet {
    grant: Grant,
    offers: Vec<Offer>,
}

impl OfferSet {
    pub fn offers(&self) -> &[Offer] {
        &self.offers
    }

    /// A claim for one of these offers, with an ID of its own.
    pub fn claim(&self) -> Claim {
        let offers =
            self.offers.iter().map(|offer| (offer.project.clone(), offer.task.clone())).collect();
        Claim { grant: self.grant.clone(), offers, request_id: uuid::Uuid::new_v4().to_string() }
    }
}

/// One claim, however often it is sent. It keeps the grant of its offers, so an answer that comes
/// late is checked against what was offered.
#[derive(Debug)]
pub struct Claim {
    grant: Grant,
    offers: Vec<(String, String)>,
    request_id: String,
}

impl Claim {
    pub fn grant(&self) -> &Grant {
        &self.grant
    }

    pub fn request(&self, wait: u32) -> ClaimRequest {
        ClaimRequest { request_id: self.request_id.clone(), wait }
    }

    pub fn assigned(self, assignment: Assignment) -> Assigned {
        Assigned { grant: self.grant, offers: self.offers, assignment }
    }
}

/// A job from the Hub that nothing has checked yet.
#[derive(Debug)]
#[must_use]
pub struct Assigned {
    grant: Grant,
    offers: Vec<(String, String)>,
    assignment: Assignment,
}

/// A job that may be prepared. Only [`Admitted::launch`] may start it.
#[derive(Debug)]
#[must_use]
pub struct Admitted {
    job: Job,
}

/// A job whose process runs. It ends under the policy and the token it was offered under, whatever
/// is withdrawn meanwhile. Dropping it ends the process.
#[derive(Debug)]
#[must_use]
pub struct Started {
    pub process: Running,
    pub job: Job,
}

/// A job with everything it was offered under.
#[derive(Debug)]
pub struct Job {
    grant: Grant,
    assignment: Assignment,
    project: Project,
    recipe: Recipe,
}

/// A job that did not start. The Hub has to hear of its [`Refused::completion`], with the token of
/// [`Refused::grant`].
#[derive(Debug, thiserror::Error)]
#[error("job {} was refused: {reason}", assignment.id())]
pub struct Refused {
    pub grant: Grant,
    pub assignment: Assignment,
    pub reason: Denied,
}

#[derive(Debug, thiserror::Error)]
pub enum LaunchError {
    #[error(transparent)]
    Refused(Box<Refused>),
    #[error("start the job: {error}")]
    Start { error: RunError, job: Box<Job> },
}

impl Assigned {
    /// Checks the job against what the machine allows now, before anything is prepared for it. A job
    /// is taken once, also when it is refused here.
    pub fn admit(self) -> Result<Admitted, Box<Refused>> {
        let Self { grant, offers, assignment } = self;
        let gate = &grant.0.gate;
        let found = gate.lock().map_err(Denied::from).and_then(|_lock| {
            gate.take(assignment.id())?;
            grant.recheck()?;
            let project = grant.policy().projects.get(assignment.project());
            let project = project.ok_or(Denied::NotConfigured)?;
            let recipe = project.jobs.get(assignment.task()).ok_or(Denied::NotConfigured)?;
            if !offers.iter().any(|(offered_project, offered_task)| {
                offered_project == assignment.project() && offered_task == assignment.task()
            }) {
                return Err(Denied::NotOffered);
            }
            Ok((project.clone(), recipe.clone()))
        });
        match found {
            Ok((project, recipe)) => {
                Ok(Admitted { job: Job { grant, assignment, project, recipe } })
            }
            Err(reason) => Err(Box::new(Refused { grant, assignment, reason })),
        }
    }

    /// Refuses an assignment without preparing or launching it.
    pub fn refuse(self, reason: Denied) -> Box<Refused> {
        Box::new(Refused { grant: self.grant, assignment: self.assignment, reason })
    }
}

impl Admitted {
    pub fn job(&self) -> &Job {
        &self.job
    }

    /// Checks once more and starts the command prepared for the job, both under the lock a withdrawal
    /// takes. So a job starts before a withdrawal returns, or never.
    pub fn launch(
        self,
        command: Command,
        limits: Limits,
        streams: Streams,
    ) -> Result<Started, LaunchError> {
        let job = self.job;
        let lock = job.grant.0.gate.lock().map_err(Denied::from);
        let _lock = match lock.and_then(|lock| job.grant.recheck().map(|()| lock)) {
            Ok(lock) => lock,
            Err(reason) => {
                let Job { grant, assignment, .. } = job;
                return Err(LaunchError::Refused(Box::new(Refused { grant, assignment, reason })));
            }
        };
        match process::start(command, limits, streams) {
            Ok(process) => Ok(Started { process, job }),
            Err(error) => Err(LaunchError::Start { error, job: Box::new(job) }),
        }
    }
}

impl Job {
    pub fn grant(&self) -> &Grant {
        &self.grant
    }

    pub fn assignment(&self) -> &Assignment {
        &self.assignment
    }

    pub fn project(&self) -> &Project {
        &self.project
    }

    pub fn recipe(&self) -> &Recipe {
        &self.recipe
    }
}

impl Refused {
    /// What to tell the Hub, so the job ends there instead of waiting for its lease. `None` for a
    /// repeated job, because the Hub would take it for the end of the one that may still run.
    pub fn completion(&self) -> Option<Completion> {
        if matches!(self.reason, Denied::AlreadyStarted) {
            return None;
        }
        let failed = Completion::new(Outcome::Failed { exit_code: None });
        Some(failed.explained(&self.reason.to_string()))
    }
}
