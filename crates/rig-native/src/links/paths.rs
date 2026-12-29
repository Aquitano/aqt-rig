//! Paths and the links on their way. A path stays as the system gives it, so a name that is not
//! valid text is never confused with another.

use std::collections::VecDeque;
use std::ffi::{OsStr, OsString};
use std::fs::{self, Metadata};
use std::io;
use std::path::{Component, Path, PathBuf, Prefix};

use super::LinkError;
use crate::atomic::make_folder;
use crate::{is_missing, unless_missing};

/// Whether a path is a symbolic link or, on Windows, a junction.
pub fn is_link(info: &Metadata) -> bool {
    info.file_type().is_symlink()
}

/// `path` without `.`, doubled separators and the names a `..` takes back.
pub fn clean(path: &Path) -> PathBuf {
    let mut out = PathBuf::new();
    for part in path.components() {
        match part {
            Component::CurDir => {}
            Component::ParentDir => match out.components().next_back() {
                Some(Component::Normal(_)) => {
                    out.pop();
                }
                Some(Component::RootDir | Component::Prefix(_)) => {}
                Some(Component::CurDir | Component::ParentDir) | None => out.push(".."),
            },
            Component::Prefix(_) | Component::RootDir | Component::Normal(_) => out.push(part),
        }
    }
    if out.as_os_str().is_empty() { PathBuf::from(".") } else { out }
}

/// Where the link at `path` points, as an absolute path with the links in its folder followed, or
/// `None` when `path` is no link. A target this account cannot follow stays as written.
pub fn target(path: &Path) -> Result<Option<PathBuf>, LinkError> {
    let failed = LinkError::io("read the link", path);
    let info = unless_missing(fs::symlink_metadata(path)).map_err(&failed)?;
    if !info.is_some_and(|info| is_link(&info)) {
        return Ok(None);
    }
    let written = fs::read_link(path).map_err(failed)?;
    let mut target = without_verbatim(&written).unwrap_or(written);
    if !target.is_absolute() {
        target = read_from(&parent(&clean(path)))?.join(target);
    }
    Ok(Some(located(&target).unwrap_or(target)))
}

/// `path` with every link on its way followed, up to the first name that does not exist. The rest
/// stays as written.
pub fn canonical(path: &Path) -> Result<PathBuf, LinkError> {
    let walk = follow(path)?;
    // A link in a loop, or a junction to a drive that is gone, leads nowhere and stays as written.
    let mut at = resolve(&walk.at).unwrap_or(walk.at);
    at.extend(walk.rest);
    Ok(clean(&at))
}

/// `path` with the links in its folder followed and its last name kept, as [`target`] gives it.
pub fn located(path: &Path) -> Result<PathBuf, LinkError> {
    let folder = canonical(&clean(&parent(path)))?;
    Ok(match path.components().next_back() {
        Some(name @ (Component::Normal(_) | Component::ParentDir)) => clean(&folder.join(name)),
        Some(Component::Prefix(_) | Component::RootDir | Component::CurDir) | None => folder,
    })
}

/// The path of what an existing path leads to, with every link followed.
pub fn resolve(path: &Path) -> io::Result<PathBuf> {
    let resolved = fs::canonicalize(path)?;
    Ok(without_verbatim(&resolved).unwrap_or(resolved))
}

/// Whether two paths are spelled the same, ignoring case where the file system does.
pub fn same_path(a: &Path, b: &Path) -> bool {
    let ignore_case = cfg!(any(windows, target_os = "macos"));
    matches!(relative(a, b, ignore_case), Some(rest) if rest.as_os_str() == ".")
}

/// Whether both paths lead to one file or folder that exists.
pub fn same_place(a: &Path, b: &Path) -> bool {
    matches!((resolve(a), resolve(b)), (Ok(a), Ok(b)) if same_path(&a, &b))
}

/// Whether both paths are one entry of a folder, maybe under two spellings. A link is not what it leads
/// to, and names that differ only in case are two entries where the volume tells them apart. It fails
/// when only the folder could tell and cannot be listed.
pub fn same_entry(a: &Path, b: &Path) -> io::Result<bool> {
    Ok(same_place(a, b) && is_one_entry(a, b)?)
}

