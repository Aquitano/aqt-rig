//! The last runs that applied a whole checkout, one file each.
//!
//! An entry is written before a run changes anything and finished after its last change, so one without
//! an end is a run that was cut off. It says which revision and profile a run applied and how many
//! things changed. It holds no value, no name of a key and no text of an error, since each of those can
//! give a secret away. No write is ever decided by it.

use std::collections::BTreeSet;
use std::fmt::{self, Display, Formatter};
use std::fs;
use std::io::{self, ErrorKind};
use std::path::{Path, PathBuf};

use rig_native::atomic::{remove_private, write_private};
use rig_native::if_there;
use rig_native::records::{StateFolder, path_text};
use rig_sync::Revision;
use serde::{Deserialize, Serialize};

use crate::apply::ApplyResult;
use crate::compiled::{CompiledId, CompiledStore};
use crate::moment::Moment;
use crate::state::Event;

/// How many runs are kept.
pub const KEPT_RUNS: usize = 30;
const VERSION: u32 = 1;
const ENDING: &str = "json";

/// Names a run, such as `20261223T231841Z`. It holds nothing that could lead out of the folder.
#[derive(Clone, Debug, PartialEq, Eq, PartialOrd, Ord, Serialize, Deserialize)]
#[serde(try_from = "String")]
pub struct RunId(String);

#[derive(Clone, Copy, Debug, PartialEq, Eq, thiserror::Error)]
#[error("a run is named by its time, as 20261223T231841Z")]
pub struct NoRunId;

impl TryFrom<String> for RunId {
    type Error = NoRunId;
    fn try_from(text: String) -> Result<Self, NoRunId> {
        let is_known = |b: u8| b.is_ascii_digit() || matches!(b, b'T' | b'Z' | b'-');
        let starts_well = text.starts_with(|c: char| c.is_ascii_digit());
        if starts_well && text.len() <= 32 && text.bytes().all(is_known) {
            Ok(Self(text))
        } else {
            Err(NoRunId)
        }
    }
}

impl Display for RunId {
    fn fmt(&self, f: &mut Formatter<'_>) -> fmt::Result {
        f.write_str(&self.0)
    }
}

/// Why a run could trust the revision it applied.
#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "kebab-case")]
pub enum Trust {
    /// Someone applied what they had checked out.
    Person,
    /// Sync took it in while `machine.yaml` named the keys that may sign config.
    Signers,
    /// Sync took it in from everyone who can push.
    AnyWriter,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "kebab-case")]
pub enum RunEnd {
    /// The machine matches the revision.
    Complete,
    /// Nothing failed, but something waits, is in the way or was held back.
    Partial,
    Failed,
}

/// How a run ended, in numbers.
#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize)]
pub struct Ended {
    pub at: Moment,
    pub end: RunEnd,
    pub changed: usize,
    pub waiting: usize,
    /// What was in the way or held back.
    pub refused: usize,
    pub failed: usize,
}

impl Ended {
    pub fn of(result: &ApplyResult) -> Self {
        let changes = &result.changes;
        let changed =
            changes.steps.len() + changes.links.len() + changes.skills.len() + changes.files.len();
        let (waiting, failed) = (result.waiting.len(), result.failed.len());
        let refused = result.in_the_way.len() + result.held_back.len();
        let end = if failed > 0 || result.error.is_some() {
            RunEnd::Failed
        } else if waiting + refused > 0 {
            RunEnd::Partial
        } else {
            RunEnd::Complete
        };
        Self { at: result.at, end, changed, waiting, refused, failed }
    }
}

#[derive(Clone, Debug, PartialEq, Eq, Serialize, Deserialize)]
pub struct Run {
    version: u32,
    pub id: RunId,
    pub command: Event,
    pub started: Moment,
    pub aqt_rig: String,
    /// The real path of the checkout.
    #[serde(serialize_with = "path_text::optional")]
    pub repo: Option<PathBuf>,
    /// The commit the checkout was on.
    pub revision: Option<Revision>,
    /// Whether the checkout held just that commit. Otherwise the revision alone does not say what the
    /// run applied.
    pub is_exact: bool,
    pub trust: Trust,
    pub profile: Option<String>,
    /// What it applied. `None` for a run that applied no plan, and for one of a release from before this.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub compiled: Option<CompiledId>,
    /// `None` for a run that was cut off or still goes on.
    pub ended: Option<Ended>,
}

/// What is known of a run before it starts.
pub struct Start {
    pub command: Event,
    pub at: Moment,
    pub aqt_rig: String,
    pub repo: Option<PathBuf>,
    pub revision: Option<Revision>,
    pub is_exact: bool,
    pub trust: Trust,
}

#[derive(Debug, thiserror::Error)]
pub enum JournalError {
    #[error("{path}: {source}")]
    Io { path: PathBuf, source: io::Error },
    #[error("{path}: {reason}")]
    Damaged { path: PathBuf, reason: String },
}

/// Every run that can be read, the last one first, and the file of each that cannot.
#[derive(Debug, Default)]
pub struct Runs {
    pub runs: Vec<Run>,
    pub damaged: Vec<JournalError>,
}

/// The entries of one home folder. Whoever writes holds the run lock.
pub struct Journal {
    folder: PathBuf,
    compiled: CompiledStore,
}

impl Journal {
    pub fn of(state: &StateFolder) -> Self {
        Self { folder: state.path().join("runs"), compiled: CompiledStore::of(state) }
    }

