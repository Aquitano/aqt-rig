//! What the owner does with files that a checkout of git left when it was killed.

use std::collections::BTreeSet;
use std::path::Path;

use rig_config::shell_path;
use rig_sync::{AtHead, Git, GitError, RepoPath, Revision, SyncSource};

/// What stands in the checkout at a path.
enum Standing {
    Nothing,
    /// A file or a link.
    File,
    /// A folder at the path, or a file or link where the path needs a folder.
    InTheWay(RepoPath),
}

impl Standing {
    fn of(path: &RepoPath, repo: &Path) -> Self {
        let mut above = Some(path.clone());
        let mut steps = Vec::new();
        while let Some(step) = above {
            above = step.parent();
            steps.push(step);
        }
        for step in steps.into_iter().rev() {
            let Ok(found) = step.local(repo).symlink_metadata() else { return Self::Nothing };
            match (found.is_dir(), step == *path) {
                (true, false) => {}
                (false, true) => return Self::File,
                (true, true) | (false, false) => return Self::InTheWay(step),
            }
        }
        Self::Nothing
    }
}

/// Says how to put back what a checkout from the last commit to `other` left, or `None` when it left
/// nothing. Which file git wrote and which is an edit made since is not knowable. So each step names
/// every path it acts on.
pub fn steps(git: &Git, other: &Revision, repo: &Path) -> Result<Option<String>, GitError> {
    let written = git.files_between(other)?;
    let mut left = Vec::new();
    let (mut away, mut added, mut at_head) = (BTreeSet::new(), Vec::new(), Vec::new());
    for change in git.local_changes()? {
        let Some(held) = written.get(&change.path) else { continue };
        let path = change.path;
        let standing = Standing::of(&path, repo);
        match (held, standing) {
            // The folder of a submodule is where it belongs.
            (AtHead::Submodule, Standing::InTheWay(found)) if found == path => {}
            (AtHead::File | AtHead::Submodule, Standing::InTheWay(found)) => {
                away.insert(found);
            }
            (AtHead::Nothing, Standing::File) => {
                away.insert(path.clone());
            }
            (AtHead::File | AtHead::Submodule, Standing::File | Standing::Nothing)
            | (AtHead::Nothing, Standing::InTheWay(_) | Standing::Nothing) => {}
        }
        match held {
            AtHead::File | AtHead::Submodule => at_head.push(path.clone()),
            AtHead::Nothing if change.staged => added.push(path.clone()),
            AtHead::Nothing => {}
        }
        left.push(path);
    }
    if left.is_empty() {
        return Ok(None);
    }
    let away: Vec<_> = away
        .iter()
        .filter(|path| !away.iter().any(|other| other != *path && path.is_or_is_in(other)))
        .collect();
    let named =
        |paths: &[&RepoPath]| paths.iter().map(ToString::to_string).collect::<Vec<_>>().join(", ");
    let command = |command: &str, paths: &[RepoPath]| {
        let paths: Vec<_> = paths.iter().map(|path| shell_path(&path.to_string())).collect();
        let repo = shell_path(&repo.to_string_lossy());
        format!("git -C {repo} --literal-pathspecs {command} -- {}", paths.join(" "))
    };
    let mut lines = vec![
        format!(
            "the rollback was cut off while git changed the checkout, which left: {}",
            named(&left.iter().collect::<Vec<_>>())
        ),
        "an edit you made since can be among them, so copy what you want to keep to another folder; then do each of these steps:".into(),
    ];
    if let Some(lock) = git.index_lock()? {
        lines
            .push(format!("make sure that no other git runs there, and remove {}", lock.display()));
    }
    if !away.is_empty() {
        lines.push(format!("move out of the checkout: {}", named(&away)));
    }
    if !added.is_empty() {
        lines.push(command("reset --quiet HEAD", &added));
    }
    if !at_head.is_empty() {
        lines.push(command("restore --source=HEAD --staged --worktree", &at_head));
    }
    lines.push("aqt-rig resume".into());
    Ok(Some(lines.join("\n")))
}
