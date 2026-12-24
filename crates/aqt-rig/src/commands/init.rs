use std::ffi::{OsStr, OsString};
use std::io::ErrorKind;
use std::path::PathBuf;

use rig_apply::Extent;
use rig_config::{
    ChosenBy, Config, ENTRY_FILE, MACHINES_FILE, Machine as Remembered, NamedBy, Repo, Rig, Secret,
    check_id, check_report_url, machine_file, report_token_file, save_report_token,
};
use rig_state::Event;
use rig_sync::{Git, shown_url};
use rig_tools::Tools;
use serde::Serialize;

use crate::applying::{Applied, ApplyJson, Applying, By};
use crate::command::{Command, Operands};
use crate::downloads::Policy;
use crate::outcome::{Answer, Exit, Failure, Json, Outcome};
use crate::screen::Screen;
use crate::session::{Flags, Session};

/// What clap reads for `--profile` without a value. No argument can hold it.
const NO_NAME: &str = "\0";

#[derive(clap::Args)]
pub struct Init {
    #[arg(
        long,
        value_name = "string",
        num_args = 0..=1,
        default_missing_value = NO_NAME,
        help = "the profile this machine uses (default: the one it remembers, else the one for its OS)"
    )]
    profile: Option<String>,
    #[arg(long, help = "leave the timer as it is")]
    no_timer: bool,
    #[arg(
        long,
        help = "replace everything in the way without asking, as a yes to apply's question does, also without a terminal"
    )]
    replace_in_the_way: bool,
    #[arg(
        long,
        value_name = "string",
        default_value = "ask",
        help = "download a missing Varlock, TypeScript or Node the repo needs: ask at a terminal, auto, or never"
    )]
    install_tools: String,
    #[command(flatten)]
    fleet: Fleet,
}

/// What init writes into machine.yaml and report.token. A flag left out keeps what the machine has.
#[derive(clap::Args)]
struct Fleet {
    #[arg(
        long,
        value_name = "string",
        help = "the id machines.yaml assigns a profile to, saved in machine.yaml (default: the one machine.yaml has)"
    )]
    id: Option<String>,
    #[arg(
        long,
        value_name = "string",
        help = "where this machine reports its status, saved in machine.yaml (default: the one machine.yaml has)"
    )]
    report_url: Option<String>,
    #[arg(
        long,
        value_name = "string",
        help = "a file whose token the report sends, copied to report.token (default: the token there)"
    )]
    report_token_file: Option<PathBuf>,
}

impl Command for Init {
    const USAGE: &'static str = "init [<git-url>]";
    const ABOUT: &'static str =
        "Set this machine up from the config repository and turn the timer on";
    const EXAMPLES: &'static str = "aqt-rig init https://github.com/you/dotfiles.git";
    const OPERANDS: Operands = Operands::AtMost(1);

    fn run(mut self, operands: Vec<OsString>, session: &mut Session<'_>) -> Answer {
        self.profile = self.profile.filter(|name| !name.is_empty());
        if let Some(name) = &self.profile {
            if name == NO_NAME {
                return Err(needs_name(session));
            }
            let flag = name.split('=').next().unwrap_or_default();
            if flag.strip_prefix("--").is_some_and(is_flag) {
                let text = format!("--profile needs a name, and got {flag}, which is another flag");
                return Err(Failure::usage(text));
            }
        }
        let policy = Policy::read(&self.install_tools).map_err(Failure::usage)?;
        self.fleet.check()?;
        if !self.no_timer {
            session.check_timer()?;
        }
        let url = operands.into_iter().next();
        let path = match &url {
            Some(_) => session.new_repo()?,
            None => session.repo_to_set_up()?.repo.path,
        };
        // Whoever starts init chooses the repo, and init makes it this machine's checkout.
        let repo = Repo { path, named_by: NamedBy::Machine, skipped: None };
        let held = session.lock_run()?;
        session.refuse_while_held("another init")?;
        let remembered = self.fleet.save(session)?;
        let (reported, before) = (repo.clone(), remembered.clone());
        session.afterwards(move |session| session.after_init(&reported, &before));
        let id = remembered.id.clone();
        let no_timer = self.no_timer;
        let (profile, applied) = self.set_up(session, &repo, remembered, url.as_deref(), policy)?;
        // launchd starts a sync as soon as it has the job.
        drop(held);
        let timer = if no_timer { Ok(()) } else { session.turn_timer_on(&repo.path) };
        let branch = if session.is_json() { branch_of(&repo) } else { String::new() };
        Ok(Box::new(SetUp { repo: repo.path, branch, profile, id, applied, timer: timer.err() }))
    }
}

