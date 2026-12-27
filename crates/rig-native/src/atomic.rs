//! Files that are replaced whole, so nobody ever reads half of one, and changes to a file of the
//! owner that never lose what an app wrote at the same moment.

use std::cmp::Reverse;
use std::ffi::{OsStr, OsString};
use std::fs::{self, DirBuilder};
use std::io::{self, ErrorKind, Write};
use std::path::{Path, PathBuf};
use std::time::{Duration, SystemTime};

use sha2::{Digest, Sha256};
use tempfile::TempPath;

use crate::{hex, is_missing, unless_missing};

#[cfg(windows)]
mod access;
#[cfg(test)]
mod interrupted;
#[cfg(test)]
pub(crate) mod steps;

/// Starts the name of every temporary file, also in a folder of the owner's, so it says whose it is.
pub const TEMPORARY: &str = ".aqt-rig-tmp-";
/// What Go releases before 0.12 began them with. Other programs may do so too.
const EARLIER_TEMPORARY: &str = ".tmp-";
/// Stands between the name of a temporary file and the name of the owner's file that was moved there.
const DISPLACED: &str = ".old.";
/// No run writes a file for this long, so an older temporary one is what a run that was cut off left.
const LEFT_AFTER: Duration = Duration::from_mins(10);

#[derive(Debug, thiserror::Error)]
pub enum ChangeError {
    #[error("{0} changed in the meantime, so it was left as it is")]
    Raced(PathBuf),
    /// Two changes met and only one can be at the path. The other is kept beside it.
    #[error("{path} changed again while it was put back; the other version is in {kept}")]
    Stranded { path: PathBuf, kept: PathBuf },
    #[error("{doing} {path}: {source}")]
    Failed { doing: &'static str, path: PathBuf, source: io::Error },
}

/// Ends the name of what is kept beside a file that aqt-rig changed.
pub const KEPT: &str = ".pre-aqt-rig";

/// Creates a folder and what leads to it, for this user alone.
pub fn make_private_folder(path: &Path) -> io::Result<()> {
    make_folders(path, 0o700)
}

/// Creates a folder outside aqt-rig's own, and what leads to it.
pub fn make_folder(path: &Path) -> io::Result<()> {
    make_folders(path, 0o750)
}

fn make_folders(path: &Path, mode: u32) -> io::Result<()> {
    let mut builder = DirBuilder::new();
    builder.recursive(true);
    #[cfg(unix)]
    std::os::unix::fs::DirBuilderExt::mode(&mut builder, mode);
    #[cfg(windows)]
    let _ = mode;
    builder.create(path)
}

/// Creates a folder with a name of its own in `beside`, for this user alone. It goes with the value.
pub fn private_draft(prefix: impl AsRef<OsStr>, beside: &Path) -> io::Result<tempfile::TempDir> {
    let mut draft = tempfile::Builder::new();
    draft.prefix(prefix.as_ref());
    #[cfg(unix)]
    draft.permissions(std::os::unix::fs::PermissionsExt::from_mode(0o700));
    draft.tempdir_in(beside)
}

/// Replaces a file of aqt-rig's own. It is on disk when this returns, for this user alone.
pub fn write_private(path: &Path, data: &[u8]) -> io::Result<()> {
    make_private_folder(folder_of(path))?;
    change_private(path, |path| Ok(stage(path, data, 0o600)?.persist(path)?))
}

/// Invalidates the old record in place, even if a later rename is lost. The caller must hold
/// the record's lock and treat a partial write as invalid.
pub fn overwrite_private(path: &Path, data: &[u8]) -> io::Result<()> {
    change_private(path, |path| {
        let before = crate::if_there(fs::symlink_metadata(path))?;
        let invalid = || io::Error::new(ErrorKind::InvalidInput, "expected a regular file");
        if before.as_ref().is_some_and(|info| !info.is_file()) {
            return Err(invalid());
        }
        let mut options = fs::OpenOptions::new();
        options.write(true).create_new(before.is_none());
        #[cfg(unix)]
        {
            use std::os::unix::fs::OpenOptionsExt;
            options.mode(0o600).custom_flags(libc::O_NOFOLLOW | libc::O_NONBLOCK);
        }
        #[cfg(windows)]
        {
            use std::os::windows::fs::OpenOptionsExt;
            use windows_sys::Win32::Storage::FileSystem::FILE_FLAG_OPEN_REPARSE_POINT;
            options.custom_flags(FILE_FLAG_OPEN_REPARSE_POINT);
        }
        let mut file = options.open(path)?;
        let opened = file.metadata()?;
        if !opened.is_file() {
            return Err(invalid());
        }
        #[cfg(unix)]
        if let Some(before) = before {
            use std::os::unix::fs::MetadataExt;
            if (before.dev(), before.ino()) != (opened.dev(), opened.ino()) {
                return Err(io::Error::other("the record changed while opening it"));
            }
        }
        file.write_all(data)?;
        file.set_len(data.len() as u64)?;
        file.sync_all()
    })
}

/// Removes a private record before a later step can rely on its absence.
pub fn remove_private(path: &Path) -> io::Result<()> {
    change_private(path, |path| fs::remove_file(path))
}

// Open the directory first: a search-only folder can allow a rename but deny the open.
fn change_private(path: &Path, change: impl FnOnce(&Path) -> io::Result<()>) -> io::Result<()> {
    #[cfg(unix)]
    let parent = fs::File::open(folder_of(path))?;
    change(path)?;
    #[cfg(unix)]
    parent.sync_all()?;
    Ok(())
}

/// Whose folder is swept.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Whose {
    /// Every temporary file and folder in it is aqt-rig's.
    Ours,
    /// Only a file whose name says that it is aqt-rig's may go.
    Owners,
}

