use std::fs;
use std::path::Path;
use std::thread;
use std::time::SystemTime;

use rig_native::{joined, unless_missing};

use crate::git::{CHANGES, Git, GitError, may_have_history};
use crate::path::RepoPath;
use crate::scope::{MANIFEST, Pending, Scope, ScopeError, sort_changes, unreadable};
use crate::secrets::{Secret, find};
use crate::source::{Distance, LocalChange, Revision, SyncSource};

/// Where a checkout stands, as of the last time it heard from the remote.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct Standing {
    pub head: Option<Revision>,
    /// `None` for a detached HEAD and before the first revision.
    pub branch: Option<String>,
    /// The repo has no remote at all.
    pub local_only: bool,
    pub upstream: Option<Tracked>,
}

/// What the branch follows.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Tracked {
    /// The whole name of the ref, such as refs/remotes/origin/main.
    pub name: String,
    pub distance: Distance,
}

/// The commit a checkout is on, and whether it holds just that commit.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct Basis {
    /// `None` before the first commit, and when it cannot be told.
    pub head: Option<Revision>,
    pub is_exact: bool,
}

/// What a status needs of a checkout.
#[derive(Debug)]
pub struct Survey<E> {
    /// What could be found out, also when `failed` says that the rest could not.
    pub standing: Standing,
    pub failed: Option<E>,
    pub changes: Result<Vec<LocalChange>, E>,
}

/// A source that can be looked at without asking the remote and without a write.
pub trait Surveyed: SyncSource {
    fn survey(&self) -> Survey<Self::Error>;

    /// The concise diagnostic a status report shows for a failed read. Sync may still use the
    /// full error, while status follows Git's human-facing `git <operation>: <diagnostic>` form.
    fn error_text(&self, error: &Self::Error) -> String {
        error.to_string()
    }
}

#[derive(Debug, thiserror::Error)]
pub enum SurveyError<E> {
    #[error(transparent)]
    Source(E),
    #[error(transparent)]
    Scope(#[from] ScopeError),
}

/// Sorts changes into what the next run commits and what waits. A skill that is gone from disk still
/// counts as one while `head` has it. What looks like a secret waits too, unless `head` has it: then
/// the owner committed it.
pub fn pending<S: SyncSource>(
    source: &S,
    root: &Path,
    scope: &Scope,
    head: Option<&Revision>,
    changes: &[LocalChange],
    now: SystemTime,
) -> Result<Pending, SurveyError<S::Error>> {
    let mut scope = scope.clone();
    if let Some(head) = head.filter(|_| !changes.is_empty()) {
        scope.add_skills_of(&source.files(head, &scope.folders).map_err(SurveyError::Source)?);
    }
    let mut pending = sort_changes(root, changes, &scope, now)?;
    let mut held = Vec::new();
    for ready in pending.skills.iter().chain(&pending.marks) {
        for change in changes.iter().filter(|change| change.path.is_or_is_in(ready)) {
            let path = change.path.local(root);
            let is_file = fs::symlink_metadata(&path).is_ok_and(|found| found.is_file());
            // The commit of a skill that became a group holds the skills in it too.
            if !is_file {
                continue;
            }
            let read = unless_missing(fs::read(&path)).map_err(unreadable(&path))?;
            let data = read.unwrap_or_default();
            if find(&data, b"").is_none() {
                continue;
            }
            let known = match head {
                Some(head) if is_file_at(source, head, &change.path)? => {
                    source.read(head, &change.path).map_err(SurveyError::Source)?
                }
                Some(_) | None => None,
            };
            if let Some((line, kind)) = find(&data, &known.unwrap_or_default()) {
                let secret = Secret { path: change.path.clone(), line, kind };
                if !pending.secrets.contains(&secret) {
                    pending.secrets.push(secret);
                }
                held.push(ready.clone());
            }
        }
    }
    pending.skills.retain(|path| !held.contains(path));
    pending.marks.retain(|path| !held.contains(path));
    Ok(pending)
}

/// Where a revision has a folder of that name, there is no file to read.
fn is_file_at<S: SyncSource>(
    source: &S,
    at: &Revision,
    path: &RepoPath,
) -> Result<bool, SurveyError<S::Error>> {
    let files = source.files(at, std::slice::from_ref(path)).map_err(SurveyError::Source)?;
    Ok(files.iter().any(|file| file.path == *path))
}

/// The paths for which sync does not publish `tip..at` by itself. A folder is a skill when it is one
/// on disk or at either end, and a skill is copied when the list says so on disk or at `at`.
pub fn config_ahead<S: SyncSource>(
    source: &S,
    scope: &Scope,
    tip: &Revision,
    at: &Revision,
) -> Result<Vec<RepoPath>, SurveyError<S::Error>> {
    let (scope, mut config) = touched(source, scope, tip, at)?;
    config.retain(|path| !scope.owns(path));
    Ok(config)
}

/// The paths that `tip..at` touches, and the scope that says which of them sync may publish.
pub(crate) fn touched<S: SyncSource>(
    source: &S,
    scope: &Scope,
    tip: &Revision,
    at: &Revision,
) -> Result<(Scope, Vec<RepoPath>), SurveyError<S::Error>> {
    let mut scope = scope.clone();
    for end in [tip, at] {
        scope.add_skills_of(&source.files(end, &scope.folders).map_err(SurveyError::Source)?);
    }
    if let Some(manifest) = source.read(at, &MANIFEST.into()).map_err(SurveyError::Source)? {
        scope.add_copied(&manifest)?;
    }
    let touched = source.touched(tip, at).map_err(SurveyError::Source)?;
    Ok((scope, touched))
}

impl Surveyed for Git {
    /// One `git status` answers what would take six commands, and the two questions it leaves run
    /// beside it.
    fn survey(&self) -> Survey<GitError> {
        let (status, remotes, upstream) = thread::scope(|scope| {
            let remotes = scope.spawn(|| self.text(["remote"]));
            let upstream = scope.spawn(|| self.tracking("@{upstream}"));
            let status = self.run(STATUS);
            (status, joined(remotes), joined(upstream))
        });
        let (mut seen, changes) = match status {
            Ok(output) => {
                let (seen, changes) = read_status(&output);
                (Ok(seen), Ok(changes))
            }
            // Without a repository there is no branch either.
            Err(error) if !may_have_history(&self.root) => (Ok(Seen::default()), Err(error)),
            // An index that cannot be read says nothing about the branch.
            Err(error) => (self.seen_without_index(), Err(error)),
        };
        let mut standing = Standing::default();
        if let Ok(seen) = &mut seen {
            standing.head = seen.head.take();
        }
        let rest = || {
            standing.local_only = remotes?.is_empty();
            let seen = seen?;
            let (Some(head), Some(branch)) = (&standing.head, seen.branch) else { return Ok(()) };
            standing.branch = Some(branch);
            if standing.local_only {
                return Ok(());
            }
            let Some(name) = upstream? else { return Ok(()) };
            let distance = match seen.distance {
                Some(distance) => distance,
                None => self.distance(head, &self.resolve(&name)?)?,
            };
            standing.upstream = Some(Tracked { name, distance });
            Ok(())
        };
        let failed: Result<(), GitError> = rest();
        Survey { failed: failed.err(), standing, changes }
    }

