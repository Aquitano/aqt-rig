use std::path::Path;

use rig_native::if_there;

use super::{Git, GitError};
use crate::source::{History, Revision};

/// Why a revision that this machine applied before may not be applied again.
#[derive(Debug, thiserror::Error)]
pub enum NotVouched {
    #[error("{0}, so no signature can be checked")]
    CannotCheck(String),
    /// Such a commit has the id of one commit and what another holds.
    #[error("{0} makes git show other commits or files than the ones it stored; remove it first")]
    Rewritten(String),
    #[error("{} is not in the history of the current commit", .0.short())]
    Elsewhere(Revision),
    #[error("{} itself has no valid SSH signature of a key in {signers}", revision.short())]
    Unsigned { revision: Revision, signers: String },
    #[error(transparent)]
    Failed(#[from] GitError),
}

impl Git {
    /// Fails while `git replace` shows one object under the id of another, so a commit need not hold what
    /// git checks out for it. A grafts file changes only the parents of a commit.
    pub fn replaces_nothing(&self) -> Result<(), NotVouched> {
        let replaced = ["for-each-ref", "--count=1", "--format=%(refname)", "refs/replace/"];
        let replaced = self.text(replaced)?;
        if replaced.is_empty() { Ok(()) } else { Err(NotVouched::Rewritten(replaced)) }
    }

    /// Fails unless `revision` is the current commit or one before it, and a key in the signers file
    /// signed that commit itself. What a signed commit after it holds does not count, since the
    /// checkout would hold the tree of this one.
    pub fn vouch(&self, revision: &Revision, signers: &Path) -> Result<(), NotVouched> {
        self.replaces_nothing()?;
        let grafts = ["rev-parse", "--path-format=absolute", "--git-path", "info/grafts"];
        let grafts = self.text(grafts)?;
        match if_there(Path::new(&grafts).symlink_metadata()) {
            Ok(None) => {}
            Ok(Some(_)) => return Err(NotVouched::Rewritten(grafts)),
            Err(source) => return Err(GitError::File { path: grafts.into(), source }.into()),
        }
        let is_before =
            ["merge-base", "--is-ancestor", "--end-of-options", revision.as_str(), "HEAD"];
        if self.ask(is_before)?.is_none() {
            return Err(NotVouched::Elsewhere(revision.clone()));
        }
        // The commit without its parents.
        let alone = format!("{revision}^!");
        match self.signed(&[&alone], signers)? {
            History::CannotCheck(why) => Err(NotVouched::CannotCheck(why)),
            // The id as well, since a name or a tag could lead to another commit later.
            History::Checked(found) => match &found[..] {
                [one] if one.trusted && one.revision == *revision => Ok(()),
                _ => Err(NotVouched::Unsigned {
                    revision: revision.clone(),
                    signers: signers.display().to_string(),
                }),
            },
        }
    }
}
