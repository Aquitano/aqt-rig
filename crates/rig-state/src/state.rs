use std::collections::BTreeMap;
use std::path::PathBuf;

use rig_config::{Action, Command, Manager, Shell};
use rig_native::records::{self, LinkRecord, StateError, StateFolder, path_text};
use serde::de::DeserializeOwned;
use serde::{Deserialize, Deserializer, Serialize, Serializer};
use serde_json::{Map, Value};

use crate::apply::ApplyResult;
use crate::moment::Moment;
use crate::sync::SyncRecord;

/// Something an earlier run wrote down.
#[derive(Clone, Debug, PartialEq, Serialize)]
#[serde(untagged)]
pub enum Remembered<T> {
    Read(T),
    /// A later release wrote it in words this one does not know. It is kept as it is.
    Later(Value),
}

impl<T> Remembered<T> {
    pub fn read(&self) -> Option<&T> {
        match self {
            Self::Read(value) => Some(value),
            Self::Later(_) => None,
        }
    }
}

// Deriving this would buffer the value, which loses the numbers of serde_json's arbitrary precision.
impl<'de, T: DeserializeOwned> Deserialize<'de> for Remembered<T> {
    fn deserialize<D: Deserializer<'de>>(from: D) -> Result<Self, D::Error> {
        let value = Value::deserialize(from)?;
        Ok(T::deserialize(&value).map_or(Self::Later(value), Self::Read))
    }
}

/// What earlier runs left on this machine.
#[derive(Clone, Debug, Default, PartialEq)]
pub struct State {
    /// The links apply made that still point where it made them point.
    pub links: Vec<LinkRecord>,
    pub apply: Option<Remembered<ApplyResult>>,
    pub sync: Option<SyncRecord>,
    /// The last upgrade that was not a dry run.
    pub upgrade: Option<Remembered<UpgradeResult>>,
    /// The last release the timer's sync could not install, while that lasts.
    pub self_upgrade: Option<SelfUpgradeFailure>,
    /// Where a release before 0.8 linked skills. apply adopts those links once and drops this.
    pub skills: Option<SkillLayout>,
    /// The links apply made in the skills folders of agents.
    pub skill_links: Vec<LinkRecord>,
    /// The last attempt to send the status.
    pub report: Option<ReportResult>,
    pub extensions: Option<Extensions>,
    /// By the name of a step, the hash its `unchanged()` check found when it last succeeded.
    pub unchanged: BTreeMap<String, String>,
    /// The steps with an undo that ran here, in the order they first ran.
    pub installed: Vec<InstalledStep>,
    /// The file as it was read. A part that still reads the same is saved from here.
    raw: Map<String, Value>,
}

/// Reads the state. A home folder where aqt-rig never ran has an empty one.
pub fn load(folder: &StateFolder) -> Result<State, StateError> {
    State::typed(folder.load()?, folder)
}

/// Changes the state while no other update, in this process or another, can do the same.
pub fn update(folder: &StateFolder, change: impl FnOnce(&mut State)) -> Result<(), StateError> {
    folder.try_update(|file| {
        let mut state = State::typed(std::mem::take(file), folder)?;
        change(&mut state);
        *file = state.untyped(folder)?;
        Ok(())
    })
}

impl State {
    /// Saves how an apply ended. One that holds back right after another continues its series.
    pub fn save_apply(&mut self, mut result: ApplyResult) {
        result.held_back_since = (!result.held_back.is_empty()).then(|| {
            let last = self.apply.as_ref().and_then(Remembered::read);
            last.filter(|last| !last.held_back.is_empty())
                .map_or(result.at, |last| last.held_back_since.unwrap_or(last.at))
        });
        self.apply = Some(Remembered::Read(result));
    }

    fn typed(file: records::State, folder: &StateFolder) -> Result<Self, StateError> {
        let parts = Parts { raw: file.other, folder };
        Ok(Self {
            links: file.links,
            skill_links: file.skill_links,
            apply: parts.read("apply")?,
            sync: parts.read("sync")?,
            upgrade: parts.read("upgrade")?,
            self_upgrade: parts.read("self_upgrade")?,
            skills: parts.read("skills")?,
            report: parts.read("report")?,
            extensions: parts.read("extensions")?,
            unchanged: parts.read("unchanged")?.unwrap_or_default(),
            installed: parts.read("installed")?.unwrap_or_default(),
            raw: parts.raw,
        })
    }

