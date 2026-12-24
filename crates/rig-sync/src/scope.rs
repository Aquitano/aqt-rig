use std::collections::{BTreeMap, BTreeSet};
use std::ffi::OsStr;
use std::path::{Path, PathBuf};
use std::time::{Duration, SystemTime};
use std::{fs, io};

use serde::Deserialize;

use crate::path::RepoPath;
use crate::report::{Waiting, Why};
use crate::source::{LocalChange, TreeFile};

/// The file that makes a folder a skill.
pub const SKILL_FILE: &str = "SKILL.md";
/// The list of skills copied from other repos, which sync never commits.
pub const MANIFEST: &str = "common/agents/upstream-skills.json";

/// How long a skill or a marked file stays unchanged before sync commits it.
const QUIET: Duration = Duration::from_mins(10);

#[derive(Debug, thiserror::Error)]
pub enum ScopeError {
    #[error("{path}: {source}")]
    Unreadable { path: PathBuf, source: io::Error },
    #[error(
        "{0}: is a file, where an m.skills call names a folder of skills; aqt-rig validate names the call"
    )]
    NotAFolder(RepoPath),
    #[error("{MANIFEST}: {0}")]
    Manifest(serde_json::Error),
}

fn unreadable(path: &Path) -> impl FnOnce(io::Error) -> ScopeError {
    move |source| ScopeError::Unreadable { path: path.into(), source }
}

/// Which files of the repo sync may commit and publish by itself: own skills, and files a link
/// marks with `sync: true`. Everything else is config.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct Scope {
    pub folders: Vec<RepoPath>,
    pub marks: Vec<RepoPath>,
    pub skills: BTreeSet<RepoPath>,
    pub copied: BTreeSet<Vec<u8>>,
}

impl Scope {
    /// Reads the skills in the checkout. A folder that cannot be listed is an error, since a skill
    /// that is not seen would count as config, or as deleted.
    pub fn read(
        root: &Path,
        folders: Vec<RepoPath>,
        marks: Vec<RepoPath>,
    ) -> Result<Self, ScopeError> {
        let mut scope = Self { folders, marks, ..Self::default() };
        // The build refuses a mark that overlaps a folder of skills.
        scope.marks.retain(|mark| {
            !scope.folders.iter().any(|dir| mark.is_or_is_in(dir) || dir.is_or_is_in(mark))
        });
        let manifest = root.join(MANIFEST);
        match fs::read(&manifest) {
            Ok(data) => scope.add_copied(&data)?,
            Err(error) if absent(&error) => {}
            Err(error) => return Err(unreadable(&manifest)(error)),
        }
        for folder in &scope.folders {
            let path = folder.local(root);
            match fs::metadata(&path) {
                Ok(found) if found.is_dir() => skills_in(root, folder, 2, &mut scope.skills)?,
                Ok(_) => return Err(ScopeError::NotAFolder(folder.clone())),
                Err(error) if error.kind() == io::ErrorKind::NotFound => {}
                Err(error) => return Err(unreadable(&path)(error)),
            }
        }
        Ok(scope)
    }

    pub(crate) fn add_copied(&mut self, manifest: &[u8]) -> Result<(), ScopeError> {
        #[derive(Deserialize)]
        struct Manifest {
            #[serde(default)]
            sources: Vec<Source>,
        }
        #[derive(Deserialize)]
        struct Source {
            #[serde(default)]
            skills: BTreeMap<String, String>,
        }
        let manifest: Manifest = serde_json::from_slice(manifest).map_err(ScopeError::Manifest)?;
        self.copied.extend(
            manifest.sources.into_iter().flat_map(|s| s.skills.into_keys()).map(String::into_bytes),
        );
        Ok(())
    }

    /// Adds the skills of a revision, so one that was deleted since still counts as a skill.
    pub fn add_skills_of(&mut self, files: &[TreeFile]) {
        self.skills.extend(skill_folders(files, &self.folders));
    }

    /// The skill a path is in: the deepest one, so a skill that became a group does not take in
    /// the skills in it. A file directly in a group is in none.
    pub fn skill_of(&self, path: &RepoPath) -> Option<&RepoPath> {
        self.folders
            .iter()
            .flat_map(|dir| two_levels(path, dir))
            .filter_map(|folder| self.skills.get(&folder))
            .max_by_key(|folder| folder.as_bytes().len())
    }