impl Init {
    /// Clones the repo when it is missing, saves the profile and applies it. The caller holds the run
    /// lock.
    fn set_up(
        self,
        session: &mut Session<'_>,
        repo: &Repo,
        mut remembered: Remembered,
        url: Option<&OsStr>,
        policy: Policy,
    ) -> Result<(String, Applied), Failure> {
        let shown = repo.path.display();
        if let Some(url) = url {
            if repo.path.try_exists().map_err(|error| Failure::new(format!("{shown}: {error}")))? {
                session.screen.info("repo", format!("{shown} exists, so nothing is cloned"));
            } else {
                session
                    .screen
                    .info("clone", format!("{} into {shown}", shown_url(&url.to_string_lossy())));
                session.clone_repo(url, &repo.path)?;
            }
        }
        let (pinned, _) = Rig::load(&repo.path);
        session.hold_for_pin(&pinned)?;
        let place = session.place(repo.clone());
        let config = session.read_config(&repo.path)?;
        session.prepare_clone(&place)?;
        let (profile, is_assigned) = self.choose_profile(session, &config, &remembered)?;
        config.plan(&profile, session.os())?;
        remembered.repo = Some(repo.path.clone());
        if !is_assigned {
            remembered.profile = Some(profile.clone());
        }
        let is_changed = remembered.save(&session.home).map_err(|error| {
            Failure::new(format!("save {}: {error}", machine_file(&session.home).display()))
        })?;
        let by = if is_assigned { format!(" as {MACHINES_FILE} assigns") } else { String::new() };
        let unchanged = if is_changed { "" } else { ", unchanged" };
        session.screen.ok("machine", format!("profile {profile}{by}, repo {shown}{unchanged}"));

        let tools = Tools::new(&place);
        let needed = session.missing_tools(&tools, remembered.extensions_off)?;
        let retry = "run this init again with --install-tools=auto to download";
        session.install_tools(&tools, policy, &needed, retry)?;

        session.warn_of_other_home();
        let source = Git::new(repo.path.clone(), pinned.sync.branch, None);
        let report = session.apply(Applying {
            place: &place,
            remembered: &remembered,
            profile: Some(profile.clone()),
            source: &source,
            config: Some(config),
            by: By::Hand {
                command: Event::Init,
                replace_in_the_way: self.replace_in_the_way,
                overwrite: Vec::new(),
            },
            extent: Extent::Everything,
            dry_run: false,
        });
        match &report.stopped {
            Some(stopped) => Err(stopped.into()),
            None => Ok((profile, Applied::new(session, &place, report, false))),
        }
    }

    /// The profile of the flag, else the one the config chooses, else the one that someone at the
    /// terminal picks. It also gives whether machines.yaml assigns it, so that machine.yaml keeps the
    /// one it remembers.
    fn choose_profile(
        &self,
        session: &mut Session<'_>,
        config: &Config,
        remembered: &Remembered,
    ) -> Result<(String, bool), Failure> {
        let os = session.os();
        let choice = config.choose_profile(remembered, os);
        if let Some(flag) = &self.profile {
            // The assignment wins at the next sync.
            if let Ok(Some(choice)) = choice
                && choice.by == ChosenBy::Assignment
                && choice.profile != *flag
            {
                let id = remembered.id.as_deref().unwrap_or_default();
                session.screen.warn("profile", format!("{MACHINES_FILE} assigns this machine ({id}) the profile {}, which the next sync applies instead of {flag}", choice.profile));
            }
            return Ok((flag.clone(), false));
        }
        if let Some(choice) = choice? {
            return Ok((choice.profile, choice.by == ChosenBy::Assignment));
        }
        let names: Vec<_> = config.profiles_for(os).into_iter().map(str::to_owned).collect();
        let person = session.machine.terminal.as_mut().filter(|_| !names.is_empty());
        let Some(person) = person else { return Err(config.no_default(os).into()) };
        let title = "Profile (the repo names no default one for this OS)";
        let picked = person.pick(title, &names).map_err(|error| {
            if error.kind() == ErrorKind::Interrupted {
                Failure::new("cancelled before a profile was saved, so nothing was applied")
            } else {
                Failure::new(error)
            }
        })?;
        let name = names.into_iter().nth(picked);
        Ok((name.ok_or_else(|| config.no_default(os))?, false))
    }
}

fn is_flag(name: &str) -> bool {
    use clap::Args;
    let command = Flags::augment_args(Init::augment_args(clap::Command::new("init")));
    name == "help" || command.get_arguments().any(|flag| flag.get_long() == Some(name))
}

