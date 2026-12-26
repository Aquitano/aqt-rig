use std::ffi::OsString;

use rig_tools::Tools as Found;

use crate::command::Command;
use crate::downloads::Policy;
use crate::outcome::{Answer, Exit, Failure, Told};
use crate::session::Session;

#[derive(clap::Args)]
pub struct Tools {
    #[arg(
        long,
        value_name = "string",
        default_value = "ask",
        help = "download a missing Varlock, TypeScript or Node the repo needs: ask at a terminal, auto, or never"
    )]
    install_tools: String,
}

impl Command for Tools {
    const USAGE: &'static str = "tools";
    const ABOUT: &'static str =
        "Download the Varlock, TypeScript or Node a repo you chose needs, and apply nothing";
    const EXAMPLES: &'static str = "aqt-rig tools";

    fn run(self, _: Vec<OsString>, session: &mut Session<'_>) -> Answer {
        let policy = Policy::read(&self.install_tools).map_err(Failure::usage)?;
        let found = session.repo_to_use("tools")?;
        let held = session.lock_run()?;
        let place = session.place(found.repo);
        let tools = Found::new(&place);
        let needed = session.missing_tools(&tools, found.remembered.extensions_off)?;
        if needed.is_empty() {
            drop(held);
            session.screen.ok("tools", "this machine has every tool the repo needs");
            return Ok(Box::new(Told(Exit::Done)));
        }
        let retry = "run this tools command again with --install-tools=auto to download";
        let missing = session.install_tools(&tools, policy, &needed, retry)?;
        Ok(Box::new(Told(if missing.is_empty() { Exit::Done } else { Exit::Failed })))
    }
}