    pub fn mark_of(&self, path: &RepoPath) -> Option<&RepoPath> {
        self.marks.iter().find(|mark| path.is_or_is_in(mark))
    }

    /// Whether sync may publish a change to this path.
    pub fn owns(&self, path: &RepoPath) -> bool {
        match self.skill_of(path) {
            Some(skill) => !self.copied.contains(skill.name()),
            None => self.mark_of(path).is_some(),
        }
    }
}

/// The folders of `path` directly in `dir` and one below that.
fn two_levels(path: &RepoPath, dir: &RepoPath) -> Vec<RepoPath> {
    let Some(rest) = path.below(dir) else { return Vec::new() };
    let mut folders = Vec::new();
    let mut names = rest.split(|b| *b == b'/').peekable();
    let mut folder = dir.clone();
    while let Some(name) = names.next()
        && names.peek().is_some()
        && folders.len() < 2
    {
        folder = folder.join(name);
        folders.push(folder.clone());
    }
    folders
}

/// The skill folders among the files of a revision: directly in one of `dirs`, or in a group there.
pub(crate) fn skill_folders(files: &[TreeFile], dirs: &[RepoPath]) -> Vec<RepoPath> {
    let holding: BTreeSet<RepoPath> = files
        .iter()
        .filter(|file| file.regular && file.path.name() == SKILL_FILE.as_bytes())
        .filter_map(|file| file.path.parent())
        .collect();
    holding
        .iter()
        .filter(|folder| {
            let Some(parent) = folder.parent() else { return false };
            dirs.contains(&parent)
                || !holding.contains(&parent) && parent.parent().is_some_and(|p| dirs.contains(&p))
        })
        .cloned()
        .collect()
}

/// Every folder where a skill could be, whether it is one or not.
pub(crate) fn possible_skills(files: &[TreeFile], dirs: &[RepoPath]) -> BTreeSet<RepoPath> {
    files.iter().flat_map(|file| dirs.iter().flat_map(|dir| two_levels(&file.path, dir))).collect()
}

fn skills_in(
    root: &Path,
    dir: &RepoPath,
    depth: u8,
    skills: &mut BTreeSet<RepoPath>,
) -> Result<(), ScopeError> {
    let path = dir.local(root);
    for entry in fs::read_dir(&path).map_err(unreadable(&path))? {
        let entry = entry.map_err(unreadable(&path))?;
        if !entry.file_type().map_err(unreadable(&path))?.is_dir() {
            continue;
        }
        let folder = dir.join(&name_bytes(&entry.file_name()));
        if holds_skill_file(&entry.path())? {
            skills.insert(folder);
        } else if depth > 1 {
            skills_in(root, &folder, depth - 1, skills)?;
        }
    }
    Ok(())
}

/// Looks for the exact name, as the source does. A plain stat finds skill.md too on Windows and
/// macOS.
fn holds_skill_file(folder: &Path) -> Result<bool, ScopeError> {
    let entries = match fs::read_dir(folder) {
        Ok(entries) => entries,
        Err(error) if error.kind() == io::ErrorKind::NotFound => return Ok(false),
        Err(error) => return Err(unreadable(folder)(error)),
    };
    for entry in entries {
        let entry = entry.map_err(unreadable(folder))?;
        if entry.file_name() == SKILL_FILE {
            return Ok(entry.file_type().map_err(unreadable(folder))?.is_file());
        }
    }
    Ok(false)
}

#[cfg(unix)]
fn name_bytes(name: &OsStr) -> Vec<u8> {
    std::os::unix::ffi::OsStrExt::as_bytes(name).into()
}

#[cfg(not(unix))]
fn name_bytes(name: &OsStr) -> Vec<u8> {
    name.to_string_lossy().into_owned().into_bytes()
}

/// The uncommitted changes, sorted into what may be committed now and what waits.
#[derive(Debug, Default, PartialEq, Eq)]
pub struct Pending {
    pub skills: Vec<RepoPath>,
    pub marks: Vec<RepoPath>,
    pub waiting: Vec<Waiting>,
}

