use std::ffi::OsString;
use std::path::PathBuf;

use rig_config::{Machine as Remembered, Repo, Rig, user};
use rig_state::Moment;
use rig_status::{Reader, Request, Scheduler, Sources, collect, render};
use rig_sync::Git;
use rig_tools::Interrupt;

use crate::checkout::read_config;
use crate::command::Command;
use crate::outcome::{Answer, Failure, Json, Outcome};
use crate::screen::Screen;
use crate::session::Session;

#[derive(clap::Args)]
pub struct Status {}

impl Command for Status {
    const USAGE: &'static str = "status";
    const ABOUT: &'static str = "Show what this machine knows about itself, without fetching";
    const EXAMPLES: &'static str = "aqt-rig status";

    fn run(self, _: Vec<OsString>, session: &mut Session<'_>) -> Answer {
        let found = session.repo_to_read()?;
        let interrupt = session.machine.interrupt.clone();
        let status = status_of(session, &found.repo, &found.remembered, &interrupt)?;
        session.go_on()?;
        Ok(Box::new(Shown {
            status,
            home: session.home.clone(),
            user: user(|name| session.machine.variable(name)).unwrap_or_default(),
            #[cfg(target_os = "linux")]
            host: if session.is_own_home() { super::host::summary() } else { None },
            #[cfg(not(target_os = "linux"))]
            host: None,
            timer_advice: session.timer_advice(&found.repo.path),
            now: session.now(),
        }))
    }
}

/// Collects what `status --json` prints about a checkout. The interrupt ends the programs it asks.
pub fn status_of(
    session: &Session<'_>,
    repo: &Repo,
    remembered: &Remembered,
    until: &Interrupt,
) -> Result<rig_status::Status, Failure> {
    let (rig, problems) = Rig::load(&repo.path);
    let schedule = session.schedule(&repo.path, problems.is_empty().then_some(&rig), until).ok();
    let place = session.place_until(repo.clone(), until.clone());
    let now = session.now();
    let request = Request {
        place: &place,
        machine: remembered,
        os: session.os(),
        hostname: &session.machine.hostname,
        version: &session.machine.version,
        now,
    };
    let checkout = Git::new(repo.path.clone(), rig.sync.branch, None);
    let scheduler = schedule.as_ref().map(|schedule| schedule as &(dyn Scheduler + Sync));
    let sources = Sources { checkout: &checkout, scheduler };
    let read = || read_config(&session.machine.streams.err, &repo.path, &session.home, until);
    let facts = collect(&request, &sources, read)
        .map_err(|error| Failure::new(format!("read the state: {error}")))?;
    #[cfg(target_os = "linux")]
    let facts = rig_status::Facts {
        host: if session.is_own_home() { super::host::status_json() } else { None },
        ..facts
    };
    Ok(rig_status::Status::new(facts, now))
}

struct Shown {
    status: rig_status::Status,
    home: PathBuf,
    user: String,
    /// How the whole machine stands to hosts.ts, for a person.
    host: Option<String>,
    timer_advice: String,
    now: Moment,
}

impl Outcome for Shown {
    fn tell(&self, screen: &mut Screen) {
        let Self { status, home, user, host, timer_advice, now } = self;
        screen.text(render(&status.facts, &Reader { home, user, timer_advice, now: *now }));
        if let Some(host) = host {
            screen.text(format!("host      {}\n", host.replace('\n', "\n          ")));
        }
    }

    fn json(&self) -> serde_json::Result<Json> {
        Json::document(&self.status)
    }
}
