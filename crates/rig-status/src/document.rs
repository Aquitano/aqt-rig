use std::path::PathBuf;

use rig_config::{ChosenBy, Manager, Os, PinCheck, escape_html};
use rig_files::Difference as FileState;
use rig_native::records::path_text;
use rig_state::{
    Changes, ExtensionFailure, ManagerUpgrade, Moment, Remembered, ReportResult, SelfUpgradeFailure,
};
use rig_sync::{Code, Distance, RepoPath, Revision, Setting, State, Why};
use serde::ser::SerializeMap;
use serde::{Serialize, Serializer};

use crate::health::{Health, judge};

/// Goes up when a key of the status changes its meaning or goes away.
pub const SCHEMA_VERSION: u32 = 8;

/// What `aqt-rig status --json` prints and what a report sends. Paths are absolute, and a hint is
/// for people only.
#[derive(Debug, Serialize)]
pub struct Status {
    schema_version: u32,
    #[serde(flatten)]
    pub facts: Facts,
    pub health: Health,
}

impl Status {
    pub fn new(facts: Facts, now: Moment) -> Self {
        let health = judge(&facts, now);
        Self { schema_version: SCHEMA_VERSION, facts, health }
    }
}

/// The report of a machine whose status could not be collected.
#[derive(Debug, Serialize)]
pub struct Uncollected {
    schema_version: u32,
    pub machine: Sender,
    pub error: String,
}

#[derive(Debug, Serialize)]
pub struct Sender {
    #[serde(serialize_with = "or_empty")]
    pub id: Option<String>,
    pub aqt_rig_version: String,
}

impl Uncollected {
    pub fn new(machine: Sender, error: String) -> Self {
        Self { schema_version: SCHEMA_VERSION, machine, error }
    }
}

/// Everything a status says but the verdict.
#[derive(Debug, Serialize)]
pub struct Facts {
    pub machine: Machine,
    pub repo: Repo,
    pub sync: Sync,
    pub waiting: Waiting,
    /// Set while a rollback holds the machine at an earlier revision.
    #[serde(skip_serializing_if = "Option::is_none")]
    pub rollback: Option<Rollback>,
    pub apply: Apply,
    pub files: Files,
    pub skills: Skills,
    pub upgrade: Upgrade,
    /// The release the pin asks for that the timer's sync could not install.
    #[serde(skip_serializing_if = "Option::is_none")]
    pub self_upgrade: Option<SelfUpgradeFailure>,
    pub timer: Timer,
    /// The last attempt to send the status.
    #[serde(serialize_with = "report")]
    pub report: Option<ReportResult>,
    pub extensions: Extensions,
    pub logs: Logs,
}

#[derive(Debug)]
pub struct Machine {
    pub name: String,
    /// What machines.yaml and reports call it.
    pub id: Option<String>,
    pub profile: Option<String>,
    /// `None` when no profile could be chosen, also when `profile` is the one machine.yaml remembers.
    pub chosen_by: Option<ChosenBy>,
    pub os: Os,
    /// What `aqt-rig --version` prints.
    pub version: String,
    /// The release this machine has to run: the one the last sync held for, else the pin of rig.yaml.
    pub pin: PinCheck,
}

impl Serialize for Machine {
    fn serialize<S: Serializer>(&self, to: S) -> Result<S::Ok, S::Error> {
        let source = match self.chosen_by {
            Some(ChosenBy::Assignment) => "assigned",
            Some(ChosenBy::Machine) => "remembered",
            Some(ChosenBy::Default) => "default",
            None => "",
        };
        let pin = self.pin.want.as_ref().map(ToString::to_string);
        let mut map = to.serialize_map(None)?;
        map.serialize_entry("name", &self.name)?;
        map.serialize_entry("id", self.id.as_deref().unwrap_or_default())?;
        map.serialize_entry("profile", self.profile.as_deref().unwrap_or_default())?;
        map.serialize_entry("profile_source", source)?;
        map.serialize_entry("os", self.os.name())?;
        map.serialize_entry("aqt_rig_version", &self.version)?;
        map.serialize_entry("aqt_rig_pin", &pin.unwrap_or_default())?;
        map.serialize_entry("aqt_rig_pin_verdict", &self.pin.verdict)?;
        map.end()
    }
}

