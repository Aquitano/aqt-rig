use std::collections::{BTreeSet, HashMap};
use std::fs;
use std::io::{self, ErrorKind};
use std::path::{Path, PathBuf};

use rig_native::links::{self, LinkError};
use rig_sync::{RepoPath, SKILL_FILE};

use crate::text::{clean, inside, suggest};

/// A path of a commit, as Git lists it.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct CommitFile {
    pub path: RepoPath,
    pub kind: EntryKind,
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub enum EntryKind {
    Folder,
    File,
    /// With the path the link holds.
    Link(Vec<u8>),
    /// A clone leaves an empty folder for it.
    Submodule,
}

/// How many links a path may go through, as operating systems bound it.
const MOST_LINKS: usize = 40;

/// What the checks see of a repo: the files on disk, or those of a commit beside a folder that
/// holds only what the build reads.
#[derive(Debug)]
pub struct Tree {
    root: PathBuf,
    /// The root with every link followed.
    real_root: PathBuf,
    commit: Option<HashMap<Vec<u8>, EntryKind>>,
}

/// What is at the path of a file that has to be a regular one.
pub(crate) enum Presence {
    Absent,
    File,
    Other,
}

impl Tree {
    pub fn on_disk(root: &Path) -> Self {
        let real_root = links::canonical(root).unwrap_or_else(|_| links::clean(root));
        Self { root: root.into(), real_root, commit: None }
    }

    /// The files a commit holds. Links in it lead where they lead in a clone.
    pub fn of_commit(root: &Path, files: Vec<CommitFile>) -> Self {
        let mut listed = HashMap::from([(b".".to_vec(), EntryKind::Folder)]);
        for CommitFile { path, kind } in files {
            let mut above = path.parent();
            while let Some(folder) = above {
                above = folder.parent();
                listed.entry(folder.as_bytes().into()).or_insert(EntryKind::Folder);
            }
            listed.insert(path.as_bytes().into(), kind);
        }
        Self { commit: Some(listed), ..Self::on_disk(root) }
    }

    pub fn root(&self) -> &Path {
        &self.root
    }

    /// A slash path of the repo on disk.
    pub(crate) fn local(&self, path: &str) -> PathBuf {
        local(&self.root, clean(path).as_bytes())
    }

    /// Whether a slash path stays in the repo with every link followed. One that cannot be followed to
    /// its end counts by where that stops, so what reads the path next says why it cannot.
    pub(crate) fn holds(&self, path: &str) -> bool {
        match links::canonical(&self.local(path)) {
            Ok(path) | Err(LinkError::Io { path, .. }) => links::within(&path, &self.real_root),
            Err(_) => false,
        }
    }

    pub(crate) fn exists(&self, path: &str) -> bool {
        match &self.commit {
            None => self.local(path).exists(),
            Some(listed) => resolve(listed, clean(path).as_bytes()).is_some(),
        }
    }

    /// The links of a commit that a path leads through, and where it ends.
    pub(crate) fn way_of(&self, path: &str) -> Vec<RepoPath> {
        let mut way = Vec::new();
        if let Some(listed) = &self.commit
            && let Some((end, _)) = follow(listed, clean(path).as_bytes(), &mut way)
        {
            way.push(end);
        }
        way.into_iter().map(RepoPath::new).collect()
    }

    pub(crate) fn is_folder(&self, path: &str) -> bool {
        self.is_folder_at(clean(path).as_bytes())
    }

    pub(crate) fn is_file(&self, path: &str) -> bool {
        self.is_file_at(clean(path).as_bytes())
    }

    fn is_folder_at(&self, path: &[u8]) -> bool {
        match &self.commit {
            None => local(&self.root, path).is_dir(),
            Some(listed) => {
                matches!(resolve(listed, path), Some((_, EntryKind::Folder | EntryKind::Submodule)))
            }
        }
    }

    fn is_file_at(&self, path: &[u8]) -> bool {
        match &self.commit {
            None => local(&self.root, path).is_file(),
            Some(listed) => matches!(resolve(listed, path), Some((_, EntryKind::File))),
        }
    }

    /// What is in a folder, sorted.
    fn names(&self, folder: &[u8]) -> io::Result<BTreeSet<Vec<u8>>> {
        let Some(listed) = &self.commit else {
            let entries = fs::read_dir(local(&self.root, folder))?;
            return entries.map(|entry| Ok(name_bytes(&entry?.file_name()))).collect();
        };
        let Some((folder, EntryKind::Folder)) = resolve(listed, folder) else {
            return Ok(BTreeSet::new());
        };
        let in_folder = |path: &&Vec<u8>| parent(path) == folder && path.as_slice() != b".";
        let names = listed.keys().filter(in_folder);
        Ok(names.map(|path| RepoPath::new(path.clone()).name().into()).collect())
    }

    /// Says that a path does not exist, and names a close one beside it.
    pub(crate) fn missing(&self, written: &str) -> String {
        let slashed = if cfg!(windows) { written.replace('\\', "/") } else { written.into() };
        format!("{written} does not exist{}", self.close_to(&slashed))
    }

