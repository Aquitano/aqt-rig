use std::collections::BTreeMap;
use std::fmt;
use std::path::Path;

use serde::{Deserialize, Serialize};

use crate::engine::Attendance;
use crate::path::RepoPath;
use crate::report::Code;
use crate::trust::Admitted;

/// A point in the shared history, or the content a merge would give, in the source's own spelling.
#[derive(Clone, Debug, PartialEq, Eq, Hash, Serialize, Deserialize)]
pub struct Revision(String);

impl Revision {
    pub fn new(id: impl Into<String>) -> Self {
        Self(id.into())
    }

    pub fn as_str(&self) -> &str {
        &self.0
    }

    /// Whether it is the whole id of a git object. Git takes a name or a part of an id for a commit too,
    /// which can be another one later.
    pub fn is_full_id(&self) -> bool {
        let is_digit = |byte| matches!(byte, b'0'..=b'9' | b'a'..=b'f');
        matches!(self.0.len(), 40 | 64) && self.0.bytes().all(is_digit)
    }

    /// Its first twelve characters, for a line of text.
    pub fn short(&self) -> &str {
        self.0.get(..12).unwrap_or(&self.0)
    }
}

impl fmt::Display for Revision {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.write_str(&self.0)
    }
}

/// Whether sync may work on the checkout at all.
#[derive(Clone, Debug, PartialEq, Eq)]
pub enum Checkout<R> {
    /// `head` is `None` before the first revision, and `remote` is `None` for a repo that is only
    /// on this machine.
    Ready {
        head: Option<Revision>,
        remote: Option<R>,
    },
    NotReady {
        code: Code,
        message: String,
    },
}

/// A path that differs from the last revision. `staged` says the owner prepared it for a revision
/// of their own.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct LocalChange {
    pub path: RepoPath,
    pub staged: bool,
}

/// How many revisions only this machine has, and how many only the remote has.
#[derive(Clone, Copy, Debug, Default, PartialEq, Eq)]
pub struct Distance {
    pub ahead: usize,
    pub behind: usize,
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub enum Combined {
    Clean(Revision),
    Conflict(Vec<RepoPath>),
    /// The source will not merge these two, and says why.
    Refused(String),
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub enum Advanced {
    Moved,
    /// Something local is in the way, so nothing moved.
    Refused {
        message: String,
        files: Vec<RepoPath>,
    },
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub enum Published {
    Done,
    Refused(String),
}

/// The result of making the revision that shares preferences. It is never made unsigned when the
/// owner asks for signatures.
#[derive(Clone, Debug, PartialEq, Eq)]
pub enum ShareCommit {
    Made(Revision),
    /// Signing needs a person.
    SignByHand,
    SignFailed(String),
    /// A dry run makes none.
    Planned,
}

/// A revision this machine does not have yet. `trusted` says a key the machine trusts signed it.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Incoming {
    pub revision: Revision,
    pub parents: Vec<Revision>,
    pub subject: String,
    pub trusted: bool,
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub enum History {
    /// Each revision before its parents.
    Checked(Vec<Incoming>),
    /// Signatures cannot be checked here, so nothing may come in.
    CannotCheck(String),
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub struct TreeFile {
    pub path: RepoPath,
    /// A file, as opposed to a link or a repository of its own.
    pub regular: bool,
}

/// The shared history of a config repo and this machine's checkout of it.
///
/// Nothing here decides whether something may happen. An error is a failure to find out or to do
/// it. A refusal the rules must react to is a value.
pub trait SyncSource {
    type Error: std::error::Error;
    /// Where revisions go and come from. It prints as people name it, such as origin/main, and in
    /// its alternate form without the branch.
    type Remote: fmt::Display;

    fn checkout(&self) -> Result<Checkout<Self::Remote>, Self::Error>;
    fn local_changes(&self) -> Result<Vec<LocalChange>, Self::Error>;

    /// Makes a revision on `onto`, where the checkout is, of `path` as it is on disk, and of
    /// nothing else.
    fn record(
        &self,
        onto: &Revision,
        path: &RepoPath,
        message: &str,
        attendance: Attendance,
    ) -> Result<Revision, Self::Error>;
    /// Learns what the remote has. `Err` with a message is no connection.
    fn receive(&self, remote: &Self::Remote) -> Result<Result<Revision, String>, Self::Error>;
    fn distance(&self, local: &Revision, remote: &Revision) -> Result<Distance, Self::Error>;
    /// Merges two revisions without touching the checkout.
    fn combine(&self, local: &Revision, remote: &Revision) -> Result<Combined, Self::Error>;
    /// Makes the revision that has `content` and both parents, without moving the checkout.
    fn merge(
        &self,
        content: &Admitted,
        parents: [&Revision; 2],
        message: &str,
    ) -> Result<Revision, Self::Error>;
    /// Moves the checkout from `from` to `to`, or changes nothing.
    fn advance(&self, from: &Revision, to: &Admitted) -> Result<Advanced, Self::Error>;
    fn publish(
        &self,
        remote: &Self::Remote,
        revision: &Revision,
        attendance: Attendance,
    ) -> Result<Published, Self::Error>;
    /// Makes a revision on `onto` that sets `files`, without moving the checkout.
    fn share(
        &self,
        onto: &Revision,
        files: &BTreeMap<RepoPath, Vec<u8>>,
        message: &str,
        attendance: Attendance,
    ) -> Result<ShareCommit, Self::Error>;

    /// The paths whose content differs. A rename is two paths.
    fn changed(&self, from: &Revision, to: &Revision) -> Result<Vec<RepoPath>, Self::Error>;
    /// Every path a revision after `from` touched, also when a later one put it back.
    fn touched(&self, from: &Revision, to: &Revision) -> Result<Vec<RepoPath>, Self::Error>;
    fn read(&self, at: &Revision, path: &RepoPath) -> Result<Option<Vec<u8>>, Self::Error>;
    fn files(&self, at: &Revision, folders: &[RepoPath]) -> Result<Vec<TreeFile>, Self::Error>;
    /// What `to` has and `from` has not, checked against the keys in the file `signers`.
    fn history(
        &self,
        from: &Revision,
        to: &Revision,
        signers: &Path,
    ) -> Result<History, Self::Error>;
}

/// A source that can work out what a run would do.
pub trait PlansSync: SyncSource {
    /// Answers as this source would after each step, and changes neither the checkout nor the
    /// remote.
    type Plan: SyncSource;

    fn plan(&self) -> Result<Self::Plan, Self::Error>;
}
