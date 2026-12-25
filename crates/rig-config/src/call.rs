//! What the profiles of `rig.ts` ask of a machine.

use std::collections::BTreeMap;
use std::fmt::{self, Display, Formatter};

use rig_native::doc;
use serde::{Deserialize, Serialize};
use serde_json::value::RawValue;

use crate::text::{escape_html, quote};
use crate::url::Url;
use crate::value::{Data, Literal, Reference, Value, ValueError};

/// The operating system a profile is for.
#[derive(Clone, Copy, Debug, PartialEq, Eq, PartialOrd, Ord, Serialize, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum Os {
    Linux,
    Mac,
    Windows,
}

impl Os {
    pub(crate) const NAMES: [&str; 3] = ["linux", "mac", "windows"];

    /// The one this program runs on.
    pub const fn current() -> Self {
        if cfg!(windows) {
            Self::Windows
        } else if cfg!(target_os = "macos") {
            Self::Mac
        } else {
            Self::Linux
        }
    }

    pub fn named(name: &str) -> Option<Self> {
        [Self::Linux, Self::Mac, Self::Windows].into_iter().find(|os| os.name() == name)
    }

    pub fn name(self) -> &'static str {
        match self {
            Self::Linux => "linux",
            Self::Mac => "mac",
            Self::Windows => "windows",
        }
    }

    /// Whether its file systems take two spellings that differ in case for one name.
    pub(crate) fn ignores_case(self) -> bool {
        match self {
            Self::Linux => false,
            Self::Mac | Self::Windows => true,
        }
    }
}

impl Display for Os {
    fn fmt(&self, f: &mut Formatter<'_>) -> fmt::Result {
        f.write_str(self.name())
    }
}

/// Where `rig.ts` made a call.
#[derive(Clone, Debug, Default, PartialEq, Eq, PartialOrd, Ord)]
pub struct Site {
    /// A slash path in the repo.
    pub file: String,
    /// The line and the column, when they are known.
    pub place: Option<(u32, u32)>,
}

impl Site {
    pub fn line(&self) -> u32 {
        self.place.map_or(0, |(line, _)| line)
    }

    /// The site without its column, as a problem names it.
    pub fn short(&self) -> String {
        match self.place {
            Some((line, _)) => format!("{}:{line}", self.file),
            None => self.file.clone(),
        }
    }
}

impl From<String> for Site {
    fn from(text: String) -> Self {
        let place = || {
            let (rest, column) = text.rsplit_once(':')?;
            let (file, line) = rest.rsplit_once(':')?;
            Some(Self {
                file: file.into(),
                place: Some((line.parse().ok()?, column.parse().ok()?)),
            })
        };
        place().unwrap_or_else(|| Self { file: text.clone(), place: None })
    }
}

impl<'de> Deserialize<'de> for Site {
    fn deserialize<D: serde::Deserializer<'de>>(deserializer: D) -> Result<Self, D::Error> {
        String::deserialize(deserializer).map(Self::from)
    }
}

impl Display for Site {
    fn fmt(&self, f: &mut Formatter<'_>) -> fmt::Result {
        match self.place {
            Some((line, column)) => write!(f, "{}:{line}:{column}", self.file),
            None => f.write_str(&self.file),
        }
    }
}

impl Serialize for Site {
    fn serialize<S: serde::Serializer>(&self, serializer: S) -> Result<S::Ok, S::Error> {
        serializer.collect_str(self)
    }
}