/// Whether a file in a folder of aqt-rig's own is a temporary one.
pub(crate) fn is_temporary(name: &OsStr) -> bool {
    let name = name.as_encoded_bytes();
    [TEMPORARY, EARLIER_TEMPORARY].iter().any(|prefix| name.starts_with(prefix.as_bytes()))
}

/// Removes what runs that were cut off left in a folder. It can hold a secret. A file of the owner's
/// that was moved aside is never removed: see [`Displaced`]. The caller holds the run lock, so no change
/// is half done. Gives everything that went wrong, and every file that had to stay beside its path.
pub fn sweep(folder: &Path, whose: Whose, now: SystemTime) -> Vec<ChangeError> {
    sweep_except(folder, whose, now, |_| false)
}

/// The same, but what was moved away from a path that `leaves` names stays where it is.
pub fn sweep_except(
    folder: &Path,
    whose: Whose,
    now: SystemTime,
    leaves: impl Fn(&Path) -> bool,
) -> Vec<ChangeError> {
    let names = match temporary_names(folder, whose) {
        Ok(names) => names,
        Err(source) => {
            return vec![ChangeError::Failed { doing: "list", path: folder.into(), source }];
        }
    };
    let (displaced, temporary): (Vec<_>, Vec<_>) =
        names.into_iter().partition(|name| is_displaced(name));
    let mut found: Vec<_> =
        displaced.iter().filter_map(|name| Displaced::of(folder, name)).collect();
    found.retain(|one| !leaves(&one.path));
    // Of two for one path, the one that was saved last goes back.
    found.sort_by_key(|one| Reverse(one.saved));
    let settled = found.into_iter().filter_map(|one| one.settle(now).err());
    let mut told: Vec<_> = settled.collect();
    // One that is still here needs its other half to say that the change was half done.
    let is_needed = |name: &OsString| {
        let other = [name.as_encoded_bytes(), b"~"].concat();
        displaced.iter().any(|one| {
            one.as_encoded_bytes().starts_with(&other)
                && occupied(&folder.join(one)).unwrap_or(true)
        })
    };
    told.extend(temporary.into_iter().filter(|name| !is_needed(name)).filter_map(|name| {
        let path = folder.join(name);
        let removed = remove_left(&path, whose, now);
        removed.map_err(|source| ChangeError::Failed { doing: "remove", path, source }).err()
    }));
    told
}

fn temporary_names(folder: &Path, whose: Whose) -> io::Result<Vec<OsString>> {
    let mut names = Vec::new();
    for entry in unless_missing(fs::read_dir(folder))?.into_iter().flatten() {
        let name = entry?.file_name();
        let is_named = match whose {
            Whose::Ours => is_temporary(&name),
            Whose::Owners => name.as_encoded_bytes().starts_with(TEMPORARY.as_bytes()),
        };
        if is_named {
            names.push(name);
        }
    }
    Ok(names)
}

/// Whether a temporary file has the name of something that was moved aside.
fn is_displaced(name: &OsStr) -> bool {
    name.as_encoded_bytes().windows(DISPLACED.len()).any(|part| part == DISPLACED.as_bytes())
}

/// What a change was about, in the name of what it moves aside. A run that is killed right after it
/// moved something could not look at that any more, and the name tells the next run whether it can go.
#[derive(Debug, PartialEq, Eq)]
struct Marks {
    new: String,
    expected: String,
}