    /// Writes the entry of a run that is about to start.
    pub fn begin(&self, start: Start) -> Result<Run, JournalError> {
        let Start { command, at, aqt_rig, repo, revision, is_exact, trust } = start;
        let taken = self.ids()?;
        let name = at.compact();
        // Runs of one second follow each other.
        let names = std::iter::once(name.clone()).chain((2..).map(|n| format!("{name}-{n:02}")));
        let id = names.map(RunId).find(|id| !taken.contains(id));
        let id = id.unwrap_or(RunId(name));
        let run = Run {
            version: VERSION,
            id,
            command,
            started: at,
            aqt_rig,
            repo,
            revision,
            is_exact,
            trust,
            profile: None,
            compiled: None,
            ended: None,
        };
        self.write(&run)?;
        Ok(run)
    }

    /// Finishes an entry, and lets the oldest go. A run that ended as the one before it and changed
    /// nothing takes its place, or a sync that waits for a value every hour would push out all others
    /// in a day.
    pub fn end(
        &self,
        run: Run,
        profile: Option<String>,
        compiled: Option<CompiledId>,
        ended: Ended,
    ) -> Result<(), JournalError> {
        let run = Run { profile, compiled, ended: Some(ended), ..run };
        self.write(&run)?;
        let mut ids = self.ids()?;
        ids.retain(|id| *id != run.id);
        if let Some(last) = ids.last() {
            let repeats = self.read(last).is_ok_and(|last| run.repeats(&last));
            if repeats {
                self.remove(last)?;
                ids.pop();
            }
        }
        let excess = (ids.len() + 1).saturating_sub(KEPT_RUNS);
        ids.iter().take(excess).try_for_each(|id| self.remove(id))?;
        self.forget_compiled()
    }

    /// Removes what no run applied any more. An entry that cannot be read may name one, so then all stay.
    fn forget_compiled(&self) -> Result<(), JournalError> {
        let Runs { runs, damaged } = self.runs()?;
        if !damaged.is_empty() {
            return Ok(());
        }
        let named: BTreeSet<_> = runs.into_iter().filter_map(|run| run.compiled).collect();
        self.compiled
            .retain(|id| named.contains(id))
            .map_err(|(path, source)| JournalError::Io { path, source })
    }

    /// A damaged entry hides no other.
    pub fn runs(&self) -> Result<Runs, JournalError> {
        let mut found = Runs::default();
        for id in self.ids()?.iter().rev() {
            match self.read(id) {
                Ok(run) => found.runs.push(run),
                Err(error) => found.damaged.push(error),
            }
        }
        Ok(found)
    }

    /// The run with this name, or `None` when there is none.
    pub fn run(&self, id: &RunId) -> Result<Option<Run>, JournalError> {
        match self.read(id) {
            Err(JournalError::Io { source, .. }) if source.kind() == ErrorKind::NotFound => {
                Ok(None)
            }
            read => read.map(Some),
        }
    }

    /// From the oldest on.
    fn ids(&self) -> Result<Vec<RunId>, JournalError> {
        let failed = |source| JournalError::Io { path: self.folder.clone(), source };
        let Some(entries) = if_there(fs::read_dir(&self.folder)).map_err(failed)? else {
            return Ok(Vec::new());
        };
        let mut ids = Vec::new();
        for entry in entries {
            let name = PathBuf::from(entry.map_err(failed)?.file_name());
            let is_entry = name.extension().is_some_and(|ending| ending == ENDING);
            let stem = name.file_stem().and_then(|stem| stem.to_str()).filter(|_| is_entry);
            // Another file in the folder is not one of ours, so it is neither read nor removed.
            ids.extend(stem.and_then(|stem| RunId::try_from(stem.to_owned()).ok()));
        }
        ids.sort_unstable();
        Ok(ids)
    }

    fn file(&self, id: &RunId) -> PathBuf {
        self.folder.join(format!("{id}.{ENDING}"))
    }

    fn read(&self, id: &RunId) -> Result<Run, JournalError> {
        #[derive(Deserialize)]
        struct Version {
            version: u32,
        }
        let path = self.file(id);
        let data =
            fs::read(&path).map_err(|source| JournalError::Io { path: path.clone(), source })?;
        let damaged = |reason: String| JournalError::Damaged { path: path.clone(), reason };
        let Version { version } =
            serde_json::from_slice(&data).map_err(|error| damaged(error.to_string()))?;
        if version != VERSION {
            return Err(damaged(format!("a later aqt-rig wrote it, in version {version}")));
        }
        serde_json::from_slice(&data).map_err(|error| damaged(error.to_string()))
    }

    fn write(&self, run: &Run) -> Result<(), JournalError> {
        let path = self.file(&run.id);
        serde_json::to_vec_pretty(run)
            .map_err(io::Error::other)
            .and_then(|data| write_private(&path, &data))
            .map_err(|source| JournalError::Io { path, source })
    }

    fn remove(&self, id: &RunId) -> Result<(), JournalError> {
        let path: &Path = &self.file(id);
        remove_private(path).map_err(|source| JournalError::Io { path: path.into(), source })
    }
}

impl Run {
    fn repeats(&self, last: &Self) -> bool {
        let told = |run: &Self| run.ended.map(|ended| Ended { at: Moment::default(), ..ended });
        self.ended.is_some_and(|ended| ended.changed == 0)
            && told(self) == told(last)
            && (self.command, &self.revision, self.is_exact, &self.profile, &self.repo)
                == (last.command, &last.revision, last.is_exact, &last.profile, &last.repo)
            && (&self.aqt_rig, self.trust, &self.compiled)
                == (&last.aqt_rig, last.trust, &last.compiled)
    }
}
