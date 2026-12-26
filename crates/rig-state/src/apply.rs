use std::path::PathBuf;
use std::time::Duration;

use rig_files::FileChange;
use rig_native::records::path_text;
use rig_sync::Revision;
use serde::{Deserialize, Deserializer, Serialize, Serializer};

use crate::moment::{self, Moment};

/// How an apply ended. It names what changed and never holds content, since generated files can hold
/// secrets.
#[derive(Clone, Debug, Default, PartialEq, Eq, Serialize, Deserialize)]
#[serde(default)]
pub struct ApplyResult {
    #[serde(deserialize_with = "moment::optional", skip_serializing_if = "Option::is_none")]
    pub started_at: Option<Moment>,
    pub at: Moment,
    pub unattended: bool,
    /// The commit the checkout was on.
    #[serde(skip_serializing_if = "Option::is_none")]
    pub head: Option<Revision>,
    /// The real path of the checkout when the run started, so the status of another checkout leaves
    /// the changes out.
    #[serde(skip_serializing_if = "Option::is_none", serialize_with = "path_text::optional")]
    pub repo: Option<PathBuf>,
    #[serde(skip_serializing_if = "Changes::is_empty")]
    pub changes: Changes,
    /// The names of the steps, files, links and skills that failed.
    #[serde(skip_serializing_if = "Vec::is_empty")]
    pub failed: Vec<String>,
    /// The inputs that are not what HEAD holds, for which an unattended run held back.
    #[serde(skip_serializing_if = "Vec::is_empty")]
    pub held_back: Vec<String>,
    /// The first run of the series of runs that held back. [`crate::State::save_apply`] sets it.
    #[serde(deserialize_with = "moment::optional", skip_serializing_if = "Option::is_none")]
    pub held_back_since: Option<Moment>,
    /// The generated files that wait for values, which no commit may bring.
    #[serde(skip_serializing_if = "Vec::is_empty")]
    pub waiting: Vec<String>,
    /// Links and generated files whose place something else holds.
    #[serde(skip_serializing_if = "Vec::is_empty", serialize_with = "path_text::list")]
    pub in_the_way: Vec<PathBuf>,
    /// The released steps whose undo waits for an apply run by hand. It is no reason for sync to
    /// apply again.
    #[serde(skip_serializing_if = "Vec::is_empty")]
    pub undo_waiting: Vec<String>,
    /// Why the run stopped before its end.
    #[serde(skip_serializing_if = "Option::is_none")]
    pub error: Option<String>,
}

/// What an apply changed on the machine, each kind in the order it ran.
#[derive(Clone, Debug, Default, PartialEq, Eq, Serialize, Deserialize)]
#[serde(default)]
pub struct Changes {
    #[serde(skip_serializing_if = "Vec::is_empty")]
    pub steps: Vec<StepChange>,
    #[serde(skip_serializing_if = "Vec::is_empty")]
    pub links: Vec<LinkChange>,
    #[serde(skip_serializing_if = "Vec::is_empty")]
    pub skills: Vec<SkillChange>,
    #[serde(skip_serializing_if = "Vec::is_empty")]
    pub files: Vec<FileChange>,
}

impl Changes {
    pub fn is_empty(&self) -> bool {
        let Self { steps, links, skills, files } = self;
        steps.is_empty() && links.is_empty() && skills.is_empty() && files.is_empty()
    }
}

#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "kebab-case")]
pub enum StepOutcome {
    Installed,
    Failed,
    /// The step is no longer declared, and its undo succeeded.
    Undone,
}

/// A step that ran because its check failed, or whose undo ran.
#[derive(Clone, Debug, PartialEq, Eq, Serialize, Deserialize)]
pub struct StepChange {
    pub name: String,
    pub outcome: StepOutcome,
    #[serde(rename = "duration_ms", serialize_with = "to_ms", deserialize_with = "from_ms")]
    pub took: Duration,
}

fn to_ms<S: Serializer>(took: &Duration, to: S) -> Result<S::Ok, S::Error> {
    to.serialize_u64(u64::try_from(took.as_millis()).unwrap_or(u64::MAX))
}

fn from_ms<'de, D: Deserializer<'de>>(from: D) -> Result<Duration, D::Error> {
    u64::deserialize(from).map(Duration::from_millis)
}

#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "kebab-case")]
pub enum LinkAction {
    /// Where nothing was, or in place of another link or of what someone agreed to replace.
    Made,
    Removed,
}

/// A link from the home folder into the repo that was made or removed.
#[derive(Clone, Debug, PartialEq, Eq, Serialize, Deserialize)]
pub struct LinkChange {
    pub action: LinkAction,
    #[serde(serialize_with = "path_text::one")]
    pub path: PathBuf,
    /// Where a made link points.
    #[serde(
        default,
        skip_serializing_if = "Option::is_none",
        serialize_with = "path_text::optional"
    )]
    pub source: Option<PathBuf>,
    /// Where the file or folder that was in the way went.
    #[serde(
        default,
        skip_serializing_if = "Option::is_none",
        serialize_with = "path_text::optional"
    )]
    pub moved_to: Option<PathBuf>,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "kebab-case")]
pub enum SkillAction {
    Linked,
    Unlinked,
}

#[derive(Clone, Debug, PartialEq, Eq, Serialize, Deserialize)]
pub struct SkillChange {
    pub action: SkillAction,
    /// The folder as the config names it, or `None` for one that no agent has any more.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub agent: Option<String>,
    pub skill: String,
    #[serde(serialize_with = "path_text::one")]
    pub path: PathBuf,
    #[serde(
        default,
        skip_serializing_if = "Option::is_none",
        serialize_with = "path_text::optional"
    )]
    pub moved_to: Option<PathBuf>,
}
