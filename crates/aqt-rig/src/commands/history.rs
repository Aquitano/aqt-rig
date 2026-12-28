use std::ffi::OsString;

use rig_state::{Journal, Run, RunEnd, Runs};
use serde_json::json;

use crate::command::Command;
use crate::outcome::{Answer, Exit, Failure, Json, Outcome};
use crate::screen::Screen;
use crate::session::Session;

#[derive(clap::Args)]
pub struct History {}

impl Command for History {
    const USAGE: &'static str = "history";
    const ABOUT: &'static str = "List the last runs that applied a checkout to this machine";

    fn run(self, _: Vec<OsString>, session: &mut Session<'_>) -> Answer {
        let runs = Journal::of(&session.state()).runs().map_err(Failure::new)?;
        Ok(Box::new(Listed(runs)))
    }
}

struct Listed(Runs);

impl Outcome for Listed {
    fn tell(&self, screen: &mut Screen) {
        let Self(Runs { runs, damaged }) = self;
        if runs.is_empty() && damaged.is_empty() {
            screen.info("history", "no run is written down yet");
        }
        for run in runs {
            let text = described(run);
            match run.ended.map(|ended| ended.end) {
                Some(RunEnd::Complete) => screen.ok("run", text),
                Some(RunEnd::Partial) | None => screen.warn("run", text),
                Some(RunEnd::Failed) => screen.fail("run", text),
            }
        }
        for error in damaged {
            screen.fail("history", format!("cannot be read: {error}"));
        }
    }

    fn json(&self) -> serde_json::Result<Json> {
        let Self(Runs { runs, damaged }) = self;
        let damaged: Vec<_> = damaged.iter().map(ToString::to_string).collect();
        Ok(Json::Result(json!({ "runs": runs, "damaged": damaged })))
    }

    fn end(&self) -> Result<Exit, Failure> {
        Ok(if self.0.damaged.is_empty() { Exit::Done } else { Exit::Failed })
    }
}

/// One run on one line.
fn described(run: &Run) -> String {
    let revision = run.revision.as_ref().map_or("no commit", |at| at.short());
    let changes = if run.is_exact { "" } else { " with local changes" };
    let profile = run.profile.as_deref().unwrap_or("no profile");
    let end = match run.ended {
        None => "cut off, or still at work".into(),
        Some(ended) => {
            let end = match ended.end {
                RunEnd::Complete => "complete",
                RunEnd::Partial => "partial",
                RunEnd::Failed => "failed",
            };
            let counts = [
                (ended.changed, "changed"),
                (ended.waiting, "waiting"),
                (ended.refused, "held or in the way"),
                (ended.failed, "failed"),
            ];
            let counts = counts.into_iter().filter(|(n, _)| *n > 0);
            let counts = counts.map(|(n, what)| format!(", {n} {what}"));
            format!("{end}{}", counts.collect::<String>())
        }
    };
    format!("{}  {}  {revision}{changes}  {profile}  {end}", run.id, run.command.name())
}
