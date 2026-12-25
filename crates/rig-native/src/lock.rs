//! Locks between processes, which the system releases when their holder ends, however it ends. The
//! Go program takes the same locks.

use std::fs::{File, OpenOptions, TryLockError};
use std::io;
use std::path::{Path, PathBuf};

#[derive(Debug, thiserror::Error)]
pub enum LockError {
    #[error("{0}: another run holds the lock")]
    Held(PathBuf),
    #[error("take the lock {path}: {source}")]
    Io { path: PathBuf, source: io::Error },
}

/// A held lock. Dropping it lets the next holder in.
#[derive(Debug)]
#[must_use]
pub struct Lock {
    file: File,
}

impl Drop for Lock {
    /// Closing the file is not enough: a program another thread is starting holds a copy of it for a
    /// moment, and the lock with it.
    fn drop(&mut self) {
        let _ = self.file.unlock();
    }
}

impl Lock {
    /// Takes the lock at `path` without waiting.
    pub fn take(path: &Path) -> Result<Self, LockError> {
        let file = open(path)?;
        match file.try_lock() {
            Ok(()) => Ok(Self { file }),
            Err(TryLockError::WouldBlock) => Err(LockError::Held(path.into())),
            Err(TryLockError::Error(source)) => Err(failed(path, source)),
        }
    }

    /// Takes the lock at `path` once no other process holds it.
    pub fn wait(path: &Path) -> Result<Self, LockError> {
        let file = open(path)?;
        file.lock().map_err(|source| failed(path, source))?;
        Ok(Self { file })
    }
}

fn failed(path: &Path, source: io::Error) -> LockError {
    LockError::Io { path: path.into(), source }
}

fn open(path: &Path) -> Result<File, LockError> {
    if let Some(folder) = path.parent() {
        crate::atomic::make_private_folder(folder).map_err(|source| failed(path, source))?;
    }
    let mut options = OpenOptions::new();
    options.read(true).write(true).create(true).truncate(false);
    #[cfg(unix)]
    std::os::unix::fs::OpenOptionsExt::mode(&mut options, 0o600);
    options.open(path).map_err(|source| failed(path, source))
}

#[cfg(test)]
mod tests {
    #![allow(clippy::unwrap_used)]

    use super::Lock;

    #[test]
    fn a_dropped_lock_is_free_while_a_starting_program_holds_a_copy_of_its_file() {
        let folder = tempfile::tempdir().unwrap();
        let path = folder.path().join("lock");
        let lock = Lock::take(&path).unwrap();
        let copy = lock.file.try_clone().unwrap();
        assert!(Lock::take(&path).is_err());
        drop(lock);
        drop(Lock::take(&path).unwrap());
        drop(copy);
    }
}
