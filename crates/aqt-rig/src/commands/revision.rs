use std::ffi::OsString;

use rig_apply::departures;
use rig_state::{Compiled, CompiledId};
use rig_sync::Basis;
use serde::Serialize;

use crate::checkout::git_of;
use crate::command::{Command, Operands};
use crate::outcome::{Answer, Failure, Json, Outcome};
use crate::screen::Screen;
use crate::session::Session;

#[derive(clap::Args)]
pub struct Revision {}

impl Command for Revision {
    const USAGE: &'static str = "revision <profile>";
    const ABOUT: &'static str =
        "Show the name of what a profile declares at this commit, as the history keeps it";
    const EXAMPLES: &'static str = "aqt-rig revision linux\naqt-rig revision linux --json";
    const OPERANDS: Operands = Operands::Exactly(1);

    fn run(self, operands: Vec<OsString>, session: &mut Session<'_>) -> Answer {
        let found = session.repo_to_read()?;
        let config = session.read_config(&found.repo.path)?;
        let profile = operands.first().map(|name| name.to_string_lossy()).unwrap_or_default();
        let plan = config.describe(&profile)?;
        // No git runs in a repo the user did not choose.
        let basis = if found.repo.is_chosen() {
            let git = git_of(&found.repo.path);
            let Basis { head, is_exact } = git.basis();
            let drafts = departures(&git, head.as_ref(), &config.plan(&plan.profile, plan.os));
            Basis { head, is_exact: is_exact && drafts.is_ok_and(|drafts| drafts.is_empty()) }
        } else {
            Basis::default()
        };
        let release = session.release_name().into();
        let compiled =
            Compiled::new(&plan, basis.head, basis.is_exact, release).map_err(Failure::new)?;
        let id = compiled.id().map_err(Failure::new)?;
        Ok(Box::new(Named { id, compiled, profile: plan.profile, os: plan.os }))
    }
}

struct Named {
    id: CompiledId,
    compiled: Compiled,
    profile: String,
    os: rig_config::Os,
}

impl Outcome for Named {
    fn tell(&self, screen: &mut Screen) {
        let Compiled { revision, is_exact, .. } = &self.compiled;
        let commit = revision.as_ref().map_or("no commit", |at| at.short());
        let changes = if *is_exact || revision.is_none() { "" } else { " with local changes" };
        screen.info("profile", format!("{}, for {}", self.profile, self.os));
        screen.info("commit", format!("{commit}{changes}"));
        screen.ok("revision", self.id.to_string());
    }

    fn json(&self) -> serde_json::Result<Json> {
        #[derive(Serialize)]
        struct Told<'a> {
            id: &'a CompiledId,
            #[serde(flatten)]
            compiled: &'a Compiled,
        }
        Json::result(&Told { id: &self.id, compiled: &self.compiled })
    }
}
