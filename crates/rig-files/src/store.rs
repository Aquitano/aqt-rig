//! A file as the rule of `rig_domain` sees it, and the one place that writes it.

use std::cell::RefCell;
use std::fs;
use std::io::{self, ErrorKind};
use std::path::{Path, PathBuf};
use std::rc::Rc;

use rig_config::FileFormat;
use rig_domain::{Content, Decided, Decision, Observation, Store, WriteError};
use rig_native::atomic::{ChangeError, keep_copy, remove_checked, replace_checked};
use rig_native::doc::{self, Change, Format};
use rig_native::links::{Found, Seen, reach};

use crate::error::{FileError, Unusable};

/// What an address holds: the value of a key, or the whole text of a file.
#[derive(Clone)]
pub(crate) enum Held {
    Key(doc::Value),
    Whole(Vec<u8>),
}

impl Content for Held {
    fn same(&self, other: &Self) -> bool {
        match (self, other) {
            (Self::Key(a), Self::Key(b)) => a == b,
            (Self::Whole(a), Self::Whole(b)) => a == b || with_newlines(a) == with_newlines(b),
            (Self::Key(_), Self::Whole(_)) | (Self::Whole(_), Self::Key(_)) => false,
        }
    }
}

/// Reads CRLF and CR as LF, so a file that an editor on Windows saved is still the same.
pub(crate) fn with_newlines(text: &[u8]) -> Vec<u8> {
    let mut out = Vec::with_capacity(text.len());
    let mut bytes = text.iter().peekable();
    while let Some(&byte) = bytes.next() {
        if byte == b'\r' {
            bytes.next_if(|next| **next == b'\n');
            out.push(b'\n');
        } else {
            out.push(byte);
        }
    }
    out
}

/// The file with the changes staged so far.
#[derive(Clone)]
pub(crate) enum Staged {
    Keys { format: Format, tree: doc::Value, changes: Vec<Change> },
    Whole(Option<Vec<u8>>),
}

impl Staged {
    pub fn read(format: FileFormat, live: Option<&[u8]>, hides: bool) -> Result<Self, Unusable> {
        Ok(match format {
            FileFormat::Keys(format @ (Format::Json | Format::Toml)) => Self::Keys {
                format,
                tree: doc::parse(format, live.unwrap_or_default())
                    .map_err(|error| Unusable::new(error, format, hides))?,
                changes: Vec::new(),
            },
            FileFormat::Keys(Format::Ini | Format::Gitconfig) | FileFormat::Text => {
                Self::Whole(live.map(<[u8]>::to_vec))
            }
        })
    }

    pub fn stage(&mut self, key: &doc::Path, to: Option<&Held>) {
        match self {
            Self::Keys { tree, changes, .. } => {
                let value = match to {
                    Some(Held::Key(value)) => Some(value.clone()),
                    Some(Held::Whole(text)) => Some(doc::Value::text(text.clone())),
                    None => None,
                };
                let change = Change { path: key.clone(), value };
                change.apply(tree);
                changes.push(change);
            }
            Self::Whole(text) => {
                *text = match to {
                    Some(Held::Whole(text)) => Some(text.clone()),
                    Some(Held::Key(_)) | None => None,
                };
            }
        }
    }

    /// Stages what was decided for one address.
    pub fn decided(&mut self, answer: &Decided<doc::Path, Held>) {
        match &answer.decision {
            Decision::Write { to, .. } => self.stage(&answer.key, Some(to)),
            Decision::GiveBack(to) => self.stage(&answer.key, to.as_ref()),
            Decision::Adopt(_)
            | Decision::InStep(_)
            | Decision::Release
            | Decision::Abandon
            | Decision::Keep(_)
            | Decision::Nothing => {}
        }
    }

    /// What the file holds after the changes, or `None` when it goes: aqt-rig created it and they
    /// leave no key and no comment, or they give back a text file that was not there.
    pub fn content(&self, job: &Job<'_>) -> Result<Option<Vec<u8>>, Unusable> {
        let (format, changes) = match self {
            Self::Keys { format, changes, .. } => (*format, changes),
            Self::Whole(text) => return Ok(text.clone()),
        };
        let empty: &[u8] = if format == Format::Json { b"{}\n" } else { b"" };
        let content = doc::edit(format, job.live.as_deref().unwrap_or(empty), changes)
            .map_err(|error| Unusable::new(error, format, job.hides))?;
        if !job.created || job.live.is_none() || changes.is_empty() {
            return Ok(Some(content));
        }
        let text = content.strip_prefix(b"\xef\xbb\xbf").unwrap_or(&content);
        let left: Vec<u8> =
            text.iter().copied().filter(|byte| !byte.is_ascii_whitespace()).collect();
        let nothing = left.is_empty() || format == Format::Json && left == b"{}";
        Ok((!nothing).then_some(content))
    }
}