/// One call a profile makes on the machine.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Call {
    pub id: String,
    pub at: Site,
    /// The calls that led to this one from the profile, innermost first.
    pub via: Vec<Site>,
    /// The conditions of the `m.when` calls around it, which must all hold.
    pub when: Vec<Condition>,
    pub kind: CallKind,
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub enum CallKind {
    Link(Link),
    File(File),
    Step(Step),
    Clean(Clean),
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Link {
    /// In the home folder, as written.
    pub target: String,
    /// A slash path in the repo.
    pub source: String,
    /// Sync commits the source by itself.
    pub sync: bool,
}

/// A file, or a part of one that several calls set.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct File {
    pub target: String,
    pub format: FileFormat,
    pub content: Value,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum FileFormat {
    /// The content is an object of keys.
    Keys(doc::Format),
    Text,
}

impl FileFormat {
    fn named(name: &str) -> Option<Self> {
        Some(match name {
            "json" => Self::Keys(doc::Format::Json),
            "toml" => Self::Keys(doc::Format::Toml),
            "ini" => Self::Keys(doc::Format::Ini),
            "gitconfig" => Self::Keys(doc::Format::Gitconfig),
            "text" => Self::Text,
            _ => return None,
        })
    }

    /// Whether aqt-rig edits single keys of the live file. It writes any other format whole.
    pub fn is_edited_by_key(self) -> bool {
        match self {
            Self::Keys(doc::Format::Json | doc::Format::Toml) => true,
            Self::Keys(doc::Format::Ini | doc::Format::Gitconfig) | Self::Text => false,
        }
    }
}

impl Display for FileFormat {
    fn fmt(&self, f: &mut Formatter<'_>) -> fmt::Result {
        match self {
            Self::Keys(format) => format.fmt(f),
            Self::Text => f.write_str("text"),
        }
    }
}

impl Serialize for FileFormat {
    fn serialize<S: serde::Serializer>(&self, serializer: S) -> Result<S::Ok, S::Error> {
        serializer.collect_str(self)
    }
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Step {
    pub name: String,
    /// The public values its check and commands get in their environment.
    pub env: BTreeMap<String, Value>,
    pub check: Action,
    pub run: Action,
    pub undo: Option<Undo>,
}

/// Folders whose dead links go.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Clean {
    pub folders: Vec<String>,
}

/// The check of a step, or what it runs when the check fails.
#[derive(Clone, Debug, PartialEq, Eq)]
pub enum Action {
    IsLink(String),
    Exists(String),
    OnPath(String),
    /// A slash path in the repo.
    Unchanged(String),
    Command(Command),
    /// A slash path in the repo.
    Script(String),
    Installer(String),
    Download(Download),
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Command {
    pub shell: Shell,
    pub text: String,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq, PartialOrd, Ord)]
pub enum Shell {
    Bash,
    PowerShell,
}

/// How a step is taken back. The state keeps its text, since the config may no longer hold it then.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Undo {
    pub command: Command,
    /// Only an undo that succeeds confirms the removal.
    pub strict: bool,
}

#[derive(Clone, Debug, PartialEq, Eq, Deserialize)]
pub struct Download {
    #[serde(default)]
    pub url: String,
    /// In lower case.
    #[serde(default)]
    pub sha256: String,
    #[serde(default)]
    pub target: String,
    #[serde(default)]
    pub executable: bool,
}

/// Holds on a machine where a value equals a literal.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Condition {
    pub on: Reference,
    pub is: Literal,
}

impl Display for Condition {
    fn fmt(&self, f: &mut Formatter<'_>) -> fmt::Result {
        write!(f, "{}.is({})", self.on, escape_html(&self.is.to_string()))
    }
}

