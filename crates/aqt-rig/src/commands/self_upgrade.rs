use std::ffi::OsString;
use std::path::PathBuf;

use rig_config::{Pin, RELEASES, Release, Rig, quote};
use rig_native::lock::LockError;
use rig_state::{Hold, WriterError, load};
use rig_status::pin_check;
use rig_system::{SelfUpgradeError, latest_release};
use serde::Serialize;

use crate::command::{Command, Operands};
use crate::outcome::{Answer, ErrorCode, Exit, Failure, Json, Outcome};
use crate::screen::Screen;
use crate::session::Session;

#[derive(clap::Args)]
pub struct SelfUpgrade {
    #[arg(long, help = "say what would be installed and moved, and change nothing")]
    dry_run: bool,
}

impl Command for SelfUpgrade {
    const USAGE: &'static str = "self-upgrade [<version>]";
    const ABOUT: &'static str = "Install the latest aqt-rig release, or the one named, through mise, and move the timer to it";
    const EXAMPLES: &'static str = "aqt-rig self-upgrade\naqt-rig self-upgrade 0.10.0";
    const OPERANDS: Operands = Operands::AtMost(1);

    fn run(self, operands: Vec<OsString>, session: &mut Session<'_>) -> Answer {
        let named = operands.first().map(|named| {
            let named = named.to_string_lossy();
            Release::new(&named).ok_or_else(|| {
                let named = quote(&named);
                Failure::usage(format!(
                    "{named} is not one release, such as 0.10.0: no v, no range and no latest"
                ))
            })
        });
        let named = named.transpose()?;
        let repo = session.repo_to_use("self-upgrade")?.repo.path;
        let folder = session.state();
        let pin = Rig::pin_of(&repo)?;
        let state = load(&folder).map_err(Failure::new)?;
        let version = &session.machine.version;
        let pin = pin_check(state.sync.as_ref(), &repo, pin.as_ref(), version).want;
        let running = session.release();
        if let Some(named) = &named {
            refuse(&mut session.screen, pin.as_ref(), running.as_ref(), named)?;
        }

        let interrupt = session.machine.interrupt.clone();
        let programs = session.programs(&interrupt)?;
        let binary = session.machine.executable.clone().unwrap_or_default();
        let upgrade = session.self_upgrade(&*programs, &binary, &folder);
        match upgrade.check() {
            Ok(()) => {}
            Err(SelfUpgradeError::NotMise) => {
                install_by_hand(&mut session.screen, named.as_ref());
                return Err(Failure::quiet(Exit::NeedsYou));
            }
            Err(error) => return Err(Failure::new(error)),
        }
        let wanted = match named {
            Some(named) => {
                if running.as_ref() != Some(&named) {
                    let released = session.check_released(&named);
                    released.map_err(|why| Failure::new(format!("nothing is installed: {why}")))?;
                }
                named
            }
            None => {
                let latest = latest_release(session.machine.http()).map_err(Failure::new)?;
                running.clone().filter(|running| latest.is_older_than(running)).unwrap_or(latest)
            }
        };
        refuse(&mut session.screen, pin.as_ref(), running.as_ref(), &wanted)?;
        upgrade.refuse_held(&wanted).map_err(held)?;

        let end = if running.as_ref() == Some(&wanted) {
            End::Runs
        } else if self.dry_run {
            match upgrade.binary(&wanted) {
                Ok(binary) => End::Would(binary),
                Err(error) => End::Failed(Failure::new(error)),
            }
        } else {
            session.screen.info("release", format!("installing {wanted} through mise"));
            match upgrade.install(&wanted) {
                Ok(binary) => End::Installed(binary),
                Err(_) if interrupt.is_raised() => End::Failed(Failure::interrupted()),
                // A rollback began since the check above.
                Err(SelfUpgradeError::Writer(
                    error @ (WriterError::Held { .. } | WriterError::Unreadable(_)),
                )) => End::Failed(held(error)),
                Err(error) => {
                    let current = session.release_name();
                    let why = Failure::new(format!(
                        "could not install {wanted}, and {current} stays in use: {error}"
                    ));
                    let busy = matches!(
                        error,
                        SelfUpgradeError::Writer(WriterError::Lock(LockError::Held(_)))
                    );
                    End::Failed(if busy { why.coded(ErrorCode::LockHeld) } else { why })
                }
            }
        };
        let held = matches!(&end, End::Installed(_)) && Hold::refuse(&folder).is_err();
        let current = session.release_name().to_owned();
        let screen = &mut session.screen;
        let target = match &end {
            End::Runs => {
                screen.ok("release", format!("this already is release {wanted}"));
                Some(&binary)
            }
            End::Would(path) => {
                let text = format!("would install {wanted} through mise in place of {current}");
                screen.info("release", text);
                Some(path)
            }
            End::Installed(path) => {
                screen.ok("release", format!("installed {wanted} in place of {current}"));
                Some(path)
            }
            End::Failed(_) => None,
        };
        if let Some(target) = target {
            // A job on another release than the one the pin names could never sync, so it moves back too.
            let back = pin == Some(Pin::Exact(wanted.clone()));
            session.move_job_to(&repo, target, &wanted, self.dry_run, back);
        }
        Ok(Box::new(Upgraded { dry_run: self.dry_run, from: running, to: wanted, end, held }))
    }
}