/// One write to a target, and what was found there when it was decided.
pub(crate) struct Job<'a> {
    pub path: PathBuf,
    pub home: &'a Path,
    pub repo: &'a Path,
    pub found: Found,
    pub seen: Seen,
    pub live: Option<Vec<u8>>,
    /// The records say that the file did not exist before aqt-rig first wrote it.
    pub created: bool,
    /// The file may hold a secret, so no message quotes it.
    pub hides: bool,
    /// The write puts a secret into the file.
    pub secret: bool,
    /// The owner's file is copied before the write.
    pub copies: bool,
    /// Where a folder in the way goes. The records name it before the write.
    pub aside: Option<PathBuf>,
    pub done: Done,
}

#[derive(Default)]
pub(crate) struct Done {
    pub tried: bool,
    pub written: bool,
    pub removed: bool,
    pub moved: Option<PathBuf>,
    pub copy: Option<PathBuf>,
}

type Written = Result<(), WriteError<FileError>>;

fn failed(error: impl Into<FileError>) -> WriteError<FileError> {
    WriteError::Failed(error.into())
}

fn change_failed(error: ChangeError) -> WriteError<FileError> {
    match error {
        ChangeError::Raced(_) => WriteError::Raced,
        ChangeError::Stranded { .. } | ChangeError::Failed { .. } => failed(error),
    }
}

impl Job<'_> {
    /// Makes the file hold `content`, or removes it, while it is what the decision was made on.
    pub fn write(&mut self, content: Option<&[u8]>) -> Written {
        self.done.tried = true;
        reach(&self.path, self.home, self.home, self.repo).map_err(failed)?;
        if !self.is_unchanged()? {
            return Err(WriteError::Raced);
        }
        let Some(content) = content else {
            if let Some(live) = &self.live {
                remove_checked(&self.path, live).map_err(change_failed)?;
            }
            self.done.removed = true;
            return Ok(());
        };
        if fs::metadata(&self.path).is_ok_and(|info| info.is_dir()) {
            self.clear()?;
        }
        if let (true, Some(live)) = (self.copies, &self.live) {
            self.done.copy = Some(keep_copy(&self.path, live).map_err(change_failed)?);
        }
        self.replace(content)
    }

    /// Puts `content` at the path, and removes the copy again when that fails.
    fn replace(&mut self, content: &[u8]) -> Written {
        if let Err(error) = replace_checked(&self.path, self.live.as_deref(), content) {
            // Without the write the copy is only clutter, and why the write failed is the news.
            if let Some(copy) = self.done.copy.take() {
                let _ = fs::remove_file(copy);
            }
            return Err(change_failed(error));
        }
        self.done.written = true;
        Ok(())
    }

    /// Whether the path still holds the same link or folder, or still a file. The content of a file
    /// is compared as it is replaced.
    fn is_unchanged(&self) -> Result<bool, WriteError<FileError>> {
        match self.found {
            Found::RealFile => match fs::symlink_metadata(&self.path) {
                Ok(info) => Ok(info.is_file()),
                Err(error) if missing(&error) => Ok(false),
                Err(error) => Err(failed(FileError::io("look at", &self.path)(error))),
            },
            Found::Nothing | Found::Replaceable(_) | Found::OtherLink(_) | Found::RealFolder => {
                Ok(Seen::at(&self.path).map_err(failed)? == self.seen)
            }
        }
    }

    /// Takes a folder, or a link to one, out of the way. A folder goes to the path the records name
    /// and to no other, since nothing would move it back from there.
    fn clear(&mut self) -> Written {
        let path = &self.path;
        let Found::RealFolder = self.found else {
            let removed = if cfg!(windows) { fs::remove_dir(path) } else { fs::remove_file(path) };
            return removed.map_err(|error| failed(FileError::io("remove", path)(error)));
        };
        let Some(aside) = self.aside.clone() else { return Err(WriteError::Raced) };
        if is_taken(&aside) {
            return Err(failed(FileError::AsideTaken(aside)));
        }
        fs::rename(path, &aside)
            .map_err(|error| failed(FileError::io("move aside", path)(error)))?;
        self.done.moved = Some(aside);
        Ok(())
    }

    /// Where the records say the folder in the way is: where it will go until the write is tried.
    pub fn moved_to(&self) -> Option<&Path> {
        if self.done.tried { self.done.moved.as_deref() } else { self.aside.as_deref() }
    }

    /// Whether the records mark the file as one with a secret, given whether they did before.
    pub fn marks(&self, marked: bool) -> bool {
        marked && !self.done.removed || self.secret && (!self.done.tried || self.done.written)
    }
}