/// Why a call of a plan cannot be read, which only a `rig.ts` that goes around its types gives.
#[derive(Clone, Debug, PartialEq, Eq, thiserror::Error)]
pub enum CallError {
    #[error("kind {} is none of link, file, step, clean", quote(.0))]
    Kind(String),
    #[error("format {} is none of json, toml, ini, gitconfig, text", quote(.0))]
    Format(String),
    #[error("when: {0} is no condition")]
    Condition(String),
    #[error("when: {0}")]
    ConditionValue(ValueError),
    #[error("{0} is no check or command")]
    Action(String),
    #[error("{0} takes a text")]
    ActionText(String),
    #[error("undo takes shell`...` or pwsh`...`, not {0}()")]
    Undo(&'static str),
    #[error("download() takes an object of url, sha256, target and executable")]
    Download,
    #[error("download() needs an HTTPS URL without credentials or a fragment")]
    DownloadUrl,
    #[error("download() needs a SHA-256 of 64 hex digits")]
    DownloadHash,
    #[error("download() needs a file under ~/ without . or .. in its path")]
    DownloadTarget,
    #[error(transparent)]
    Value(#[from] ValueError),
}

impl Call {
    /// Names the call as its problems and output do.
    pub fn what(&self) -> String {
        match &self.kind {
            CallKind::Link(link) => format!("link {}", link.target),
            CallKind::File(file) => format!("file {}", file.target),
            CallKind::Step(step) => format!("step {}", step.name),
            CallKind::Clean(clean) => {
                let folders: Vec<_> =
                    clean.folders.iter().map(|folder| listed_path(folder)).collect();
                format!("clean {}", folders.join(", "))
            }
        }
    }

    /// The target of a link or a file.
    pub fn target(&self) -> Option<&str> {
        match &self.kind {
            CallKind::Link(link) => Some(&link.target),
            CallKind::File(file) => Some(&file.target),
            CallKind::Step(_) | CallKind::Clean(_) => None,
        }
    }

    /// The values of the machine it names, in its conditions too.
    pub fn references(&self) -> Vec<&Reference> {
        let content = match &self.kind {
            CallKind::File(file) => file.content.references(),
            CallKind::Link(_) | CallKind::Step(_) | CallKind::Clean(_) => Vec::new(),
        };
        content.into_iter().chain(self.public_references()).collect()
    }

    /// The values it names outside the content of a file, where only a public one may go.
    pub fn public_references(&self) -> Vec<&Reference> {
        let env = match &self.kind {
            CallKind::Step(step) => step.env.values().flat_map(Value::references).collect(),
            CallKind::Link(_) | CallKind::File(_) | CallKind::Clean(_) => Vec::new(),
        };
        self.when.iter().flat_map(|condition| condition.on.references()).chain(env).collect()
    }
}

/// A path in a list, quoted where the list would hide where it ends.
pub(crate) fn listed_path(path: &str) -> String {
    if path.contains([',', '"', '\r', '\n', '\t']) { quote(path) } else { path.into() }
}

impl Step {
    pub fn actions(&self) -> [&Action; 2] {
        [&self.check, &self.run]
    }
}

impl Action {
    pub fn name(&self) -> &'static str {
        match self {
            Self::IsLink(_) => "isLink",
            Self::Exists(_) => "exists",
            Self::OnPath(_) => "onPath",
            Self::Unchanged(_) => "unchanged",
            Self::Command(command) => command.shell.name(),
            Self::Script(_) => "script",
            Self::Installer(_) => "installer",
            Self::Download(_) => "download",
        }
    }

    /// The file of the repo it reads.
    pub fn repo_file(&self) -> Option<&str> {
        match self {
            Self::Unchanged(path) | Self::Script(path) => Some(path),
            Self::IsLink(_)
            | Self::Exists(_)
            | Self::OnPath(_)
            | Self::Command(_)
            | Self::Installer(_)
            | Self::Download(_) => None,
        }
    }

    fn read(json: Option<&RawValue>) -> Result<Self, CallError> {
        let json = json.map_or("", RawValue::get);
        let unknown = || CallError::Action(json.into());
        let fields: BTreeMap<String, Box<RawValue>> =
            serde_json::from_str(json).map_err(|_| unknown())?;
        let mut fields = fields.into_iter();
        let (Some((name, value)), None) = (fields.next(), fields.next()) else {
            return Err(unknown());
        };
        let command = |shell| move |text| Self::Command(Command { shell, text });
        let action: &dyn Fn(String) -> Self = match name.as_str() {
            "isLink" => &Self::IsLink,
            "exists" => &Self::Exists,
            "onPath" => &Self::OnPath,
            "unchanged" => &Self::Unchanged,
            "shell" => &command(Shell::Bash),
            "pwsh" => &command(Shell::PowerShell),
            "script" => &Self::Script,
            "installer" => &Self::Installer,
            "download" => return Download::read(&value).map(Self::Download),
            _ => return Err(CallError::Action(name)),
        };
        serde_json::from_str(value.get()).map(action).map_err(|_| CallError::ActionText(name))
    }
}

impl Display for Action {
    fn fmt(&self, f: &mut Formatter<'_>) -> fmt::Result {
        let text = match self {
            Self::IsLink(text)
            | Self::Exists(text)
            | Self::OnPath(text)
            | Self::Unchanged(text)
            | Self::Command(Command { text, .. })
            | Self::Script(text)
            | Self::Installer(text) => text,
            Self::Download(download) => &download.to_string(),
        };
        write!(f, "{} {}", self.name(), quote(text))
    }
}

impl Shell {
    pub fn name(self) -> &'static str {
        match self {
            Self::Bash => "shell",
            Self::PowerShell => "pwsh",
        }
    }
}

impl Download {
    fn read(json: &RawValue) -> Result<Self, CallError> {
        let mut file: Self = serde_json::from_str(json.get()).map_err(|_| CallError::Download)?;
        let url = Url::parse(&file.url);
        if !url.is_some_and(|url| url.scheme == "https" && !url.has_user && !url.has_fragment) {
            return Err(CallError::DownloadUrl);
        }
        if file.sha256.len() != 64 || !file.sha256.bytes().all(|b| b.is_ascii_hexdigit()) {
            return Err(CallError::DownloadHash);
        }
        file.sha256.make_ascii_lowercase();
        let plain = |name: &str| !matches!(name, "" | "." | "..");
        let safe = file
            .target
            .strip_prefix("~/")
            .is_some_and(|path| path.split('/').all(plain) && !path.contains([':', '\\', '\0']));
        if safe { Ok(file) } else { Err(CallError::DownloadTarget) }
    }
}

impl Display for Download {
    fn fmt(&self, f: &mut Formatter<'_>) -> fmt::Result {
        let Self { url, sha256, target, executable } = self;
        write!(f, "{url} to {target} (sha256 {sha256}, executable {executable})")
    }
}

