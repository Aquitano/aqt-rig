//! What aqt-rig and the worker do with the operating system: files, links, documents, locks and
//! programs, on Linux, macOS and Windows.

use std::borrow::Cow;
use std::ffi::{OsStr, OsString};
use std::io::{self, ErrorKind};
use std::panic::resume_unwind;
use std::thread::ScopedJoinHandle;

pub mod atomic;
pub mod doc;
pub mod links;
pub mod lock;
pub mod process;
pub mod records;

/// What was read, removed or looked at, or `None` when nothing is there. Every other failure stays one,
/// so what cannot be looked at never counts as gone.
pub fn if_there<T>(done: io::Result<T>) -> io::Result<Option<T>> {
    match done {
        Err(error) if error.kind() == ErrorKind::NotFound => Ok(None),
        done => done.map(Some),
    }
}

/// Whether an error means that a path does not exist, also because a folder on its way is a file.
pub fn is_missing(error: &io::Error) -> bool {
    matches!(error.kind(), ErrorKind::NotFound | ErrorKind::NotADirectory)
}

/// As [`if_there`], and also `None` when a folder on the way is a file.
pub fn unless_missing<T>(done: io::Result<T>) -> io::Result<Option<T>> {
    match done {
        Err(error) if is_missing(&error) => Ok(None),
        done => done.map(Some),
    }
}

/// What a thread gave. A panic in it goes on in this one.
pub fn joined<T>(thread: ScopedJoinHandle<'_, T>) -> T {
    thread.join().unwrap_or_else(|panic| resume_unwind(panic))
}

/// JSON as the Go release writes it. The characters are nowhere in JSON but in its strings.
pub fn escape_html(json: &str) -> String {
    let mut out = String::with_capacity(json.len());
    for letter in json.chars() {
        match letter {
            '<' | '>' | '&' | '\u{2028}' | '\u{2029}' => {
                out.push_str(&format!("\\u{:04x}", u32::from(letter)));
            }
            _ => out.push(letter),
        }
    }
    out
}

/// Why a Windows call failed that gives zero when it does.
#[cfg(windows)]
pub(crate) fn check(done: i32) -> io::Result<()> {
    if done == 0 { Err(io::Error::last_os_error()) } else { Ok(()) }
}

/// Bytes as text, in lower case.
pub fn hex(bytes: &[u8]) -> String {
    bytes.iter().map(|byte| format!("{byte:02x}")).collect()
}

/// What a message adds about `text`, which is nothing when there is none.
pub fn after_colon(text: &str) -> String {
    if text.is_empty() { String::new() } else { format!(": {text}") }
}

/// A file name as Git writes it: its bytes on Unix, and UTF-8 on Windows.
pub fn os_bytes(name: &OsStr) -> Cow<'_, [u8]> {
    #[cfg(unix)]
    return Cow::Borrowed(std::os::unix::ffi::OsStrExt::as_bytes(name));
    #[cfg(not(unix))]
    match name.to_string_lossy() {
        Cow::Borrowed(name) => Cow::Borrowed(name.as_bytes()),
        Cow::Owned(name) => Cow::Owned(name.into_bytes()),
    }
}

/// The file name that Git writes as `bytes`.
pub fn os_name(bytes: &[u8]) -> OsString {
    #[cfg(unix)]
    return OsStr::to_owned(std::os::unix::ffi::OsStrExt::from_bytes(bytes));
    #[cfg(not(unix))]
    String::from_utf8_lossy(bytes).into_owned().into()
}
