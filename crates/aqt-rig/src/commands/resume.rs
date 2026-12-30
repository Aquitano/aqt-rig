pub mod leftovers;

use std::collections::BTreeSet;
use std::ffi::OsString;

use rig_apply::{Action, Gap, Item, Kind};
use rig_config::Rig;
use rig_native::lock::Lock;
use rig_state::{Event, Hold, HoldError};
use rig_sync::{Git, Revision};
use rig_system::Source;

use crate::applying::{Applied, Applying};
use crate::checkout::{Checkout, git_of};
use crate::command::Command;
use crate::commands::rollback::{NOTHING, Whereabouts, back_to, moved};
use crate::outcome::{Answer, Exit, Failure, Json, Outcome};
use crate::screen::Screen;
use crate::session::{Session, run_lock};

#[derive(clap::Args)]
pub struct Resume {}

impl Command for Resume {
    const USAGE: &'static str = "resume";
    const ABOUT: &'static str = "Leave a local rollback hold and follow the checkout again";
    const EXAMPLES: &'static str = "aqt-rig resume";

    fn run(self, _: Vec<OsString>, session: &mut Session<'_>) -> Answer {
        let state = session.state();
        let _held = Lock::take(&run_lock(&state))?;
        let mut hold = Hold::read(&state)
            .map_err(|error| unreadable(&error))?
            .ok_or_else(|| Failure::new("this machine has no rollback hold"))?;
        let Checkout { repo, remembered } = session.repo_to_use("resume")?;
        if !rig_native::links::same_place(&hold.repo, &repo.path) {
            return Err(Failure::new(format!(
                "the rollback hold in {} is for the checkout at {}, not {}; move the checkout back there, or write its new path as repo into that file, then run aqt-rig resume again",
                session.shown(&Hold::path(&state)),
                session.shown(&hold.repo),
                session.shown(&repo.path)
            )));
        }
        let source = git_of(&repo.path);
        go_back(&source, &hold, &session.shown(&Hold::path(&state)))?;
        // What differs from the branch from here on is the owner's work.
        if hold.is_switching {
            hold.is_switching = false;
            session.save_rollback_hold(&hold)?;
        }
        // The branch may pin another release by now, and the hold stays until that one resumes.
        session.hold_for_pin(&Rig::load(&repo.path).0)?;
        // Do not report an apply when the release pin rejects the resume before any files change.
        session.afterwards(|session| session.after_run(&[Event::Apply], Source::Manual));
        let config = session.read_config(&repo.path)?;
        match Whereabouts::of(&source, &hold)? {
            Whereabouts::Branch => {}
            Whereabouts::Target => return Err(moved("the target again", &hold, NOTHING)),
            Whereabouts::Elsewhere(at) => return Err(moved(&at, &hold, NOTHING)),
        }
        let path = repo.path.clone();
        let place = session.place(repo);
        // The profile is the one of this machine, since the run it went back to may have had another.
        let report = session.apply(Applying {
            config: Some(config),
            ..Applying::by_hand(Event::Apply, &place, &remembered, &source)
        });
        let applied = Applied::new(session, place, report, false);
        // The rollback ran no step, so one that fails now is for the next apply to try again. A hold
        // would keep that from running.
        let is_failed_step = |item: &&Item| (item.kind, item.action) == (Kind::Step, Action::Fail);
        let steps: BTreeSet<_> =
            applied.report.items.iter().filter(is_failed_step).map(|item| &item.target).collect();
        // Waiting values, links in the way and undo-waiting steps are ordinary apply outcomes. The
        // branch is live again once no phase stopped and no file or link failed. A held-back run is
        // represented by `Gap::HeldBack` in `incomplete` and therefore keeps the hold. Values that
        // Varlock did not give wait too, and `aqt-rig tools`, which downloads it, refuses during a hold.
        let clear = applied.report.stopped.is_none()
            && applied.report.incomplete.iter().all(|gap| *gap == Gap::ValuesUnread)
            && applied.report.result.failed.iter().all(|name| steps.contains(name))
            && applied.report.result.error.is_none();
        if clear {
            session.clear_rollback_hold()?;
            session.follow_release(&path, false);
        }
        Ok(Box::new(Resumed { applied, clear }))
    }
}