/// What keeps sync and apply from following the checkout.
#[derive(Clone, Debug, PartialEq, Eq, Serialize)]
#[serde(untagged)]
pub enum Rollback {
    Held {
        target: String,
        profile: String,
        /// What `resume` goes back to.
        branch: String,
    },
    /// Nothing runs then either.
    Unreadable { error: String },
}

/// The checkout, compared with the remote as of the last fetch.
#[derive(Debug, Default, Serialize)]
pub struct Repo {
    #[serde(serialize_with = "path_text::one")]
    pub path: PathBuf,
    #[serde(serialize_with = "or_empty")]
    pub branch: Option<String>,
    /// The whole name of the ref the branch follows.
    #[serde(serialize_with = "or_empty")]
    pub upstream: Option<String>,
    pub local_only: bool,
    #[serde(serialize_with = "or_empty")]
    pub head: Option<Revision>,
    #[serde(flatten, serialize_with = "distance")]
    pub distance: Distance,
    /// The unpushed commits change only what sync publishes by itself.
    pub unpushed_own_skills_only: bool,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub error: Option<String>,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum SyncState {
    Never,
    Ended(State),
}

impl Serialize for SyncState {
    fn serialize<S: Serializer>(&self, to: S) -> Result<S::Ok, S::Error> {
        match self {
            Self::Never => to.serialize_str("never"),
            Self::Ended(state) => state.serialize(to),
        }
    }
}

#[derive(Debug, Serialize)]
pub struct Sync {
    pub state: SyncState,
    pub last_attempt_at: Option<Moment>,
    pub last_ok_at: Option<Moment>,
    pub first_attempt_at: Option<Moment>,
    pub push_failing_since: Option<Moment>,
    pub held_since: Option<Moment>,
    pub interval_seconds: u64,
    pub reason: Option<Reason>,
    #[serde(serialize_with = "or_null")]
    pub committed: Vec<Commit>,
    pub pushed: usize,
    pub held: usize,
    #[serde(rename = "shared_settings", skip_serializing_if = "Vec::is_empty")]
    pub shared: Vec<Setting>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub hint: Option<&'static str>,
}

#[derive(Debug, Serialize)]
pub struct Reason {
    pub code: Code,
    pub message: String,
    #[serde(skip_serializing_if = "Vec::is_empty", serialize_with = "path_text::list")]
    pub files: Vec<PathBuf>,
}

#[derive(Debug, Serialize)]
pub struct Commit {
    #[serde(skip_serializing_if = "Option::is_none")]
    pub skill: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub file: Option<RepoPath>,
    #[serde(serialize_with = "or_empty")]
    pub hash: Option<Revision>,
}

/// The changed files sync leaves alone, or why they could not be told.
#[derive(Debug)]
pub struct Waiting(pub Result<WaitCounts, String>);

#[derive(Debug, Default, Serialize)]
pub struct WaitCounts {
    pub copied_skills: usize,
    pub own_skills_quiet: usize,
    pub own_skills_staged: usize,
    pub own_skills_nested_repo: usize,
    pub outside_skills: usize,
    pub marked_files_quiet: usize,
    pub marked_files_staged: usize,
    pub marked_files_nested_repo: usize,
    /// The own skills and marked files the next sync commits.
    #[serde(serialize_with = "or_null")]
    pub own_skills_ready: Vec<String>,
    #[serde(serialize_with = "or_null")]
    pub files: Vec<WaitingFile>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub hint: Option<&'static str>,
}

#[derive(Debug, Serialize)]
pub struct WaitingFile {
    #[serde(serialize_with = "path_text::one")]
    pub path: PathBuf,
    pub why: Why,
}

impl Serialize for Waiting {
    fn serialize<S: Serializer>(&self, to: S) -> Result<S::Ok, S::Error> {
        #[derive(Serialize)]
        struct Failed<'a> {
            #[serde(flatten)]
            counts: WaitCounts,
            error: &'a str,
        }
        match &self.0 {
            Ok(counts) => counts.serialize(to),
            Err(error) => Failed { counts: WaitCounts::default(), error }.serialize(to),
        }
    }
}

