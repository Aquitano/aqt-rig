use std::ffi::OsString;
use std::path::{Path, PathBuf};

use rig_config::{
    Config, Machine as Remembered, Manager, NamedBy, Os, Release, Repo, Rig, expand_home,
    shell_path, skill_folder_of,
};
use rig_native::links::clean;
use rig_tools::Tool;
use serde::Serialize;

use crate::agent_skill::{self, Installed, global_folders, install_global, version_tag};
use crate::command::{Command, Operands};
use crate::commands::skill::tell_installed;
use crate::editor;
use crate::example::{AGENTS, Building, Choices, SKILLS, SkillPlace, is_empty_folder};
use crate::outcome::{Answer, Exit, Failure, Json, Outcome};
use crate::screen::Screen;
use crate::session::Session;

const EDITOR_SETUP: &str =
    "https://github.com/Aquitano/aqt-rig/blob/main/docs/typed-data.md#set-up-your-editor";

#[derive(clap::Args)]
pub struct New {
    #[arg(
        long,
        value_name = "strings",
        value_delimiter = ',',
        help = "the coding agents that get the instructions and the shared skills, of claude, codex and opencode (default claude,codex)"
    )]
    agents: Option<Vec<String>>,
    #[arg(
        long,
        help = "the repo holds values or secrets, such as a git email or a token, which aqt-rig reads with Varlock: write .env.schema with an example"
    )]
    values: bool,
    #[arg(
        long,
        help = "write a GitHub Actions workflow that checks the config with this aqt-rig's release"
    )]
    workflow: bool,
    #[arg(
        long,
        value_name = "string",
        help = "where to install the aqt-rig agent skill: local, global or none (default local)"
    )]
    skill: Option<String>,
    #[arg(
        long,
        value_name = "string",
        help = "what the timer upgrades weekly: none, mise, brew-formulae or all (default none)"
    )]
    upgrade: Option<String>,
    #[arg(long, help = "take the flags and the defaults without asking, also at a terminal")]
    yes: bool,
}

impl Command for New {
    const USAGE: &'static str = "new [<dir>]";
    const ABOUT: &'static str = "Start a config repository from the example";
    const EXAMPLES: &'static str = "aqt-rig new ~/.dotfiles";
    const OPERANDS: Operands = Operands::AtMost(1);

    fn run(self, operands: Vec<OsString>, session: &mut Session<'_>) -> Answer {
        let release = session.release();
        let mut choices = self.choices(release.clone()).map_err(Failure::usage)?;
        let remembered = Remembered::load(&session.home)?;
        let folder = match operands.first() {
            Some(named) => clean(&session.absolute(&expand_home(Path::new(named), &session.home))),
            None => session.new_repo()?,
        };
        is_empty_folder(&folder).map_err(Failure::new)?;
        if !self.yes {
            self.ask(session, &mut choices)?;
        }

        let _held =
            (choices.skill == SkillPlace::Global).then(|| session.lock_skills()).transpose()?;
        let building = Building::start(&folder, &choices).map_err(Failure::new)?;
        let (branch, config) = build(session, &building)?;
        building.finish().map_err(Failure::new)?;

        let mut skills = Vec::new();
        let mut stop = None;
        match choices.skill {
            SkillPlace::Local => skills.push(Installed {
                shown: format!("{SKILLS}/{}", agent_skill::NAME),
                outcome: agent_skill::Outcome::Installed,
                previous: None,
                version: version_tag(release.as_ref()),
            }),
            SkillPlace::Global => {
                for folder in global_folders() {
                    match install_global(&session.home, &folder, release.as_ref()) {
                        Ok(installed) => skills.push(installed),
                        Err(error) => {
                            stop = Some(Failure::new(error));
                            break;
                        }
                    }
                }
            }
            SkillPlace::None => {}
        }
        let next =
            NextSteps::of(session, &folder, other_profile(&remembered, &config, session.os()));
        Ok(Box::new(Started { repo: folder, branch, skills, next, stop }))
    }
}

/// Makes the new folder a repository and writes the types for an editor, while `rig.ts` runs once. A
/// repo that does not build is never moved into place.
fn build(session: &Session<'_>, building: &Building) -> Result<(String, Config), Failure> {
    let (rig, problems) = Rig::load(building.path());
    problems.or(rig.clone())?;
    let named_by = NamedBy::Flag;
    let repo = Repo { path: building.path().into(), named_by, skipped: None };
    let place = session.place(repo);
    let mapper = &session.machine.mapper;
    let (config, prepared) = std::thread::scope(|threads| {
        let prepared = threads.spawn(|| {
            building.init_git(&rig.sync.branch).map_err(|error| error.to_string())?;
            editor::refresh(&place, mapper).map(drop).map_err(|error| error.to_string())
        });
        let config = session.read_config(building.path());
        (config, prepared.join().unwrap_or_else(|panic| std::panic::resume_unwind(panic)))
    });
    let config = config?;
    prepared.map_err(Failure::new)?;
    config.problems().or(())?;
    Ok((rig.sync.branch, config))
}

