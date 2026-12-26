use std::ffi::OsString;
use std::path::PathBuf;

use serde::Serialize;

use crate::agent_skill::{
    self, Installed, MAIN, global_folders, install_global, install_local, version_tag,
};
use crate::command::{Command, Operands};
use crate::outcome::{Answer, Exit, Failure, Json, Outcome};
use crate::screen::Screen;
use crate::session::Session;

#[derive(clap::Args)]
pub struct Install {
    #[arg(
        long,
        help = "install into each agent's user skills folder (~/.claude/skills and ~/.agents/skills)"
    )]
    global: bool,
    #[arg(
        long,
        help = "install into the config repository's folder of shared skills, the from of the machine's profile in rig.ts"
    )]
    local: bool,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize)]
#[serde(rename_all = "lowercase")]
enum Scope {
    Global,
    Local,
}

impl Command for Install {
    const USAGE: &'static str = "install";
    const ABOUT: &'static str =
        "Write the embedded aqt-rig agent skill globally or into the config repository";

    fn run(self, _: Vec<OsString>, session: &mut Session<'_>) -> Answer {
        let scope = match (self.global, self.local) {
            (true, true) => {
                return Err(Failure::usage("pass either --global or --local, not both"));
            }
            (true, false) => Scope::Global,
            (false, true) => Scope::Local,
            (false, false) => ask_scope(session)?,
        };
        let release = session.release();
        let version = version_tag(release.as_ref());
        let mut done =
            SkillInstall { scope, version, repo: None, installed: Vec::new(), stop: None };
        match scope {
            Scope::Global => {
                // A profile step can install globally while its parent holds the run lock.
                rig_state::Hold::refuse(&session.state())?;
                for folder in global_folders() {
                    match install_global(&session.home, &folder, release.as_ref()) {
                        Ok(installed) => done.installed.push(installed),
                        Err(error) => {
                            done.stop = Some(Failure::new(error));
                            break;
                        }
                    }
                }
            }
            Scope::Local => {
                let _held = session.lock_run()?;
                let (repo, folder) = shared_skills(session)?;
                let installed = install_local(&repo, &folder, release.as_ref());
                done.installed.push(installed.map_err(Failure::new)?);
                done.repo = Some(repo);
            }
        }
        Ok(Box::new(done))
    }
}

fn ask_scope(session: &mut Session<'_>) -> Result<Scope, Failure> {
    let Some(person) = &mut session.machine.terminal else {
        let text = "pass --global or --local to choose where to install the skill";
        return Err(Failure::usage(text));
    };
    let [claude, shared] = global_folders();
    let answers = [
        "Local (config repository's shared skills folder)".into(),
        format!("Global ({claude} and {shared})"),
    ];
    let picked =
        person.pick("Install the aqt-rig agent skill. Choose where to write the skill.", &answers);
    match picked.map_err(Failure::unanswered)? {
        0 => Ok(Scope::Local),
        _ => Ok(Scope::Global),
    }
}

/// The repo, and the folder that the profile of this machine takes the shared skills from.
fn shared_skills(session: &Session<'_>) -> Result<(PathBuf, String), Failure> {
    let found = session.repo_to_read()?;
    let config = session.read_config(&found.repo.path)?;
    let os = session.os();
    let Some(choice) = config.choose_profile(&found.remembered, os)? else {
        return Err(Failure::new(format!(
            "this machine has no profile and rig.ts names no default for {os}, so no profile says where the shared skills are; run aqt-rig init --profile <name>"
        )));
    };
    let profile = choice.profile;
    let folders = config.skills(Some(&profile))?;
    match folders.first() {
        Some(folder) => Ok((found.repo.path, folder.from.clone())),
        None => Err(Failure::new(format!(
            "profile {profile} links no shared skills, so it names no folder for them; pass skills: {{ from }} to agents(), or call m.skills(dir, from, options)"
        ))),
    }
}

struct SkillInstall {
    scope: Scope,
    version: String,
    repo: Option<PathBuf>,
    installed: Vec<Installed>,
    /// Why it stopped before every folder had the skill.
    stop: Option<Failure>,
}

/// Says what an install did at one folder.
pub fn tell_installed(screen: &mut Screen, installed: &Installed) {
    let Installed { shown, outcome, previous, version } = installed;
    match (outcome, previous) {
        (agent_skill::Outcome::Installed, _) => {
            screen.ok("skill", format!("{shown}: installed ({version})"));
        }
        (agent_skill::Outcome::Updated, Some(previous)) if previous != version => {
            screen.ok("skill", format!("{shown}: updated from {previous} to {version}"));
        }
        (agent_skill::Outcome::Updated, _) => {
            screen.ok("skill", format!("{shown}: updated ({version})"));
        }
        (agent_skill::Outcome::Unchanged, _) => {
            screen.info("skill", format!("{shown}: already up to date ({version})"));
        }
        (agent_skill::Outcome::Foreign, _) => {
            screen.warn("skill", format!("{shown}: not written by aqt-rig, so it stays"));
        }
    }
}

impl Outcome for SkillInstall {
    fn tell(&self, screen: &mut Screen) {
        self.installed.iter().for_each(|installed| tell_installed(screen, installed));
    }

    fn json(&self) -> serde_json::Result<Json> {
        #[derive(Serialize)]
        struct Result<'a> {
            scope: Scope,
            version: &'a str,
            #[serde(skip_serializing_if = "Option::is_none")]
            repo: Option<&'a PathBuf>,
            targets: Vec<Target<'a>>,
        }
        #[derive(Serialize)]
        struct Target<'a> {
            path: &'a str,
            outcome: agent_skill::Outcome,
        }
        if self.stop.is_some() {
            return Ok(Json::Nothing);
        }
        let targets = self.installed.iter();
        let targets = targets.map(|one| Target { path: &one.shown, outcome: one.outcome });
        let Self { scope, version, repo, .. } = self;
        Json::result(&Result {
            scope: *scope,
            version,
            repo: repo.as_ref(),
            targets: targets.collect(),
        })
    }

    fn end(&self) -> Result<Exit, Failure> {
        self.stop.clone().map_or(Ok(Exit::Done), Err)
    }
}

#[derive(clap::Args)]
pub struct Print {}

impl Command for Print {
    const USAGE: &'static str = "print [<file>]";
    const ABOUT: &'static str =
        "Write the embedded aqt-rig agent skill, or one of its reference files, to standard output";
    const EXAMPLES: &'static str = "aqt-rig skill print sync.md";
    const OPERANDS: Operands = Operands::AtMost(1);

    fn run(self, operands: Vec<OsString>, _: &mut Session<'_>) -> Answer {
        let name = operands.first().map_or(MAIN.into(), |name| name.to_string_lossy());
        let files = agent_skill::files();
        match files.iter().find(|(file, _)| *file == name) {
            Some((_, data)) => Ok(Box::new(Printed(String::from_utf8_lossy(data).into_owned()))),
            None => {
                let names: Vec<_> = files.iter().map(|(name, _)| *name).collect();
                let names = names.join(", ");
                Err(Failure::usage(format!("the skill has no file {name}; it has {names}")))
            }
        }
    }
}

struct Printed(String);

impl Outcome for Printed {
    fn tell(&self, screen: &mut Screen) {
        screen.text(&self.0);
    }

    fn json(&self) -> serde_json::Result<Json> {
        Ok(Json::Result(serde_json::json!({ "text": self.0 })))
    }
}
