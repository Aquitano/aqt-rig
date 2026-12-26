//! The pre-push hook of the clone, and the check it runs: a push that changes what the config is
//! built from must carry a `rig.ts` that builds a config without problems.

use std::collections::HashSet;
use std::fs;
use std::io::{self, BufRead};
use std::path::{MAIN_SEPARATOR, Path, PathBuf};

use rig_config::{CommitFile, ENTRY_FILE, EntryKind, PREFERENCES_FOLDER, Problems, RIG_FILE, Rig};
use rig_native::atomic::private_draft;
use rig_native::atomic::{rename_new, stage};
use rig_native::if_there;
use rig_native::links::{LinkError, canonical, resolve, within};
use rig_script::is_data_file;
use rig_sync::{RepoPath, SKILL_FILE};

use crate::commits::{Change, CommitError, Commits, Entry, Kind};

/// The line that makes a pre-push hook aqt-rig's own. The Go program looks for it too.
const MARKER: &str = "# Written by aqt-rig, which replaces this file; a pre-push hook of your own in its place stays.";
/// The one that releases before 0.8.0 wrote.
const EARLIER_MARKER: &str =
    "# Written by aqt-rig for hooks.pre-push in rig.yaml; aqt-rig replaces or removes this file.";

/// The hook aqt-rig writes. Without aqt-rig on PATH, or with one too old to know the hook command,
/// which is wrong usage, the push goes ahead, since a missing tool must not stop every push.
pub const HOOK_SCRIPT: &str = r#"#!/bin/sh
# Written by aqt-rig, which replaces this file; a pre-push hook of your own in its place stays.
if ! command -v aqt-rig >/dev/null 2>&1; then
  echo "aqt-rig: not on PATH, so this push goes ahead without a check of rig.ts" >&2
  exit 0
fi
aqt-rig hook pre-push "$@"
code=$?
if [ "$code" -eq 2 ]; then
  echo "aqt-rig: this aqt-rig cannot check pushes, so this push goes ahead; upgrade aqt-rig" >&2
  exit 0
fi
exit "$code"
"#;

/// What an owner's own pre-push hook needs to check pushes too.
pub const HOOK_LINE: &str = r#"aqt-rig hook pre-push "$@" || exit 1"#;

const SCHEMA_FILE: &str = ".env.schema";

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum HookPlace {
    /// aqt-rig's current hook was there.
    Unchanged,
    Installed,
    /// aqt-rig did not write the hook that is there, so it stays.
    Foreign,
    /// core.hooksPath is outside the clone's git folder, where aqt-rig writes nothing.
    Outside,
}

/// What became of the clone's pre-push hook.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Hook {
    pub place: HookPlace,
    pub path: PathBuf,
}

impl Hook {
    /// Whether pushes stay unchecked until the owner acts.
    pub fn needs_owner(&self) -> bool {
        match self.place {
            HookPlace::Foreign | HookPlace::Outside => true,
            HookPlace::Unchanged | HookPlace::Installed => false,
        }
    }

    /// What a command says about it, when there is something to say.
    pub fn message(&self) -> Option<String> {
        let path = self.path.display();
        match self.place {
            HookPlace::Unchanged => None,
            HookPlace::Installed => Some(format!(
                "installed {path}, which refuses a push whose {ENTRY_FILE} does not build"
            )),
            HookPlace::Foreign => Some(format!(
                "{path} is not aqt-rig's, so it stays; to check pushes, add this line to it before anything reads standard input: {HOOK_LINE}"
            )),
            HookPlace::Outside => Some(format!(
                "core.hooksPath is outside the clone's git folder, so aqt-rig writes no hook there; to check pushes, add this line to {path} before anything reads standard input: {HOOK_LINE}"
            )),
        }
    }
}