/// Refuses a release the pin does not allow, and one older than the running one unless the pin names
/// exactly it.
fn refuse(
    screen: &mut Screen,
    pin: Option<&Pin>,
    running: Option<&Release>,
    wanted: &Release,
) -> Result<(), Failure> {
    if let Some(pin) = pin.filter(|pin| !pin.allows(wanted)) {
        let mut text = format!("the repo pins {pin}, which does not allow {wanted}");
        if let Some(allowed) = pin.release().filter(|allowed| Some(*allowed) != running) {
            text += &format!("; aqt-rig self-upgrade {allowed} installs a release it allows");
        }
        screen.fail("pin", text);
        return Err(Failure::quiet(Exit::NeedsYou).coded(ErrorCode::Pinned));
    }
    let is_named = pin == Some(&Pin::Exact(wanted.clone()));
    match running.filter(|running| wanted.is_older_than(running) && !is_named) {
        Some(running) => Err(Failure::new(format!("{wanted} is older than this release, {running}; self-upgrade goes back only to the one release rig: in rig.yaml names")).ending(Exit::NeedsYou)),
        None => Ok(()),
    }
}

/// Why a hold keeps a release from being installed, with the way out for a branch that pins an older one.
fn held(error: WriterError) -> Failure {
    let text = format!(
        "{error}. Until then self-upgrade only goes to a newer release, since an older one may not know of the rollback; if resume needs another release, let rig: in rig.yaml allow this one"
    );
    Failure { message: Some(text), ..error.into() }
}

fn install_by_hand(screen: &mut Screen, named: Option<&Release>) {
    let (page, tool) = match named {
        Some(named) => (format!("{RELEASES}/tag/v{named}"), named.to_string()),
        None => (format!("{RELEASES}/latest"), "latest".into()),
    };
    screen.fail("release", "mise did not install this aqt-rig, so nothing changed. Install the release the way you installed this one:");
    screen
        .info("", format!("from {page}, or by downloading the aqt-rig archive for your platform"));
    screen.info(
        "",
        format!("To let mise install it: mise use -g --pin github:Aquitano/aqt-rig@{tool}"),
    );
    screen.info("", "Then run aqt-rig resume when status reports a rollback hold, or aqt-rig sync otherwise, which can move the timer to it. Run aqt-rig timer on if status still says the timer is outdated.");
}

/// What became of the release, with its binary.
enum End {
    Runs,
    Would(PathBuf),
    Installed(PathBuf),
    Failed(Failure),
}

struct Upgraded {
    dry_run: bool,
    /// `None` for a development build.
    from: Option<Release>,
    to: Release,
    end: End,
    held: bool,
}

fn installed_message(to: &Release, held: bool) -> String {
    if held {
        format!(
            "the next aqt-rig command runs {to}; a rollback hold is still active, so run aqt-rig resume with a release the repo pin allows"
        )
    } else {
        format!(
            "the next aqt-rig command runs {to}; aqt-rig sync takes in and applies the config with it"
        )
    }
}

impl Outcome for Upgraded {
    fn tell(&self, screen: &mut Screen) {
        match self.end {
            End::Runs | End::Failed(_) => {}
            End::Would(_) => screen.ok("done", "dry run, nothing changed"),
            End::Installed(_) => screen.ok("done", installed_message(&self.to, self.held)),
        }
    }

    fn end(&self) -> Result<Exit, Failure> {
        if let End::Failed(why) = &self.end {
            return Err(why.clone());
        }
        Ok(Exit::Done)
    }

    fn json(&self) -> serde_json::Result<Json> {
        #[derive(Serialize)]
        struct Whole {
            dry_run: bool,
            from: String,
            to: String,
            changed: bool,
        }
        Json::result(&Whole {
            dry_run: self.dry_run,
            from: self.from.as_ref().map(Release::to_string).unwrap_or_default(),
            to: self.to.to_string(),
            changed: matches!(self.end, End::Installed(_)),
        })
    }
}

#[cfg(test)]
mod tests {
    use super::installed_message;
    use rig_config::Release;

    #[test]
    fn an_install_during_a_hold_tells_the_owner_to_resume() {
        let release = Release::new("0.12.0").unwrap();
        let message = installed_message(&release, true);
        assert!(message.contains("aqt-rig resume"));
        assert!(!message.contains("aqt-rig sync"));
    }
}
