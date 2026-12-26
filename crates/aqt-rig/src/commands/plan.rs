use std::ffi::OsString;

use rig_config::{CallChange, PlanComparison, ProfilePlan};

use crate::command::{Command, Operands};
use crate::outcome::{Answer, Exit, Failure, Json, Outcome};
use crate::screen::Screen;
use crate::session::Session;

#[derive(clap::Args)]
pub struct Plan {
    #[arg(long, value_name = "string", help = "show only the calls that differ from this profile")]
    from: Option<String>,
    #[arg(long, help = "exit with 3 when the calls differ from --from")]
    exit_code: bool,
}

impl Command for Plan {
    const USAGE: &'static str = "plan <profile>";
    const ABOUT: &'static str =
        "Show what a profile declares on any OS, without reading machine values or running steps";
    const EXAMPLES: &'static str = "aqt-rig plan win\naqt-rig plan win --from lin";
    const OPERANDS: Operands = Operands::Exactly(1);

    fn run(self, operands: Vec<OsString>, session: &mut Session<'_>) -> Answer {
        let from = self.from.filter(|from| !from.is_empty());
        if self.exit_code && from.is_none() {
            return Err(Failure::usage("--exit-code needs --from <profile>"));
        }
        let found = session.repo_to_read()?;
        let config = session.read_config(&found.repo.path)?;
        let profile = operands.first().map(|name| name.to_string_lossy()).unwrap_or_default();
        let plan = config.describe(&profile)?;
        Ok(match from {
            None => Box::new(plan),
            Some(from) => {
                let comparison = plan.compare(&config.describe(&from)?);
                Box::new(Compared { comparison, exit_code: self.exit_code })
            }
        })
    }
}

impl Outcome for ProfilePlan {
    fn tell(&self, screen: &mut Screen) {
        screen.info("profile", format!("{}, for {}", self.profile, self.os));
        for call in &self.calls {
            screen.info("plan", format!("{}  {}", call.at, call.call));
        }
    }

    fn json(&self) -> serde_json::Result<Json> {
        Json::result(self)
    }
}

struct Compared {
    comparison: PlanComparison,
    exit_code: bool,
}

impl Outcome for Compared {
    fn tell(&self, screen: &mut Screen) {
        let PlanComparison { profile, os, from, from_os, changes } = &self.comparison;
        screen.info("profile", format!("{profile} ({os}) compared with {from} ({from_os})"));
        if changes.is_empty() {
            screen.ok("plan", "both profiles make the same calls");
        }
        for change in changes {
            screen.info("plan", described(change));
        }
    }

    fn json(&self) -> serde_json::Result<Json> {
        Json::result(&self.comparison)
    }

    fn end(&self) -> Result<Exit, Failure> {
        let differs = self.exit_code && !self.comparison.changes.is_empty();
        Ok(if differs { Exit::NeedsYou } else { Exit::Done })
    }
}

/// What changed in one call, for a person.
pub fn described(change: &CallChange) -> String {
    let runs = |after: &Option<String>| {
        after.as_ref().map_or("first".into(), |after| format!("after {after}"))
    };
    match change {
        CallChange::Added { call } => format!("added {call}"),
        CallChange::Changed { call, was } => format!("changed {call}\nwas {was}"),
        CallChange::Removed { call } => format!("removed {call}"),
        CallChange::Moved { call, after, was_after } => {
            format!("moved {call}\nnow {}, was {}", runs(after), runs(was_after))
        }
    }
}