fn is_one_entry(a: &Path, b: &Path) -> io::Result<bool> {
    let is_one = |a: &Path, b: &Path, follow| matches!((identity(a, follow), identity(b, follow)), (Ok(Some(a)), Ok(Some(b))) if a == b);
    let (folder, other) = (parent(a), parent(b));
    if !(is_one(a, b, false) && is_one(&folder, &other, true)) {
        return Ok(false);
    }
    // A file with one hard link has one name, so the folder needs no look.
    let (a_name, b_name) = (a.file_name(), b.file_name());
    Ok(a_name == b_name || system::hard_links(a)? == 1 || !lists_both(&folder, a_name, b_name)?)
}

/// Whether a folder lists two names, as it does for two hard links to one file. It lists another
/// spelling of a name only once.
fn lists_both(folder: &Path, a: Option<&OsStr>, b: Option<&OsStr>) -> io::Result<bool> {
    let (mut has_a, mut has_b) = (false, false);
    for entry in fs::read_dir(folder)? {
        let name = entry?.file_name();
        has_a |= Some(name.as_os_str()) == a;
        has_b |= Some(name.as_os_str()) == b;
    }
    Ok(has_a && has_b)
}

/// The first part of `path`, a slash path in `root`, that is there and neither a folder nor a file of
/// its own, such as a link that could lead out of `root`.
pub fn link_on_the_way(root: &Path, path: &str) -> Option<String> {
    let ends = path.match_indices('/').map(|(at, _)| at).chain([path.len()]);
    let mut parts = ends.filter_map(|end| path.get(..end));
    parts
        .find(|part| {
            let found = root.join(part).symlink_metadata();
            found.is_ok_and(|found| !found.is_dir() && !found.is_file())
        })
        .map(str::to_owned)
}

/// Whether `path` is `folder` or inside it, as both are spelled.
pub fn within(path: &Path, folder: &Path) -> bool {
    inside(folder, path).is_some()
}

/// Whether `path` lies in `home`, as written or with the links on the way to both followed. The last
/// name of `path` is not followed, since a record's path is often a link itself.
pub fn in_home(path: &Path, home: &Path) -> Result<bool, LinkError> {
    let (path, home) = (clean(path), clean(home));
    Ok(below_home(&path, &home)? || below_home(&located(&path)?, &canonical(&home)?)?)
}

/// Compares names exactly. Where names ignore case, a folder spelled in another case counts when it
/// is `home` itself on disk, since a volume can tell case apart all the same.
fn below_home(path: &Path, home: &Path) -> Result<bool, LinkError> {
    if path.starts_with(home) {
        return Ok(true);
    }
    let ignores_case = cfg!(any(windows, target_os = "macos"));
    let below = relative(home, path, true).is_some_and(|rest| !rest.starts_with(".."));
    if !ignores_case || !below {
        return Ok(false);
    }
    let depth = home.components().count();
    let above: PathBuf = path.components().take(depth).collect();
    // A link spelled like home in another case is not home.
    let follow = path.components().count() > depth;
    let found = if follow { reached(&above) } else { identity(&above, false) }?;
    Ok(found.is_some() && found == identity(home, true)?)
}

/// Whether the folder `path` is made in lies in `repo`, or `path` is the repo or a folder that holds
/// it. Folders are compared as files, so case and the links on the way do not matter.
pub fn in_repo(path: &Path, repo: &Path) -> Result<bool, LinkError> {
    let Some(repo_itself) = identity(repo, true)? else { return Ok(false) };
    if look_at(path)?.is_some_and(|info| info.is_dir()) {
        let folder = identity(path, false)?;
        for above in canonical(repo)?.ancestors() {
            if identity(above, true)? == folder {
                return Ok(true);
            }
        }
    }
    for above in follow(&parent(&absolute(path)?))?.at.ancestors() {
        if reached(above)?.as_ref() == Some(&repo_itself) {
            return Ok(true);
        }
    }
    Ok(false)
}

/// Refuses a path below `from` when a folder between the two is a link. The link is named as seen
/// from `home`.
pub fn on_the_way(path: &Path, from: &Path, home: &Path) -> Result<(), LinkError> {
    if !within(path, from) {
        return Ok(());
    }
    let above = clean(&parent(path));
    for folder in above.ancestors().take_while(|folder| !same_path(folder, from)) {
        if look_at(folder)?.is_some_and(|info| is_link(&info)) {
            return Err(LinkError::OnTheWay(display(folder, home)));
        }
    }
    Ok(())
}