/// Tells one content from another, where `None` is a dead link.
fn mark(content: Option<&[u8]>) -> String {
    const LENGTH: usize = 8;
    let digest = content.map(Sha256::digest).unwrap_or_default();
    hex(&digest[..LENGTH])
}

impl Marks {
    fn of(new: &[u8], expected: Option<&[u8]>) -> Self {
        Self { new: mark(Some(new)), expected: mark(expected) }
    }

    /// Whether a file is one of the two versions. What cannot be read is none of aqt-rig's, and neither is a
    /// link to a copy of the new one.
    fn know(&self, path: &Path) -> bool {
        let found = content(path).ok().and_then(|content| content.mark());
        found.is_some_and(|found| found == self.expected || found == self.new && is_file(path))
    }

    fn read(text: &str) -> Option<Self> {
        let is_mark = |text: &str| {
            text.len() == mark(None).len() && text.bytes().all(|byte| byte.is_ascii_hexdigit())
        };
        let (new, expected) = text.split_once('-')?;
        (is_mark(new) && is_mark(expected))
            .then(|| Self { new: new.into(), expected: expected.into() })
    }
}

/// Ends the temporary name of what was at `path`, so a sweep knows where it belongs. It is empty for a name
/// that would get too long: then a run that is killed right after a change loses what an app saved right
/// before it.
fn displaced_suffix(path: &Path, marks: Option<&Marks>) -> OsString {
    const LONGEST_NAME: usize = 255;
    // What comes before it: six random characters, and what `system::aside_of` adds to them.
    const RANDOM: usize = 6 + 2;
    let text = marks.map(|Marks { new, expected }| format!(".{new}-{expected}"));
    let mut suffix = OsString::from(text.unwrap_or_default());
    suffix.push(DISPLACED);
    suffix.push(path.file_name().unwrap_or_default());
    if TEMPORARY.len() + RANDOM + system::length(&suffix) <= LONGEST_NAME {
        suffix
    } else {
        OsString::new()
    }
}

fn recovery_suffix(path: &Path, marks: Option<&Marks>) -> io::Result<OsString> {
    let suffix = displaced_suffix(path, marks);
    if suffix.is_empty() {
        Err(io::Error::new(
            ErrorKind::InvalidFilename,
            "the file name leaves no room for a recovery name",
        ))
    } else {
        Ok(suffix)
    }
}

/// Checks that a whole-file change can name what it moves aside before it changes the path.
pub fn check_recovery_name(
    path: &Path,
    expected: Option<&[u8]>,
    new: &[u8],
) -> Result<(), ChangeError> {
    recovery_suffix(path, Some(&Marks::of(new, expected))).map(|_| ()).map_err(|source| {
        ChangeError::Failed { doing: "name the recovery file", path: path.into(), source }
    })
}

/// A file of the owner's that a run moved aside and did not get to deal with, or aqt-rig's own version
/// that was about to take the owner's place under this name.
struct Displaced {
    aside: PathBuf,
    path: PathBuf,
    saved: SystemTime,
    marks: Option<Marks>,
}

impl Displaced {
    fn of(folder: &Path, name: &OsStr) -> Option<Self> {
        let (before, original) = name.to_str()?.split_once(DISPLACED)?;
        let original = Path::new(original);
        if original.file_name()? != original.as_os_str() {
            return None;
        }
        let aside = folder.join(name);
        let saved = fs::symlink_metadata(&aside).and_then(|info| info.modified()).ok()?;
        let marks = before.rsplit('.').next().and_then(Marks::read);
        Some(Self { aside, path: folder.join(original), saved, marks })
    }

    /// Finishes what the run was doing. What it was to replace can go, and so can aqt-rig's version. Anything
    /// else was saved at that moment and is the only copy: it goes back when its place is empty, changes
    /// places with aqt-rig's version, or stays beside what came to the path since, which is told as an
    /// error.
    fn settle(&self, now: SystemTime) -> Result<(), ChangeError> {
        let Self { aside, path, marks, .. } = self;
        let failed =
            |doing| move |source| ChangeError::Failed { doing, path: aside.clone(), source };
        let is_empty = !occupied(path).map_err(failed("put back"))?;
        let is_known = marks.as_ref().is_some_and(|marks| marks.know(aside));
        // The change was over when someone removed the file, so it stays gone.
        if is_known && !(is_empty && self.is_half_done()) {
            return remove_left(aside, Whose::Owners, now).map_err(failed("remove"));
        }
        if is_empty {
            return system::rename_new(aside, path).map_err(failed("put back"));
        }
        if let Some(marks) = marks
            && is_file(path)
            && let Ok(Content::File(new)) = content(path)
            && mark(Some(&new)) == marks.new
        {
            let old = TempPath::try_from_path(aside).map_err(failed("put back"))?;
            let suffix = displaced_suffix(path, Some(marks));
            return Change { path, new: &new, suffix }.put_back(old).map_or(Ok(()), Err);
        }
        let kept = free_path(&with_suffix(path, KEPT), |to| system::rename_new(aside, to))
            .map_err(failed("keep"))?;
        Err(ChangeError::Stranded { path: path.clone(), kept })
    }

