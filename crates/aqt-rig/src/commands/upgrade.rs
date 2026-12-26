use std::ffi::OsString;

use rig_config::Rig;
use rig_native::lock::LockError;
use rig_state::{Event, Hold, Remembered, UpgradeResult, WriterError};
use rig_system::{Source, UNATTENDED_LIMIT, Upgrade as Upgrading, UpgradeError};

use crate::command::Command;
use crate::outcome::{Answer, Exit, Failure, Json, Outcome};
use crate::screen::Screen;
use crate::session::Session;
use crate::upgrades::tell;

#[derive(clap::Args)]
pub struct Upgrade {
    #[arg(long, help = "list what is outdated and change nothing")]
    dry_run: bool,
}

impl Command for Upgrade {
    const USAGE: &'static str = "upgrade";
    const ABOUT: &'static str =
        "Upgrade the tools mise and Homebrew installed, within the versions their files allow";
    const EXAMPLES: &'static str = "aqt-rig upgrade --dry-run";

    fn run(self, _: Vec<OsString>, session: &mut Session<'_>) -> Answer {
        let Self { dry_run } = self;
        if !dry_run {
            session.afterwards(|session| session.after_run(&[Event::Upgrade], Source::Manual));
            Hold::refuse(&session.state())?;
        }
        let repo = session.repo_to_use("upgrade")?.repo.path;
        let (rig, problems) = Rig::load(&repo);
        problems.or(())?;
        let managers = rig.upgrade.by_hand();
        if managers.is_empty() {
            return Ok(left(session, "upgrade.managers is empty; nothing to upgrade"));
        }
        let programs = session.programs(&session.machine.interrupt)?;
        let limit = (!session.is_at_terminal()).then_some(UNATTENDED_LIMIT);
        let upgrade = Upgrading { programs: &*programs, managers, limit };
        let (at, folder) = (session.now(), session.state());
        let mut say = |note| tell(&mut session.screen, &note);
        let result = if dry_run {
            UpgradeResult { at, managers: upgrade.preview(&mut say) }
        } else {
            match upgrade.run(&folder, at, &mut say) {
                Ok(result) => result,
                Err(UpgradeError::Writer(WriterError::Lock(LockError::Held(_)))) => {
                    return Ok(left(session, "another upgrade is running; this one stops"));
                }
                Err(UpgradeError::Writer(error)) => return Err(error.into()),
                Err(error @ UpgradeError::Save(_)) => return Err(Failure::new(error)),
            }
        };
        let upgrade = rig_status::Upgrade::new(Some(&Remembered::Read(result)), false);
        Ok(Box::new(Upgraded { upgrade, dry_run }))
    }
}

/// Says why this run upgrades nothing. No extension runs and no report goes out for it.
fn left(session: &mut Session<'_>, why: &str) -> Box<dyn Outcome> {
    session.afterwards(|_| {});
    session.screen.info("upgrade", why);
    Box::new(Left)
}

struct Left;

impl Outcome for Left {
    fn tell(&self, _: &mut Screen) {}
}

struct Upgraded {
    upgrade: rig_status::Upgrade,
    dry_run: bool,
}

impl Outcome for Upgraded {
    fn tell(&self, screen: &mut Screen) {
        let failed: Vec<_> = self.upgrade.failed.iter().map(|manager| manager.name()).collect();
        if !failed.is_empty() {
            screen.fail("failed", failed.join(", "));
        } else if self.dry_run {
            screen.ok("done", "dry run, nothing changed");
        } else {
            screen.ok("done", "upgraded");
        }
    }

    fn json(&self) -> serde_json::Result<Json> {
        Json::result(&self.upgrade)
    }

    fn end(&self) -> Result<Exit, Failure> {
        Ok(if self.upgrade.failed.is_empty() { Exit::Done } else { Exit::Failed })
    }
}