/// Refuses a path aqt-rig may not act on: one in the repo, or one behind a link below `from`.
pub fn reach(path: &Path, from: &Path, home: &Path, repo: &Path) -> Result<(), LinkError> {
    if in_repo(path, repo)? { Err(LinkError::InRepo) } else { on_the_way(path, from, home) }
}

/// A path as people read it: `~/.claude/skills/alpha`. Only this may lose bytes of a name.
pub fn display(path: &Path, home: &Path) -> String {
    match inside(home, path) {
        Some(rest) => {
            let names: Vec<_> = rest.iter().map(OsStr::to_string_lossy).collect();
            format!("~/{}", names.join("/"))
        }
        None => path.to_string_lossy().into_owned(),
    }
}

/// Makes `path` a link to the absolute path `source`, and the folder it is in. On Windows a link to a
/// folder is a junction, which needs no privilege. Any other link is relative to its own folder.
pub fn make(path: &Path, source: &Path) -> Result<(), LinkError> {
    let path = clean(path);
    let folder = parent(&path);
    make_folder(&folder).map_err(LinkError::io("create", &folder))?;
    let at = match path.file_name() {
        Some(name) => read_from(&folder)?.join(name),
        None => path,
    };
    if fs::metadata(source).is_ok_and(|info| info.is_dir()) {
        return system::link_folder(&at, source);
    }
    system::link_file(&at, &link_text(&at, source))
}

fn link_text(at: &Path, source: &Path) -> PathBuf {
    relative(&parent(at), source, cfg!(windows)).unwrap_or_else(|| source.into())
}

/// What is at `path`, a link itself and not what it leads to, or `None` for nothing.
pub(super) fn look_at(path: &Path) -> Result<Option<Metadata>, LinkError> {
    unless_missing(fs::symlink_metadata(path)).map_err(LinkError::io("look at", path))
}

pub(super) use system::{linkable, remove_link};

/// Tells one file from another for as long as both exist.
#[derive(Clone, Debug, PartialEq, Eq)]
pub(super) struct Identity(u64, u64);

/// The identity of what is at `path`, or of what it leads to, or `None` for nothing.
pub(super) fn identity(path: &Path, follow: bool) -> Result<Option<Identity>, LinkError> {
    unless_missing(system::identity(path, follow)).map_err(LinkError::io("look at", path))
}

/// What tells the folder at `path` from every other one: the volume it is on and its number there.
#[cfg(windows)]
pub fn folder_id(path: &Path) -> io::Result<(u64, u64)> {
    system::identity(path, true).map(|Identity(volume, index)| (volume, index))
}

/// The identity of what `path` leads to, or `None` when it leads to nothing, also because it is a
/// link that nothing can be opened or made through, such as one that leads to itself.
fn reached(path: &Path) -> Result<Option<Identity>, LinkError> {
    match system::identity(path, true) {
        Ok(identity) => Ok(Some(identity)),
        Err(error) if is_missing(&error) || system::leads_nowhere(&error) => Ok(None),
        Err(error) => Err(LinkError::io("look at", path)(error)),
    }
}

/// `path` as seen from `folder`, when it is that folder or inside it.
pub(super) fn inside(folder: &Path, path: &Path) -> Option<PathBuf> {
    relative(folder, path, cfg!(windows)).filter(|rest| !rest.starts_with(".."))
}

pub(super) fn parent(path: &Path) -> PathBuf {
    match path.parent() {
        Some(folder) if folder.as_os_str().is_empty() => ".".into(),
        Some(folder) => folder.into(),
        None => path.into(),
    }
}

