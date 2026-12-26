//! Carries a decision out: the claim, the write, the records, and the folder that comes back.

use std::cell::RefCell;
use std::path::{Path, PathBuf};

use rig_domain::{Failure, Plan, WriteError};
use rig_native::links::{Found, GivenBack, give_back};
use rig_native::records::{StateError, StateFolder};

use crate::error::FileError;
use crate::facts::{Facts, Undone};
use crate::outcome::{FolderBack, Outcome, State};
use crate::records::{FileJournal, Stored};
use crate::store::{FileStore, Job, is_taken};

/// A place where a run may be cut off. The next run recovers from each. A point is passed only when
/// what it names was done.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Point {
    /// The records are saved, and nothing is written yet or at all.
    Claimed,
    /// The file is written.
    Written,
    /// The records of a file that was written hold what is there now.
    Based,
}

/// What carries a decision out.
pub(crate) struct Step<'a> {
    pub home: &'a Path,
    pub repo: &'a Path,
    pub state: &'a StateFolder,
    pub plan: Plan<FileStore<'a>>,
    pub journal: FileJournal<'a>,
    pub stored: Stored,
    /// An address already holds a declared secret, whether aqt-rig put it there or not.
    pub finds_secret: bool,
}

impl Step<'_> {
    pub fn carry_out(
        mut self,
        facts: &Facts,
        outcome: &mut Outcome,
        passed: &mut dyn FnMut(Point),
    ) -> Result<(), FileError> {
        if let Err(error) = self.mark_what_was_found(facts, &outcome.path) {
            facts.sum_up(outcome, Some(Undone::NotApplied), false);
            return Err(FileError::SaveRecords(error));
        }
        let job = self.journal.job.clone();
        let ran = run(self.plan, self.journal, &job, passed);
        let undone = match ran.as_ref().map_err(Box::as_ref) {
            Ok(()) | Err(Failure::Settle(_)) => None,
            Err(Failure::Raced) => Some(Undone::Raced),
            Err(Failure::Claim(_) | Failure::Write(_) | Failure::ClaimLeft { .. }) => {
                Some(Undone::NotApplied)
            }
        };
        if undone.is_some() {
            facts.sum_up(outcome, undone, false);
        }
        let mut job = job.borrow_mut();
        let replaced = match (&job.found, &facts.live) {
            (Found::Replaceable(_) | Found::OtherLink(_), Some(live))
                if ran.is_ok() && !job.done.written && !job.done.removed =>
            {
                job.write(Some(live))
            }
            (
                Found::Nothing
                | Found::Replaceable(_)
                | Found::OtherLink(_)
                | Found::RealFile
                | Found::RealFolder,
                _,
            ) => Ok(()),
        };
        (outcome.written, outcome.removed) = (job.done.written, job.done.removed);
        (outcome.moved, outcome.copy) = (job.done.moved.take(), job.done.copy.take());
        match ran.map_err(|failure| *failure) {
            Ok(()) => {}
            Err(Failure::Raced) => return Ok(()),
            Err(Failure::Claim(error) | Failure::Settle(error)) => {
                return Err(FileError::SaveRecords(error));
            }
            Err(Failure::Write(error)) => return Err(error),
            Err(Failure::ClaimLeft { write, journal }) => {
                return Err(FileError::ClaimLeft { write: write.map(Box::new), records: journal });
            }
        }
        match replaced {
            Ok(()) => {}
            Err(WriteError::Raced) => {
                outcome.state = State::Raced;
                return Ok(());
            }
            Err(WriteError::Failed(error)) => return Err(error),
        }
        if facts.rendering.is_nothing() {
            return bring_folder_back(self.home, self.repo, self.state, outcome);
        }
        Ok(())
    }

    /// Brings the mark of a secret up to what was found, before anything is written. Only a file found
    /// gone loses it: a link the owner put there may lead to a file that still holds the secret.
    fn mark_what_was_found(&mut self, facts: &Facts, path: &Path) -> Result<(), StateError> {
        let marked = self.journal.file.secret;
        let is_gone = facts.live.is_none() && !is_taken(path);
        let marks = !is_gone && (marked || self.finds_secret);
        if marks == marked {
            return Ok(());
        }
        let all = &mut self.stored.all;
        if all.target.is_empty() {
            all.target.clone_from(&self.journal.file.target);
            all.format.clone_from(&self.journal.file.format);
        }
        all.secret = marks;
        self.state.save_records(all)?;
        self.journal.file.secret = marks;
        Ok(())
    }
}

fn run<'a>(
    plan: Plan<FileStore<'a>>,
    journal: FileJournal<'a>,
    job: &RefCell<Job<'a>>,
    passed: &mut dyn FnMut(Point),
) -> Result<(), Box<Failure<FileError, StateError>>> {
    let saves = journal.saves.clone();
    let claimed = plan.claim(journal)?;
    let claims = saves.get();
    if claims > 0 {
        passed(Point::Claimed);
    }
    let written = claimed.write()?;
    let is_written = job.borrow().done.written || job.borrow().done.removed;
    if is_written {
        passed(Point::Written);
    }
    written.settle()?;
    if saves.get() > claims {
        passed(if is_written { Point::Based } else { Point::Claimed });
    }
    Ok(())
}

/// Moves a folder back that made room for a file, once the file is given back. Its record goes when
/// it is back, when it is gone, or when the owner has something at the path.
fn bring_folder_back(
    home: &Path,
    repo: &Path,
    state: &StateFolder,
    outcome: &mut Outcome,
) -> Result<(), FileError> {
    let stored = state.records(&outcome.target).map_err(FileError::ReadRecords)?;
    let Some(mut stored) = stored.filter(|stored| {
        stored.format == outcome.format.to_string()
            && stored.records.is_empty()
            && !stored.moved_to.is_empty()
    }) else {
        return Ok(());
    };
    let from = PathBuf::from(std::mem::take(&mut stored.moved_to));
    let back = outcome.folder_back.insert(FolderBack { from: from.clone(), how: None });
    let how: GivenBack = give_back(&from, &outcome.path, home, home, repo)?;
    back.how = Some(how);
    state.save_records(&stored).map_err(FileError::SaveRecords)
}