#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize)]
#[serde(rename_all = "kebab-case")]
pub enum ApplyState {
    Ok,
    Failed,
    HeldBack,
    Error,
    Never,
}

#[derive(Debug, Serialize)]
pub struct Apply {
    pub state: ApplyState,
    pub started_at: Option<Moment>,
    pub at: Option<Moment>,
    pub unattended: bool,
    #[serde(serialize_with = "or_empty")]
    pub head: Option<Revision>,
    #[serde(serialize_with = "or_null")]
    pub failed: Vec<String>,
    #[serde(serialize_with = "paths_or_null")]
    pub held_back: Vec<PathBuf>,
    /// The first run of the present series of runs that held back.
    pub held_back_since: Option<Moment>,
    /// Links and files whose place something else holds.
    #[serde(serialize_with = "paths_or_null")]
    pub in_the_way: Vec<PathBuf>,
    /// The released steps whose undo waits for an apply run by hand.
    #[serde(serialize_with = "or_null")]
    pub undo_waiting: Vec<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub error: Option<String>,
    /// Empty for an apply of another checkout.
    pub changes: Changes,
}

/// The generated files that differ from what the profile wants, or why they were not compared.
#[derive(Debug)]
pub struct Files(pub Result<Vec<FileDifference>, String>);

impl Serialize for Files {
    fn serialize<S: Serializer>(&self, to: S) -> Result<S::Ok, S::Error> {
        list_or_error("differ", &self.0, to)
    }
}

#[derive(Debug, Serialize)]
pub struct FileDifference {
    pub name: String,
    #[serde(serialize_with = "path_text::one")]
    pub path: PathBuf,
    pub difference: Difference,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize)]
#[serde(rename_all = "kebab-case")]
pub enum Difference {
    Differs,
    NotGenerated,
    WaitsForValues,
    CannotRender,
    Unreadable,
    /// A link to somewhere else, or a folder, is at the target.
    InTheWay,
}

impl Difference {
    /// `None` for a file that does not differ.
    pub fn of(state: &FileState) -> Option<Self> {
        match state {
            FileState::Same => None,
            FileState::NotGenerated => Some(Self::NotGenerated),
            FileState::WaitsForValues(_) => Some(Self::WaitsForValues),
            FileState::CannotRender(_) => Some(Self::CannotRender),
            FileState::CannotRead(_) => Some(Self::Unreadable),
            FileState::Obstructed { .. } => Some(Self::InTheWay),
            FileState::Keys(_)
            | FileState::Text(_)
            | FileState::GivesBack(_)
            | FileState::Secret(_) => Some(Self::Differs),
        }
    }

    pub fn name(self) -> &'static str {
        match self {
            Self::Differs => "differs",
            Self::NotGenerated => "not-generated",
            Self::WaitsForValues => "waits-for-values",
            Self::CannotRender => "cannot-render",
            Self::Unreadable => "unreadable",
            Self::InTheWay => "in-the-way",
        }
    }
}

/// The skills folders of agents, or why the skills could not be read.
#[derive(Debug)]
pub struct Skills(pub Result<Vec<Agent>, String>);

impl Serialize for Skills {
    fn serialize<S: Serializer>(&self, to: S) -> Result<S::Ok, S::Error> {
        list_or_error("agents", &self.0, to)
    }
}

#[derive(Debug, Serialize)]
pub struct Agent {
    pub name: String,
    #[serde(serialize_with = "path_text::one")]
    pub dir: PathBuf,
    pub linked: usize,
    #[serde(serialize_with = "or_null")]
    pub not_linked: Vec<NotLinked>,
    /// The folder is itself a link, so nothing is linked in it.
    pub blocked: bool,
}

/// A skill an agent should have and has not.
#[derive(Clone, Debug, PartialEq, Eq, Serialize)]
pub struct NotLinked {
    pub skill: String,
    #[serde(flatten)]
    pub why: NotLinkedWhy,
}

#[derive(Clone, Debug, PartialEq, Eq, Serialize)]
#[serde(tag = "why", content = "command", rename_all = "kebab-case")]
pub enum NotLinkedWhy {
    CommandMissing(String),
    InTheWay,
    NotLinkedYet,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize)]