/// The path that leads from `from` to `to`, as both are spelled.
fn relative(from: &Path, to: &Path, ignore_case: bool) -> Option<PathBuf> {
    let (from, to) = (clean(from), clean(to));
    let mut left = from.components().filter(|part| *part != Component::CurDir).peekable();
    let mut right = to.components().filter(|part| *part != Component::CurDir).peekable();
    while let (Some(a), Some(b)) = (left.peek(), right.peek()) {
        if !same_name(a.as_os_str(), b.as_os_str(), ignore_case) {
            break;
        }
        left.next();
        right.next();
    }
    let mut out = PathBuf::new();
    for part in left {
        match part {
            Component::Normal(_) => out.push(".."),
            Component::Prefix(_)
            | Component::RootDir
            | Component::CurDir
            | Component::ParentDir => {
                return None;
            }
        }
    }
    for part in right {
        match part {
            Component::Normal(_) | Component::ParentDir => out.push(part),
            Component::Prefix(_) | Component::RootDir | Component::CurDir => return None,
        }
    }
    Some(if out.as_os_str().is_empty() { ".".into() } else { out })
}

fn same_name(a: &OsStr, b: &OsStr, ignore_case: bool) -> bool {
    a == b
        || ignore_case
            && matches!((a.to_str(), b.to_str()), (Some(a), Some(b)) if a.to_lowercase() == b.to_lowercase())
}

fn absolute(path: &Path) -> Result<PathBuf, LinkError> {
    if path.is_absolute() {
        return Ok(path.into());
    }
    let here =
        std::env::current_dir().map_err(LinkError::io("find the current folder for", path))?;
    Ok(here.join(path))
}

/// The folder a relative link in `folder` is read from. Windows keeps the junctions on the way there.
fn read_from(folder: &Path) -> Result<PathBuf, LinkError> {
    let walk = follow(folder)?;
    if walk.rest.is_empty() { Ok(walk.reached) } else { Ok(clean(&absolute(folder)?)) }
}

struct Walk {
    /// What was reached, with every link followed.
    at: PathBuf,
    /// The same folder as the system reaches it to read a relative link there.
    reached: PathBuf,
    /// The names left at the first one that does not exist.
    rest: VecDeque<OsString>,
}

/// Follows each link where it meets one and applies `..` after it, as the system does. Cleaning the
/// path first would apply `..` to the link's own name.
fn follow(path: &Path) -> Result<Walk, LinkError> {
    const MOST_LINKS: usize = 64;
    let (root, rest) = split(&absolute(path)?);
    let mut walk = Walk { at: root.clone(), reached: root, rest };
    let mut links = 0;
    while let Some(name) = walk.rest.pop_front() {
        if name == ".." {
            walk.at.pop();
            walk.reached.pop();
            continue;
        }
        let next = walk.at.join(&name);
        let Some(info) = look_at(&next)? else {
            walk.rest.push_front(name);
            return Ok(walk);
        };
        if !is_link(&info) {
            walk.at = next;
            walk.reached.push(name);
            continue;
        }
        let (junction, text) = system::is_junction(&next)
            .and_then(|junction| Ok((junction, without_verbatim(&fs::read_link(&next)?))))
            .map_err(LinkError::io("read the link", &next))?;
        let Some(text) = text.filter(|_| !junction) else {
            let Ok(resolved) = resolve(&next) else {
                walk.at = next;
                return Ok(walk);
            };
            if junction {
                walk.reached.push(name);
            } else {
                walk.reached.clone_from(&resolved);
            }
            walk.at = resolved;
            continue;
        };
        if links == MOST_LINKS {
            walk.at = next;
            return Ok(walk);
        }
        links += 1;
        let (root, mut names) = split(&walk.reached.join(text));
        names.append(&mut walk.rest);
        walk = Walk { at: root.clone(), reached: root, rest: names };
    }
    Ok(walk)
}

fn split(path: &Path) -> (PathBuf, VecDeque<OsString>) {
    let mut root = PathBuf::new();
    let mut names = VecDeque::new();
    for part in path.components() {
        match part {
            Component::Prefix(_) | Component::RootDir => root.push(part),
            Component::CurDir => {}
            Component::ParentDir | Component::Normal(_) => names.push_back(part.as_os_str().into()),
        }
    }
    (root, names)
}