    fn untyped(self, folder: &StateFolder) -> Result<records::State, StateError> {
        let mut parts = Parts { raw: self.raw, folder };
        parts.write("apply", self.apply)?;
        parts.write("sync", self.sync)?;
        parts.write("upgrade", self.upgrade)?;
        parts.write("self_upgrade", self.self_upgrade)?;
        parts.write("skills", self.skills)?;
        parts.write("report", self.report)?;
        parts.write("extensions", self.extensions)?;
        parts.write("unchanged", Some(self.unchanged).filter(|hashes| !hashes.is_empty()))?;
        parts.write("installed", Some(self.installed).filter(|steps| !steps.is_empty()))?;
        Ok(records::State { links: self.links, skill_links: self.skill_links, other: parts.raw })
    }
}

struct Parts<'a> {
    raw: Map<String, Value>,
    folder: &'a StateFolder,
}

impl Parts<'_> {
    fn read<T: DeserializeOwned>(&self, name: &str) -> Result<Option<T>, StateError> {
        let Some(value) = self.raw.get(name) else { return Ok(None) };
        Option::deserialize(value).map_err(|error| StateError::Damaged {
            path: self.file(),
            reason: format!("{name}: {error}"),
        })
    }

    fn write<T>(&mut self, name: &str, value: Option<T>) -> Result<(), StateError>
    where
        T: Serialize + DeserializeOwned + PartialEq,
    {
        if self.read(name)? == value {
            return Ok(());
        }
        match value {
            Some(value) => {
                let value = serde_json::to_value(value)
                    .map_err(|source| StateError::Encode { path: self.file(), source })?;
                self.raw.insert(name.into(), value);
            }
            None => {
                self.raw.shift_remove(name);
            }
        }
        Ok(())
    }

    fn file(&self) -> PathBuf {
        self.folder.path().join("state.json")
    }
}

/// A step whose command ran here and succeeded, with the undo to run once the step is no longer
/// declared. The command, the undo and the environment tell whether a step of another name or
/// profile is the same one.
#[derive(Clone, Debug, PartialEq, Serialize, Deserialize)]
pub struct InstalledStep {
    pub name: String,
    pub profile: String,
    pub run: RecordedAction,
    pub undo: RecordedAction,
    /// Tells after a failed undo whether what the step installed is gone all the same. Only a check
    /// whose text is all it reads is kept.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub check: Option<RecordedAction>,
    #[serde(default, skip_serializing_if = "BTreeMap::is_empty")]
    pub env: BTreeMap<String, String>,
    /// The machine left the profile and the step did not move to the new one, so its undo is owed
    /// however the step changes later.
    #[serde(default, skip_serializing_if = "std::ops::Not::not")]
    pub released: bool,
    #[serde(flatten)]
    later: Map<String, Value>,
}

impl InstalledStep {
    pub fn new(
        name: impl Into<String>,
        profile: impl Into<String>,
        run: &Action,
        undo: &Command,
    ) -> Self {
        Self {
            name: name.into(),
            profile: profile.into(),
            run: run.into(),
            undo: undo.into(),
            check: None,
            env: BTreeMap::new(),
            released: false,
            later: Map::new(),
        }
    }

    /// Keeps the check of the step, unless it reads more than its own text.
    pub fn with_check(self, check: &Action) -> Self {
        let check = RecordedAction::from(check);
        Self { check: check.action().is_some().then_some(check), ..self }
    }
}

/// A check or command as the config had it when it ran.
#[derive(Clone, Debug, PartialEq, Eq, Serialize, Deserialize)]
pub struct RecordedAction {
    pub kind: String,
    pub arg: String,
}

impl RecordedAction {
    /// What can still run without the repo, or `None` for any other kind, such as one of a later
    /// release.
    pub fn action(&self) -> Option<Action> {
        let arg = self.arg.clone();
        Some(match self.kind.as_str() {
            "isLink" => Action::IsLink(arg),
            "exists" => Action::Exists(arg),
            "onPath" => Action::OnPath(arg),
            _ => Action::Command(self.command()?),
        })
    }

    pub fn command(&self) -> Option<Command> {
        let shells = [Shell::Bash, Shell::PowerShell];
        let shell = shells.into_iter().find(|shell| shell.name() == self.kind)?;
        Some(Command { shell, text: self.arg.clone() })
    }
}

