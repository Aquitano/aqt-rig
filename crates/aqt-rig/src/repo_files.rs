//! Changes to files of a config repo that never lose what the owner wrote there.

use std::fs::{self, DirBuilder};
use std::io;
use std::path::{Path, PathBuf};

use rig_native::atomic::{ChangeError, remove_checked, replace_checked};

/// Creates a folder of the repo and what leads to it.
pub fn make_folder(path: &Path) -> io::Result<()> {
    let mut builder = DirBuilder::new();
    builder.recursive(true);
    #[cfg(unix)]
    std::os::unix::fs::DirBuilderExt::mode(&mut builder, 0o750);
    builder.create(path)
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

/// Files that are written together. Each is written only while it holds what the caller read there.
pub struct Changes<'r> {
    repo: &'r Path,
    made: Vec<Change>,
}

struct Change {
    file: String,
    was: Option<Vec<u8>>,
    now: Vec<u8>,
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
        put(&self.repo.join(&file), was.as_deref(), &now)?;
        self.made.push(Change { file, was, now });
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
            let path = self.repo.join(file);
            undone = undone.and(match was {
                Some(was) => put(&path, Some(&now), &was),
                None => remove_checked(&path, &now),
            });
        }
        undone
    }
}

fn put(path: &Path, was: Option<&[u8]>, now: &[u8]) -> Result<(), ChangeError> {
    if was == Some(now) {
        return Ok(());
    }
    let failed = |source| ChangeError::Failed {
        doing: "create the folder of",
        path: PathBuf::from(path),
        source,
    };
    make_folder(path.parent().unwrap_or(path)).map_err(failed)?;
    replace_checked(path, was, now)
}

/// Changes one file of the repo that holds `was`, or that is not there. A link is followed, so it
/// stays one.
pub fn change(path: &Path, was: Option<&[u8]>, now: &[u8]) -> Result<(), ChangeError> {
    put(&fs::canonicalize(path).unwrap_or_else(|_| path.into()), was, now)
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
        assert_eq!(fs::read(path("mine")).unwrap(), b"edited");

        fs::write(path("old"), "old").unwrap();
        changes.write("old".into(), Some(b"old".into()), b"new".into()).unwrap();
        changes.write("sub/new".into(), None, b"new".into()).unwrap();
        fs::write(path("sub/new"), "edited").unwrap();
        assert!(changes.undo().is_err());
        assert_eq!(fs::read(path("old")).unwrap(), b"old");
        assert_eq!(fs::read(path("sub/new")).unwrap(), b"edited");
    }
}