#[serde(rename_all = "kebab-case")]
pub enum UpgradeState {
    Ok,
    Failed,
    Never,
}

#[derive(Debug, Serialize)]
pub struct Upgrade {
    pub state: UpgradeState,
    pub at: Option<Moment>,
    #[serde(serialize_with = "or_null")]
    pub failed: Vec<Manager>,
    #[serde(serialize_with = "or_null")]
    pub managers: Vec<ManagerUpgrade>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub error: Option<String>,
    /// The timer's sync upgrades, so a failed upgrade is a finding.
    #[serde(skip)]
    pub scheduled: bool,
}

/// Whether the scheduler runs sync, and runs what `aqt-rig timer on` would schedule now.
#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize)]
#[serde(rename_all = "kebab-case")]
pub enum TimerState {
    On,
    Outdated,
    Off,
    Unknown,
}

#[derive(Debug, Serialize)]
pub struct Timer {
    pub state: TimerState,
    /// On Linux, whether the job starts at boot instead of at login.
    #[serde(skip_serializing_if = "Option::is_none")]
    pub linger: Option<bool>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub error: Option<String>,
}

#[derive(Debug, Serialize)]
pub struct Extensions {
    /// The commit whose extensions are installed.
    #[serde(serialize_with = "or_empty")]
    pub commit: Option<String>,
    /// The schema of a report has no form for a failure that a later release wrote, so only `health`
    /// names it.
    #[serde(serialize_with = "read_or_null")]
    pub failed: Vec<Remembered<ExtensionFailure>>,
    /// machine.yaml turns them off.
    pub off: bool,
}

#[derive(Debug, Serialize)]
pub struct Logs {
    #[serde(serialize_with = "path_text::one")]
    pub sync: PathBuf,
}

/// The JSON of a document as every command prints it, without a line break at its end.
pub fn json(document: &impl Serialize) -> Result<String, serde_json::Error> {
    serde_json::to_string_pretty(document).map(|json| escape_html(&json))
}

/// Writes what is not there as an empty text.
fn or_empty<S: Serializer, T: Serialize>(value: &Option<T>, to: S) -> Result<S::Ok, S::Error> {
    match value {
        Some(value) => value.serialize(to),
        None => to.serialize_str(""),
    }
}

fn or_null<S: Serializer, T: Serialize>(list: &[T], to: S) -> Result<S::Ok, S::Error> {
    if list.is_empty() { to.serialize_none() } else { list.serialize(to) }
}

fn read_or_null<S: Serializer, T: Serialize>(
    list: &[Remembered<T>],
    to: S,
) -> Result<S::Ok, S::Error> {
    or_null(&list.iter().filter_map(Remembered::read).collect::<Vec<_>>(), to)
}

fn paths_or_null<S: Serializer>(paths: &[PathBuf], to: S) -> Result<S::Ok, S::Error> {
    if paths.is_empty() { to.serialize_none() } else { path_text::list(paths, to) }
}

fn list_or_error<S: Serializer, T: Serialize>(
    name: &'static str,
    list: &Result<Vec<T>, String>,
    to: S,
) -> Result<S::Ok, S::Error> {
    let mut map = to.serialize_map(None)?;
    let list_or_none = list.as_ref().ok().filter(|list| !list.is_empty());
    map.serialize_entry(name, &list_or_none)?;
    if let Err(error) = list {
        map.serialize_entry("error", error)?;
    }
    map.end()
}

fn distance<S: Serializer>(distance: &Distance, to: S) -> Result<S::Ok, S::Error> {
    let mut map = to.serialize_map(None)?;
    map.serialize_entry("unpushed", &distance.ahead)?;
    map.serialize_entry("behind", &distance.behind)?;
    map.end()
}

fn report<S: Serializer>(report: &Option<ReportResult>, to: S) -> Result<S::Ok, S::Error> {
    let at = report.as_ref().map(|report| report.at).filter(|at| !at.is_never());
    let error = report.as_ref().and_then(|report| report.error.as_deref());
    let mut map = to.serialize_map(None)?;
    map.serialize_entry("at", &at)?;
    map.serialize_entry("error", error.unwrap_or_default())?;
    map.end()
}
