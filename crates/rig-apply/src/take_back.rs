//! Takes the change of an app that replaced a link with a file of its own into the repo, as if the app
//! had written through the link, and makes the link again.

use std::fs;
use std::path::{Path, PathBuf};
use std::time::SystemTime;

use rig_config::Plan;
use rig_native::atomic::{ChangeError, keep_copy, remove_checked, replace_checked};
use rig_native::links::{self, Action, Found, Input, LinkError, Want, display};
use rig_native::records::{LinkRecord, StateError, StateFolder};
use rig_state::{Replaced, State, update};
use rig_sync::{QUIET, RepoPath, Scope};
use rig_tools::Place;

/// What became of a link that something real took the place of.
#[derive(Debug)]
pub enum TakenBack {
    /// The repo has the app's version, and the link is back. A preview has no copy.
    Taken(Option<SafeCopy>),
    /// Both held the same, and the link is back.
    LinkedAgain(Option<SafeCopy>),
    /// It changed within the quiet period, or the repo's file has a change that is not committed yet.
    Waits,
    /// Nothing changed, since the repo's file may have a change that this one lacks.
    Diverged,
    /// Nothing changed, since a filter of git hides how this differs from the last commit.
    Hidden,
    /// One of the two is a folder, which nothing here merges.
    NoFile,
    /// The repo's file changed before a commit had the app's version, which is in this copy.
    Copied(PathBuf),
    Failed(String),
}

/// The app's version beside the link. Another program may write the repo's file at any moment, so this
/// stays until a commit has the content, or until sync is done with the checkout.
#[derive(Debug)]
pub struct SafeCopy {
    path: PathBuf,
    /// The file it was copied to.
    kept: PathBuf,
    content: Vec<u8>,
}

impl SafeCopy {
    pub fn content(&self) -> &[u8] {
        &self.content
    }

    pub fn remove(self) -> Result<(), ChangeError> {
        remove_checked(&self.path, &self.content)
    }

    /// Removes the copy when the repo's file has its content, and otherwise returns where it is.
    pub fn settle(self) -> Result<Option<PathBuf>, ChangeError> {
        if fs::read(&self.kept).is_ok_and(|now| now == self.content) {
            return self.remove().map(|()| None);
        }
        Ok(Some(self.path))
    }
}

type IsHidden<'a> = dyn Fn(&RepoPath, &[u8]) -> Result<bool, String> + 'a;

pub struct TakeBack<'a> {
    pub place: &'a Place,
    /// What the profile of this machine declares.
    pub plan: &'a Plan,
    /// What sync may commit.
    pub scope: &'a Scope,
    /// Whether a file of the repo has a change that is not committed. Taking the app's file would lose it.
    pub is_draft: &'a dyn Fn(&RepoPath) -> bool,
    /// Whether no commit could hold this content for a file of the repo.
    pub is_hidden: &'a IsHidden<'a>,
    pub now: SystemTime,
    pub is_preview: bool,
}

