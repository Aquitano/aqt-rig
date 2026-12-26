//! Locks between processes, which the system releases when their holder ends, however it ends. The
//! Go program takes the same locks.

use std::fs::{File, OpenOptions, TryLockError};
use std::io;
use std::path::{Path, PathBuf};
use std::time::Duration;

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

/// The lock of a folder itself, so every path to it meets the same lock, whatever the home folder of the
/// run, and nothing is written into it. Dropping it lets the next holder in.
#[derive(Debug)]
#[must_use]
pub struct FolderLock {
    #[cfg(unix)]
    _folder: Lock,
    #[cfg(windows)]
    _event: std::os::windows::io::OwnedHandle,
}

impl FolderLock {
    /// Takes the lock of the folder at `path` without waiting.
    #[cfg(unix)]
    pub fn take(path: &Path) -> Result<Self, LockError> {
        let folder = File::open(path).map_err(|source| failed(path, source))?;
        Ok(Self { _folder: Lock::of(folder, path)? })
    }

    /// Takes the lock of the folder at `path` without waiting. It is an event named after the folder,
    /// since Windows locks no folder, and is there for as long as a process has it open. The Go program
    /// uses the same name.
    #[cfg(windows)]
    #[allow(unsafe_code)]
    pub fn take(path: &Path) -> Result<Self, LockError> {
        use std::os::windows::io::{FromRawHandle, OwnedHandle};

        use windows_sys::Win32::Foundation::{ERROR_ACCESS_DENIED, ERROR_ALREADY_EXISTS};
        use windows_sys::Win32::System::Threading::CreateEventW;

        let (volume, index) =
            crate::links::folder_id(path).map_err(|source| failed(path, source))?;
        let name = format!("Global\\aqt-rig-folder-{volume:x}-{index:x}\0");
        let name: Vec<u16> = name.encode_utf16().collect();
        // SAFETY: the name ends with a zero, and lives until the call returns.
        let event = unsafe { CreateEventW(std::ptr::null(), 1, 0, name.as_ptr()) };
        let error = io::Error::last_os_error();
        let is = |code: u32| error.raw_os_error() == Some(code.cast_signed());
        if event.is_null() {
            // Another user has it.
            let is_held = is(ERROR_ACCESS_DENIED);
            return Err(if is_held { LockError::Held(path.into()) } else { failed(path, error) });
        }
        // SAFETY: the call above opened the handle, and nothing else closes it.
        let event = unsafe { OwnedHandle::from_raw_handle(event) };
        if is(ERROR_ALREADY_EXISTS) {
            return Err(LockError::Held(path.into()));
        }
        Ok(Self { _event: event })
    }
}

impl Lock {
    /// Takes the lock at `path` without waiting.
    pub fn take(path: &Path) -> Result<Self, LockError> {
        Self::of(open(path)?, path)
    }

    fn of(file: File, path: &Path) -> Result<Self, LockError> {
        match file.try_lock() {
            Ok(()) => Ok(Self { file }),
            Err(TryLockError::WouldBlock) => Err(LockError::Held(path.into())),
            Err(TryLockError::Error(source)) => Err(failed(path, source)),
        }
    }

    /// Takes the lock at `path` once no other process holds it.
    pub fn wait(path: &Path) -> Result<Self, LockError> {
        let file = open(path)?;
        loop {
            match file.try_lock() {
                Ok(()) => return Ok(Self { file }),
                Err(TryLockError::WouldBlock) => std::thread::sleep(Duration::from_millis(25)),
                Err(TryLockError::Error(source)) => return Err(failed(path, source)),
            }
        }
    }

    /// Takes the lock at `path`, checking `stopped` while another process holds it.
    pub fn wait_until(
        path: &Path,
        mut stopped: impl FnMut() -> bool,
    ) -> Result<Option<Self>, LockError> {
        let file = open(path)?;
        loop {
            if stopped() {
                return Ok(None);
            }
            match file.try_lock() {
                Ok(()) => return Ok(Some(Self { file })),
                Err(TryLockError::WouldBlock) => std::thread::sleep(Duration::from_millis(25)),
                Err(TryLockError::Error(source)) => return Err(failed(path, source)),
            }
        }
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

    #[test]
    fn a_waiting_lock_can_be_interrupted() {
        let folder = tempfile::tempdir().unwrap();
        let path = folder.path().join("lock");
        let _held = Lock::take(&path).unwrap();
        let mut attempts = 0;
        let waited = Lock::wait_until(&path, || {
            attempts += 1;
            attempts > 2
        })
        .unwrap();
        assert!(waited.is_none());
    }
}
