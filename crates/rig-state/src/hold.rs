//! The small durable marker that keeps sync from undoing a local rollback.

use std::fs;
use std::io::{self, ErrorKind};
use std::path::PathBuf;

use rig_native::atomic::write_private;
use rig_native::records::{StateFolder, path_text};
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

#[derive(Debug, thiserror::Error)]
pub enum HoldError {
    #[error("{path}: {source}")]
    Io { path: PathBuf, source: io::Error },
    #[error("{path}: {reason}")]
    Damaged { path: PathBuf, reason: String },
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
        let data = match fs::read(&path) {
            Ok(data) => data,
            Err(source) if source.kind() == ErrorKind::NotFound => return Ok(None),
            Err(source) => return Err(HoldError::Io { path, source }),
        };
        let hold: Self = serde_json::from_slice(&data).map_err(|error| HoldError::Damaged {
            path: path.clone(),
            reason: error.to_string(),
        })?;
        if hold.version != VERSION {
            return Err(HoldError::Damaged {
                path,
                reason: format!("a later aqt-rig wrote version {}", hold.version),
            });
        }
        if hold.repo.as_os_str().is_empty() || hold.branch.is_empty() || hold.target.is_empty() {
            return Err(HoldError::Damaged {
                path,
                reason: "it names no checkout or revision".into(),
            });
        }
        Ok(Some(hold))
    }

    pub fn save(&self, state: &StateFolder) -> Result<(), HoldError> {
        let path = Self::path(state);
        let data = serde_json::to_vec_pretty(self).map_err(|error| HoldError::Damaged {
            path: path.clone(),
            reason: error.to_string(),
        })?;
        write_private(&path, &data).map_err(|source| HoldError::Io { path, source })
    }

    pub fn clear(state: &StateFolder) -> Result<(), HoldError> {
        let path = Self::path(state);
        match fs::remove_file(&path) {
            Ok(()) => Ok(()),
            Err(source) if source.kind() == ErrorKind::NotFound => Ok(()),
            Err(source) => Err(HoldError::Io { path, source }),
        }
    }
}