impl From<&Action> for RecordedAction {
    fn from(action: &Action) -> Self {
        let arg = match action {
            Action::IsLink(arg)
            | Action::Exists(arg)
            | Action::OnPath(arg)
            | Action::Unchanged(arg)
            | Action::Script(arg)
            | Action::Installer(arg) => arg.clone(),
            Action::Command(command) => command.text.clone(),
            Action::Download(download) => download.to_string(),
        };
        Self { kind: action.name().into(), arg }
    }
}

impl From<&Command> for RecordedAction {
    fn from(command: &Command) -> Self {
        Self { kind: command.shell.name().into(), arg: command.text.clone() }
    }
}

/// The commit whose extensions are installed.
#[derive(Clone, Debug, Default, PartialEq, Serialize, Deserialize)]
pub struct Extensions {
    pub commit: String,
    /// The folder of this install under the extensions folder. Each install gets a new one, so the
    /// live one stays until the next is in place.
    pub folder: String,
    /// Names the content of the installed files, so a commit that changes none keeps the install.
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub files: String,
    /// The extensions that failed in their last run.
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub failed: Vec<Remembered<ExtensionFailure>>,
    #[serde(flatten)]
    later: Map<String, Value>,
}

impl Extensions {
    pub fn new(commit: impl Into<String>, folder: impl Into<String>) -> Self {
        Self { commit: commit.into(), folder: folder.into(), ..Self::default() }
    }
}

#[derive(Clone, Debug, PartialEq, Eq, Serialize, Deserialize)]
pub struct ExtensionFailure {
    pub name: String,
    pub event: Event,
    pub error: String,
    pub at: Moment,
}

/// The command that extensions and the report follow.
#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "kebab-case")]
pub enum Event {
    Init,
    Sync,
    Apply,
    Upgrade,
}

impl Event {
    pub fn name(self) -> &'static str {
        match self {
            Self::Init => "init",
            Self::Sync => "sync",
            Self::Apply => "apply",
            Self::Upgrade => "upgrade",
        }
    }
}

/// When a report was sent, and why it did not arrive.
#[derive(Clone, Debug, PartialEq, Eq, Serialize, Deserialize)]
pub struct ReportResult {
    pub at: Moment,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub error: Option<String>,
}

#[derive(Clone, Debug, PartialEq, Eq, Serialize, Deserialize)]
pub struct SkillLayout {
    pub source: PathBuf,
    #[serde(default, deserialize_with = "list", serialize_with = "path_text::list")]
    pub dirs: Vec<PathBuf>,
}

/// A release that could not be installed.
#[derive(Clone, Debug, PartialEq, Eq, Serialize, Deserialize)]
pub struct SelfUpgradeFailure {
    pub release: String,
    pub at: Moment,
    pub error: String,
}

#[derive(Clone, Debug, PartialEq, Eq, Serialize, Deserialize)]
pub struct UpgradeResult {
    pub at: Moment,
    #[serde(default, deserialize_with = "list", serialize_with = "list_or_null")]
    pub managers: Vec<ManagerUpgrade>,
}

#[derive(Clone, Debug, PartialEq, Eq, Serialize, Deserialize)]
pub struct ManagerUpgrade {
    pub manager: Manager,
    pub outcome: UpgradeOutcome,
    /// Why it was skipped or failed.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub message: Option<String>,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub changed: Vec<ToolChange>,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "kebab-case")]
pub enum UpgradeOutcome {
    Ran,
    Skipped,
    Failed,
}

/// A tool whose installed version changed.
#[derive(Clone, Debug, PartialEq, Eq, Serialize, Deserialize)]
pub struct ToolChange {
    pub tool: String,
    /// Empty for a new tool.
    pub from: String,
    /// Empty for a tool that is gone.
    pub to: String,
}

fn list<'de, D: Deserializer<'de>, T: Deserialize<'de>>(from: D) -> Result<Vec<T>, D::Error> {
    Ok(Option::deserialize(from)?.unwrap_or_default())
}

/// Go writes a list nothing was added to as null.
fn list_or_null<S: Serializer, T: Serialize>(list: &[T], to: S) -> Result<S::Ok, S::Error> {
    if list.is_empty() { to.serialize_none() } else { list.serialize(to) }
}
