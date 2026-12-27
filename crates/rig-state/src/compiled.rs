//! What a run applied, as `rig.ts` declared it: the calls of its profile and the commit they are from.
//!
//! Each is one file, named by the hash of its bytes, so it never changes and a damaged one shows. It
//! holds what `aqt-rig plan --json` prints: text of the config repo and names of values, and never a
//! value of the machine.

use std::fmt::{self, Display, Formatter};
use std::fs;
use std::path::PathBuf;

use rig_config::ProfilePlan;
use rig_native::atomic::{remove_private, write_private};
use rig_native::if_there;
use rig_native::records::StateFolder;
use rig_sync::Revision;
use serde::{Deserialize, Serialize};
use serde_json::Value;
use sha2::{Digest, Sha256};

const VERSION: u32 = 1;
const ENDING: &str = "json";

/// The SHA-256 of a compiled revision. It holds nothing that could lead out of the folder.
#[derive(Clone, Debug, PartialEq, Eq, PartialOrd, Ord, Hash, Serialize, Deserialize)]
#[serde(try_from = "String")]
pub struct CompiledId(String);

#[derive(Clone, Copy, Debug, PartialEq, Eq, thiserror::Error)]
#[error("a compiled revision is named by its SHA-256")]
pub struct NoCompiledId;

impl TryFrom<String> for CompiledId {
    type Error = NoCompiledId;
    fn try_from(text: String) -> Result<Self, NoCompiledId> {
        let is_hex = text.bytes().all(|byte| matches!(byte, b'0'..=b'9' | b'a'..=b'f'));
        if is_hex && text.len() == 64 { Ok(Self(text)) } else { Err(NoCompiledId) }
    }
}

impl Display for CompiledId {
    fn fmt(&self, f: &mut Formatter<'_>) -> fmt::Result {
        f.write_str(&self.0)
    }
}

impl CompiledId {
    fn of(bytes: &[u8]) -> Self {
        Self(Sha256::digest(bytes).iter().map(|byte| format!("{byte:02x}")).collect())
    }
}

#[derive(Clone, Debug, PartialEq, Eq, Serialize, Deserialize)]
pub struct Compiled {
    version: u32,
    /// The release that compiled it, since another one may describe the same calls in other words.
    pub aqt_rig: String,
    /// The commit the checkout was on.
    pub revision: Option<Revision>,
    /// Whether the checkout held just that commit.
    pub is_exact: bool,
    pub plan: Value,
}

#[derive(Debug, thiserror::Error)]
pub enum CompiledError {
    #[error("{path}: {source}")]
    Io { path: PathBuf, source: std::io::Error },
    #[error("encode a compiled revision: {0}")]
    Encode(#[from] serde_json::Error),
    #[error("{path}: {reason}")]
    Damaged { path: PathBuf, reason: String },
}

impl Compiled {
    pub fn new(
        plan: &ProfilePlan,
        revision: Option<Revision>,
        is_exact: bool,
        aqt_rig: String,
    ) -> Result<Self, CompiledError> {
        let plan = serde_json::to_value(plan)?;
        Ok(Self { version: VERSION, aqt_rig, revision, is_exact, plan })
    }

    /// Its name, and the bytes that name stands for.
    fn encoded(&self) -> Result<(CompiledId, Vec<u8>), CompiledError> {
        let bytes = serde_json::to_vec(self)?;
        Ok((CompiledId::of(&bytes), bytes))
    }

    pub fn id(&self) -> Result<CompiledId, CompiledError> {
        Ok(self.encoded()?.0)
    }

    /// What the run and its saved plan must agree about even if a newer release reads the calls
    /// differently.
    pub fn matches_run(&self, run: &crate::Run) -> bool {
        self.revision == run.revision
            && self.is_exact == run.is_exact
            && self.plan["profile"].as_str() == run.profile.as_deref()
    }

    /// Whether it holds the same calls, at the same places of `rig.ts`.
    pub fn declares(&self, plan: &ProfilePlan) -> Result<bool, CompiledError> {
        Ok(self.plan == serde_json::to_value(plan)?)
    }
}

/// The compiled revisions of one home folder. Whoever writes holds the run lock.
pub struct CompiledStore {
    folder: PathBuf,
}

impl CompiledStore {
    pub fn of(state: &StateFolder) -> Self {
        Self { folder: state.path().join("revisions") }
    }

    pub fn save(&self, compiled: &Compiled) -> Result<CompiledId, CompiledError> {
        let (id, bytes) = compiled.encoded()?;
        if !matches!(self.read(&id), Ok(Some(_))) {
            let path = self.file(&id);
            write_private(&path, &bytes).map_err(|source| CompiledError::Io { path, source })?;
        }
        Ok(id)
    }

    /// `None` when there is none with this name.
    pub fn read(&self, id: &CompiledId) -> Result<Option<Compiled>, CompiledError> {
        let path = self.file(id);
        let bytes = match if_there(fs::read(&path)) {
            Ok(Some(bytes)) => bytes,
            Ok(None) => return Ok(None),
            Err(source) => return Err(CompiledError::Io { path, source }),
        };
        let damaged = |reason: String| CompiledError::Damaged { path: path.clone(), reason };
        if CompiledId::of(&bytes) != *id {
            return Err(damaged("it does not hold what its name says".into()));
        }
        let compiled: Compiled =
            serde_json::from_slice(&bytes).map_err(|error| damaged(error.to_string()))?;
        if compiled.version != VERSION {
            let reason = format!("a later aqt-rig wrote it, in version {}", compiled.version);
            return Err(damaged(reason));
        }
        Ok(Some(compiled))
    }

    /// Removes those that no run names any more. A file of another name is not one of ours.
    pub(crate) fn retain(
        &self,
        is_named: impl Fn(&CompiledId) -> bool,
    ) -> Result<(), (PathBuf, std::io::Error)> {
        let failed = |source| (self.folder.clone(), source);
        let Some(entries) = if_there(fs::read_dir(&self.folder)).map_err(failed)? else {
            return Ok(());
        };
        for entry in entries {
            let path = entry.map_err(failed)?.path();
            let is_entry = path.extension().is_some_and(|ending| ending == ENDING);
            let stem = path.file_stem().and_then(|stem| stem.to_str()).filter(|_| is_entry);
            let id = stem.and_then(|stem| CompiledId::try_from(stem.to_owned()).ok());
            if id.is_some_and(|id| !is_named(&id)) {
                if_there(remove_private(&path)).map_err(|source| (path, source))?;
            }
        }
        Ok(())
    }

    fn file(&self, id: &CompiledId) -> PathBuf {
        self.folder.join(format!("{id}.{ENDING}"))
    }
}