    pub(crate) fn close_to(&self, path: &str) -> String {
        let trimmed = path.strip_suffix('/').unwrap_or(path);
        let folder = clean(trimmed.rsplit_once('/').map_or(".", |(folder, _)| folder));
        let beside: Vec<String> = self
            .names(folder.as_bytes())
            .unwrap_or_default()
            .iter()
            .map(|name| clean(&format!("{folder}/{}", String::from_utf8_lossy(name))))
            .collect();
        suggest(path, beside.iter().map(String::as_str))
    }

    /// The skills in a folder of skills, as paths from it: a folder that holds a SKILL.md, directly
    /// in it or in a group there. A folder that cannot be listed is an error, since its skills would
    /// count as deleted.
    pub fn skills(&self, folder: &str) -> io::Result<Vec<RepoPath>> {
        let folder = RepoPath::new(clean(folder));
        let is_skill =
            |path: &RepoPath| self.is_file_at(path.join(SKILL_FILE.as_bytes()).as_bytes());
        let mut skills = Vec::new();
        for name in self.names(folder.as_bytes())? {
            let path = folder.join(&name);
            let name = RepoPath::new(name);
            if is_skill(&path) {
                skills.push(name);
            } else if self.is_folder_at(path.as_bytes()) {
                let inner = self.names(path.as_bytes())?;
                skills.extend(
                    inner
                        .iter()
                        .filter(|inner| is_skill(&path.join(inner)))
                        .map(|inner| name.join(inner)),
                );
            }
        }
        Ok(skills)
    }

    pub(crate) fn presence(&self, path: &str) -> Presence {
        if let Some(listed) = &self.commit {
            return match listed.get(clean(path).as_bytes()) {
                None => Presence::Absent,
                Some(EntryKind::File) => Presence::File,
                Some(EntryKind::Folder | EntryKind::Link(_) | EntryKind::Submodule) => {
                    Presence::Other
                }
            };
        }
        match fs::symlink_metadata(self.local(path)) {
            Ok(found) if found.is_file() => Presence::File,
            Err(error) if error.kind() == ErrorKind::NotFound => Presence::Absent,
            Ok(_) | Err(_) => Presence::Other,
        }
    }
}

fn local(root: &Path, path: &[u8]) -> PathBuf {
    let inside = path.iter().position(|byte| *byte != b'/').map_or(&[][..], |start| &path[start..]);
    if inside.is_empty() || inside == b"." {
        root.into()
    } else {
        RepoPath::new(inside).local(root)
    }
}

fn parent(path: &[u8]) -> Vec<u8> {
    RepoPath::new(path).parent().map_or_else(|| b".".to_vec(), |folder| folder.as_bytes().into())
}

#[cfg(unix)]
fn name_bytes(name: &std::ffi::OsStr) -> Vec<u8> {
    std::os::unix::ffi::OsStrExt::as_bytes(name).into()
}

#[cfg(not(unix))]
fn name_bytes(name: &std::ffi::OsStr) -> Vec<u8> {
    name.to_string_lossy().into_owned().into_bytes()
}

/// Follows the links in a path one name at a time, as a checkout does, and gives the path and kind it
/// ends at. A link that leaves the repo leads nowhere.
fn resolve<'t>(
    listed: &'t HashMap<Vec<u8>, EntryKind>,
    path: &[u8],
) -> Option<(Vec<u8>, &'t EntryKind)> {
    follow(listed, path, &mut Vec::new())
}

fn follow<'t>(
    listed: &'t HashMap<Vec<u8>, EntryKind>,
    path: &[u8],
    links_passed: &mut Vec<Vec<u8>>,
) -> Option<(Vec<u8>, &'t EntryKind)> {
    let names =
        |path: &[u8]| path.split(|b| *b == b'/').rev().map(<[u8]>::to_vec).collect::<Vec<_>>();
    let mut rest = names(path);
    let mut at = b".".to_vec();
    let mut kind = &EntryKind::Folder;
    let mut links = 0;
    while let Some(name) = rest.pop() {
        if !matches!(kind, EntryKind::Folder | EntryKind::Submodule) {
            return None;
        }
        match name.as_slice() {
            b"" | b"." => continue,
            b".." if at == b"." => return None,
            b".." => {
                at = parent(&at);
                kind = &EntryKind::Folder;
                continue;
            }
            _ => {}
        }
        let next = if at == b"." { name } else { [at.as_slice(), b"/", &name].concat() };
        match listed.get(&next)? {
            EntryKind::Link(target) => {
                links += 1;
                if links > MOST_LINKS || target.is_empty() || target.starts_with(b"/") {
                    return None;
                }
                rest.extend(names(target));
                links_passed.push(next);
            }
            found @ (EntryKind::Folder | EntryKind::File | EntryKind::Submodule) => {
                (at, kind) = (next, found);
            }
        }
    }
    Some((at, kind))
}

/// Whether a clean slash path names something inside the repo without looking at links.
pub(crate) fn is_local(path: &str) -> bool {
    path != ".."
        && !inside(path, "..")
        && Path::new(path).components().all(|part| matches!(part, std::path::Component::Normal(_)))
}
