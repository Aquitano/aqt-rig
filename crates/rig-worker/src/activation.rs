//! The record that says whether a worker aqt-rig manages may start work, and under which policy.
//!
//! aqt-rig withdraws before it changes the config, the program or the service, and publishes last.
//! A crash in between leaves the worker suspended.

use std::fs::OpenOptions;
use std::io::{self, Write};
use std::path::{Path, PathBuf};

use rig_native::atomic::write_private;
use rig_native::lock::{Lock, LockError};
use serde::{Deserialize, Serialize};

use crate::policy::{Digest, Policy};

const VERSION: u64 = 1;

/// Names one activation or one suspension. It never comes back, also not for the same policy.
#[derive(Clone, Debug, PartialEq, Eq, Serialize, Deserialize)]
pub struct Generation(String);

impl Generation {
    fn fresh() -> Self {
        Self(uuid::Uuid::new_v4().to_string())
    }
}

#[derive(Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
struct Record {
    version: u64,
    state: State,
}

#[derive(Serialize, Deserialize)]
#[serde(rename_all = "camelCase", deny_unknown_fields)]
enum State {
    Suspended { generation: Generation },
    Active { generation: Generation, policy: Digest, binary: Digest },
}

/// Why the activation record allows no work.
#[derive(Debug, thiserror::Error)]
pub enum Inactive {
    #[error("aqt-rig has not activated this worker")]
    Missing,
    #[error("read the activation: {0}")]
    Unreadable(io::Error),
    #[error("the activation is damaged")]
    Malformed,
    #[error("the activation has version {0}, which this program does not know")]
    UnknownVersion(u64),
    #[error("aqt-rig suspended this worker")]
    Suspended,
    #[error("the config is not the one aqt-rig activated")]
    OtherPolicy,
    #[error("the worker program is not the one aqt-rig activated")]
    OtherBinary,
}

/// Why a withdrawal or an activation did not take effect.
#[derive(Debug, thiserror::Error)]
pub enum ActivationError {
    #[error(transparent)]
    Lock(#[from] LockError),
    #[error("write the activation: {0}")]
    Write(io::Error),
    #[error("read the worker config: {0}")]
    Config(io::Error),
    #[error("the worker config on disk is not the policy to activate")]
    ConfigDiffers,
    #[error("another run changed the activation after this one withdrew it")]
    Superseded,
}

/// A worker whose right to start work comes from aqt-rig.
#[derive(Clone, Debug)]
pub struct ManagedWorker {
    config: PathBuf,
}

/// Proof that the worker is suspended, so its config, program and service may change. Publishing
/// uses it up.
#[derive(Debug)]
#[must_use = "the worker stays suspended until a policy is published"]
pub struct Withdrawn {
    worker: ManagedWorker,
    generation: Generation,
}

impl ManagedWorker {
    pub fn new(config: PathBuf) -> Self {
        Self { config }
    }

    pub(crate) fn config(&self) -> &Path {
        &self.config
    }

    /// Suspends the worker. Once this returns, no job starts that has not started before, also
    /// after a crash. It does not wait for running jobs.
    pub fn withdraw(&self) -> Result<Withdrawn, ActivationError> {
        let _lock = admission_lock(&self.config)?;
        let generation = Generation::fresh();
        encode(State::Suspended { generation: generation.clone() })
            .and_then(|data| overwrite(&self.record(), &data))
            .map_err(ActivationError::Write)?;
        Ok(Withdrawn { worker: self.clone(), generation })
    }

    /// The generation in which `policy` and `binary` may start work. A repeated apply that gets one
    /// has nothing to withdraw or publish.
    pub fn active(&self, policy: &Policy, binary: &Digest) -> Result<Generation, Inactive> {
        match self.read()? {
            State::Suspended { .. } => Err(Inactive::Suspended),
            State::Active { policy: active, .. } if active != *policy.digest() => {
                Err(Inactive::OtherPolicy)
            }
            State::Active { binary: active, .. } if active != *binary => Err(Inactive::OtherBinary),
            State::Active { generation, .. } => Ok(generation),
        }
    }

    fn record(&self) -> PathBuf {
        beside(&self.config, ".activation")
    }

    fn read(&self) -> Result<State, Inactive> {
        #[derive(Deserialize)]
        struct Version {
            version: u64,
        }
        let data = std::fs::read(self.record()).map_err(|error| {
            if error.kind() == io::ErrorKind::NotFound {
                Inactive::Missing
            } else {
                Inactive::Unreadable(error)
            }
        })?;
        let Version { version } = serde_json::from_slice(&data).map_err(|_| Inactive::Malformed)?;
        if version != VERSION {
            return Err(Inactive::UnknownVersion(version));
        }
        let record: Record = serde_json::from_slice(&data).map_err(|_| Inactive::Malformed)?;
        Ok(record.state)
    }
}

impl Withdrawn {
    /// Lets the worker start work again, under `policy`, which must be in place by now, and as the
    /// program `binary`. Offers of an earlier generation stay refused. After an error nothing
    /// was activated. A power cut right after a success can leave the worker suspended.
    pub fn publish(self, policy: &Policy, binary: &Digest) -> Result<Generation, ActivationError> {
        let _lock = admission_lock(&self.worker.config)?;
        match self.worker.read() {
            Ok(State::Suspended { generation }) if generation == self.generation => {}
            Ok(State::Suspended { .. } | State::Active { .. }) | Err(_) => {
                return Err(ActivationError::Superseded);
            }
        }
        let config = std::fs::read(&self.worker.config).map_err(ActivationError::Config)?;
        if Digest::of(&config) != *policy.digest() {
            return Err(ActivationError::ConfigDiffers);
        }
        let generation = Generation::fresh();
        encode(State::Active {
            generation: generation.clone(),
            policy: policy.digest().clone(),
            binary: binary.clone(),
        })
        .and_then(|data| write_private(&self.worker.record(), &data))
        .map_err(ActivationError::Write)?;
        Ok(generation)
    }
}

/// The lock between a job's start and a withdrawal. It is held briefly, unlike the lock a worker
/// holds for as long as it runs.
pub(crate) fn admission_lock(config: &Path) -> Result<Lock, LockError> {
    Lock::wait(&beside(config, ".admission"))
}

fn beside(config: &Path, suffix: &str) -> PathBuf {
    let mut path = config.as_os_str().to_owned();
    path.push(suffix);
    path.into()
}

fn encode(state: State) -> io::Result<Vec<u8>> {
    Ok(serde_json::to_vec(&Record { version: VERSION, state })?)
}

/// Writes into the file that is there. A power cut can undo a rename, and Windows has no way to
/// flush one, but then the file that comes back is one an earlier withdrawal suspended this way. A
/// record cut off partway is malformed and allows no work either.
fn overwrite(path: &Path, data: &[u8]) -> io::Result<()> {
    let mut options = OpenOptions::new();
    options.write(true).create(true).truncate(false);
    #[cfg(unix)]
    std::os::unix::fs::OpenOptionsExt::mode(&mut options, 0o600);
    let mut file = options.open(path)?;
    file.write_all(data)?;
    file.set_len(data.len() as u64)?;
    file.sync_all()
}
