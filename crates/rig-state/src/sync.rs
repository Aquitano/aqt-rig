use std::path::{Path, PathBuf};

use rig_config::same_folder;
use rig_native::links::same_path;
use rig_native::records::path_text;
use rig_sync::{
    Code, Committed, RepoPath, Report, Setting, State as SyncState, Stopped, Update, Waiting,
};
use serde::{Deserialize, Serialize};
use serde_json::{Map, Value};

use crate::apply::ApplyResult;
use crate::moment::{self, Moment};
use crate::state::Remembered;

/// The aqt-rig release a sync held for: the one that the commit it would move to pins. That release
/// has to run the next sync until one gets past the pin.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct WantedRelease {
    pub release: String,
    /// The checkout it is for. A release before this field recorded none.
    pub repo: Option<PathBuf>,
}

/// One run of sync, with what apply reported when it ran.
#[derive(Clone, Debug, PartialEq, Eq, Serialize, Deserialize)]
#[serde(from = "Saved", into = "Saved")]
pub struct SyncResult {
    pub at: Moment,
    pub report: Report,
    pub wanted: Option<WantedRelease>,
    pub apply: Option<ApplyResult>,
}

/// A [`SyncResult`] with its fields in the order Go writes them.
#[derive(Serialize, Deserialize)]
struct Saved {
    state: SyncState,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    reason: Option<Stopped>,
    #[serde(default)]
    at: Moment,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    committed: Vec<Committed>,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    waiting: Vec<Waiting>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    update: Option<Update>,
    #[serde(default, skip_serializing_if = "is_zero")]
    incoming: usize,
    #[serde(default, skip_serializing_if = "is_zero")]
    pushed: usize,
    #[serde(default, skip_serializing_if = "is_zero")]
    held: usize,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    held_by: Vec<RepoPath>,
    #[serde(default, skip_serializing_if = "std::ops::Not::not")]
    local_only: bool,
    #[serde(flatten)]
    wanted: Wanted,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    apply: Option<ApplyResult>,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    shared_settings: Vec<Setting>,
}

#[derive(Default, Serialize, Deserialize)]
struct Wanted {
    #[serde(default, rename = "wanted_release", skip_serializing_if = "Option::is_none")]
    release: Option<String>,
    #[serde(
        default,
        rename = "wanted_repo",
        skip_serializing_if = "Option::is_none",
        serialize_with = "path_text::optional"
    )]
    repo: Option<PathBuf>,
}

#[expect(clippy::trivially_copy_pass_by_ref, reason = "serde passes a reference")]
fn is_zero(count: &usize) -> bool {
    *count == 0
}

impl From<Wanted> for Option<WantedRelease> {
    fn from(Wanted { release, repo }: Wanted) -> Self {
        release.map(|release| WantedRelease { release, repo })
    }
}

impl From<Saved> for SyncResult {
    fn from(saved: Saved) -> Self {
        let state = saved.state;
        Self {
            at: saved.at,
            report: Report {
                state,
                reason: saved.reason.map(|reason| Stopped { state, ..reason }),
                committed: saved.committed,
                waiting: saved.waiting,
                update: saved.update,
                incoming: saved.incoming,
                pushed: saved.pushed,
                held: saved.held,
                held_by: saved.held_by,
                local_only: saved.local_only,
                settings: saved.shared_settings,
            },
            wanted: saved.wanted.into(),
            apply: saved.apply,
        }
    }
}

impl From<SyncResult> for Saved {
    fn from(SyncResult { at, report, wanted, apply }: SyncResult) -> Self {
        let wanted = wanted
            .map(|WantedRelease { release, repo }| Wanted { release: Some(release), repo })
            .unwrap_or_default();
        Self {
            state: report.state,
            reason: report.reason,
            at,
            committed: report.committed,
            waiting: report.waiting,
            update: report.update,
            incoming: report.incoming,
            pushed: report.pushed,
            held: report.held,
            held_by: report.held_by,
            local_only: report.local_only,
            wanted,
            apply,
            shared_settings: report.settings,
        }
    }
}

/// The last sync, and since when what `status` warns about has lasted.
#[derive(Clone, Debug, PartialEq, Serialize, Deserialize)]
pub struct SyncRecord {
    pub last: Remembered<SyncResult>,
    #[serde(default)]
    pub first_attempt_at: Moment,
    #[serde(
        default,
        deserialize_with = "moment::optional",
        skip_serializing_if = "Option::is_none"
    )]
    pub last_ok_at: Option<Moment>,
    /// The first of the runs since which every push failed.
    #[serde(
        default,
        deserialize_with = "moment::optional",
        skip_serializing_if = "Option::is_none"
    )]
    pub push_failing_since: Option<Moment>,
    /// The first of the runs since which commits wait for the owner's push.
    #[serde(
        default,
        deserialize_with = "moment::optional",
        skip_serializing_if = "Option::is_none"
    )]
    pub held_since: Option<Moment>,
    #[serde(flatten)]
    pub(crate) later: Map<String, Value>,
}

impl SyncRecord {
    /// Records a run that began as one that failed, so a run that is cut off never leaves an earlier
    /// ok behind. [`Self::ended`] replaces it.
    pub fn started(before: Option<Self>, at: Moment) -> Self {
        let message = format!(
            "a sync started at {} and has not finished; if none is running, it was cut off",
            at.to_the_second()
        );
        let last = SyncResult {
            at,
            report: Report {
                state: SyncState::Error,
                reason: Some(Stopped::new(SyncState::Error, Code::Unfinished, message)),
                ..Report::default()
            },
            wanted: before.as_ref().and_then(Self::wanted),
            apply: None,
        };
        Self::with(before, last)
    }

    pub fn ended(before: Option<Self>, result: SyncResult) -> Self {
        let (at, state, held) = (result.at, result.report.state, result.report.held);
        let mut record = Self::with(before, result);
        if state == SyncState::Ok {
            record.last_ok_at = Some(at);
        }
        record.push_failing_since =
            (state == SyncState::PushFailed).then(|| record.push_failing_since.unwrap_or(at));
        record.held_since = match state {
            _ if held > 0 => record.held_since.or(Some(at)),
            SyncState::Ok | SyncState::PushFailed => None,
            // The run may have stopped before it could push, so it says nothing about the push.
            SyncState::Offline | SyncState::Conflict | SyncState::Blocked | SyncState::Error => {
                record.held_since
            }
        };
        record
    }

    fn with(before: Option<Self>, last: SyncResult) -> Self {
        let at = last.at;
        let last = Remembered::Read(last);
        match before {
            Some(before) if before.first_attempt_at.is_never() => {
                Self { last, first_attempt_at: at, ..before }
            }
            Some(before) => Self { last, ..before },
            None => Self {
                last,
                first_attempt_at: at,
                last_ok_at: None,
                push_failing_since: None,
                held_since: None,
                later: Map::new(),
            },
        }
    }

    /// The release the last sync of the checkout `repo` held for.
    pub fn wanted_for(&self, repo: &Path) -> Option<String> {
        let wanted = self.wanted()?;
        let is_here = |of: &PathBuf| same_path(of, repo) || same_folder(of, repo);
        wanted.repo.as_ref().is_none_or(is_here).then_some(wanted.release)
    }

    fn wanted(&self) -> Option<WantedRelease> {
        match &self.last {
            Remembered::Read(last) => last.wanted.clone(),
            Remembered::Later(last) => Wanted::deserialize(last).ok()?.into(),
        }
    }
}
