use std::ffi::OsString;
use std::fs;

use rig_config::{Pin as Wanted, RELEASES, RIG_FILE, Release, Rig, with_pin};
use serde::Serialize;

use crate::command::{Command, Operands};
use crate::outcome::{Answer, Failure, Json, Outcome};
use crate::repo_files::change;
use crate::screen::Screen;
use crate::session::Session;

/// The first release that reads a minimum. An earlier one holds back on it.
const FIRST_WITH_MINIMUM: &str = "0.6.0";

#[derive(clap::Args)]
pub struct Pin {
    #[arg(long, help = "print the change to rig.yaml and write nothing")]
    dry_run: bool,
    #[arg(
        long,
        help = "pin the lowest release instead, as >=<version>, so every release at or above it applies the repo"
    )]
    min: bool,
}

impl Command for Pin {
    const USAGE: &'static str = "pin [<version>]";
    const ABOUT: &'static str = "Pin the aqt-rig release every machine applies the repo with, or the lowest one, in rig.yaml";
    const EXAMPLES: &'static str = "aqt-rig pin 0.6.1\naqt-rig pin --min 0.6.1";
    const OPERANDS: Operands = Operands::AtMost(1);

    fn run(self, operands: Vec<OsString>, session: &mut Session<'_>) -> Answer {
        let named = operands.first().map(|version| version.to_string_lossy());
        let (pin, release) = self.wanted(named.as_deref(), session.release())?;
        let repo = session.repo_to_read()?.repo.path;
        let path = repo.join(RIG_FILE);
        let data = fs::read(&path)
            .map_err(|error| Failure::new(format!("{}: {error}", path.display())))?;
        let was = Rig::parse(&data).0.pin;
        if was.as_ref() == Some(&pin) {
            return Ok(Box::new(Pinned { pin, release, was, end: End::Same }));
        }
        let pinned = with_pin(&data, &pin).map_err(Failure::new)?;
        let sums = format!("{RELEASES}/download/v{release}/checksums.txt");
        let found = session.machine.http().found(&sums, &session.machine.interrupt);
        session.go_on()?;
        found.map_err(|error| {
            Failure::new(format!("aqt-rig {release} has no release, so nothing is pinned: {error}"))
        })?;
        if self.dry_run {
            return Ok(Box::new(Pinned { pin, release, was, end: End::Would }));
        }
        change(&path, Some(&data), &pinned).map_err(Failure::new)?;
        Ok(Box::new(Pinned { pin, release, was, end: End::Written }))
    }
}

impl Pin {
    /// The pin to write and the release it names, which is this one when no other is given.
    fn wanted(
        &self,
        named: Option<&str>,
        running: Option<Release>,
    ) -> Result<(Wanted, Release), Failure> {
        let pin = match (named, running) {
            (Some(named), _) => Wanted::parse(named).map_err(Failure::usage)?,
            (None, Some(running)) => Wanted::Exact(running),
            (None, None) => {
                return Err(Failure::usage(
                    "this aqt-rig is a dev build, which no release has; name the release to pin",
                ));
            }
        };
        let (release, is_minimum) = match pin {
            Wanted::Exact(release) => (release, self.min),
            Wanted::Minimum(release) => (release, true),
            Wanted::Unreadable(text) => return Err(Failure::usage(text)),
        };
        if !is_minimum {
            return Ok((Wanted::Exact(release.clone()), release));
        }
        if Release::new(FIRST_WITH_MINIMUM).is_some_and(|first| release.is_older_than(&first)) {
            return Err(Failure::usage(format!(
                "releases before {FIRST_WITH_MINIMUM} cannot read a minimum pin and would hold back on >={release}; pin --min {FIRST_WITH_MINIMUM} or later, or pin {release} for exactly that release"
            )));
        }
        Ok((Wanted::Minimum(release.clone()), release))
    }
}

struct Pinned {
    pin: Wanted,
    release: Release,
    was: Option<Wanted>,
    end: End,
}

#[derive(Clone, Copy, PartialEq, Eq)]
enum End {
    /// The repo has this pin already.
    Same,
    /// A dry run, which wrote nothing.
    Would,
    Written,
}

impl Outcome for Pinned {
    fn tell(&self, screen: &mut Screen) {
        let Self { pin, release, was, end } = self;
        match (end, was) {
            (End::Same, _) => screen.ok("pin", format!("{RIG_FILE} already pins {pin}")),
            (End::Would, None) => {
                let change = format!("would add rig: \"{pin}\" to {RIG_FILE}");
                screen.info("pin", format!("{change}; dry run, nothing changed"));
            }
            (End::Would, Some(was)) => {
                let change = format!("would change rig: in {RIG_FILE} from {was} to {pin}");
                screen.info("pin", format!("{change}; dry run, nothing changed"));
            }
            (End::Written, _) => {
                let (other, until) = match pin {
                    Wanted::Minimum(_) => ("an older release", format!("{release} or a later one")),
                    Wanted::Exact(_) | Wanted::Unreadable(_) => {
                        ("another release", release.to_string())
                    }
                };
                screen.ok("pin", format!("{RIG_FILE} pins {pin}; once you commit and push it, a machine with {other} holds sync and apply until it installs {until}"));
            }
        }
    }

    fn json(&self) -> serde_json::Result<Json> {
        #[derive(Serialize)]
        struct Result {
            pin: String,
            changed: bool,
        }
        Json::result(&Result { pin: self.pin.to_string(), changed: self.end != End::Same })
    }
}
