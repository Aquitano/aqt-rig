use std::ffi::OsString;
use std::path::Path;

use rig_config::Rig;
use rig_status::Timer as Standing;

use crate::command::{Command, Operands};
use crate::outcome::{Answer, Failure, Json, Outcome};
use crate::screen::Screen;
use crate::session::Session;

#[derive(clap::Args)]
pub struct Timer {}

impl Command for Timer {
    const USAGE: &'static str = "timer on|off";
    const ABOUT: &'static str = "Schedule sync, or remove it from the scheduler";
    const EXAMPLES: &'static str = "aqt-rig timer on";
    const OPERANDS: Operands = Operands::OneOf(&["on", "off"]);

    fn run(self, operands: Vec<OsString>, session: &mut Session<'_>) -> Answer {
        let interrupt = session.machine.interrupt.clone();
        let schedule = if operands.first().is_some_and(|word| word == "on") {
            session.check_timer()?;
            let repo = session.repo_to_use("timer on")?.repo.path;
            session.turn_timer_on(&repo)?;
            if !session.is_json() {
                return Ok(Box::new(Turned { timer: None }));
            }
            session.schedule(&repo, Some(&Rig::load(&repo).0), &interrupt)?
        } else {
            let schedule = session.schedule(Path::new(""), None, &interrupt)?;
            let timer = schedule.timer().map_err(Failure::new)?;
            let is_changed = timer.turn_off().map_err(Failure::new)?;
            let name = timer.name().unwrap_or("the job of this home");
            let what = if is_changed { "removed" } else { "was not scheduled" };
            session.screen.ok("timer", format!("{name} {what}"));
            schedule
        };
        let timer = session.is_json().then(|| Standing::new(Some(&schedule)));
        Ok(Box::new(Turned { timer }))
    }
}

/// How the scheduler stands afterwards, which only the document shows.
struct Turned {
    timer: Option<Standing>,
}

impl Outcome for Turned {
    fn tell(&self, _: &mut Screen) {}

    fn json(&self) -> serde_json::Result<Json> {
        self.timer.as_ref().map_or(Ok(Json::Nothing), Json::result)
    }
}
