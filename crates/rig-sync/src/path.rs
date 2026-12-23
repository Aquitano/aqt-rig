use std::borrow::Cow;
use std::fmt;
use std::path::{Path, PathBuf};

/// A path in the repo as the source names it: slashes, and bytes that need not be UTF-8. It is
/// text only where a person reads it.
#[derive(Clone, PartialEq, Eq, PartialOrd, Ord, Hash)]
pub struct RepoPath(Vec<u8>);

impl RepoPath {
    pub fn new(path: impl Into<Vec<u8>>) -> Self {
        Self(path.into())
    }

    pub fn as_bytes(&self) -> &[u8] {
        &self.0
    }

    pub fn name(&self) -> &[u8] {
        self.0.rsplit(|b| *b == b'/').next().unwrap_or_default()
    }

    pub fn parent(&self) -> Option<Self> {
        let slash = self.0.iter().rposition(|b| *b == b'/')?;
        Some(Self::new(&self.0[..slash]))
    }

    pub fn join(&self, name: &[u8]) -> Self {
        Self([&self.0, b"/".as_slice(), name].concat())
    }

    /// What follows `folder/` in this path, for a path inside the folder.
    pub fn below(&self, folder: &Self) -> Option<&[u8]> {
        self.0.strip_prefix(folder.0.as_slice())?.strip_prefix(b"/")
    }

    pub fn is_or_is_in(&self, other: &Self) -> bool {
        self == other || self.below(other).is_some()
    }

    /// The path in a checkout at `root`.
    pub fn local(&self, root: &Path) -> PathBuf {
        root.join(os_path(&self.0))
    }
}

#[cfg(unix)]
fn os_path(bytes: &[u8]) -> Cow<'_, Path> {
    use std::os::unix::ffi::OsStrExt;
    Cow::Borrowed(Path::new(std::ffi::OsStr::from_bytes(bytes)))
}

/// Git for Windows gives every path as UTF-8.
#[cfg(not(unix))]
fn os_path(bytes: &[u8]) -> Cow<'_, Path> {
    Cow::Owned(PathBuf::from(String::from_utf8_lossy(bytes).as_ref()))
}

impl fmt::Display for RepoPath {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.write_str(&String::from_utf8_lossy(&self.0))
    }
}

impl fmt::Debug for RepoPath {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        write!(f, "{:?}", String::from_utf8_lossy(&self.0))
    }
}

impl From<&str> for RepoPath {
    fn from(path: &str) -> Self {
        Self::new(path)
    }
}

impl serde::Serialize for RepoPath {
    fn serialize<S: serde::Serializer>(&self, serializer: S) -> Result<S::Ok, S::Error> {
        serializer.collect_str(self)
    }
}

/// Reads the text a path was saved as, so a name that is not UTF-8 comes back as people read it.
impl<'de> serde::Deserialize<'de> for RepoPath {
    fn deserialize<D: serde::Deserializer<'de>>(from: D) -> Result<Self, D::Error> {
        String::deserialize(from).map(Self::new)
    }
}