#[derive(Debug, thiserror::Error)]
pub enum HookError {
    #[error(transparent)]
    Git(#[from] CommitError),
    #[error(transparent)]
    Link(#[from] LinkError),
    #[error("write {}: it changed while aqt-rig wrote its own", .0.display())]
    Changed(PathBuf),
    #[error("{doing} {}: {source}", path.display())]
    Io { doing: &'static str, path: PathBuf, source: io::Error },
}

/// What is at the path of the hook.
#[derive(PartialEq, Eq)]
enum Found {
    Nothing,
    /// A hook of aqt-rig's with other text, such as an older one, or one that git skips since it is not
    /// executable.
    Old,
    Current,
    /// Someone else's. A link is one, also to aqt-rig's own text or to nothing.
    Foreign,
}

/// Writes aqt-rig's pre-push hook into the clone, or replaces an older one of aqt-rig's.
pub fn ensure_hook(repo: &Path) -> Result<Hook, HookError> {
    let commits = Commits::around(repo);
    let folder = commits.hooks_folder()?;
    let path = folder.join("pre-push");
    let found = inspect(&path)?;
    match found {
        Found::Current => return Ok(Hook { place: HookPlace::Unchanged, path }),
        Found::Foreign => return Ok(Hook { place: HookPlace::Foreign, path }),
        Found::Old | Found::Nothing => {}
    }
    if !within(&canonical(&folder)?, &canonical(&commits.shared_folder()?)?) {
        return Ok(Hook { place: HookPlace::Outside, path });
    }
    let failed = |source| HookError::Io { doing: "write", path: path.clone(), source };
    fs::create_dir_all(&folder).map_err(failed)?;
    // Git runs a hook only when it is executable.
    let staged = stage(&path, HOOK_SCRIPT.as_bytes(), 0o755).map_err(failed)?;
    if inspect(&path)? != found {
        return Err(HookError::Changed(path));
    }
    match found {
        // It fails when a hook came meanwhile.
        Found::Nothing => rename_new(&staged, &path),
        Found::Old | Found::Current | Found::Foreign => fs::rename(&staged, &path),
    }
    .map_err(failed)?;
    Ok(Hook { place: HookPlace::Installed, path })
}

fn inspect(path: &Path) -> Result<Found, HookError> {
    let failed = |source| HookError::Io { doing: "read", path: path.into(), source };
    let info = match if_there(fs::symlink_metadata(path)).map_err(failed)? {
        None => return Ok(Found::Nothing),
        Some(info) if !info.is_file() => return Ok(Found::Foreign),
        Some(info) => info,
    };
    #[cfg(unix)]
    let runs = std::os::unix::fs::PermissionsExt::mode(&info.permissions()) & 0o100 != 0;
    #[cfg(windows)]
    let runs = info.is_file();
    let data = fs::read(path).map_err(failed)?;
    let mut lines = data.split(|b| *b == b'\n').skip(1);
    let second = lines.next().map(|line| line.strip_suffix(b"\r").unwrap_or(line));
    let is_own = [MARKER, EARLIER_MARKER].iter().any(|own| second == Some(own.as_bytes()));
    Ok(match is_own {
        true if runs && data == HOOK_SCRIPT.as_bytes() => Found::Current,
        true => Found::Old,
        false => Found::Foreign,
    })
}

/// A commit that is about to be pushed.
pub struct PushedCommit<'a> {
    /// Holds only what the build reads.
    pub folder: &'a Path,
    /// All that the commit holds.
    pub files: Vec<CommitFile>,
    /// The paths the push changes, or `None` when every file counts as changed.
    pub changed: Option<&'a [RepoPath]>,
}

#[derive(Debug, thiserror::Error)]
pub enum PushError {
    #[error("refused the push of {name}: {why}")]
    Refused { name: String, why: Refusal },
    #[error(transparent)]
    Git(#[from] CommitError),
    #[error("read what git pushes: {0}")]
    Input(#[source] io::Error),
    #[error("build the commit: {0}")]
    Folder(#[source] io::Error),
}

/// Why a push would break the machines that take it in.
#[derive(Debug, thiserror::Error)]
pub enum Refusal {
    #[error("{file} at {commit} is {kind}, where aqt-rig reads a file")]
    NotAFile { file: &'static str, commit: String, kind: &'static str },
    #[error(
        "git has no content for {RIG_FILE} at {commit}, so its config was not checked; git fetch --refetch gets it again"
    )]
    NoContent { commit: String },
    #[error("{RIG_FILE} at {commit} does not parse: {problems}")]
    Rig { commit: String, problems: Problems },
    #[error("{ENTRY_FILE} at {commit} does not build: {error}")]
    Build { commit: String, error: String },
    #[error("the config at {commit} has problems:\n{}", .problems.join("\n"))]
    Config { commit: String, problems: Vec<String> },
}

/// Builds a commit and gives the problems of what it built, or why it does not build.
type Build<'b> = &'b mut dyn FnMut(PushedCommit<'_>) -> Result<Vec<String>, String>;

/// Checks what a push sends, as git gives it to its pre-push hook, and fails for the first ref that
/// changes what the build reads and does not build, or builds a config with problems.
pub fn check_push(
    repo: &Path,
    remote: &str,
    refs: impl BufRead,
    build: Build<'_>,
) -> Result<(), PushError> {
    let commits = Commits::around(repo);
    for line in refs.split(b'\n') {
        let line = line.map_err(PushError::Input)?;
        let line = String::from_utf8_lossy(&line);
        let [name, local, _, theirs] = line.split_whitespace().collect::<Vec<_>>()[..] else {
            continue;
        };
        if is_none(local) {
            continue;
        }
        let from = start(&commits, remote, local, theirs)?;
        if let Err(refused) = check(&commits, from.as_deref(), local, build)? {
            return Err(PushError::Refused { name: name.into(), why: refused });
        }
    }
    Ok(())
}

/// Git writes only zeros for a side of a push that does not exist.
fn is_none(commit: &str) -> bool {
    commit.bytes().all(|b| b == b'0')
}

/// The commit a push starts from: the remote's, or for a new branch or one this clone does not have,
/// where it left the remote's default branch.
fn start(
    commits: &Commits,
    remote: &str,
    local: &str,
    theirs: &str,
) -> Result<Option<String>, CommitError> {
    if !is_none(theirs) && commits.has(theirs)? {
        return Ok(Some(theirs.into()));
    }
    commits.merge_base(local, &format!("refs/remotes/{remote}/HEAD"))
}

fn check(
    commits: &Commits,
    from: Option<&str>,
    commit: &str,
    build: Build<'_>,
) -> Result<Result<(), Refusal>, PushError> {
    let entries = commits.entries(commit, None)?;
    let changes = from.map(|from| commits.changes(from, commit)).transpose()?;
    let skills = skill_folders(&entries);
    if changes.as_ref().is_some_and(|all| !all.iter().any(|one| may_break(one, &skills))) {
        return Ok(Ok(()));
    }
    let short = || commit.chars().take(7).collect::<String>();
    let not_a_file = |file| {
        let kind = kind_at(&entries, file)?;
        Some(Refusal::NotAFile { file, commit: short(), kind })
    };
    if let Some(refused) = not_a_file(RIG_FILE) {
        return Ok(Err(refused));
    }
    let Some(rig) = entries.iter().find(|entry| entry.path.as_bytes() == RIG_FILE.as_bytes())
    else {
        return Ok(Ok(()));
    };
    let Some(data) = commits.contents([rig])?.remove(&rig.object) else {
        return Ok(Err(Refusal::NoContent { commit: short() }));
    };
    if let Some(refused) = not_a_file(SCHEMA_FILE) {
        return Ok(Err(refused));
    }
    let (_, problems) = Rig::parse(&data);
    if !problems.is_empty() {
        return Ok(Err(Refusal::Rig { commit: short(), problems }));
    }
    let changed: Option<Vec<_>> =
        changes.map(|changes| changes.into_iter().map(|change| change.path).collect());
    Ok(match build_commit(commits, &entries, changed.as_deref(), build)? {
        Err(error) => Err(Refusal::Build { commit: short(), error }),
        Ok(problems) if problems.is_empty() => Ok(()),
        Ok(problems) => Err(Refusal::Config { commit: short(), problems }),
    })
}

/// Builds what the commit holds and never the working tree, in a folder that no message names.
fn build_commit(
    commits: &Commits,
    entries: &[Entry],
    changed: Option<&[RepoPath]>,
    build: Build<'_>,
) -> Result<Result<Vec<String>, String>, PushError> {
    with_inputs(commits, entries, |folder, files| {
        build(PushedCommit { folder, files, changed })
            .map_err(|error| without_folder(error, folder))
    })
}

/// Reads a commit by its full ID, since a name recorded in a run could lead elsewhere by now.
/// Gives `read` a temporary folder with the build inputs and a list of everything the commit holds.
/// Leaves the checkout alone.
pub fn read_commit<T>(
    repo: &Path,
    commit: &str,
    read: impl FnOnce(&Path, Vec<CommitFile>) -> T,
) -> Result<T, PushError> {
    let commits = Commits::around(repo);
    match commits.resolve(commit)? {
        None => return Err(CommitError::NoCommit(commit.into()).into()),
        Some(id) if id != commit => return Err(CommitError::NotCommitId(commit.into()).into()),
        Some(_) => {}
    }
    with_inputs(&commits, &commits.entries(commit, None)?, read)
}

fn with_inputs<T>(
    commits: &Commits,
    entries: &[Entry],
    read: impl FnOnce(&Path, Vec<CommitFile>) -> T,
) -> Result<T, PushError> {
    let links = entries.iter().filter(|entry| entry.kind == Kind::Link);
    let targets = commits.contents(links)?;
    // A link that rig.ts never imports changes nothing, and an import through one fails as a missing
    // file.
    let is_read = |entry: &&Entry| entry.kind.is_file() && is_input(&entry.path);
    let inputs: Vec<_> = entries.iter().filter(is_read).cloned().collect();
    let file = |entry: &Entry| CommitFile {
        path: entry.path.clone(),
        kind: match entry.kind {
            Kind::File | Kind::Script => EntryKind::File,
            Kind::Link => EntryKind::Link(targets.get(&entry.object).cloned().unwrap_or_default()),
            Kind::Submodule | Kind::Absent => EntryKind::Submodule,
        },
    };
    let files = entries.iter().map(file).collect();
    let folder = private_draft("aqt-rig-commit-", &std::env::temp_dir());
    let folder = folder.map_err(PushError::Folder)?;
    commits.write_files(&inputs, folder.path())?;
    let given = read(folder.path(), files);
    folder.close().map_err(PushError::Folder)?;
    Ok(given)
}

fn without_folder(error: String, folder: &Path) -> String {
    let resolved = resolve(folder).unwrap_or_else(|_| folder.into());
    [resolved.as_path(), folder].iter().fold(error, |error, folder| {
        let folder = folder.display().to_string();
        error
            .replace(&format!("{folder}{MAIN_SEPARATOR}"), "")
            .replace(&format!("{}/", folder.replace('\\', "/")), "")
    })
}

/// Whether a change can break the build: one of a build input, or of what a link or a template may
/// name, which is a path that goes or becomes something else, or a link that is new or leads elsewhere.
/// A push that only adds or edits skills, as sync makes one, cannot.
fn may_break(change: &Change, skills: &HashSet<RepoPath>) -> bool {
    let changes_kind = match change.before {
        Kind::File | Kind::Script => !change.after.is_file(),
        Kind::Link | Kind::Submodule => change.after != change.before,
        Kind::Absent => false,
    };
    changes_kind
        || change.after == Kind::Link
        || is_input(&change.path) && !is_in_one_of(&change.path, skills)
}

/// Whether the build reads the file, or fails when it is no file. A value that `sync()` shares is one,
/// and so is what lies under the path of one.
fn is_input(path: &RepoPath) -> bool {
    let folder = |name: &str| path.is_or_is_in(&RepoPath::from(name));
    let name = path.to_string();
    let is_script = [".ts", ".mts", ".js", ".mjs"].iter().any(|end| name.ends_with(end));
    let is_preference = name
        .strip_prefix(PREFERENCES_FOLDER)
        .and_then(|rest| rest.strip_prefix('/')?.split('/').next())
        .is_some_and(|name| name.ends_with(".json"));
    folder(RIG_FILE) || folder(SCHEMA_FILE) || is_script || is_data_file(&name) || is_preference
}

fn skill_folders(entries: &[Entry]) -> HashSet<RepoPath> {
    let skill = |entry: &&Entry| entry.path.name() == SKILL_FILE.as_bytes();
    entries.iter().filter(skill).filter_map(|entry| entry.path.parent()).collect()
}

fn is_in_one_of(path: &RepoPath, folders: &HashSet<RepoPath>) -> bool {
    std::iter::successors(path.parent(), RepoPath::parent).any(|above| folders.contains(&above))
}

/// What a commit holds at `file` when that is something else than a file.
fn kind_at(entries: &[Entry], file: &str) -> Option<&'static str> {
    let file = RepoPath::from(file);
    entries.iter().find_map(|entry| {
        if entry.path == file {
            (!entry.kind.is_file()).then(|| entry.kind.name())
        } else {
            entry.path.below(&file).map(|_| "a folder")
        }
    })
}