    /// Whether the run was killed between the two renames of a change on Windows: then what was to take the
    /// place of this is still there. See `system::aside_of`.
    fn is_half_done(&self) -> bool {
        let name = self.aside.file_name().and_then(OsStr::to_str).unwrap_or_default();
        let Some((_, rest)) = name.split_once('.') else { return false };
        let (random, suffix) = rest.split_at(rest.find('.').unwrap_or(rest.len()));
        let Some(other) = random.strip_suffix('~') else { return false };
        [format!(".{other}"), format!(".{other}{suffix}")]
            .iter()
            .any(|name| occupied(&self.aside.with_file_name(name)).unwrap_or(false))
    }
}

/// Removes something temporary that no run writes any more.
fn remove_left(path: &Path, whose: Whose, now: SystemTime) -> io::Result<()> {
    // One that is gone by now is another run's.
    let Some(info) = unless_missing(fs::symlink_metadata(path))? else { return Ok(()) };
    let is_left =
        info.modified().is_ok_and(|at| now.duration_since(at).is_ok_and(|age| age > LEFT_AFTER));
    match whose {
        _ if !is_left => Ok(()),
        Whose::Ours if info.is_dir() => fs::remove_dir_all(path),
        Whose::Owners if info.is_dir() => Ok(()),
        Whose::Ours | Whose::Owners => fs::remove_file(path),
    }
}

/// Replaces the file at `path` with `new` while it holds `expected`, where `None` is a path that
/// holds nothing or a dead link. A link is compared by what it leads to, and the link itself is
/// replaced. A file keeps its mode, and a new one gets 0600, or 0700 in place of a link to a script. On
/// Windows a file keeps who may open it: see [`stage`].
///
/// The new file and the old one change places in one step, so a change that lands just before is
/// found and put back, by the next [`sweep`] of its folder when this run is killed before it can. Windows
/// takes two steps, and a change that lands between them stays. Some file systems have no exchange.
/// There the file is compared right before the rename, and a change in between is lost. So is one that an
/// app writes through a file it opened before the exchange.
pub fn replace_checked(
    path: &Path,
    expected: Option<&[u8]>,
    new: &[u8],
) -> Result<(), ChangeError> {
    let failed = |doing| move |source| ChangeError::Failed { doing, path: path.into(), source };
    let raced = || ChangeError::Raced(path.into());
    make_private_folder(folder_of(path)).map_err(failed("create the folder of"))?;
    if !holds(path, expected).map_err(failed("read"))? {
        return Err(raced());
    }
    check_recovery_name(path, expected, new)?;
    let suffix = displaced_suffix(path, Some(&Marks::of(new, expected)));
    let staged =
        stage(path, new, replaced_mode(path)).map_err(failed("write the new version of"))?;
    if !occupied(path).map_err(failed("look at"))? {
        return system::rename_new(&staged, path).map_err(|source| {
            if source.kind() == ErrorKind::AlreadyExists {
                raced()
            } else {
                failed("create")(source)
            }
        });
    }
    let change = Change { path, new, suffix };
    match system::exchange(staged, &change, At::Replaced) {
        Exchange::Displaced(old) => match holds(&old, expected) {
            Ok(true) => Ok(()),
            Ok(false) => Err(change.put_back(old).unwrap_or_else(raced)),
            Err(source) => Err(change.put_back(old).unwrap_or_else(|| failed("read")(source))),
        },
        #[cfg(unix)]
        Exchange::Unsupported(staged) => {
            if !holds(path, expected).map_err(failed("read"))? {
                return Err(raced());
            }
            fs::rename(&staged, path).map_err(failed("replace"))
        }
        Exchange::Failed { source, .. } => match holds(path, expected) {
            Ok(false) => Err(raced()),
            Ok(true) | Err(_) => Err(failed("replace")(source)),
        },
        #[cfg(windows)]
        Exchange::Overtaken { displaced, .. } => {
            let is_replaced =
                occupied(path).unwrap_or(false) && holds(&displaced, expected).unwrap_or(false);
            let kept = if is_replaced { None } else { restore(displaced, path) };
            Err(kept.unwrap_or_else(raced))
        }
    }
}