pub(crate) struct FileStore<'a> {
    pub staged: Staged,
    pub job: Rc<RefCell<Job<'a>>>,
}

impl Store for FileStore<'_> {
    type Key = doc::Path;
    type Value = Held;
    type Error = FileError;

    fn look(&self, key: &doc::Path) -> Observation<Held> {
        match &self.staged {
            Staged::Whole(None) => Observation::Vacant,
            Staged::Whole(Some(text)) => Observation::Present(Held::Whole(text.clone())),
            Staged::Keys { tree, .. } => match doc::look(tree, key) {
                Observation::Vacant => Observation::Vacant,
                Observation::Present(value) => Observation::Present(Held::Key(value)),
                Observation::Blocked(value) => Observation::Blocked(value.map(Held::Key)),
            },
        }
    }

    fn blocked_without(&self, key: &doc::Path, removed: &[doc::Path]) -> bool {
        let Staged::Keys { tree, .. } = &self.staged else { return false };
        let mut tree = tree.clone();
        for path in removed {
            Change { path: path.clone(), value: None }.apply(&mut tree);
        }
        matches!(doc::look(&tree, key), Observation::Blocked(_))
    }

    fn stage(&mut self, key: &doc::Path, to: Option<&Held>) {
        self.staged.stage(key, to);
    }

    fn write(&mut self) -> Written {
        let mut job = self.job.borrow_mut();
        let content = self.staged.content(&job);
        job.write(content.map_err(failed)?.as_deref())
    }
}

pub(crate) fn missing(error: &io::Error) -> bool {
    matches!(error.kind(), ErrorKind::NotFound | ErrorKind::NotADirectory)
}

pub(crate) fn is_taken(path: &Path) -> bool {
    fs::symlink_metadata(path).is_ok()
}

/// The first free path of `<path>.pre-aqt-rig`, `<path>.pre-aqt-rig-2` and so on. `freed` counts as
/// free.
pub(crate) fn backup_of(path: &Path, freed: Option<&Path>) -> PathBuf {
    let with = |suffix: &str| {
        let mut name = path.as_os_str().to_owned();
        name.push(suffix);
        PathBuf::from(name)
    };
    let mut backup = with(".pre-aqt-rig");
    let mut n = 2;
    while Some(backup.as_path()) != freed && is_taken(&backup) {
        backup = with(&format!(".pre-aqt-rig-{n}"));
        n += 1;
    }
    backup
}

#[cfg(test)]
#[allow(clippy::unwrap_used)]
mod tests {
    use super::*;

    #[test]
    fn a_change_that_lands_after_the_copy_leaves_no_copy() {
        let folder = tempfile::tempdir().unwrap();
        let path = folder.path().join("settings.json");
        fs::write(&path, "mine").unwrap();
        let mut job = Job {
            path: path.clone(),
            home: folder.path(),
            repo: folder.path(),
            found: Found::RealFile,
            seen: Seen::at(&path).unwrap(),
            live: Some(b"mine".to_vec()),
            created: false,
            hides: false,
            secret: false,
            copies: true,
            aside: None,
            done: Done { copy: Some(keep_copy(&path, b"mine").unwrap()), ..Done::default() },
        };
        fs::write(&path, "the app's").unwrap();
        assert!(matches!(job.replace(b"ours"), Err(WriteError::Raced)));
        assert_eq!(fs::read_to_string(&path).unwrap(), "the app's");
        assert_eq!(fs::read_dir(folder.path()).unwrap().count(), 1);
        assert!(job.done.copy.is_none() && !job.done.written);
    }
}
