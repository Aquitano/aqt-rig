//! The small durable marker that keeps sync from undoing a local rollback.

use std::fs;
use std::io;
use std::path::{Path, PathBuf};

use rig_native::atomic::{remove_private, write_private};
use rig_native::if_there;
use rig_native::lock::{Lock, LockError};
use rig_native::records::{StateFolder, path_text};
use rig_sync::Revision;
use serde::{Deserialize, Serialize};

const VERSION: u32 = 1;

#[derive(Clone, Debug, PartialEq, Eq, Serialize, Deserialize)]
pub struct Hold {
    version: u32,
    /// The checkout this hold belongs to. It is compared before a command changes anything.
    #[serde(serialize_with = "path_text::one")]
    pub repo: PathBuf,
    pub branch: String,
    pub target: String,
    pub profile: String,
    /// The checkout is about to leave the branch, or did and is not back yet. A rollback that was cut off
    /// leaves it so.
    #[serde(default, skip_serializing_if = "std::ops::Not::not")]
    pub is_switching: bool,
}

#[derive(Deserialize)]
struct Versioned {
    version: u32,
}

#[derive(Debug, thiserror::Error)]
pub enum HoldError {
    #[error("{path}: {source}")]
    Io { path: PathBuf, source: io::Error },
    #[error("{path}: {reason}")]
    Damaged { path: PathBuf, reason: String },
    #[error("{path}: a later aqt-rig wrote version {version}")]
    Later { path: PathBuf, version: u32 },
}

/// Why a run that changes this machine may not start.
#[derive(Debug, thiserror::Error)]
pub enum WriterError {
    #[error(transparent)]
    Lock(#[from] LockError),
    #[error("a rollback holds this machine at {target}; run aqt-rig resume first")]
    Held { target: String },
    /// Nobody can tell whether a rollback goes on, so it counts as one.
    #[error("a rollback may hold this machine, since {0}; aqt-rig resume says what to do")]
    Unreadable(HoldError),
}

/// Takes a lock for a run that changes this machine, while no rollback holds it. A rollback has every
/// such lock when it writes its hold, so a run sees the hold or is done before it.
pub fn lock_to_write(path: &Path, state: &StateFolder) -> Result<Lock, WriterError> {
    let lock = Lock::take(path)?;
    Hold::refuse(state)?;
    Ok(lock)
}

impl Hold {
    /// The hold of a rollback that is about to start.
    pub fn new(repo: PathBuf, branch: String, target: String, profile: String) -> Self {
        Self { version: VERSION, repo, branch, target, profile, is_switching: true }
    }

    pub fn path(state: &StateFolder) -> PathBuf {
        state.path().join("rollback.json")
    }

    pub fn read(state: &StateFolder) -> Result<Option<Self>, HoldError> {
        let path = Self::path(state);
        let data = match if_there(fs::read(&path)) {
            Ok(Some(data)) => data,
            Ok(None) => {
                return match if_there(fs::symlink_metadata(&path)) {
                    Ok(None) => Ok(None),
                    Ok(Some(_)) => {
                        Err(HoldError::Damaged { path, reason: "a link that leads nowhere".into() })
                    }
                    Err(source) => Err(HoldError::Io { path, source }),
                };
            }
            Err(source) => return Err(HoldError::Io { path, source }),
        };
        // A later version may have other fields.
        if let Ok(Versioned { version }) = serde_json::from_slice(&data)
            && version > VERSION
        {
            return Err(HoldError::Later { path, version });
        }
        let hold: Self = serde_json::from_slice(&data).map_err(|error| HoldError::Damaged {
            path: path.clone(),
            reason: error.to_string(),
        })?;
        if hold.version != VERSION {
            return Err(HoldError::Damaged {
                path,
                reason: format!("no aqt-rig wrote version {}", hold.version),
            });
        }
        hold.check(path)?;
        Ok(Some(hold))
    }

    fn check(&self, path: PathBuf) -> Result<(), HoldError> {
        let reason = if self.repo.as_os_str().is_empty() || self.branch.is_empty() {
            "it names no checkout or branch".into()
        } else if !Revision::new(self.target.as_str()).is_full_id() {
            format!("its target {:?} is not the whole id of a commit", self.target)
        } else {
            return Ok(());
        };
        Err(HoldError::Damaged { path, reason })
    }

    /// Fails while a rollback holds this home, or when nobody can tell.
    pub fn refuse(state: &StateFolder) -> Result<(), WriterError> {
        match Self::read(state) {
            Ok(None) => Ok(()),
            Ok(Some(hold)) => Err(WriterError::Held { target: hold.target }),
            Err(error) => Err(WriterError::Unreadable(error)),
        }
    }

    pub fn save(&self, state: &StateFolder) -> Result<(), HoldError> {
        let path = Self::path(state);
        self.check(path.clone())?;
        let data = serde_json::to_vec_pretty(self).map_err(|error| HoldError::Damaged {
            path: path.clone(),
            reason: error.to_string(),
        })?;
        write_private(&path, &data).map_err(|source| HoldError::Io { path, source })
    }

    pub fn clear(state: &StateFolder) -> Result<(), HoldError> {
        let path = Self::path(state);
        if_there(remove_private(&path)).map(drop).map_err(|source| HoldError::Io { path, source })
    }
}