/// Copies the file at `path`, which holds `expected`, with its mode or access list to the first free path of
/// `<path>.pre-aqt-rig`, `<path>.pre-aqt-rig-2` and so on.
pub fn keep_copy(path: &Path, expected: &[u8]) -> Result<PathBuf, ChangeError> {
    let failed = |doing| move |source| ChangeError::Failed { doing, path: path.into(), source };
    let info = unless_missing(fs::symlink_metadata(path)).map_err(failed("look at"))?;
    let is_file = info.is_some_and(|info| info.is_file());
    if !is_file || !holds(path, Some(expected)).map_err(failed("read"))? {
        return Err(ChangeError::Raced(path.into()));
    }
    let staged = stage(path, expected, replaced_mode(path)).map_err(failed("copy"))?;
    free_path(&with_suffix(path, KEPT), |to| system::rename_new(&staged, to))
        .map_err(failed("copy"))
}

/// Removes the file or link at `path` while it holds `expected`. A path that is already empty is
/// fine. The file is moved aside first, so a change that lands just before is found and put back.
pub fn remove_checked(path: &Path, expected: &[u8]) -> Result<(), ChangeError> {
    let failed = |doing| move |source| ChangeError::Failed { doing, path: path.into(), source };
    if !occupied(path).map_err(failed("look at"))? {
        return Ok(());
    }
    if !holds(path, Some(expected)).map_err(failed("read"))? {
        return Err(ChangeError::Raced(path.into()));
    }
    let suffix = recovery_suffix(path, None).map_err(failed("name the recovery file"))?;
    let moved = tempfile::Builder::new()
        .prefix(TEMPORARY)
        .suffix(&suffix)
        .make_in(folder_of(path), |aside| system::move_aside(path, aside));
    let Some(aside) = unless_missing(moved).map_err(failed("remove"))? else { return Ok(()) };
    let aside = aside.into_temp_path();
    let why = match holds(&aside, Some(expected)) {
        Ok(true) => return fs::remove_file(&aside).map_err(failed("remove")),
        Ok(false) => ChangeError::Raced(path.into()),
        Err(source) => failed("read")(source),
    };
    Err(restore(aside, path).unwrap_or(why))
}

/// One change of the owner's file.
struct Change<'a> {
    path: &'a Path,
    new: &'a [u8],
    /// Ends the temporary name of whatever this moves away from the path.
    suffix: OsString,
}

impl Change<'_> {
    /// Swaps `old` back to the path, where `new` was put. An error is a third version that arrived in
    /// between: it stays at the path, and `old` is kept beside it.
    fn put_back(&self, old: TempPath) -> Option<ChangeError> {
        let Self { path, new, .. } = *self;
        let is_ours = |path: &Path| is_file(path) && holds(path, Some(new)).unwrap_or(false);
        match system::exchange(old, self, At::PutBack) {
            Exchange::Displaced(ours) => {
                if is_ours(&ours) {
                    return None;
                }
                match system::exchange(ours, self, At::PutBack) {
                    Exchange::Displaced(kept) | Exchange::Failed { staged: kept, .. } => {
                        Some(strand(kept, path))
                    }
                    #[cfg(unix)]
                    Exchange::Unsupported(kept) => Some(strand(kept, path)),
                    #[cfg(windows)]
                    Exchange::Overtaken { staged, displaced } => {
                        strand(displaced, path);
                        Some(strand(staged, path))
                    }
                }
            }
            #[cfg(unix)]
            Exchange::Unsupported(old) => restore(old, path),
            Exchange::Failed { staged: old, .. } => restore(old, path),
            #[cfg(windows)]
            Exchange::Overtaken { staged: old, displaced } => {
                if !is_ours(&displaced) {
                    strand(displaced, path);
                }
                restore(old, path)
            }
        }
    }
}

fn restore(old: TempPath, path: &Path) -> Option<ChangeError> {
    match system::rename_new(&old, path) {
        Ok(()) => None,
        Err(_) => Some(strand(old, path)),
    }
}

/// Keeps `old` under a name that no sweep takes for a temporary file.
fn strand(old: TempPath, path: &Path) -> ChangeError {
    let kept = free_path(&with_suffix(path, KEPT), |to| system::rename_new(&old, to));
    let kept = kept.unwrap_or_else(|_| old.to_path_buf());
    // TempPath::keep removes the file when it fails.
    std::mem::forget(old);
    ChangeError::Stranded { path: path.into(), kept }
}

/// What an exchange is for.
#[derive(Clone, Copy)]
enum At {
    /// The staged version takes the place of the one it was made to replace.
    Replaced,
    /// The owner's version goes back.
    PutBack,
}

