use std::ffi::{OsStr, OsString};
use std::fs;
use std::io;
use std::path::{Path, PathBuf};
use std::time::Duration;

use rig_native::is_missing;
use rig_native::process::{Failure, Output, RunError};
use rig_sync::{may_have_history, points_elsewhere};

use crate::place::{How, Place};
use crate::varlock::LOCAL;

/// This machine's `.env.local`, which a commit could take to the remote.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Unguarded {
    /// As the index spells it, which can differ in case.
    pub file: String,
    pub is_tracked: bool,
}

impl std::fmt::Display for Unguarded {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        let Self { file, is_tracked } = self;
        if *is_tracked {
            write!(
                f,
                "{file} holds this machine's values and git tracks it, so the next commit takes them to the remote; run git rm --cached {file}, which keeps the file here, and add {LOCAL} to .gitignore"
            )
        } else {
            write!(
                f,
                "{file} holds this machine's values and git does not ignore it, so a commit could take them to the remote; add {LOCAL} to .gitignore"
            )
        }
    }
}

#[derive(Debug, thiserror::Error)]
pub enum GuardError {
    #[error("ask git which values files it ignores: {0}")]
    Unguarded(#[source] RunError),
    #[error("ask git whether it ignores {LOCAL}: {0}")]
    Ignored(#[source] RunError),
}

/// Whether [`find_unguarded`] could find a file in `repo`, which costs no start of git. A folder that
/// cannot be listed may hold one.
pub fn may_have_local(repo: &Path) -> bool {
    let is_local = |entry: io::Result<fs::DirEntry>| {
        entry.map_or(true, |entry| entry.file_name().eq_ignore_ascii_case(LOCAL))
    };
    // A file system can find it by a name that it lists in another way.
    let is_gone = repo.join(LOCAL).symlink_metadata().is_err_and(|error| is_missing(&error));
    !is_gone || fs::read_dir(repo).map_or(true, |mut entries| entries.any(is_local))
}

/// Finds `.env.local` files on disk that git tracks or would add. Outside a checkout there are none.
pub fn find_unguarded(place: &Place) -> Result<Vec<Unguarded>, GuardError> {
    if !may_have_history(&place.repo.path) {
        return Ok(Vec::new());
    }
    let pattern = format!(":(literal,icase){LOCAL}");
    let listed = ["ls-files", "-z", "-t", "--cached", "--others", "--exclude-standard", "--"];
    let listed = listed.into_iter().chain([pattern.as_str()]).collect::<Vec<_>>();
    let output = match git(place, &listed) {
        Ok(output) => output,
        Err(_) if !may_have_local(&place.repo.path) => return Ok(Vec::new()),
        Err(error) => {
            return match in_work_tree(place) {
                Ok(false) => Ok(Vec::new()),
                Ok(true) | Err(_) => Err(GuardError::Unguarded(error)),
            };
        }
    };
    let mut found: Vec<Unguarded> = Vec::new();
    for entry in String::from_utf8_lossy(&output.stdout.kept).split('\0') {
        let Some((tag, file)) = entry.split_once(' ') else { continue };
        // An unmerged file is listed once for each stage, and a folder of that name by its files.
        let is_new = file.eq_ignore_ascii_case(LOCAL) && found.iter().all(|f| f.file != file);
        if is_new && place.repo.path.join(file).symlink_metadata().is_ok() {
            found.push(Unguarded { file: file.into(), is_tracked: tag != "?" });
        }
    }
    Ok(found)
}

/// Whether git ignores `.env.local`, which need not exist. Outside a checkout nothing commits it.
pub fn is_local_ignored(place: &Place) -> Result<bool, GuardError> {
    if !in_work_tree(place).map_err(GuardError::Ignored)? {
        return Ok(true);
    }
    match git(place, &["check-ignore", "-q", "--", LOCAL]) {
        Ok(_) => Ok(true),
        Err(error) if error.code() == Some(1) => Ok(false),
        Err(error) => Err(GuardError::Ignored(error)),
    }
}

/// Whether the repo is in a checkout of git, which need not be its own. Git fails outside a checkout, and
/// also in one when its config is broken or someone else owns the folder. That is an error here, since
/// the folder may be in a checkout then.
pub fn in_work_tree(place: &Place) -> Result<bool, RunError> {
    match git(place, &["rev-parse", "--is-inside-work-tree"]) {
        Ok(output) => Ok(output.stdout.kept.trim_ascii() == b"true"),
        // A file named HEAD can sit in an unpacked folder that is no repository.
        Err(error) if !may_have_history(&place.repo.path) || not_a_repository(&error) => Ok(false),
        Err(error) => Err(error),
    }
}

fn not_a_repository(error: &RunError) -> bool {
    String::from_utf8_lossy(&error.output.stderr.kept).contains("not a git repository")
}

fn git(place: &Place, args: &[&str]) -> Result<Output, RunError> {
    let path = place.environment.get("PATH").unwrap_or_default();
    let program = place.find("git", &path).unwrap_or_else(|| PathBuf::from("git"));
    let environment = place.environment.without(points_elsewhere);
    let set: [(&str, &OsStr); 8] = [
        ("GIT_TERMINAL_PROMPT", "0".as_ref()),
        // The work-tree probe reads Git's English "not a git repository".
        ("LC_ALL", "C".as_ref()),
        ("LANGUAGE", "C".as_ref()),
        // Git reads an empty value as unset, so the pathspec keeps its meaning.
        ("GIT_LITERAL_PATHSPECS", "".as_ref()),
        ("GIT_GLOB_PATHSPECS", "".as_ref()),
        ("GIT_NOGLOB_PATHSPECS", "".as_ref()),
        ("GIT_ICASE_PATHSPECS", "".as_ref()),
        ("GIT_OPTIONAL_LOCKS", "0".as_ref()),
    ];
    let mut all: Vec<OsString> = vec!["-C".into(), place.repo.path.clone().into()];
    all.push("--no-optional-locks".into());
    all.extend(args.iter().map(OsString::from));
    let all: Vec<&OsStr> = all.iter().map(OsString::as_os_str).collect();
    let how = How::captured(Duration::from_mins(1));
    match place.run(&program, &all, environment.with(&set), how) {
        // Git is done. A monitor it started may hold its output.
        Err(RunError { failure: Failure::OutputHeld, output, .. }) => Ok(*output),
        done => done,
    }
}
