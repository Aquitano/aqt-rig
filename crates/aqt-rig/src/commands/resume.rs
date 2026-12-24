use std::ffi::OsString;

use rig_apply::Extent;
use rig_config::{Rig, shell_path};
use rig_state::{Event, Hold};
use rig_sync::{Git, Revision, SyncSource, list};
use rig_system::Source;

use crate::applying::{Applied, Applying, By};
use crate::checkout::Checkout;
use crate::command::Command;
use crate::commands::rollback::back_to;
use crate::outcome::{Answer, Exit, Failure, Json, Outcome};
use crate::screen::Screen;
use crate::session::Session;

#[derive(clap::Args)]
pub struct Resume {}

impl Command for Resume {
    const USAGE: &'static str = "resume";
    const ABOUT: &'static str = "Leave a local rollback hold and follow the checkout again";
    const EXAMPLES: &'static str = "aqt-rig resume";

    fn run(self, _: Vec<OsString>, session: &mut Session<'_>) -> Answer {
        let _held = session.lock_run()?;
        let mut hold = session
            .rollback_hold()?
            .ok_or_else(|| Failure::new("this machine has no rollback hold"))?;
        let Checkout { repo, remembered } = session.repo_to_use("resume")?;
        if !rig_config::same_folder(&hold.repo, &repo.path) {
            return Err(Failure::new(format!(
                "the rollback hold in {} is for the checkout at {}, not {}; move the checkout back there, or write its new path as repo into that file, then run aqt-rig resume again",
                session.shown(&Hold::path(&session.state())),
                session.shown(&hold.repo),
                session.shown(&repo.path)
            )));
        }
        let rig = Rig::load(&repo.path).0;
        let source = Git::new(repo.path.clone(), rig.sync.branch.clone(), None);
        go_back(&source, &hold)?;
        // What differs from the branch from here on is the owner's work.
        if hold.is_switching {
            hold.is_switching = false;
            session.save_rollback_hold(&hold)?;
        }
        let config = session.read_config(&repo.path)?;
        let place = session.place(repo);
        session.afterwards(|session| session.after_run(&[Event::Apply], Source::Manual));
        let report = session.apply(Applying {
            place: &place,
            remembered: &remembered,
            // The one of this machine, since the run it went back to may have had another.
            profile: None,
            source: &source,
            config: Some(config),
            by: By::Hand {
                command: Event::Apply,
                replace_in_the_way: false,
                overwrite: Vec::new(),
            },
            extent: Extent::Everything,
            dry_run: false,
        });
        let applied = Applied::new(session, &place, report, false);
        let clear = applied.report.stopped.is_none()
            && applied.report.incomplete.is_empty()
            && applied.report.result.failed.is_empty()
            && applied.report.result.error.is_none();
        if clear {
            session.clear_rollback_hold()?;
        }
        Ok(Box::new(Resumed { applied, clear }))
    }
}

/// Brings the checkout back to its branch when the rollback was cut off before it did. One that someone
/// moved since stays where it is.
fn go_back(git: &Git, hold: &Hold) -> Result<(), Failure> {
    let target = Revision::new(hold.target.clone());
    let (branch, head) = (git.branch().map_err(Failure::new)?, git.head().map_err(Failure::new)?);
    let away = match branch {
        Some(branch) if branch == hold.branch => false,
        None if hold.is_switching && head.as_ref() == Some(&target) => true,
        Some(other) => {
            let text = format!("the checkout is on {other}, and the rollback left {}", hold.branch);
            return Err(Failure::new(format!("{text}; switch back to it first")));
        }
        None => {
            let text = "the checkout has a detached HEAD, which this rollback did not leave";
            return Err(Failure::new(format!("{text}; switch back to {} first", hold.branch)));
        }
    };
    if !hold.is_switching {
        return Ok(());
    }
    if away {
        let branch = git.resolve_branch(&hold.branch).map_err(Failure::new)?;
        stop_for_leftovers(git, &branch, hold)?;
        back_to(git, &hold.branch).map_err(Failure::new)
    } else {
        stop_for_leftovers(git, &target, hold)
    }
}

/// Stops when a checkout from the last commit to `other` was cut off and left files behind. Which of them
/// git wrote and which are an edit made since is not knowable, so the owner decides. Sync would publish
/// them all.
fn stop_for_leftovers(git: &Git, other: &Revision, hold: &Hold) -> Result<(), Failure> {
    let written = git.files_between(other).map_err(Failure::new)?;
    let mut left: Vec<_> = git.local_changes().map_err(Failure::new)?;
    left.retain(|change| written.contains(&change.path));
    if left.is_empty() {
        return Ok(());
    }
    let left: Vec<_> = left.into_iter().map(|change| change.path).collect();
    let unlock = git.index_lock().map_err(Failure::new)?.map_or_else(String::new, |lock| {
        format!("make sure that no other git runs there and remove {}; ", lock.display())
    });
    // On a branch that exists, the first command would fail and the commit land on the current one.
    let mut n = 1;
    while git.resolve_branch(&format!("rollback-leftovers-{n}")).is_ok() {
        n += 1;
    }
    // A stash refuses a folder that is a link in one of the commits.
    let git = format!("git -C {}", shell_path(&hold.repo.to_string_lossy()));
    let branch = shell_path(&hold.branch);
    let text = format!(
        "the rollback was cut off while git changed the checkout, which left {}; an edit you made since can be among them; {unlock}keep every change of the checkout on a branch of its own, then run aqt-rig resume again: {git} checkout -b rollback-leftovers-{n}; {git} add --all; {git} commit --allow-empty -m leftovers; {git} checkout --no-overwrite-ignore {branch}",
        list(&left)
    );
    Err(Failure::new(text).ending(Exit::NeedsYou))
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
        } else {
            screen
                .warn("rollback", "the hold remains because the checkout did not apply completely");
        }
    }

    fn json(&self) -> serde_json::Result<Json> {
        Json::result(&serde_json::json!({
            "resume": true,
            "hold_cleared": self.clear,
            "apply": self.applied.json(),
        }))
    }

    fn end(&self) -> Result<Exit, Failure> {
        if self.clear { self.applied.end() } else { Ok(Exit::NeedsYou) }
    }
}
