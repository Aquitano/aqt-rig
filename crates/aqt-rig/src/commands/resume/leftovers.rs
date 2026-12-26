//! What the owner does with files that a checkout of git left when it was killed.

use std::collections::BTreeSet;
use std::path::Path;

use rig_config::shell_word;
use rig_sync::{AtHead, Flagged, Git, GitError, LocalChange, RepoPath, Revision, SyncSource};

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

/// The files of this machine alone that a checkout of `other` would write over, so git refuses it. The
/// checkout has no local changes, so git ignores each of them.
pub fn own_files(git: &Git, other: &Revision, repo: &Path) -> Result<Vec<RepoPath>, GitError> {
    let written = git.files_between(other)?;
    let folded = |path: &RepoPath| path.to_string().to_lowercase();
    let (new, old): (Vec<_>, Vec<_>) =
        written.into_iter().partition(|(_, held)| *held == AtHead::Nothing);
    // Where the file system ignores case, a file whose name changed only in that is still there.
    let renamed: BTreeSet<_> = old.iter().map(|(path, _)| folded(path)).collect();
    let new = new.into_iter().map(|(path, _)| path).filter(|path| !renamed.contains(&folded(path)));
    Ok(new.filter(|path| matches!(Standing::of(path, repo), Standing::File)).collect())
}

/// Says how to put back what a checkout from the last commit to `other` left, or `None` when it left
/// nothing. Which file git wrote and which is an edit made since is not knowable. So each step names
/// every path it acts on.
pub fn steps(git: &Git, other: &Revision, repo: &Path) -> Result<Option<String>, GitError> {
    let written = git.files_between(other)?;
    let mut left = Vec::new();
    let (mut away, mut added, mut at_head) = (BTreeSet::new(), Vec::new(), Vec::new());
    let flagged = git.flagged(&written)?;
    let mut changes = git.local_changes()?;
    let seen: BTreeSet<_> = changes.iter().map(|change| change.path.clone()).collect();
    let hidden = flagged.iter().filter(|(path, flags)| flags.is_changed && !seen.contains(path));
    changes.extend(hidden.map(|(path, _)| LocalChange { path: path.clone(), staged: false }));
    for change in changes {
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
    let names: Vec<_> = left.iter().map(|path| format!("{path:?}")).collect();
    let mut lines = vec![
        format!(
            "the rollback was cut off while git changed the checkout, which left: {}",
            names.join(", ")
        ),
        "an edit you made since can be among them, so copy what you want to keep to another folder; then do each of these steps:".into(),
    ];
    if let Some(lock) = git.index_lock()? {
        lines
            .push(format!("make sure that no other git runs there, and remove {}", lock.display()));
    }
    for path in &away {
        if !away.iter().any(|other| other != path && path.is_or_is_in(other)) {
            let shown = word_of(path).unwrap_or_else(|| format!("{path:?}"));
            lines.push(format!("move out of the checkout: {shown}"));
        }
    }
    // Git restores no file while it is told to pass over it.
    let marked = |is_marked: fn(&Flagged) -> bool| -> Vec<_> {
        left.iter().filter(|path| flagged.get(path).is_some_and(is_marked)).cloned().collect()
    };
    let (skipped, assumed) = (marked(|flags| flags.is_skipped), marked(|flags| flags.is_assumed));
    let names: Vec<_> = left.iter().filter(|path| flagged.contains_key(path)).collect();
    if !names.is_empty() {
        let names = names.iter().map(|path| format!("{path:?}")).collect::<Vec<_>>().join(", ");
        let text = format!(
            "git was told to hide changes of {names}, so git status shows none until the update-index below takes that back"
        );
        lines.insert(1, text);
    }
    lines.extend(commands(repo, "update-index --no-skip-worktree", &skipped));
    lines.extend(commands(repo, "update-index --no-assume-unchanged", &assumed));
    lines.extend(commands(repo, "reset --quiet HEAD", &added));
    let restore = "restore --source=HEAD --staged --worktree --no-recurse-submodules";
    lines.extend(commands(repo, restore, &at_head));
    lines.push("aqt-rig resume".into());
    Ok(Some(lines.join("\n")))
}

fn word_of(path: &RepoPath) -> Option<String> {
    str::from_utf8(path.as_bytes()).ok().and_then(shell_word)
}

/// The command for the paths it can name. For each other one it says what the command would do.
fn commands(repo: &Path, command: &str, paths: &[RepoPath]) -> Vec<String> {
    let at = repo.to_str().and_then(shell_word);
    let (mut words, mut lines) = (Vec::new(), Vec::new());
    for path in paths {
        match word_of(path) {
            Some(word) if at.is_some() => words.push(word),
            Some(_) | None => lines.push(format!(
                "put back by hand, since no command can show the name: {path:?}; it needs what git {command} does"
            )),
        }
    }
    if let Some(at) = at.filter(|_| !words.is_empty()) {
        let words = words.join(" ");
        lines.insert(0, format!("git -C {at} --literal-pathspecs {command} -- {words}"));
    }
    lines
}