enum Exchange {
    /// What was at the path, now beside it.
    Displaced(TempPath),
    #[cfg(unix)]
    Unsupported(TempPath),
    /// Something else came to the path once `displaced` was moved away from it.
    #[cfg(windows)]
    Overtaken { staged: TempPath, displaced: TempPath },
    /// Both files are where they were.
    Failed { staged: TempPath, source: io::Error },
}

/// Writes `data` to a file beside `path`, for a caller that then renames it there. It is on disk when
/// this returns. On Windows it has no mode. There nobody can open it who may not open the file at `path`,
/// from the moment it is created, and it fails when that cannot be told or done.
pub fn stage(path: &Path, data: &[u8], mode: u32) -> io::Result<TempPath> {
    let mut draft = tempfile::Builder::new();
    draft.prefix(TEMPORARY);
    #[cfg(unix)]
    let mut file = draft.tempfile_in(folder_of(path))?;
    #[cfg(windows)]
    let access = access::Access::at(path)?;
    #[cfg(windows)]
    let mut file =
        draft.make_in(folder_of(path), |at| access::Access::create(at, access.as_ref()))?;
    file.write_all(data)?;
    #[cfg(unix)]
    file.as_file().set_permissions(std::os::unix::fs::PermissionsExt::from_mode(mode))?;
    #[cfg(windows)]
    let _ = mode;
    #[cfg(windows)]
    if let Some(access) = access {
        access.keep(file.as_file())?;
    }
    file.as_file().sync_all()?;
    Ok(file.into_temp_path())
}

/// The mode a new file at `path` takes. A link gives only the execute bit of what it leads to: a
/// value the new file holds must not take the mode of a readable file in the repo.
#[cfg(unix)]
fn replaced_mode(path: &Path) -> u32 {
    use std::os::unix::fs::PermissionsExt;
    match fs::symlink_metadata(path) {
        Ok(info) if info.is_file() => info.permissions().mode() & 0o777,
        Ok(info) if info.is_symlink() => match fs::metadata(path) {
            Ok(reached) if reached.is_file() => 0o600 | reached.permissions().mode() & 0o100,
            Ok(_) | Err(_) => 0o600,
        },
        Ok(_) | Err(_) => 0o600,
    }
}

#[cfg(windows)]
fn replaced_mode(_: &Path) -> u32 {
    0o600
}

enum Content {
    File(Vec<u8>),
    /// Nothing, or a dead link.
    Missing,
    Other,
}

impl Content {
    fn mark(&self) -> Option<String> {
        match self {
            Self::File(data) => Some(mark(Some(data))),
            Self::Missing => Some(mark(None)),
            Self::Other => None,
        }
    }
}

/// What a path leads to.
fn content(path: &Path) -> io::Result<Content> {
    let read = fs::metadata(path)
        .and_then(|info| if info.is_file() { fs::read(path).map(Some) } else { Ok(None) });
    match read {
        Ok(Some(data)) => Ok(Content::File(data)),
        Ok(None) => Ok(Content::Other),
        Err(error) if is_missing(&error) => Ok(Content::Missing),
        Err(error) => Err(error),
    }
}

/// Whether a path is a file itself, as each that aqt-rig writes is, and no link to one.
fn is_file(path: &Path) -> bool {
    fs::symlink_metadata(path).is_ok_and(|info| info.is_file())
}

fn holds(path: &Path, expected: Option<&[u8]>) -> io::Result<bool> {
    Ok(match content(path)? {
        Content::File(data) => expected == Some(data.as_slice()),
        Content::Missing => expected.is_none(),
        Content::Other => false,
    })
}

/// Stands before and after each step of a change, where a test has an app save its file or kills the run.
pub(crate) fn step() {
    #[cfg(test)]
    steps::pass();
}

/// Whether something is at `path`, a dead link included.
pub(crate) fn occupied(path: &Path) -> io::Result<bool> {
    unless_missing(fs::symlink_metadata(path)).map(|info| info.is_some())
}

/// Has `rename` move something to `wanted`, or to `wanted` with -2, -3 and so on added when that is
/// taken, and returns where it went.
pub(crate) fn free_path(
    wanted: &Path,
    rename: impl Fn(&Path) -> io::Result<()>,
) -> io::Result<PathBuf> {
    let mut to = wanted.to_path_buf();
    let mut n = 2;
    loop {
        match rename(&to) {
            Ok(()) => return Ok(to),
            Err(error) if error.kind() == ErrorKind::AlreadyExists => {
                to = with_suffix(wanted, &format!("-{n}"));
                n += 1;
            }
            Err(error) => return Err(error),
        }
    }
}

