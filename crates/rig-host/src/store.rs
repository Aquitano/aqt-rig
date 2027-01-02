//! What aqt-rig did to the machine, which outlives an interrupted run. Only root reads it.

use std::fs;
use std::io;
use std::path::{Path, PathBuf};

use rig_native::atomic::{make_private_folder, write_private};
use rig_native::{hex, if_there};
use serde::{Deserialize, Serialize};
use sha2::{Digest, Sha256};

use crate::Changes;

#[derive(Debug, thiserror::Error)]
#[error("{path}: {source}")]
pub struct StoreError {
    path: PathBuf,
    source: io::Error,
}

/// Where the config comes from.
#[derive(Clone, Debug, PartialEq, Eq, Serialize, Deserialize)]
pub struct Origin {
    pub url: String,
    pub branch: String,
}

#[derive(Debug, Default, Serialize, Deserialize)]
pub struct State {
    pub origin: Option<Origin>,
    /// The commit the machine follows. Only one that descends from it comes next.
    pub commit: Option<String>,
    /// The account that the `~/` and the user steps of the records mean.
    #[serde(default)]
    pub user: Option<String>,
    /// Someone ran `host apply` once. Until then every change waits.
    #[serde(default)]
    pub is_adopted: bool,
    /// apt was at work, so dpkg may have been cut off.
    #[serde(default)]
    pub is_installing: bool,
    /// In the order they were made.
    #[serde(default)]
    pub records: Vec<Record>,
}

/// Something aqt-rig has to take back once it is no longer declared.
#[derive(Clone, Debug, PartialEq, Eq, Serialize, Deserialize)]
pub struct Record {
    pub id: String,
    pub module: String,
    pub changes: Changes,
    #[serde(flatten)]
    pub made: Made,
}

#[derive(Clone, Debug, PartialEq, Eq, Serialize, Deserialize)]
#[serde(tag = "made", rename_all = "lowercase")]
pub enum Made {
    File {
        path: String,
        /// Of the content aqt-rig last wrote or was about to write.
        hash: String,
        /// Of what aqt-rig wrote before that, until the new content is settled. A run that is cut off
        /// before the write leaves it there.
        #[serde(default)]
        earlier: Option<String>,
        /// The mode of what was there before, whose content is in the folder `before`.
        before: Option<String>,
        then: Option<String>,
        /// `then` ran to its end after the last write. False from before the write on, so a run that
        /// is cut off anywhere in between leaves it false.
        settled: bool,
    },
    Step {
        name: String,
        user: bool,
        undo: String,
    },
}

#[derive(Debug)]
pub struct Store {
    folder: PathBuf,
    pub state: State,
}

impl Store {
    /// Reads the state in `folder`. One that cannot be read is an error, since a fresh one would forget
    /// which commit the machine follows.
    pub fn open(folder: &Path) -> Result<Self, StoreError> {
        make_private_folder(folder).map_err(|source| failed(folder, source))?;
        let path = folder.join("state.json");
        let state = match if_there(fs::read(&path)).map_err(|source| failed(&path, source))? {
            Some(text) => {
                serde_json::from_slice(&text).map_err(|error| failed(&path, error.into()))?
            }
            None => State::default(),
        };
        Ok(Self { folder: folder.into(), state })
    }

    /// The checkout of the config repo.
    pub fn checkout(&self) -> PathBuf {
        self.folder.join("config")
    }

    pub fn save(&self) -> Result<(), StoreError> {
        let path = self.folder.join("state.json");
        serde_json::to_vec_pretty(&self.state)
            .map_err(io::Error::from)
            .and_then(|text| write_private(&path, &text))
            .map_err(|source| failed(&path, source))
    }

    pub(crate) fn record(&self, id: &str) -> Option<&Record> {
        self.state.records.iter().find(|record| record.id == id)
    }

    /// Saves a record, in the place of the one it replaces.
    pub(crate) fn keep(&mut self, record: Record) -> Result<(), StoreError> {
        let records = &mut self.state.records;
        match records.iter_mut().find(|old| old.id == record.id) {
            Some(old) if *old == record => return Ok(()),
            Some(old) => *old = record,
            None => records.push(record),
        }
        self.save()
    }

    pub(crate) fn forget(&mut self, id: &str) -> Result<(), StoreError> {
        self.state.records.retain(|record| record.id != id);
        self.save()?;
        let path = self.before(id);
        if_there(fs::remove_file(&path)).map_err(|source| failed(&path, source))?;
        Ok(())
    }

    fn before(&self, id: &str) -> PathBuf {
        self.folder.join("before").join(hash(id.as_bytes()))
    }

    pub(crate) fn keep_before(&self, id: &str, body: &[u8]) -> Result<(), StoreError> {
        let path = self.before(id);
        make_private_folder(&self.folder.join("before"))
            .and_then(|()| write_private(&path, body))
            .map_err(|source| failed(&path, source))
    }

    pub(crate) fn read_before(&self, id: &str) -> Result<Vec<u8>, StoreError> {
        let path = self.before(id);
        fs::read(&path).map_err(|source| failed(&path, source))
    }
}

pub(crate) fn hash(data: &[u8]) -> String {
    hex(&Sha256::digest(data))
}

fn failed(path: &Path, source: io::Error) -> StoreError {
    StoreError { path: path.into(), source }
}
