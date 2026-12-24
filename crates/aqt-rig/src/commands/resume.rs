use std::ffi::OsString;

use rig_apply::Extent;
use rig_config::Rig;
use rig_state::Event;
use rig_sync::Git;
use rig_system::Source;

use crate::applying::{Applied, Applying, By};
use crate::checkout::Checkout;
use crate::command::Command;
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
        let hold = session
            .rollback_hold()?
            .ok_or_else(|| Failure::new("this machine has no rollback hold"))?;
        let Checkout { repo, remembered } = session.repo_to_use("resume")?;
        if !rig_config::same_folder(&hold.repo, &repo.path) {
            return Err(Failure::new("the rollback hold belongs to another config repository"));
        }
        let rig = Rig::load(&repo.path).0;
        let source = Git::new(repo.path.clone(), rig.sync.branch.clone(), None);
        let branch = source.branch().map_err(Failure::new)?;
        if branch != hold.branch {
            return Err(Failure::new(format!(
                "the checkout is on {branch}, but the rollback hold expects {}",
                hold.branch
            )));
        }
        let config = session.read_config(&repo.path)?;
        config.describe(&hold.profile).map_err(Failure::new)?;
        let place = session.place(repo);
        session.afterwards(|session| session.after_run(&[Event::Apply], Source::Manual));
        let report = session.apply(Applying {
            place: &place,
            remembered: &remembered,
            profile: Some(hold.profile.clone()),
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