/// The path with something added to its last name.
pub fn with_suffix(path: &Path, suffix: &(impl AsRef<OsStr> + ?Sized)) -> PathBuf {
    let mut name = OsString::from(path);
    name.push(suffix);
    name.into()
}

fn folder_of(path: &Path) -> &Path {
    match path.parent() {
        Some(folder) if !folder.as_os_str().is_empty() => folder,
        Some(_) | None => Path::new("."),
    }
}

pub(crate) use system::move_aside;
pub use system::rename_new;

#[cfg(unix)]
mod system {
    use std::ffi::OsStr;
    use std::fs;
    use std::io::{self, ErrorKind};
    use std::path::Path;

    use rustix::fs::{CWD, RenameFlags, renameat_with};
    use rustix::io::Errno;
    use tempfile::TempPath;

    use super::{At, Change, Exchange, occupied, step, with_suffix};

    /// How much of the longest name a part takes.
    pub fn length(name: &OsStr) -> usize {
        name.len()
    }

    fn unsupported(error: Errno) -> bool {
        [Errno::INVAL, Errno::NOSYS, Errno::NOTSUP, Errno::OPNOTSUPP].contains(&error)
    }

    pub fn exchange(staged: TempPath, change: &Change<'_>, _: At) -> Exchange {
        let staged = match named_aside(staged, &change.suffix) {
            Ok(staged) => staged,
            // Some file systems take only shorter names. The swap goes on without the help.
            Err((staged, source)) if source.kind() == ErrorKind::InvalidFilename => staged,
            Err((staged, source)) => return Exchange::Failed { staged, source },
        };
        match rename_with(&staged, change.path, RenameFlags::EXCHANGE) {
            Ok(()) => Exchange::Displaced(staged),
            Err(error) if unsupported(error) => Exchange::Unsupported(staged),
            Err(error) => Exchange::Failed { staged, source: error.into() },
        }
    }

    /// Gives the version that is about to change places the name that what was at the path has from
    /// then on.
    fn named_aside(staged: TempPath, suffix: &OsStr) -> Result<TempPath, (TempPath, io::Error)> {
        if staged.as_os_str().as_encoded_bytes().ends_with(suffix.as_encoded_bytes()) {
            return Ok(staged);
        }
        let aside = with_suffix(&staged, suffix);
        let renamed = rename_new(&staged, &aside).and_then(|()| TempPath::try_from_path(aside));
        renamed.map_err(|source| (staged, source))
    }

    fn rename_with(from: &Path, to: &Path, flags: RenameFlags) -> Result<(), Errno> {
        #[cfg(test)]
        if super::tests::WITHOUT_FLAGS.get() {
            return Err(Errno::INVAL);
        }
        step();
        let renamed = renameat_with(CWD, from, CWD, to, flags);
        step();
        renamed
    }

    /// Renames a file, link or folder of aqt-rig's own to a path that holds nothing. Where the file
    /// system has no such step, a file an app saves at `from` meanwhile is lost: see [`move_aside`].
    pub fn rename_new(from: &Path, to: &Path) -> io::Result<()> {
        match rename_with(from, to, RenameFlags::NOREPLACE) {
            Err(error) if unsupported(error) => {}
            done => return Ok(done?),
        }
        match fs::hard_link(from, to) {
            Ok(()) => return fs::remove_file(from),
            Err(error) if error.kind() == ErrorKind::AlreadyExists => return Err(error),
            Err(_) => {}
        }
        rename_unchecked(from, to)
    }

    /// Renames what is at the owner's path `from`, whatever that is by now, to a path of aqt-rig's
    /// own that holds nothing.
    pub fn move_aside(from: &Path, to: &Path) -> io::Result<()> {
        match rename_with(from, to, RenameFlags::NOREPLACE) {
            Err(error) if unsupported(error) => rename_unchecked(from, to),
            done => Ok(done?),
        }
    }

    fn rename_unchecked(from: &Path, to: &Path) -> io::Result<()> {
        if occupied(to)? {
            return Err(ErrorKind::AlreadyExists.into());
        }
        fs::rename(from, to)
    }
}

#[cfg(windows)]
mod system {
    #![allow(unsafe_code)]

    use std::ffi::{OsStr, OsString};
    use std::io::{self, ErrorKind};
    use std::os::windows::ffi::OsStrExt;
    use std::path::{Path, PathBuf};

    use tempfile::TempPath;
    use windows_sys::Win32::Storage::FileSystem::MoveFileExW;

    use super::access::Access;
    use super::{At, Change, Exchange, step};
    use crate::check;