/// What to do about a marker that says too little to go back by itself.
fn unreadable(error: &HoldError) -> Failure {
    let how = match error {
        HoldError::Later { .. } => "run aqt-rig resume with that release",
        HoldError::Io { .. } | HoldError::Damaged { .. } => BY_HAND,
    };
    let text = format!("the rollback hold cannot be read, so it stays: {error}; {how}");
    Failure::new(text).ending(Exit::NeedsYou)
}

const BY_HAND: &str = "switch the checkout back to its branch and look at git status, then remove that file and run aqt-rig apply";

/// Brings the checkout back to its branch when the rollback was cut off before it did. One that someone
/// moved since stays where it is.
fn go_back(git: &Git, hold: &Hold, file: &str) -> Result<(), Failure> {
    let target = Revision::new(hold.target.clone());
    let wrong = |what: &str| {
        let text = format!(
            "the rollback hold in {file} names {what}, which the checkout does not have; {BY_HAND}"
        );
        Failure::new(text).ending(Exit::NeedsYou)
    };
    let branch = git.resolve_branch(&hold.branch).map_err(Failure::new)?;
    let branch = branch.ok_or_else(|| wrong(&format!("the branch {}", hold.branch)))?;
    if hold.is_switching {
        // Both would make what the checkout left look like an edit of the owner.
        if !git.has_commit(&target).map_err(Failure::new)? {
            return Err(wrong(&format!("the commit {target}")));
        }
        git.replaces_nothing().map_err(|why| {
            let text = format!("{why}, then run aqt-rig resume again");
            Failure::new(text).ending(Exit::NeedsYou)
        })?;
    }
    let away = match Whereabouts::of(git, hold)? {
        Whereabouts::Branch => false,
        Whereabouts::Target if hold.is_switching => true,
        Whereabouts::Target => return Err(moved("the target again", hold, NOTHING)),
        Whereabouts::Elsewhere(at) => return Err(moved(&at, hold, NOTHING)),
    };
    if !hold.is_switching {
        return Ok(());
    }
    if away {
        stop_for_leftovers(git, &branch, hold)?;
        back_to(git, hold, NOTHING)
    } else {
        stop_for_leftovers(git, &target, hold)
    }
}

/// Stops when a checkout from the last commit to `other` was cut off and left files behind. Sync would
/// publish them.
fn stop_for_leftovers(git: &Git, other: &Revision, hold: &Hold) -> Result<(), Failure> {
    match leftovers::steps(git, other, &hold.repo).map_err(Failure::new)? {
        Some(steps) => Err(Failure::new(steps).ending(Exit::NeedsYou)),
        None => Ok(()),
    }
}

struct Resumed {
    applied: Applied,
    clear: bool,
}

impl Outcome for Resumed {
    fn tell(&self, screen: &mut Screen) {
        self.applied.tell_end(screen);
        if self.clear {
            screen.ok("rollback", "the hold is gone and this machine follows the checkout again");
            if !self.applied.report.result.failed.is_empty() {
                screen.info("rollback", "the next apply tries again what failed");
            }
        } else {
            screen
                .warn("rollback", "the hold remains because the checkout did not apply completely");
        }
    }

    fn json(&self) -> serde_json::Result<Json> {
        Ok(Json::Result(serde_json::json!({
            "resume": true,
            "hold_cleared": self.clear,
            "apply": self.applied.json(),
        })))
    }

    fn end(&self) -> Result<Exit, Failure> {
        let end = self.applied.end();
        if self.clear {
            return end;
        }
        end.map_err(|why| why.ending(Exit::NeedsYou))?;
        Ok(Exit::NeedsYou)
    }
}