#[derive(Debug, thiserror::Error)]
enum Failure {
    #[error(transparent)]
    Link(#[from] LinkError),
    #[error(transparent)]
    Change(#[from] ChangeError),
    #[error(transparent)]
    State(#[from] StateError),
    #[error("{0}")]
    Git(String),
    #[error("read it: {0}")]
    Read(#[from] std::io::Error),
}

impl TakeBack<'_> {
    /// Looks at every replaced link that the profile marks with `sync: true`. Each comes with its target
    /// and its file in the repo.
    pub fn run(&self, state: &State) -> Vec<(String, RepoPath, TakenBack)> {
        let Place { home, repo, .. } = self.place;
        let mut done = Vec::new();
        for replaced in state.replaced_links(&repo.path) {
            let path = &replaced.record.path;
            if !replaced.is_shared(self.plan, self.scope, home, &repo.path) {
                continue;
            }
            let loses_draft = replaced.how == Replaced::Newer && (self.is_draft)(&replaced.source);
            let waits = loses_draft || !self.is_quiet(path);
            let became = match replaced.how {
                Replaced::NoFile => TakenBack::NoFile,
                Replaced::Diverged => TakenBack::Diverged,
                Replaced::Same | Replaced::Newer if waits => TakenBack::Waits,
                Replaced::Same | Replaced::Newer => {
                    let took = self.take(state, replaced.record, &replaced.source);
                    took.unwrap_or_else(|failure| TakenBack::Failed(failure.to_string()))
                }
            };
            done.push((display(path, home), replaced.source, became));
        }
        done
    }

    fn is_quiet(&self, path: &Path) -> bool {
        let changed = fs::symlink_metadata(path).and_then(|found| found.modified());
        changed.is_ok_and(|at| self.now.duration_since(at).is_ok_and(|age| age >= QUIET))
    }

    /// The repo gets the content before the link takes the file's place, so a run that is cut off in
    /// between leaves two files that hold the same, which the next one links.
    fn take(
        &self,
        state: &State,
        record: &LinkRecord,
        source: &RepoPath,
    ) -> Result<TakenBack, Failure> {
        let Place { home, repo, .. } = self.place;
        let want = Want {
            target: display(&record.path, home),
            path: record.path.clone(),
            source: source.local(Path::new("")),
            ..Want::default()
        };
        // The plan is made before the file is read. It refuses to replace a file that an app saves
        // after that.
        let mut plan = links::plan(&Input {
            home,
            repo: &repo.path,
            want: &[want],
            clean: &[],
            recorded: std::slice::from_ref(record),
            skills: false,
        })?;
        let Some(entry) = plan.entries.first_mut() else { return Ok(TakenBack::Waits) };
        if !matches!(entry.action, Action::InTheWay(Found::RealFile)) {
            return Ok(TakenBack::Waits);
        }
        entry.action = Action::Relink;
        for entry in &plan.entries {
            plan.refusal(entry)?;
        }
        let changed_at = fs::metadata(&record.path)?.modified()?;
        let (live, kept) = (fs::read(&record.path)?, fs::read(&record.source)?);
        let how = state.compare_content(record, &live, &kept);
        if matches!(how, Replaced::Same | Replaced::Newer)
            && (self.is_hidden)(source, &live).map_err(Failure::Git)?
        {
            return Ok(TakenBack::Hidden);
        }
        let took: fn(Option<SafeCopy>) -> TakenBack = match how {
            Replaced::Diverged | Replaced::NoFile => return Ok(TakenBack::Diverged),
            Replaced::Same if self.is_preview => return Ok(TakenBack::LinkedAgain(None)),
            Replaced::Newer if self.is_preview => return Ok(TakenBack::Taken(None)),
            Replaced::Same => TakenBack::LinkedAgain,
            Replaced::Newer => {
                replace_checked(&record.source, Some(&kept), &live)?;
                update(&StateFolder::of(home), |state| state.note_content(record, &live))?;
                // The quiet period counts from the app's save. Without this it only starts over.
                let written = fs::File::options().write(true).open(&record.source);
                let _ = written.and_then(|file| file.set_modified(changed_at));
                TakenBack::Taken
            }
        };
        let copy = keep_copy(&record.path, &live)?;
        let copy = SafeCopy { path: copy, kept: record.source.clone(), content: live };
        let mut stays = None;
        for outcome in plan.execute(false) {
            if let Some(error) = outcome.error() {
                stays = Some(TakenBack::Failed(error.to_string()));
            } else if matches!(outcome.entry.action, Action::InTheWay(_)) {
                // The app saved once more, and the next sync takes that.
                stays = Some(TakenBack::Waits);
            }
        }
        let Some(stays) = stays else { return Ok(took(Some(copy))) };
        Ok(copy.settle()?.map_or(stays, TakenBack::Copied))
    }
}
