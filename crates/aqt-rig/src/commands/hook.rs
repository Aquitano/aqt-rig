use std::ffi::OsString;
use std::io::BufReader;

use rig_config::{Config, RIG_FILE, SkillNames, Tree};
use rig_host::Hosts;
use rig_script::{Limits, evaluate_hosts};
use rig_status::validate::check;
use rig_sync::RepoPath;
use rig_system::{PushedCommit, check_push};

use crate::command::{Command, Operands};
use crate::outcome::{Answer, Exit, Failure, Told};
use crate::session::Session;

/// What the hook of the clone runs. It takes no lock, since sync's own push runs it while sync holds
/// the run lock.
#[derive(clap::Args)]
pub struct PrePush {}

impl Command for PrePush {
    const USAGE: &'static str = "pre-push <remote> [<url>]";
    const ABOUT: &'static str = "Refuse a push that changes the TypeScript when the pushed rig.ts does not build or builds a config with problems";
    const OPERANDS: Operands = Operands::Between(1, 2);

    fn run(self, operands: Vec<OsString>, session: &mut Session<'_>) -> Answer {
        let repo = session.machine.folder.clone();
        let repo = repo.ok_or_else(|| Failure::new("the current folder cannot be read"))?;
        let remote = operands.first().map(|name| name.to_string_lossy()).unwrap_or_default();
        let input = std::mem::replace(&mut session.machine.input, Box::new(std::io::empty()));
        let checked = check_push(&repo, &remote, BufReader::new(input), &mut |commit| {
            problems_of(session, commit)
        });
        session.go_on()?;
        let Err(refusal) = checked else { return Ok(Box::new(Told(Exit::Done))) };
        session.screen.complain(&format!("aqt-rig: {refusal}\n"));
        Ok(Box::new(Told(Exit::Failed)))
    }
}

/// Builds a pushed commit and checks what it declares. It runs no Varlock, which only some machines
/// have. The names of skills count only when the push changes the config, so sync's push of a skill it
/// deleted goes out while `rig.ts` still names it.
fn problems_of(session: &Session<'_>, commit: PushedCommit<'_>) -> Result<Vec<String>, String> {
    let PushedCommit { folder, files, changed } = commit;
    let built = session.build_plan(folder).map_err(|error| error.to_string())?;
    let is_config = |path: &RepoPath| {
        let is_at = |file: &str| path.as_bytes() == file.as_bytes();
        is_at(RIG_FILE) || built.files.keys().any(|file| is_at(file))
    };
    let names = if changed.is_none_or(|changed| changed.iter().any(is_config)) {
        SkillNames::Check
    } else {
        SkillNames::Skip
    };
    let config = Config::read(Tree::of_commit(folder, files), || Ok(built));
    let mut problems: Vec<_> = check(&config, names).iter().map(ToString::to_string).collect();
    // The folder has the code of the commit alone, so the files that hosts.ts copies are not checked.
    if Hosts::are_in(folder) {
        let built = evaluate_hosts(folder, &Limits::default(), &mut |_| {});
        problems.extend(built.err().map(|error| error.to_string()));
    }
    Ok(problems)
}
