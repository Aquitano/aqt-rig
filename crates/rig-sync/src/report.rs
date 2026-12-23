use serde::{Deserialize, Serialize};

use crate::path::RepoPath;
use crate::source::Revision;

/// How a run ended. The names are what `state.json`, `status --json` and the report hold.
#[derive(Clone, Copy, Debug, Default, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "kebab-case")]
pub enum State {
    #[default]
    Ok,
    Offline,
    Conflict,
    Blocked,
    PushFailed,
    Error,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "kebab-case")]
pub enum Code {
    NotOnBranch,
    DetachedHead,
    NoUpstream,
    OperationInProgress,
    FetchFailed,
    Conflict,
    UpdateRefused,
    RigVersion,
    PushFailed,
    ConfigInvalid,
    ProfileUnknown,
    /// Someone stopped the run before its end.
    Unfinished,
    Unexpected,
}

/// Why a run did not end ok.
#[derive(Clone, Debug, PartialEq, Eq, Serialize, Deserialize)]
pub struct Stopped {
    #[serde(skip)]
    pub state: State,
    pub code: Code,
    pub message: String,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub files: Vec<RepoPath>,
}

impl Stopped {
    pub fn new(state: State, code: Code, message: impl Into<String>) -> Self {
        Self { state, code, message: message.into(), files: Vec::new() }
    }

    pub(crate) fn about(mut self, files: Vec<RepoPath>) -> Self {
        self.files = files;
        self
    }

    pub(crate) fn unexpected(error: impl std::fmt::Display) -> Self {
        Self::new(State::Error, Code::Unexpected, one_line(&error.to_string()))
    }
}

/// A skill or a marked file that got a revision of its own.
#[derive(Clone, Debug, PartialEq, Eq, Serialize, Deserialize)]
pub struct Committed {
    #[serde(skip_serializing_if = "Option::is_none")]
    pub skill: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub file: Option<RepoPath>,
    /// `None` in a dry run, which commits nothing.
    #[serde(skip_serializing_if = "Option::is_none")]
    pub hash: Option<Revision>,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "kebab-case")]
pub enum Why {
    CopiedSkill,
    Quiet,
    Staged,
    OutsideSkills,
    NestedRepo,
}

/// A changed file that waits for the owner or for time to pass.
#[derive(Clone, Debug, PartialEq, Eq, Serialize, Deserialize)]
pub struct Waiting {
    pub path: RepoPath,
    pub why: Why,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "kebab-case")]
pub enum Update {
    FastForward,
    Merge,
}

/// Why a value an app changed was not shared.
#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "kebab-case")]
pub enum Held {
    ConfigUnpushed,
    NoPush,
    PushFailed,
    NotAllowed,
    NoCommit,
    SignFailed,
    SignByHand,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize)]
#[serde(tag = "state", content = "reason", rename_all = "kebab-case")]
pub enum SettingState {
    Shared,
    Conflict,
    Held(Held),
}

/// What became of a value an app changed. It never holds the value.
#[derive(Clone, Debug, PartialEq, Eq, Serialize, Deserialize)]
pub struct Setting {
    pub file: String,
    pub key: String,
    #[serde(flatten)]
    pub state: SettingState,
}

/// One run of sync.
#[derive(Clone, Debug, Default, PartialEq, Eq, Serialize, Deserialize)]
pub struct Report {
    pub state: State,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub reason: Option<Stopped>,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub committed: Vec<Committed>,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub waiting: Vec<Waiting>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub update: Option<Update>,
    #[serde(default, skip_serializing_if = "is_zero")]
    pub incoming: usize,
    #[serde(default, skip_serializing_if = "is_zero")]
    pub pushed: usize,
    /// How many revisions wait for the owner's own push, and the files outside skills they change.
    #[serde(default, skip_serializing_if = "is_zero")]
    pub held: usize,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub held_by: Vec<RepoPath>,
    #[serde(default, skip_serializing_if = "std::ops::Not::not")]
    pub local_only: bool,
    #[serde(default, rename = "shared_settings", skip_serializing_if = "Vec::is_empty")]
    pub settings: Vec<Setting>,
}

#[expect(clippy::trivially_copy_pass_by_ref, reason = "serde passes a reference")]
fn is_zero(count: &usize) -> bool {
    *count == 0
}

/// A message on one line, short enough for a status line.
pub fn one_line(text: &str) -> String {
    const MOST: usize = 300;
    let text = text.split_whitespace().collect::<Vec<_>>().join(" ");
    if text.len() <= MOST {
        return text;
    }
    format!("{}...", &text[..text.floor_char_boundary(MOST)])
}

/// A few names for a person, then how many more.
pub fn list<T: std::fmt::Display>(names: &[T]) -> String {
    const MOST: usize = 3;
    let shown: Vec<_> = names.iter().take(MOST).map(ToString::to_string).collect();
    match names.len().saturating_sub(MOST) {
        0 => shown.join(", "),
        more => format!("{} and {more} more", shown.join(", ")),
    }
}