    /// How much of the longest name a part takes.
    pub fn length(name: &OsStr) -> usize {
        name.encode_wide().count()
    }

    /// Neither rename replaces anything, where ReplaceFile loses what an app saves between its own two.
    pub fn exchange(staged: TempPath, change: &Change<'_>, at: At) -> Exchange {
        let path = change.path;
        let displaced = match TempPath::try_from_path(aside_of(&staged, &change.suffix)) {
            Ok(displaced) => displaced,
            Err(source) => return Exchange::Failed { staged, source },
        };
        if let Err(source) = rename_new(path, &displaced) {
            return Exchange::Failed { staged, source };
        }
        // Someone may have closed the file since the staged version took over who may open it.
        let is_kept = match at {
            At::Replaced => Access::check_kept(&staged, &displaced),
            At::PutBack => Ok(()),
        };
        match is_kept.and_then(|()| rename_new(&staged, path)) {
            Ok(()) => Exchange::Displaced(displaced),
            Err(source) if rename_new(&displaced, path).is_ok() => {
                Exchange::Failed { staged, source }
            }
            Err(_) => Exchange::Overtaken { staged, displaced },
        }
    }

    /// A name beside `staged`, which may be one of these itself. Each has the one random part.
    fn aside_of(staged: &Path, suffix: &OsStr) -> PathBuf {
        let name = staged.file_name().unwrap_or_default().to_string_lossy();
        let random = name.split('.').nth(1).unwrap_or_default();
        let mut aside = OsString::from(format!(".{random}~"));
        aside.push(suffix);
        staged.with_file_name(aside)
    }

    /// Renames a file, link or folder to a path that holds nothing.
    pub fn rename_new(from: &Path, to: &Path) -> io::Result<()> {
        let (from, to) = (wide(from)?, wide(to)?);
        step();
        // SAFETY: both names end in a zero and outlive the call.
        let renamed = check(unsafe { MoveFileExW(from.as_ptr(), to.as_ptr(), 0) });
        step();
        renamed
    }

    pub fn move_aside(from: &Path, to: &Path) -> io::Result<()> {
        rename_new(from, to)
    }

    /// `path` as Windows takes it, ending in a zero, also when it is longer than 260 characters.
    pub fn wide(path: &Path) -> io::Result<Vec<u16>> {
        const LONGEST_FOLDER: usize = 248;
        let mut name: Vec<u16> = std::path::absolute(path)?.as_os_str().encode_wide().collect();
        if name.contains(&0) {
            return Err(ErrorKind::InvalidInput.into());
        }
        let starts =
            |prefix: &str| name.iter().copied().take(prefix.len()).eq(prefix.encode_utf16());
        if name.len() >= LONGEST_FOLDER && !starts(r"\\?\") && !starts(r"\\.\") {
            name = if starts(r"\\") {
                r"\\?\UNC".encode_utf16().chain(name.iter().copied().skip(1)).collect()
            } else {
                r"\\?\".encode_utf16().chain(name.iter().copied()).collect()
            };
        }
        name.push(0);
        Ok(name)
    }
}

#[cfg(all(test, unix))]
mod tests {
    #![allow(clippy::unwrap_used)]

    use std::cell::Cell;
    use std::fs;
    use std::sync::Barrier;
    use std::thread;
    use std::time::{Duration, Instant};

    use super::remove_checked;

    thread_local! {
        /// Makes this thread's renames those of a file system without an exchange.
        pub static WITHOUT_FLAGS: Cell<bool> = const { Cell::new(false) };
    }

    #[test]
    fn a_save_during_a_removal_survives_where_renames_take_no_flags() {
        WITHOUT_FLAGS.set(true);
        let home = tempfile::tempdir().unwrap();
        let (path, app_file) = (home.path().join("settings"), home.path().join("app"));
        for round in 0..3000u64 {
            fs::write(&path, "old").unwrap();
            fs::write(&app_file, "saved").unwrap();
            let barrier = Barrier::new(2);
            let removed = thread::scope(|scope| {
                scope.spawn(|| {
                    barrier.wait();
                    let began = Instant::now();
                    while began.elapsed() < Duration::from_nanos(round % 300 * 200) {
                        std::hint::spin_loop();
                    }
                    fs::rename(&app_file, &path).unwrap();
                });
                barrier.wait();
                remove_checked(&path, b"old")
            });
            let kept = fs::read_to_string(&path);
            assert!(kept.is_ok_and(|text| text == "saved"), "round {round}: {removed:?}");
        }
        assert_eq!(fs::read_dir(home.path()).unwrap().count(), 1, "a temporary file was left");
    }
}