impl New {
    /// What the flags say, with the defaults for the rest.
    fn choices(&self, release: Option<Release>) -> Result<Choices, String> {
        let default = ["claude", "codex"].map(String::from).to_vec();
        let named = self.agents.clone().unwrap_or(default);
        let named: Vec<_> =
            named.iter().map(String::as_str).filter(|name| !name.is_empty()).collect();
        if let Some(name) = named.iter().find(|name| !AGENTS.contains(name)) {
            return Err(format!("--agents: {name} is none of {}", AGENTS.join(", ")));
        }
        let skill = match self.skill.as_deref().unwrap_or_default() {
            "" | "local" => SkillPlace::Local,
            "global" => SkillPlace::Global,
            "none" => SkillPlace::None,
            other => return Err(format!("--skill: {other} is none of local, global, none")),
        };
        let upgrade = match self.upgrade.as_deref().unwrap_or_default() {
            "" | "none" => Vec::new(),
            "mise" => vec![Manager::Mise],
            "brew-formulae" => vec![Manager::BrewFormulae],
            "all" => vec![Manager::Mise, Manager::BrewFormulae],
            other => {
                return Err(format!(
                    "--upgrade: {other} is none of none, mise, brew-formulae, all"
                ));
            }
        };
        if self.workflow && release.is_none() {
            return Err("--workflow downloads this aqt-rig's release, and this build is none; use a released aqt-rig".into());
        }
        Ok(Choices {
            agents: AGENTS.into_iter().filter(|agent| named.contains(agent)).collect(),
            values: self.values,
            workflow: self.workflow,
            skill,
            upgrade,
            release,
        })
    }

    /// Asks at a terminal for what no flag says.
    fn ask(&self, session: &mut Session<'_>, choices: &mut Choices) -> Result<(), Failure> {
        let Some(person) = &mut session.machine.terminal else { return Ok(()) };
        if self.agents.is_none() {
            let chosen = AGENTS.map(|agent| choices.agents.contains(&agent));
            let shown: Vec<_> = AGENTS
                .iter()
                .zip(chosen)
                .map(|(agent, is_default)| {
                    let default = if is_default { ", default" } else { "" };
                    format!("{agent} ({}{default})", skill_folder_of(agent))
                })
                .collect();
            let title = "Coding agents that get your instructions and shared skills, linked into their skill folders";
            let marked = person.mark(title, &shown, &chosen).map_err(Failure::unanswered)?;
            choices.agents = marked.into_iter().filter_map(|at| AGENTS.get(at).copied()).collect();
        }
        if !self.values {
            let question = "Will this repo hold values or secrets, such as your git email or a token? aqt-rig reads them with Varlock. [y/N] ";
            choices.values = person.confirm(question).map_err(Failure::unanswered)?;
        }
        if let (false, Some(release)) = (self.workflow, &choices.release) {
            let question = format!(
                "Add GitHub Actions workflow? Validates the config in CI with aqt-rig {release}. [y/N] "
            );
            choices.workflow = person.confirm(&question).map_err(Failure::unanswered)?;
        }
        if self.skill.is_none() {
            let [claude, shared] = global_folders();
            let answers = [
                "Local (in this repo's shared skills, default)".into(),
                format!("Global ({claude} and {shared})"),
                "None (install later with aqt-rig skill install)".into(),
            ];
            let title = "Install the aqt-rig agent skill? Lets coding agents operate aqt-rig and resolve sync issues.";
            let picked = person.pick(title, &answers).map_err(Failure::unanswered)?;
            let places = [SkillPlace::Local, SkillPlace::Global, SkillPlace::None];
            choices.skill = places.get(picked).copied().unwrap_or(choices.skill);
        }
        if self.upgrade.is_none() {
            let answers = ["None (default)", "mise", "Homebrew formulae", "Both"];
            let title = "Which tools should the timer upgrade weekly? Within the versions their files allow. upgrade: in rig.yaml changes this later.";
            let picked = person.pick(title, &answers.map(String::from));
            choices.upgrade = match picked.map_err(Failure::unanswered)? {
                1 => vec![Manager::Mise],
                2 => vec![Manager::BrewFormulae],
                3 => vec![Manager::Mise, Manager::BrewFormulae],
                _ => Vec::new(),
            };
        }
        Ok(())
    }
}

/// The profile this machine takes in place of the one it remembers.
struct OtherProfile {
    remembered: String,
    default: String,
}

/// The default of the new repo when it does not declare the profile that machine.yaml remembers, so
/// init has to name one.
fn other_profile(remembered: &Remembered, config: &Config, os: Os) -> Option<OtherProfile> {
    let remembered = remembered.profile.as_ref()?;
    let mut declared = config.profiles().ok()?;
    if declared.any(|(name, _)| name == remembered) {
        return None;
    }
    let default = config.defaults().get(&os)?.clone();
    Some(OtherProfile { remembered: remembered.clone(), default })
}