pub(crate) fn sort_changes(
    root: &Path,
    changes: &[LocalChange],
    scope: &Scope,
    now: SystemTime,
) -> Result<Pending, ScopeError> {
    let mut pending = Pending::default();
    let mut skills: BTreeMap<&RepoPath, Vec<&LocalChange>> = BTreeMap::new();
    let mut marks: BTreeMap<&RepoPath, Vec<&LocalChange>> = BTreeMap::new();
    for change in changes {
        if let Some(skill) = scope.skill_of(&change.path) {
            skills.entry(skill).or_default().push(change);
        } else if let Some(mark) = scope.mark_of(&change.path) {
            marks.entry(mark).or_default().push(change);
        } else {
            pending.waiting.push(Waiting { path: change.path.clone(), why: Why::OutsideSkills });
        }
    }
    for (groups, ready, are_skills) in
        [(marks, &mut pending.marks, false), (skills, &mut pending.skills, true)]
    {
        for (path, changes) in groups {
            let why = if are_skills && scope.copied.contains(path.name()) {
                Some(Why::CopiedSkill)
            } else {
                waits(&path.local(root), &changes, now)?
            };
            match why {
                None => ready.push(path.clone()),
                Some(why) => pending
                    .waiting
                    .extend(changes.iter().map(|c| Waiting { path: c.path.clone(), why })),
            }
        }
    }
    Ok(pending)
}

fn waits(
    path: &Path,
    changes: &[&LocalChange],
    now: SystemTime,
) -> Result<Option<Why>, ScopeError> {
    // A commit would replace what the owner staged with what is on disk.
    if changes.iter().any(|change| change.staged) {
        return Ok(Some(Why::Staged));
    }
    Ok(match last_change(path)? {
        Seen::NestedRepo => Some(Why::NestedRepo),
        Seen::ChangedAt(at) if now.duration_since(at).is_ok_and(|age| age >= QUIET) => None,
        Seen::ChangedAt(_) => Some(Why::Quiet),
    })
}

enum Seen {
    /// A `.git` is somewhere in the folder, so a commit would hold an entry without its files.
    NestedRepo,
    ChangedAt(SystemTime),
}

/// When a path or anything in it last changed. A deleted path is dated by the nearest folder above
/// it that is left, which its deletion changed.
fn last_change(path: &Path) -> Result<Seen, ScopeError> {
    let found = match fs::symlink_metadata(path) {
        Ok(found) => found,
        Err(error) if absent(&error) => {
            let Some(parent) = path.parent() else { return Err(unreadable(path)(error)) };
            return match fs::symlink_metadata(parent) {
                Ok(parent) => Ok(Seen::ChangedAt(changed_at(path, &parent)?)),
                Err(_) => last_change(parent),
            };
        }
        Err(error) => return Err(unreadable(path)(error)),
    };
    let mut newest = changed_at(path, &found)?;
    let mut folders = if found.is_dir() { vec![path.to_path_buf()] } else { Vec::new() };
    while let Some(folder) = folders.pop() {
        let entries = match fs::read_dir(&folder) {
            Ok(entries) => entries,
            // It went while this ran.
            Err(error) if absent(&error) => continue,
            Err(error) => return Err(unreadable(&folder)(error)),
        };
        for entry in entries {
            let entry = entry.map_err(unreadable(&folder))?;
            if entry.file_name() == ".git" {
                return Ok(Seen::NestedRepo);
            }
            // On Windows a listing can give a folder the time it had before its last change.
            let found = match fs::symlink_metadata(entry.path()) {
                Ok(found) => found,
                Err(error) if absent(&error) => continue,
                Err(error) => return Err(unreadable(&entry.path())(error)),
            };
            newest = newest.max(changed_at(&entry.path(), &found)?);
            if found.is_dir() {
                folders.push(entry.path());
            }
        }
    }
    Ok(Seen::ChangedAt(newest))
}

fn changed_at(path: &Path, found: &fs::Metadata) -> Result<SystemTime, ScopeError> {
    found.modified().map_err(unreadable(path))
}

fn absent(error: &io::Error) -> bool {
    matches!(error.kind(), io::ErrorKind::NotFound | io::ErrorKind::NotADirectory)
}
