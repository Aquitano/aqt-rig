use std::path::PathBuf;

use rig_config::Exposed;
use rig_native::atomic::ChangeError;
use rig_native::doc::{DocError, Format};
use rig_native::links::LinkError;
use rig_native::records::StateError;

/// Why a document cannot be read or written. The message of one that may hold a secret quotes
/// nothing of it.
#[derive(Clone, Debug, PartialEq, Eq, thiserror::Error)]
pub enum Unusable {
    #[error(transparent)]
    Told(DocError),
    #[error(
        "the {format} file {what}; the details are not shown, since they may quote a secret it holds"
    )]
    Withheld { format: Format, what: &'static str },
}

impl Unusable {
    pub(crate) fn new(error: DocError, format: Format, secret: bool) -> Self {
        if secret { Self::Withheld { format, what: error.withheld() } } else { Self::Told(error) }
    }
}

#[derive(Debug, thiserror::Error)]
pub enum FileError {
    #[error(transparent)]
    Exposes(#[from] Exposed),
    #[error(transparent)]
    Document(#[from] Unusable),
    #[error(transparent)]
    Link(#[from] LinkError),
    #[error(transparent)]
    Change(#[from] ChangeError),
    #[error("read the records: {0}")]
    ReadRecords(#[source] StateError),
    #[error("save the records: {0}")]
    SaveRecords(#[source] StateError),
    /// The file was not written. `write` is why, `None` for a file that changed during the run.
    #[error(
        "{}, and the records still say that aqt-rig was about to write it, which the next run settles: {records}",
        write.as_ref().map_or("the file changed during the run".into(), ToString::to_string)
    )]
    ClaimLeft { write: Option<Box<FileError>>, records: StateError },
    #[error("{0} is taken, so the folder in the way stays")]
    AsideTaken(PathBuf),
    #[error("{doing} {path}: {source}")]
    Io { doing: &'static str, path: PathBuf, source: std::io::Error },
}

impl FileError {
    pub(crate) fn io(
        doing: &'static str,
        path: &std::path::Path,
    ) -> impl FnOnce(std::io::Error) -> Self {
        let path = path.into();
        move |source| Self::Io { doing, path, source }
    }
}

/// Why a run that writes only settings cannot start.
#[derive(Debug, thiserror::Error)]
pub enum SettingsError {
    #[error(
        "{0} is still what an earlier profile made it, a link or a file of another format, which only a whole apply settles"
    )]
    KindChanged(String),
    #[error("read the records: {0}")]
    Records(#[from] StateError),
    #[error(transparent)]
    Link(#[from] LinkError),
}