/// Lists the profiles of the repo that init would work on, for a `--profile` without a name.
fn needs_name(session: &Session<'_>) -> Failure {
    let list = || {
        let found = session.find_repo()?;
        let config = session.read_config(&found.repo.path)?;
        let file = found.repo.path.join(ENTRY_FILE);
        config.problems().or(())?;
        let (file, list) = (file.display(), config.list_profiles());
        Ok(if list.is_empty() {
            format!("--profile needs a name, and {file} declares no profile yet")
        } else {
            format!("--profile needs a name; the profiles in {file} are:\n{list}")
        })
    };
    list().map_or_else(|failure| failure, Failure::usage)
}

impl Fleet {
    /// Refuses what machine.yaml would refuse, before init changes anything.
    fn check(&self) -> Result<(), Failure> {
        if let Some(id) = given(self.id.as_ref()) {
            check_id(id).map_err(|error| Failure::usage(format!("--id: {error}")))?;
        }
        if let Some(url) = given(self.report_url.as_ref()) {
            check_report_url(url)
                .map_err(|error| Failure::usage(format!("--report-url: {error}")))?;
        }
        Ok(())
    }

    /// Writes the settings over those of machine.yaml, which it reads under the run lock so that no
    /// other init's settings are lost, and gives what machine.yaml says then.
    fn save(&self, session: &mut Session<'_>) -> Result<Remembered, Failure> {
        let home = session.home.clone();
        let mut remembered = Remembered::load(&home)?;
        let file = self.report_token_file.as_ref().filter(|file| !file.as_os_str().is_empty());
        let token = file.map(|file| {
            let file = session.absolute(file);
            std::fs::read(&file).map(|token| Secret::new(Vec::new(), token)).map_err(|error| {
                Failure::new(format!("read the report token: {}: {error}", file.display()))
            })
        });
        let token = token.transpose()?;
        let (id, url) = (given(self.id.as_ref()), given(self.report_url.as_ref()));
        if id.is_some() || url.is_some() {
            remembered.id = id.cloned().or(remembered.id);
            remembered.report_url = url.cloned().or(remembered.report_url);
            let file = machine_file(&home);
            let file = file.display();
            let saved = remembered.save(&home);
            saved.map_err(|error| Failure::new(format!("save {file}: {error}")))?;
            session.screen.ok("fleet", format!("saved in {file}"));
        }
        if let Some(token) = token {
            let file = report_token_file(&home);
            let file = file.display();
            let saved = save_report_token(&home, token.expose());
            saved.map_err(|error| Failure::new(format!("save {file}: {error}")))?;
            session.screen.ok("token", format!("saved in {file}"));
        }
        Ok(remembered)
    }
}

/// A flag with an empty value counts as left out.
fn given(flag: Option<&String>) -> Option<&String> {
    flag.filter(|value| !value.is_empty())
}

/// The branch the checkout is on, or nothing when git cannot tell.
fn branch_of(repo: &Repo) -> String {
    let git = Git::new(repo.path.clone(), String::new(), None);
    let args = ["symbolic-ref", "-q", "--short", "HEAD"].map(OsStr::new);
    let branch = git.question(&args, &[], Vec::new()).unwrap_or_default();
    String::from_utf8_lossy(&branch).trim().into()
}

/// A machine that init applied the repo to.
struct SetUp {
    repo: PathBuf,
    branch: String,
    profile: String,
    id: Option<String>,
    applied: Applied,
    /// Why the timer is not on, when it should be.
    timer: Option<Failure>,
}

impl Outcome for SetUp {
    fn tell(&self, screen: &mut Screen) {
        let failed = &self.applied.report.result.failed;
        if self.timer.is_some() {
        } else if !failed.is_empty() {
            screen.fail("failed", failed.join(", "));
        } else {
            match self.applied.exceptions() {
                None => screen.ok("done", "this machine is set up"),
                Some(but) => screen.warn("done", format!("this machine is set up, except {but}")),
            }
        }
    }

    fn json(&self) -> serde_json::Result<Json> {
        #[derive(Serialize)]
        struct Whole<'a> {
            repo: &'a str,
            branch: &'a str,
            profile: &'a str,
            #[serde(skip_serializing_if = "Option::is_none")]
            id: Option<&'a str>,
            #[serde(skip_serializing_if = "Option::is_none")]
            apply: Option<ApplyJson<'a>>,
        }
        Json::result(&Whole {
            repo: &self.repo.to_string_lossy(),
            branch: &self.branch,
            profile: &self.profile,
            id: self.id.as_deref(),
            apply: self.applied.report.saved.then(|| self.applied.json()),
        })
    }

    fn end(&self) -> Result<Exit, Failure> {
        match &self.timer {
            Some(failure) => Err(failure.clone()),
            None => self.applied.end(),
        }
    }
}
