//! Changes to files of a config repo that never lose what the owner wrote there.

use std::fs::{self, DirBuilder};
use std::io;
use std::path::{Path, PathBuf};

use rig_native::atomic::{ChangeError, remove_checked, replace_checked};

/// Creates a folder of the repo and what leads to it.
pub fn make_folder(path: &Path) -> io::Result<()> {
    folder_builder().recursive(true).create(path)
}

/// Creates a folder of the repo, and fails when something is there already.
pub fn make_new_folder(path: &Path) -> io::Result<()> {
    folder_builder().create(path)
}

fn folder_builder() -> DirBuilder {
    #[allow(unused_mut, reason = "Windows has no mode to set")]
    let mut builder = DirBuilder::new();
    #[cfg(unix)]
    std::os::unix::fs::DirBuilderExt::mode(&mut builder, 0o750);
    builder
}

/// The first part of a slash path of the repo that is neither a folder nor a file of its own, such as
/// a link that could lead out of the repo.
pub fn link_on_the_way(repo: &Path, name: &str) -> Option<String> {
    let ends = name.match_indices('/').map(|(at, _)| at).chain([name.len()]);
    let mut parts = ends.filter_map(|end| name.get(..end));
    parts
        .find(|part| {
            let found = repo.join(part).symlink_metadata();
            found.is_ok_and(|found| !found.is_dir() && !found.is_file())
        })
        .map(str::to_owned)
}

/// Files that change together. Each changes only while it holds what the caller read there.
pub struct Changes<'r> {
    repo: &'r Path,
    made: Vec<Change>,
}

struct Change {
    file: String,
    was: Option<Vec<u8>>,
    now: Option<Vec<u8>>,
}

impl<'r> Changes<'r> {
    pub fn new(repo: &'r Path) -> Self {
        Self { repo, made: Vec::new() }
    }

    /// Writes a file, given as a slash path. `was` is what it holds, and `None` is no file.
    pub fn write(
        &mut self,
        file: String,
        was: Option<Vec<u8>>,
        now: Vec<u8>,
    ) -> Result<(), ChangeError> {
        self.make(Change { file, was, now: Some(now) })
    }

    pub fn remove(&mut self, file: String, was: Vec<u8>) -> Result<(), ChangeError> {
        self.make(Change { file, was: Some(was), now: None })
    }

    fn make(&mut self, change: Change) -> Result<(), ChangeError> {
        let path = self.repo.join(&change.file);
        put(&path, change.was.as_deref(), change.now.as_deref())?;
        self.made.push(change);
        Ok(())
    }

    /// The files that changed, in the order they did.
    pub fn into_files(self) -> Vec<String> {
        self.made.into_iter().map(|change| change.file).collect()
    }

    /// Puts back what every file held. One that someone changed since stays as it is, and is an error.
    pub fn undo(self) -> Result<(), ChangeError> {
        let mut undone = Ok(());
        for Change { file, was, now } in self.made.into_iter().rev() {
            let put_back = put(&self.repo.join(file), now.as_deref(), was.as_deref());
            undone = undone.and(put_back);
        }
        undone
    }
}

fn put(path: &Path, was: Option<&[u8]>, now: Option<&[u8]>) -> Result<(), ChangeError> {
    match (was, now) {
        _ if was == now => Ok(()),
        (_, Some(now)) => {
            let folder = path.parent().unwrap_or(path);
            make_folder(folder).map_err(|source| ChangeError::Failed {
                doing: "create the folder of",
                path: PathBuf::from(path),
                source,
            })?;
            replace_checked(path, was, now)
        }
        (Some(was), None) => remove_checked(path, was),
        (None, None) => Ok(()),
    }
}

/// Changes one file of the repo that holds `was`, or that is not there. A link is followed, so it
/// stays one.
pub fn change(path: &Path, was: Option<&[u8]>, now: &[u8]) -> Result<(), ChangeError> {
    let real = fs::canonicalize(path).unwrap_or_else(|_| path.into());
    put(&real, was, Some(now))
}

#[cfg(test)]
mod tests {
    #![allow(clippy::unwrap_used)]

    use std::fs;

    use super::Changes;

    #[test]
    fn a_file_someone_changed_meanwhile_keeps_what_they_wrote() {
        let repo = tempfile::tempdir().unwrap();
        let path = |name: &str| repo.path().join(name);
        fs::write(path("mine"), "edited").unwrap();
        let mut changes = Changes::new(repo.path());
        assert!(changes.write("mine".into(), Some(b"read".into()), b"new".into()).is_err());
        assert!(changes.write("mine".into(), None, b"new".into()).is_err());
        assert!(changes.remove("mine".into(), b"read".into()).is_err());
        assert_eq!(fs::read(path("mine")).unwrap(), b"edited");

        fs::write(path("old"), "old").unwrap();
        fs::write(path("gone"), "gone").unwrap();
        changes.write("old".into(), Some(b"old".into()), b"new".into()).unwrap();
        changes.write("sub/new".into(), None, b"new".into()).unwrap();
        changes.remove("gone".into(), b"gone".into()).unwrap();
        fs::write(path("sub/new"), "edited").unwrap();
        assert!(changes.undo().is_err());
        assert_eq!(fs::read(path("old")).unwrap(), b"old");
        assert_eq!(fs::read(path("gone")).unwrap(), b"gone");
        assert_eq!(fs::read(path("sub/new")).unwrap(), b"edited");
    }
}