/// A Windows path without `\\?\`, or `None` for one that only that form can spell, such as a volume
/// without a drive letter. Any other path is returned as it is.
fn without_verbatim(path: &Path) -> Option<PathBuf> {
    let mut parts = path.components();
    let Some(Component::Prefix(prefix)) = parts.next() else { return Some(path.into()) };
    let mut root = match prefix.kind() {
        Prefix::VerbatimDisk(letter) => OsString::from(format!("{}:", char::from(letter))),
        Prefix::VerbatimUNC(server, share) => {
            let mut root = OsString::from(r"\\");
            root.push(server);
            root.push(r"\");
            root.push(share);
            root
        }
        Prefix::Verbatim(_) | Prefix::DeviceNS(_) => return None,
        Prefix::UNC(..) | Prefix::Disk(_) => return Some(path.into()),
    };
    root.push(r"\");
    let mut out = PathBuf::from(root);
    out.extend(parts.filter(|part| *part != Component::RootDir));
    Some(out)
}

#[cfg(unix)]
mod system {
    use std::fs;
    use std::io;
    use std::os::unix::fs::{MetadataExt, symlink};
    use std::path::Path;

    use super::{Identity, LinkError, link_text};

    pub fn link_file(at: &Path, text: &Path) -> Result<(), LinkError> {
        symlink(text, at).map_err(LinkError::io("make the link", at))
    }

    pub fn link_folder(at: &Path, source: &Path) -> Result<(), LinkError> {
        link_file(at, &link_text(at, source))
    }

    pub fn linkable(_: &Path) -> Result<(), LinkError> {
        Ok(())
    }

    pub fn remove_link(path: &Path) -> io::Result<()> {
        fs::remove_file(path)
    }

    #[allow(clippy::unnecessary_wraps, reason = "Windows has to ask, and that can fail")]
    pub fn is_junction(_: &Path) -> io::Result<bool> {
        Ok(false)
    }

    pub fn leads_nowhere(error: &io::Error) -> bool {
        error.raw_os_error() == Some(rustix::io::Errno::LOOP.raw_os_error())
    }

    pub fn identity(path: &Path, follow: bool) -> io::Result<Identity> {
        let info = if follow { fs::metadata(path) } else { fs::symlink_metadata(path) }?;
        Ok(Identity(info.dev(), info.ino()))
    }

    pub fn hard_links(path: &Path) -> io::Result<u64> {
        Ok(fs::symlink_metadata(path)?.nlink())
    }
}

#[cfg(windows)]
mod system {
    #![allow(unsafe_code)]

    use std::fs::{self, File, OpenOptions};
    use std::io;
    use std::os::windows::ffi::OsStrExt;
    use std::os::windows::fs::{MetadataExt, OpenOptionsExt, symlink_file};
    use std::os::windows::io::AsRawHandle;
    use std::path::{Component, Path, Prefix};
    use std::ptr::{from_mut, null_mut};

    use windows_sys::Win32::Foundation::{
        ERROR_BAD_PATHNAME, ERROR_CANT_ACCESS_FILE, ERROR_CANT_RESOLVE_FILENAME,
        ERROR_INVALID_NAME, ERROR_INVALID_REPARSE_DATA, ERROR_PRIVILEGE_NOT_HELD, GENERIC_WRITE,
    };
    use windows_sys::Win32::Storage::FileSystem::{
        BY_HANDLE_FILE_INFORMATION, FILE_ATTRIBUTE_DIRECTORY, FILE_ATTRIBUTE_TAG_INFO,
        FILE_FLAG_BACKUP_SEMANTICS, FILE_FLAG_OPEN_REPARSE_POINT, FileAttributeTagInfo,
        GetDriveTypeW, GetFileInformationByHandle, GetFileInformationByHandleEx,
        MAXIMUM_REPARSE_DATA_BUFFER_SIZE,
    };
    use windows_sys::Win32::System::IO::DeviceIoControl;
    use windows_sys::Win32::System::Ioctl::FSCTL_SET_REPARSE_POINT;
    use windows_sys::Win32::System::SystemServices::IO_REPARSE_TAG_MOUNT_POINT;

    use super::{Identity, LinkError, canonical};
    use crate::check;

    pub fn link_file(at: &Path, text: &Path) -> Result<(), LinkError> {
        symlink_file(text, at).map_err(|error| {
            if error.raw_os_error() == Some(ERROR_PRIVILEGE_NOT_HELD as i32) {
                LinkError::NoFileLinks(at.into())
            } else {
                LinkError::io("make the link", at)(error)
            }
        })
    }

    pub fn link_folder(at: &Path, source: &Path) -> Result<(), LinkError> {
        if on_network(source)? {
            return Err(LinkError::NetworkFolder);
        }
        fs::create_dir(at).map_err(LinkError::io("make the junction", at))?;
        let made = point_to(at, source);
        if made.is_err() {
            // The folder is empty, and the failure to make the junction is the one to report.
            let _ = fs::remove_dir(at);
        }
        made
    }

    /// Turns the empty folder at `at` into a junction to `source`.
    fn point_to(at: &Path, source: &Path) -> Result<(), LinkError> {
        let failed = LinkError::io("make the junction", at);
        let shown: Vec<u16> = source.as_os_str().encode_wide().collect();
        let opened: Vec<u16> = r"\??\".encode_utf16().chain(shown.iter().copied()).collect();
        let sizes = || {
            let bytes = |units: usize| u16::try_from(units * 2).ok();
            let names = bytes(opened.len() + 1 + shown.len() + 1)?;
            let total = usize::from(names) + 16;
            if total > MAXIMUM_REPARSE_DATA_BUFFER_SIZE as usize {
                return None;
            }
            let after = bytes(opened.len() + 1)?;
            Some([names.checked_add(8)?, 0, 0, bytes(opened.len())?, after, bytes(shown.len())?])
        };
        let Some(sizes) = sizes() else { return Err(LinkError::TooLong(source.into())) };
        let mut buffer = IO_REPARSE_TAG_MOUNT_POINT.to_le_bytes().to_vec();
        let units = sizes.into_iter().chain(opened).chain([0]).chain(shown).chain([0]);
        buffer.extend(units.flat_map(u16::to_le_bytes));
        let folder = OpenOptions::new()
            .access_mode(GENERIC_WRITE)
            .share_mode(0)
            .custom_flags(FILE_FLAG_OPEN_REPARSE_POINT | FILE_FLAG_BACKUP_SEMANTICS)
            .open(at)
            .map_err(&failed)?;
        let mut returned = 0;
        // SAFETY: the handle is open, and the buffer holds as many bytes as its length says. Its
        // length fits, since it is at most MAXIMUM_REPARSE_DATA_BUFFER_SIZE.
        let done = unsafe {
            DeviceIoControl(
                folder.as_raw_handle(),
                FSCTL_SET_REPARSE_POINT,
                buffer.as_ptr().cast(),
                buffer.len() as u32,
                null_mut(),
                0,
                &mut returned,
                null_mut(),
            )
        };
        if done == 0 { Err(failed(io::Error::last_os_error())) } else { Ok(()) }
    }

    /// Refuses a folder on a network drive: Windows makes a junction to one, but nothing opens it.
    pub fn linkable(source: &Path) -> Result<(), LinkError> {
        if on_network(source)? && fs::metadata(source).is_ok_and(|info| info.is_dir()) {
            return Err(LinkError::NetworkFolder);
        }
        Ok(())
    }

    fn on_network(path: &Path) -> Result<bool, LinkError> {
        Ok(network_volume(path) || network_volume(&canonical(path)?))
    }

    fn network_volume(path: &Path) -> bool {
        const DRIVE_REMOTE: u32 = 4;
        let Some(Component::Prefix(prefix)) = path.components().next() else { return false };
        match prefix.kind() {
            Prefix::UNC(..) | Prefix::VerbatimUNC(..) => true,
            Prefix::Disk(letter) | Prefix::VerbatimDisk(letter) => {
                let root = [u16::from(letter), u16::from(b':'), u16::from(b'\\'), 0];
                // SAFETY: the name ends in a zero and outlives the call.
                unsafe { GetDriveTypeW(root.as_ptr()) == DRIVE_REMOTE }
            }
            Prefix::Verbatim(_) | Prefix::DeviceNS(_) => false,
        }
    }

    pub fn remove_link(path: &Path) -> io::Result<()> {
        if fs::symlink_metadata(path)?.file_attributes() & FILE_ATTRIBUTE_DIRECTORY == 0 {
            fs::remove_file(path)
        } else {
            fs::remove_dir(path)
        }
    }

    pub fn is_junction(path: &Path) -> io::Result<bool> {
        let link = open(path, false)?;
        let mut info = FILE_ATTRIBUTE_TAG_INFO::default();
        // SAFETY: the handle is open, and info is of the kind asked for and as large as given.
        check(unsafe {
            GetFileInformationByHandleEx(
                link.as_raw_handle(),
                FileAttributeTagInfo,
                from_mut(&mut info).cast(),
                size_of::<FILE_ATTRIBUTE_TAG_INFO>() as u32,
            )
        })?;
        Ok(info.ReparseTag == IO_REPARSE_TAG_MOUNT_POINT)
    }

    /// Not those that another program or a missing right causes for a while.
    pub fn leads_nowhere(error: &io::Error) -> bool {
        const CODES: [u32; 5] = [
            ERROR_CANT_RESOLVE_FILENAME,
            ERROR_CANT_ACCESS_FILE,
            ERROR_INVALID_REPARSE_DATA,
            ERROR_INVALID_NAME,
            ERROR_BAD_PATHNAME,
        ];
        error.raw_os_error().is_some_and(|code| CODES.contains(&code.cast_unsigned()))
    }

    pub fn identity(path: &Path, follow: bool) -> io::Result<Identity> {
        let info = information(path, follow)?;
        let index = u64::from(info.nFileIndexHigh) << 32 | u64::from(info.nFileIndexLow);
        Ok(Identity(info.dwVolumeSerialNumber.into(), index))
    }

    pub fn hard_links(path: &Path) -> io::Result<u64> {
        Ok(information(path, false)?.nNumberOfLinks.into())
    }

    fn information(path: &Path, follow: bool) -> io::Result<BY_HANDLE_FILE_INFORMATION> {
        let file = open(path, follow)?;
        let mut info = BY_HANDLE_FILE_INFORMATION::default();
        // SAFETY: the handle is open, and info is a struct of this function to fill.
        check(unsafe { GetFileInformationByHandle(file.as_raw_handle(), &mut info) })?;
        Ok(info)
    }

    fn open(path: &Path, follow: bool) -> io::Result<File> {
        let link = if follow { 0 } else { FILE_FLAG_OPEN_REPARSE_POINT };
        OpenOptions::new().access_mode(0).custom_flags(FILE_FLAG_BACKUP_SEMANTICS | link).open(path)
    }
}

#[cfg(test)]
mod tests {
    #![allow(clippy::unwrap_used)]

    use super::*;

    #[test]
    fn a_link_that_leads_to_itself_reaches_nothing() {
        let folder = tempfile::tempdir().unwrap();
        let link = folder.path().join("link");
        system::link_file(&link, Path::new("link")).unwrap();
        assert_eq!(reached(&link).unwrap(), None);
        assert!(identity(&link, false).unwrap().is_some());
    }

    #[cfg(unix)]
    #[test]
    fn two_names_of_one_file_are_not_taken_for_one_when_their_folder_cannot_be_listed() {
        use std::os::unix::fs::PermissionsExt;

        let folder = tempfile::tempdir().unwrap();
        let (a, b) = (folder.path().join("one"), folder.path().join("two"));
        fs::write(&a, "").unwrap();
        fs::hard_link(&a, &b).unwrap();
        assert!(!is_one_entry(&a, &b).unwrap());

        let allow = |mode| fs::set_permissions(folder.path(), fs::Permissions::from_mode(mode));
        allow(0o300).unwrap();
        // Root lists it all the same.
        let is_hidden = fs::read_dir(folder.path()).is_err();
        let answers = (is_one_entry(&a, &b), is_one_entry(&a, &a));
        allow(0o700).unwrap();
        assert_eq!(answers.0.is_err(), is_hidden);
        assert!(answers.1.unwrap());
    }

    #[test]
    fn another_spelling_of_a_file_is_the_same_entry_where_names_ignore_case() {
        let folder = tempfile::tempdir().unwrap();
        let (a, b) = (folder.path().join("Settings"), folder.path().join("settings"));
        fs::write(&a, "").unwrap();
        if b.exists() {
            assert!(same_entry(&a, &b).unwrap());
            fs::hard_link(&a, folder.path().join("other")).unwrap();
            assert!(same_entry(&a, &b).unwrap());
        }
    }
}
