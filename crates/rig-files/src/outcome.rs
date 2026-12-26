use std::fmt::{self, Debug, Display, Formatter};
use std::path::PathBuf;

use rig_config::FileFormat;
use rig_domain::{Decision, Kept};
use rig_native::doc;
use rig_native::links::{Found, GivenBack};
use rig_native::records::path_text;
use serde::{Deserialize, Serialize};

use crate::error::FileError;

/// How a file ended, or would end, summed up from its addresses.
#[derive(Debug)]
pub enum State {
    /// There was no file, so it was written.
    Created,
    /// The file already holds what its parts want.
    InStep,
    Updated,
    /// Values were given back and nothing else was written.
    GaveBack,
    /// An app changed a text file aqt-rig wrote, and the config did not. The app's version stays.
    AppEdited,
    /// A file edited by key keeps values of an app that its parts set otherwise.
    KeptLeaves,
    /// A text file holds something else than its parts want, which aqt-rig did not write or which
    /// both changed. It stays.
    Waiting,
    /// `--overwrite` named the file, so it takes what its parts want.
    Overwritten,
    /// The file changed during the run, so nothing was written. The next run decides again.
    Raced,
    /// The file or its records could not be written, so nothing of it changed.
    NotApplied,
    /// The parts use values that this machine has not set.
    NeedsValues(Vec<String>),
    /// The file does not parse, so it stays.
    BrokenLive(FileError),
    /// What the parts want cannot be written.
    BrokenRendering(FileError),
    /// The file or its records cannot be read, so it stays.
    Unreadable(FileError),
    InTheWay(Box<InTheWay>),
}

/// A link to somewhere else, or a folder, which stays until someone agrees to replace it.
#[derive(Debug)]
pub struct InTheWay {
    pub found: Found,
    /// The values the file waits for too.
    pub waits: Vec<String>,
    /// Why not even a yes writes there.
    pub refused: Option<FileError>,
    /// What a yes to replacing a link to a file does.
    pub if_replaced: Option<Outcome>,
}

/// What became of one address: a key, or the whole text of a file.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Effect {
    /// `reset` says it undoes an app's change.
    Wrote {
        reset: bool,
    },
    FoundAsDeclared,
    GaveBack,
    /// No longer declared, and left as it is.
    Released,
    /// No longer declared, and an app changed it since, so it stays.
    ChangedSince,
    Kept(Kept),
    Raced,
    NotApplied,
}

impl Effect {
    /// `None` is an address with nothing to report.
    pub(crate) fn of<V>(decision: &Decision<V>) -> Option<Self> {
        Some(match decision {
            Decision::Write { reset, .. } => Self::Wrote { reset: *reset },
            Decision::Adopt(_) => Self::FoundAsDeclared,
            Decision::GiveBack(_) => Self::GaveBack,
            Decision::Release => Self::Released,
            Decision::Abandon => Self::ChangedSince,
            Decision::Keep(kept) => Self::Kept(*kept),
            Decision::InStep(_) | Decision::Nothing => return None,
        })
    }

    pub fn writes(self) -> bool {
        match self {
            Self::Wrote { .. } | Self::GaveBack => true,
            Self::FoundAsDeclared
            | Self::Released
            | Self::ChangedSince
            | Self::Kept(_)
            | Self::Raced
            | Self::NotApplied => false,
        }
    }
}

/// Why an address is no longer declared.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Why {
    LineGone,
    /// The part that sets it is under a condition that does not hold any more.
    ConditionFalse,
    OtherProfile,
}

impl Display for Why {
    fn fmt(&self, f: &mut Formatter<'_>) -> fmt::Result {
        f.write_str(match self {
            Self::LineGone => "the line that set it is gone",
            Self::ConditionFalse => "its m.when no longer holds",
            Self::OtherProfile => "the machine took another profile",
        })
    }
}

/// An address by its key, which is empty for the whole text of a file, or [`Withheld`].
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Address<N> {
    pub name: N,
    pub effect: Effect,
    /// For an address that is no longer declared.
    pub why: Option<Why>,
}

/// Stands where the name of a key of a file with a secret would be.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub struct Withheld;

/// The addresses of a file with something to report.
#[derive(Clone, Debug, PartialEq, Eq)]
pub enum Addresses {
    Open(Vec<Address<doc::Path>>),
    /// The file holds a secret, or once did, so no output can name its keys.
    Secret(Vec<Address<Withheld>>),
}

impl Addresses {
    pub(crate) fn new(open: Vec<Address<doc::Path>>, secret: bool) -> Self {
        if secret {
            Self::Secret(open.iter().map(Address::withheld).collect())
        } else {
            Self::Open(open)
        }
    }

    /// Each one by its key, or by `None` where no output can name it.
    pub fn each(&self) -> Vec<Address<Option<&doc::Path>>> {
        match self {
            Self::Open(list) => list.iter().map(|a| a.with_name(Some(&a.name))).collect(),
            Self::Secret(list) => list.iter().map(|a| a.with_name(None)).collect(),
        }
    }

