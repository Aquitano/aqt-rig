use rig_apply::Stopped;
use rig_config::{ConfigError, FindRepoError, Problems};
use rig_native::lock::LockError;
use rig_state::WriterError;
use serde::Serialize;
use serde_json::Value;

use crate::screen::{Line, Screen};

/// How a command ended.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Exit {
    Done,
    /// Something failed, or a check found a problem.
    Failed,
    WrongUsage,
    /// It stopped safely and needs someone, or found the difference it was asked for.
    NeedsYou,
    /// Another release of aqt-rig ran in place of this one and ended so.
    HandedOver(u8),
}

impl Exit {
    pub fn code(self) -> u8 {
        match self {
            Self::Done => 0,
            Self::Failed => 1,
            Self::WrongUsage => 2,
            Self::NeedsYou => 3,
            Self::HandedOver(code) => code,
        }
    }
}

/// What a command found or did. Its two renderings are the lines for a person and the JSON.
pub trait Outcome {
    /// Says it on the screen, whose lines a document has too. What a long command said while it ran is
    /// not repeated.
    fn tell(&self, screen: &mut Screen);
    fn json(&self) -> serde_json::Result<Json> {
        Ok(Json::Nothing)
    }
    fn end(&self) -> Result<Exit, Failure> {
        Ok(Exit::Done)
    }
}

/// What a command gives when all there is to say was said while it ran.
pub struct Told(pub Exit);

impl Outcome for Told {
    fn tell(&self, _: &mut Screen) {}

    fn end(&self) -> Result<Exit, Failure> {
        Ok(self.0)
    }
}

/// What `--json` prints of an outcome.
pub enum Json {
    Nothing,
    /// The result in the envelope every command shares.
    Result(Value),
    /// A document of its own, in place of the envelope.
    Document(Value),
    /// Another release of aqt-rig printed the document.
    Printed,
}

impl Json {
    pub fn result(value: &impl Serialize) -> serde_json::Result<Self> {
        serde_json::to_value(value).map(Self::Result)
    }

    pub fn document(value: &impl Serialize) -> serde_json::Result<Self> {
        serde_json::to_value(value).map(Self::Document)
    }
}

/// What a command gives. A failure is one that stopped it before it had an outcome.
pub type Answer = Result<Box<dyn Outcome>, Failure>;

/// Names an error that a script can act on without reading its message.
#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize)]
pub enum ErrorCode {
    #[serde(rename = "config-invalid")]
    InvalidConfig,
    #[serde(rename = "rig-version")]
    Pinned,
    #[serde(rename = "usage")]
    Usage,
    #[serde(rename = "lock-held")]
    LockHeld,
    #[serde(rename = "profile-unknown")]
    UnknownProfile,
    #[serde(rename = "unknown-file")]
    UnknownFile,
    #[serde(rename = "no-repo")]
    NoRepo,
    #[serde(rename = "repo-not-chosen")]
    NotChosen,
    #[serde(rename = "interrupted")]
    Interrupted,
}

/// Why a command stopped.
#[derive(Clone, Debug)]
pub struct Failure {
    pub exit: Exit,
    /// `None` when the lines already said it.
    pub message: Option<String>,
    pub code: Option<ErrorCode>,
    /// Whether the usage of the command helps.
    pub(crate) shows_usage: bool,
}

impl Failure {
    pub fn new(message: impl std::fmt::Display) -> Self {
        let message = Some(message.to_string());
        Self { exit: Exit::Failed, message, code: None, shows_usage: false }
    }

    /// Ends with this code and says nothing, since a line did.
    pub fn quiet(exit: Exit) -> Self {
        Self { exit, message: None, code: None, shows_usage: false }
    }

    pub fn usage(message: impl std::fmt::Display) -> Self {
        Self { exit: Exit::WrongUsage, code: Some(ErrorCode::Usage), ..Self::new(message) }
    }

    /// Wrong operands, which the usage line explains.
    pub fn operands(message: impl std::fmt::Display) -> Self {
        Self { shows_usage: true, ..Self::usage(message) }
    }

    pub fn interrupted() -> Self {
        Self::new("interrupted").coded(ErrorCode::Interrupted)
    }

    /// A question that got no answer. A person who leaves it wants nothing written.
    pub(crate) fn unanswered(error: std::io::Error) -> Self {
        if error.kind() == std::io::ErrorKind::Interrupted {
            Self::new("cancelled, so nothing was written")
        } else {
            Self::new(error)
        }
    }

    pub fn coded(self, code: ErrorCode) -> Self {
        Self { code: Some(code), ..self }
    }

    pub fn ending(self, exit: Exit) -> Self {
        Self { exit, ..self }
    }
}

impl From<ConfigError> for Failure {
    fn from(error: ConfigError) -> Self {
        let code = match &error {
            ConfigError::Problems(_) => Some(ErrorCode::InvalidConfig),
            ConfigError::UnknownProfile(_) => Some(ErrorCode::UnknownProfile),
            ConfigError::NoRigFile(_) => Some(ErrorCode::NoRepo),
            ConfigError::NoProfileForSkills | ConfigError::UnknownProfileForSkills(_) => None,
        };
        Self { code, ..Self::new(error) }
    }
}

impl From<Problems> for Failure {
    fn from(problems: Problems) -> Self {
        ConfigError::from(problems).into()
    }
}

impl From<FindRepoError> for Failure {
    fn from(error: FindRepoError) -> Self {
        Self::new(error).coded(ErrorCode::NoRepo)
    }
}

impl From<LockError> for Failure {
    fn from(error: LockError) -> Self {
        match error {
            LockError::Held(_) => Self::from(&Stopped::Busy),
            LockError::Io { .. } => Self::new(error),
        }
    }
}

impl From<WriterError> for Failure {
    fn from(error: WriterError) -> Self {
        match error {
            WriterError::Lock(error) => error.into(),
            WriterError::Held { .. } | WriterError::Unreadable(_) => {
                Self::new(error).ending(Exit::NeedsYou)
            }
        }
    }
}

impl From<&Stopped> for Failure {
    fn from(stopped: &Stopped) -> Self {
        let failure = Self::new(stopped);
        match stopped {
            Stopped::Interrupted => failure.coded(ErrorCode::Interrupted),
            Stopped::Config(error) => Self::from(error.clone()),
            Stopped::UnknownFile(_) => {
                failure.coded(ErrorCode::UnknownFile).ending(Exit::WrongUsage)
            }
            Stopped::Save { stopped: Some(why), .. } => {
                Self { message: failure.message, ..Self::from(&**why) }
            }
            Stopped::Busy => failure.coded(ErrorCode::LockHeld),
            Stopped::State(_)
            | Stopped::Source(_)
            | Stopped::Settings(_)
            | Stopped::Values(_)
            | Stopped::Ask(_)
            | Stopped::Link(_)
            | Stopped::Worker(_)
            | Stopped::WorkerPolicy(_)
            | Stopped::Save { stopped: None, .. } => failure,
        }
    }
}

/// What `--json` prints for a command without a document of its own.
#[derive(Serialize)]
pub struct Envelope {
    pub schema_version: u32,
    pub command: String,
    pub exit_code: u8,
    pub lines: Vec<Line>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub result: Option<Value>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub error: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub error_code: Option<ErrorCode>,
}

/// Raised only for a change that `docs/spec.md` lists.
pub const ENVELOPE_VERSION: u32 = 1;