impl Condition {
    fn read(json: &RawValue) -> Result<Self, CallError> {
        #[derive(Deserialize)]
        struct Raw<'a> {
            #[serde(borrow)]
            is: [&'a RawValue; 2],
        }
        let unknown = || CallError::Condition(json.get().into());
        let Raw { is: [on, is] } = serde_json::from_str(json.get()).map_err(|_| unknown())?;
        let on = Value::from_plan(on.get()).map_err(|_| unknown())?;
        let is = Value::from_plan(is.get()).map_err(CallError::ConditionValue)?;
        match (on.data, is.data) {
            (Data::Reference(on), Data::Literal(is)) => Ok(Self { on, is }),
            (Data::Reference(_) | Data::Literal(_) | Data::List(_) | Data::Object(_), _) => {
                Err(unknown())
            }
        }
    }
}

/// A call as the plan holds it.
#[derive(Default, Deserialize)]
#[serde(rename_all = "camelCase", default)]
pub(crate) struct RawCall {
    id: String,
    kind: String,
    pub at: Site,
    via: Vec<Site>,
    when: Vec<Box<RawValue>>,
    target: String,
    source: String,
    format: String,
    #[serde(deserialize_with = "written")]
    doc: Option<Box<RawValue>>,
    sync: bool,
    name: String,
    env: BTreeMap<String, Box<RawValue>>,
    #[serde(deserialize_with = "written")]
    check: Option<Box<RawValue>>,
    #[serde(deserialize_with = "written")]
    run: Option<Box<RawValue>>,
    #[serde(deserialize_with = "written")]
    undo: Option<Box<RawValue>>,
    strict_undo: bool,
    folders: Vec<String>,
}

/// Keeps a `null` that is written apart from a field that is not.
fn written<'de, D: serde::Deserializer<'de>>(value: D) -> Result<Option<Box<RawValue>>, D::Error> {
    Box::<RawValue>::deserialize(value).map(Some)
}

impl RawCall {
    /// Reads the call, or says with its id what is wrong.
    pub fn read(self) -> Result<Call, String> {
        let id = match self.id.split_once(':') {
            Some((kind @ ("link" | "file"), target)) => format!("{kind}:{}", one_spelling(target)),
            Some(_) | None => self.id.clone(),
        };
        let failed = |error: CallError| format!("{id}: {error}");
        let when = self.when.iter().map(|condition| Condition::read(condition));
        let when = when.collect::<Result<_, _>>().map_err(failed)?;
        let (at, via) = (self.at.clone(), self.via.clone());
        let kind = self.kind().map_err(failed)?;
        Ok(Call { id, at, via, when, kind })
    }

    fn kind(self) -> Result<CallKind, CallError> {
        let target = one_spelling(&self.target);
        Ok(match self.kind.as_str() {
            "link" => CallKind::Link(Link { target, source: self.source, sync: self.sync }),
            "file" => {
                let format =
                    FileFormat::named(&self.format).ok_or(CallError::Format(self.format))?;
                let content = Value::from_plan(self.doc.as_deref().map_or("", RawValue::get))?;
                CallKind::File(File { target, format, content })
            }
            "step" => {
                let check = Action::read(self.check.as_deref())?;
                let run = Action::read(self.run.as_deref())?;
                let undo = self.undo.as_deref().map(|undo| match Action::read(Some(undo))? {
                    Action::Command(command) => Ok(Undo { command, strict: self.strict_undo }),
                    other @ (Action::IsLink(_)
                    | Action::Exists(_)
                    | Action::OnPath(_)
                    | Action::Unchanged(_)
                    | Action::Script(_)
                    | Action::Installer(_)
                    | Action::Download(_)) => Err(CallError::Undo(other.name())),
                });
                let undo = undo.transpose()?;
                let read = |(name, value): (String, Box<RawValue>)| {
                    Ok((name, Value::from_plan(value.get())?))
                };
                let env = self.env.into_iter().map(read).collect::<Result<_, CallError>>()?;
                CallKind::Step(Step { name: self.name, env, check, run, undo })
            }
            "clean" => CallKind::Clean(Clean { folders: self.folders }),
            _ => return Err(CallError::Kind(self.kind)),
        })
    }
}

/// The one way to write a target, so two spellings of a path are one target. A `..` stays: after a
/// link to a folder it leads elsewhere than the path without it shows, and the checks refuse it.
fn one_spelling(target: &str) -> String {
    for root in ["~/", "/"] {
        if let Some(rest) = target.strip_prefix(root) {
            let names: Vec<_> = rest.split('/').filter(|name| !matches!(*name, "" | ".")).collect();
            return format!("{root}{}", names.join("/"));
        }
    }
    target.into()
}