    pub fn effects(&self) -> Vec<Effect> {
        self.each().iter().map(|address| address.effect).collect()
    }
}

impl<N> Address<N> {
    /// The same address by another name.
    pub fn with_name<M>(&self, name: M) -> Address<M> {
        Address { name, effect: self.effect, why: self.why }
    }

    pub(crate) fn withheld(&self) -> Address<Withheld> {
        self.with_name(Withheld)
    }
}

/// A key that `sync()` wraps whose value an app changed on this machine. `rig.ts` holds the key and
/// what it may be in plain text, so sync may name it although the file holds a secret elsewhere.
#[derive(Clone, PartialEq, Eq)]
pub struct AppChanged {
    pub target: String,
    pub key: doc::Path,
    /// Whatever the app put there, so only an allowed one may be shown.
    pub value: doc::Value,
    pub allowed: bool,
    /// The repo's value changed too, so the app's stays on this machine only.
    pub conflict: bool,
}

impl Debug for AppChanged {
    fn fmt(&self, f: &mut Formatter<'_>) -> fmt::Result {
        let Self { target, key, allowed, conflict, value: _ } = self;
        write!(f, "AppChanged({target} {key}, allowed: {allowed}, conflict: {conflict})")
    }
}

/// The folder that once made room for the file, now that the file is given back.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct FolderBack {
    pub from: PathBuf,
    /// `None` when it was not moved, because this is a preview or the move failed.
    pub how: Option<GivenBack>,
}

/// What a run did, or would do, with one file.
#[derive(Debug)]
pub struct Outcome {
    pub target: String,
    pub path: PathBuf,
    pub format: FileFormat,
    pub state: State,
    pub addresses: Addresses,
    /// For sync only. No other output names them.
    pub app_changed: Vec<AppChanged>,
    /// What was at the path, such as a link that the file replaces.
    pub found: Found,
    /// The decision changes the content, as opposed to making a link a file with the same content.
    pub changes: bool,
    /// The decision removes the file, which aqt-rig created.
    pub removes: bool,
    pub written: bool,
    pub removed: bool,
    /// Where a folder that was in the way went.
    pub moved: Option<PathBuf>,
    /// Where the owner's file went, or would go, before aqt-rig first writes into it.
    pub copy: Option<PathBuf>,
    pub folder_back: Option<FolderBack>,
    /// What went wrong after the decision.
    pub failure: Option<FileError>,
}

/// The names are what `state.json` and the report hold.
#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "kebab-case")]
pub enum FileAction {
    Created,
    Updated,
    Merged,
    Overwritten,
    GaveBack,
    Removed,
    /// A link became a file with the content it led to.
    LinkReplaced,
    /// A folder was moved aside for a write that then failed.
    SetAside,
}

/// What applying a file changed in the home folder.
#[derive(Clone, Debug, PartialEq, Eq, Serialize, Deserialize)]
pub struct FileChange {
    pub action: FileAction,
    #[serde(rename = "name")]
    pub target: String,
    #[serde(serialize_with = "path_text::one")]
    pub path: PathBuf,
    #[serde(
        default,
        skip_serializing_if = "Option::is_none",
        serialize_with = "path_text::optional"
    )]
    pub moved_to: Option<PathBuf>,
}

impl Outcome {
    /// Why the file is not as its parts want, when that is a fault and not a choice.
    pub fn error(&self) -> Option<&FileError> {
        match &self.state {
            State::BrokenLive(error) | State::BrokenRendering(error) | State::Unreadable(error) => {
                Some(error)
            }
            State::InTheWay(way) => way.refused.as_ref(),
            State::Created
            | State::InStep
            | State::Updated
            | State::GaveBack
            | State::AppEdited
            | State::KeptLeaves
            | State::Waiting
            | State::Overwritten
            | State::Raced
            | State::NotApplied
            | State::NeedsValues(_) => self.failure.as_ref(),
        }
    }

    pub fn change(&self) -> Option<FileChange> {
        let action = if self.removed {
            FileAction::Removed
        } else if self.written {
            if self.changes { self.written_action() } else { FileAction::LinkReplaced }
        } else if self.moved.is_some() {
            FileAction::SetAside
        } else {
            return None;
        };
        Some(FileChange {
            action,
            target: self.target.clone(),
            path: self.path.clone(),
            moved_to: self.moved.clone(),
        })
    }

    fn written_action(&self) -> FileAction {
        match self.state {
            State::Created => FileAction::Created,
            State::KeptLeaves => FileAction::Merged,
            State::Overwritten => FileAction::Overwritten,
            State::GaveBack => FileAction::GaveBack,
            State::Updated
            | State::InStep
            | State::AppEdited
            | State::Waiting
            | State::Raced
            | State::NotApplied
            | State::NeedsValues(_)
            | State::BrokenLive(_)
            | State::BrokenRendering(_)
            | State::Unreadable(_)
            | State::InTheWay(_) => FileAction::Updated,
        }
    }
}