    fn error_text(&self, error: &GitError) -> String {
        error.status_message()
    }
}

const BASIS: [&str; 7] =
    ["status", "--porcelain=v2", "--branch", "--no-ahead-behind", "-z", "-uall", "--no-renames"];

const STATUS: [&str; 7] =
    ["status", "--porcelain=v2", "--branch", "--ahead-behind", "-z", "-uall", "--no-renames"];

/// The head of `git status --branch`.
#[derive(Default)]
struct Seen {
    head: Option<Revision>,
    branch: Option<String>,
    distance: Option<Distance>,
}

impl Git {
    /// Asks both with one command. That one fails on an index or a remote that cannot be read, which
    /// says nothing about the commit. The checkout is compared with the commit as it is stored, and not
    /// with what `git replace` shows in its place.
    pub fn basis(&self) -> Basis {
        if !may_have_history(&self.root) {
            return Basis::default();
        }
        match self.run_as_stored(BASIS) {
            Ok(output) => {
                let (seen, changes) = read_status(&output);
                Basis { head: seen.head, is_exact: changes.is_empty() }
            }
            Err(_) => {
                let head = self.head().ok().flatten();
                let is_clean = self.run_as_stored(CHANGES).is_ok_and(|found| found.is_empty());
                // A commit in between would make the changes those of another revision.
                let is_exact = is_clean && self.head().ok().flatten() == head;
                Basis { head, is_exact }
            }
        }
    }

    fn seen_without_index(&self) -> Result<Seen, GitError> {
        let head = self.resolve("HEAD").ok();
        let branch = self.ask(["symbolic-ref", "-q", "--short", "HEAD"])?;
        Ok(Seen { head, branch, distance: None })
    }
}

/// Reads the second format of `git status`. It lists what is unmerged after the other changes, and
/// the first format, whose order people know, has both by path.
fn read_status(output: &[u8]) -> (Seen, Vec<LocalChange>) {
    let mut seen = Seen::default();
    let (mut tracked, mut new) = (Vec::new(), Vec::new());
    for entry in output.split(|b| *b == 0) {
        let fields_before_path = match entry.first() {
            Some(b'#') => {
                seen.read(&String::from_utf8_lossy(entry));
                continue;
            }
            Some(b'1') => 8,
            Some(b'u') => 10,
            Some(b'?') => 1,
            Some(_) | None => continue,
        };
        let Some(path) = entry.splitn(fields_before_path + 1, |b| *b == b' ').last() else {
            continue;
        };
        let is_new = fields_before_path == 1;
        let staged = !is_new && entry.get(2) != Some(&b'.');
        let list = if is_new { &mut new } else { &mut tracked };
        list.push(LocalChange { path: RepoPath::new(path), staged });
    }
    tracked.sort_by(|a, b| a.path.cmp(&b.path));
    tracked.append(&mut new);
    (seen, tracked)
}

impl Seen {
    fn read(&mut self, line: &str) {
        if let Some(head) = line.strip_prefix("# branch.oid ") {
            self.head = (head != "(initial)").then(|| Revision::new(head));
        } else if let Some(branch) = line.strip_prefix("# branch.head ") {
            self.branch = (branch != "(detached)").then(|| branch.into());
        } else if let Some(counts) = line.strip_prefix("# branch.ab +") {
            self.distance = counts.split_once(" -").and_then(|(ahead, behind)| {
                Some(Distance { ahead: ahead.parse().ok()?, behind: behind.parse().ok()? })
            });
        }
    }
}