/// What to type after a repo is there. Each command names the repo, and the home a flag or a variable
/// chose, so it works from any folder of this shell.
enum NextSteps {
    /// The preview and the setup, each with what it does.
    Copy { commands: [(String, String); 2], flags: String },
    /// A path holds a line break, which a printed command would change.
    ByHand { and_home: &'static str },
}

impl NextSteps {
    fn of(session: &Session<'_>, repo: &Path, other: Option<OtherProfile>) -> Self {
        let home = session.home_flag();
        let breaks = |path: &Path| path.to_string_lossy().contains(['\r', '\n']);
        if breaks(repo) || breaks(&session.home) {
            return Self::ByHand { and_home: if home.is_empty() { "" } else { " and --home" } };
        }
        let flags = format!(" --repo {}{home}", shell_path(&repo.to_string_lossy()));
        let (preview, profile, instead) = match other {
            None => (
                (
                    format!("aqt-rig apply --dry-run{flags}"),
                    "shows what would change on this machine, and changes nothing".into(),
                ),
                String::new(),
                String::new(),
            ),
            Some(OtherProfile { remembered, default }) => {
                let name = shell_path(&default);
                (
                    (
                        format!("aqt-rig plan {name}{flags}"),
                        format!("shows what profile {default} declares, and changes nothing"),
                    ),
                    format!(" --profile {name}"),
                    format!(" with {default} in place of its profile {remembered}"),
                )
            }
        };
        // systemd runs no timer for a home that is not the user's own.
        let (no_timer, does) = if session.os() == Os::Linux && !session.is_own_home() {
            (" --no-timer", " and remembers this repo")
        } else {
            ("", ", remembers this repo, and turns the hourly timer on")
        };
        let set_up = (
            format!("aqt-rig init{flags}{profile}{no_timer}"),
            format!("sets this machine up{instead}{does}"),
        );
        Self::Copy { commands: [preview, set_up], flags }
    }

    fn lines(&self) -> Vec<String> {
        let mut lines = match self {
            Self::ByHand { and_home } => vec![format!(
                "a path holds a line break, so type aqt-rig apply --dry-run and then aqt-rig init by hand, with --repo{and_home}"
            )],
            Self::Copy { commands, .. } => {
                let width = commands.iter().map(|(command, _)| command.chars().count()).max();
                let width = width.unwrap_or_default();
                let line = |(command, does): &(String, String)| format!("{command:width$}  {does}");
                let mut lines: Vec<_> = commands.iter().map(line).collect();
                if cfg!(windows) {
                    lines.push("these commands are for PowerShell".into());
                }
                lines
            }
        };
        lines.push("the first commit is yours to make, and a remote is optional".into());
        lines
    }
}

/// What to paste into a coding agent that sets up or migrates the config. README.md shows it for
/// `~/.dotfiles`.
fn agent_prompt(repo: &Path, flags: &str) -> String {
    let shell = if cfg!(windows) {
        "Run aqt-rig commands in PowerShell, which these paths are written for.\n"
    } else {
        ""
    };
    format!(
        "Set up my config with aqt-rig in {}.
If I have dotfiles already, migrate them. First read the aqt-rig skill
(`aqt-rig skill print`) and run `aqt-rig{flags} module list`.
{shell}Build the config from the modules and m.* calls aqt-rig ships instead of
porting my old setup file by file, and give me a reason for each shell step.",
        repo.display()
    )
}

/// A repo that is in place.
struct Started {
    repo: PathBuf,
    branch: String,
    skills: Vec<Installed>,
    next: NextSteps,
    /// Why the skill is not in every folder it should be in.
    stop: Option<Failure>,
}

impl Outcome for Started {
    fn tell(&self, screen: &mut Screen) {
        let Self { repo, branch, skills, next, stop } = self;
        let shown = repo.display();
        screen.ok("new", format!("example config repository in {shown}, branch {branch}"));
        skills.iter().for_each(|installed| tell_installed(screen, installed));
        if stop.is_some() {
            return;
        }
        for (at, line) in next.lines().into_iter().enumerate() {
            screen.info(if at == 0 { "next" } else { "" }, line);
        }
        let typescript = Tool::TypeScript.version();
        screen.info("editor", format!("types that follow your files need TypeScript {typescript} with content mappers allowed; see {EDITOR_SETUP}"));
        screen.info("agent", "aqt-rig skill print prints the skill that teaches a coding agent aqt-rig, and aqt-rig skill install --global installs it for every project");
        match next {
            NextSteps::Copy { flags, .. } => {
                let prompt = agent_prompt(repo, flags);
                screen.info(
                    "",
                    format!("to have an agent set up or migrate this config, paste:\n{prompt}"),
                );
            }
            NextSteps::ByHand { .. } => {}
        }
    }

    fn json(&self) -> serde_json::Result<Json> {
        #[derive(Serialize)]
        struct Result<'a> {
            repo: &'a Path,
            branch: &'a str,
        }
        Json::result(&Result { repo: &self.repo, branch: &self.branch })
    }

    fn end(&self) -> Result<Exit, Failure> {
        self.stop.clone().map_or(Ok(Exit::Done), Err)
    }
}
