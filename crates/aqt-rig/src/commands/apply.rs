use std::ffi::OsString;
use std::path::Path;

use rig_config::{Config, ConfigError, Machine as Remembered, Rig};
use rig_state::{ApplyResult, Event, update};
use rig_sync::Git;
use rig_system::Source;
use rig_tools::Place;

use crate::applying::{Applied, ApplyJson, Applying, By, Decisions};
use crate::checkout::Checkout;
use crate::command::Command;
use crate::commands::host;
use crate::outcome::{Answer, ErrorCode, Exit, Failure, Json, Outcome};
use crate::screen::Screen;
use crate::session::Session;

#[derive(clap::Args)]
pub struct Apply {
    #[arg(long, help = "print what would change and change nothing")]
    dry_run: bool,
    #[arg(
        long,
        help = "exit 3 if a file or step waits for values or Varlock gave none, and nothing failed"
    )]
    require_values: bool,
    #[arg(
        long,
        value_name = "strings",
        value_delimiter = ',',
        help = "replace this generated file with what the profile wants, even if an app changed it"
    )]
    overwrite: Vec<String>,
}

impl Command for Apply {
    const USAGE: &'static str = "apply";
    const ABOUT: &'static str = "Make this machine match the checkout as it is";
    const EXAMPLES: &'static str = "aqt-rig apply --dry-run";

    fn run(self, _: Vec<OsString>, session: &mut Session<'_>) -> Answer {
        let dry_run = self.dry_run;
        Ok(match self.run_or_stop(session) {
            Ok(outcome) => outcome,
            Err(failure) => Box::new(Unapplied { failure, dry_run, saved: None }),
        })
    }
}

impl Apply {
    fn run_or_stop(self, session: &mut Session<'_>) -> Answer {
        if self.dry_run {
            let found = session.repo_to_read()?;
            return self.apply(found, session);
        }
        session.repo_to_use("apply")?;
        let _held = session.lock_run()?;
        // Found again under the lock, as machine.yaml may have changed while it waited.
        let found = session.repo_to_use("apply")?;
        session.afterwards(|session| session.after_run(&[Event::Apply], Source::Manual));
        self.apply(found, session)
    }

    fn apply(self, found: Checkout, session: &mut Session<'_>) -> Answer {
        let Self { dry_run, require_values, overwrite } = self;
        let Checkout { repo, remembered } = found;
        let place = session.place(repo);
        let (rig, _) = Rig::load(&place.repo.path);
        session.hold_for_pin(&rig)?;
        let (config, profile) = match built(session, &place, &remembered, !dry_run) {
            Ok(built) => built,
            Err(failure) if dry_run => return Err(failure),
            Err(failure) => {
                let (failure, saved) = save_stopped(session, &remembered, failure);
                return Ok(Box::new(Unapplied { failure, dry_run, saved }));
            }
        };
        if !dry_run {
            session.warn_of_other_home();
        }
        if let Some(note) = host::note(&config, &profile) {
            session.screen.info("host", note);
        }
        let source = Git::new(place.repo.path.clone(), rig.sync.branch, None);
        let report = session.apply(Applying {
            profile: Some(profile),
            config: Some(config),
            by: By::Hand { command: Event::Apply, replace_in_the_way: false, overwrite },
            dry_run,
            ..Applying::by_hand(Event::Apply, &place, &remembered, &source)
        });
        session.follow_release(&place.repo.path, dry_run);
        let applied = Applied::new(session, place, report, dry_run);
        Ok(Box::new(Ran { applied, require_values }))
    }
}

/// Runs `rig.ts`, prepares the clone for a run that writes, and chooses the profile. A profile the repo
/// does not declare stops it before it writes anything.
fn built(
    session: &mut Session<'_>,
    place: &Place,
    remembered: &Remembered,
    writes: bool,
) -> Result<(Config, String), Failure> {
    let config = session.read_config(&place.repo.path)?;
    let os = session.os();
    let choice = config.choose_profile(remembered, os);
    let prepared = if writes && !matches!(choice, Err(ConfigError::UnknownProfile(_))) {
        session.prepare_clone(place)
    } else {
        Ok(())
    };
    session.go_on()?;
    let choice = choice?.ok_or_else(|| config.no_default(os))?;
    prepared?;
    Ok((config, choice.profile))
}

/// Keeps an apply that stopped before it changed anything as the last one. On another checkout a
/// profile the repo does not declare changed nothing of this machine, so the last apply stands.
fn save_stopped(
    session: &Session<'_>,
    remembered: &Remembered,
    failure: Failure,
) -> (Failure, Option<ApplyResult>) {
    let is_own = session.reported_checkout(remembered).is_some();
    if !is_own && failure.code == Some(ErrorCode::UnknownProfile) {
        return (failure, None);
    }
    let error = failure.message.clone();
    let stopped = ApplyResult { at: session.now(), error, ..ApplyResult::default() };
    match update(&session.state(), |state| state.save_apply(stopped.clone())) {
        Ok(()) => (failure, Some(stopped)),
        Err(error) => {
            let first = failure.message.clone().unwrap_or_default();
            let message = Some(format!("{first}\nsave the state: {error}"));
            (Failure { message, ..failure }, None)
        }
    }
}

/// An apply that stopped before it looked at a target.
struct Unapplied {
    failure: Failure,
    dry_run: bool,
    saved: Option<ApplyResult>,
}

impl Outcome for Unapplied {
    fn tell(&self, _: &mut Screen) {}

    fn json(&self) -> serde_json::Result<Json> {
        let decisions = Decisions::none(self.dry_run);
        let nowhere = Path::new("");
        Json::result(&ApplyJson::new(decisions, self.saved.as_ref(), &[], nowhere, nowhere))
    }

    fn end(&self) -> Result<Exit, Failure> {
        Err(self.failure.clone())
    }
}

struct Ran {
    applied: Applied,
    require_values: bool,
}

impl Outcome for Ran {
    fn tell(&self, screen: &mut Screen) {
        self.applied.tell_end(screen);
    }

    fn json(&self) -> serde_json::Result<Json> {
        Json::result(&self.applied.json())
    }

    fn end(&self) -> Result<Exit, Failure> {
        let exit = self.applied.end()?;
        let waits = self.require_values && self.applied.lacks_values();
        Ok(if exit == Exit::Done && waits { Exit::NeedsYou } else { exit })
    }
}
