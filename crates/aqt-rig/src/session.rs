use std::ffi::{OsStr, OsString};
use std::fs::File;
use std::path::{Path, PathBuf};

use rig_config::{Os, Repo, shell_path};
use rig_native::links::{self, clean, same_place};
use rig_native::lock::{Lock, LockError};
use rig_native::process;
use rig_native::records::StateFolder;
use rig_state::{Hold, Moment, lock_to_write};
use rig_system::{Programs, extensions_lock, upgrade_lock};
use rig_tools::{Interrupt, Place, Writers};

use crate::command::folder;
use crate::machine::Machine;
use crate::outcome::{ErrorCode, Failure};
use crate::screen::{Log, Screen};

/// The flags every command takes.
#[derive(Clone, Debug, clap::Args)]
pub struct Flags {
    #[arg(long, global = true, value_name = "string", help = "the config repository (default: $AQT_RIG_REPO, else the current folder or the nearest one above it with a rig.yaml, else the repo machine.yaml remembers, else ~/.dotfiles)", value_parser = folder("repo"))]
    repo: Option<PathBuf>,
    #[arg(long, global = true, value_name = "string", help = "the home folder to work on (default: $AQT_RIG_HOME, else your own)", value_parser = folder("home"))]
    home: Option<PathBuf>,
    #[arg(long, global = true, help = "print without colours")]
    no_color: bool,
    #[arg(
        long,
        global = true,
        help = "print one JSON document on standard output, and ask nothing"
    )]
    json: bool,
}

/// One run of a command: the machine, the home folder it works on, and the screen.
pub struct Session<'m> {
    pub machine: &'m mut Machine,
    /// What `--home` or `AQT_RIG_HOME` names, else the user's own.
    pub home: PathBuf,
    pub screen: Screen,
    flags: Flags,
    /// The arguments of this run, for another release that takes it over.
    pub args: Vec<OsString>,
    follow_up: Option<FollowUp>,
}

/// What a command does once its end is told.
type FollowUp = Box<dyn FnOnce(&mut Session<'_>)>;

impl<'m> Session<'m> {
    pub(crate) fn new(machine: &'m mut Machine, flags: Flags, args: Vec<OsString>) -> Self {
        let named = flags.home.clone();
        let named = named.or_else(|| machine.variable("AQT_RIG_HOME").map(PathBuf::from));
        let absolute = |home: PathBuf| {
            let from = machine.folder.as_deref().unwrap_or(Path::new(""));
            clean(&from.join(home))
        };
        let home = named.map_or_else(|| machine.home.clone(), absolute);
        if flags.json {
            machine.terminal = None;
        }
        let shows_color =
            machine.has_color && !flags.no_color && machine.variable("NO_COLOR").is_none();
        let screen = Screen::new(machine.streams.clone(), flags.json, shows_color);
        Self { machine, home, screen, flags, args, follow_up: None }
    }

    /// Runs this after the command told how it ended, whatever that is.
    pub fn afterwards(&mut self, follow_up: impl FnOnce(&mut Session<'_>) + 'static) {
        self.follow_up = Some(Box::new(follow_up));
    }

    pub(crate) fn follow_up(&mut self) {
        if let Some(follow_up) = self.follow_up.take() {
            follow_up(self);
        }
    }

    pub fn is_json(&self) -> bool {
        self.flags.json
    }

    /// The repo `--repo` or `AQT_RIG_REPO` names.
    pub(crate) fn named_repo(&self) -> (Option<PathBuf>, Option<PathBuf>) {
        let variable = self.machine.variable("AQT_RIG_REPO").map(PathBuf::from);
        (self.flags.repo.clone(), variable)
    }

    /// Whether the home folder is the user's own. Another one still shares this machine: its scheduler,
    /// and whatever a step changes outside `HOME`.
    pub fn is_own_home(&self) -> bool {
        let own = &self.machine.home;
        clean(&self.home) == clean(own) || same_place(&self.home, own)
    }

    /// The `--home` that a command to copy needs, or nothing when this shell works on that home anyway.
    pub fn home_flag(&self) -> String {
        if self.flags.home.is_none() && self.machine.variable("AQT_RIG_HOME").is_none() {
            return String::new();
        }
        format!(" --home {}", shell_path(&self.home.to_string_lossy()))
    }

    /// Writes each line from now on into a log too.
    pub(crate) fn log_to(&mut self, file: File) {
        self.screen.log_to(Log { file, now: self.machine.now.clone() });
    }

    pub fn is_at_terminal(&self) -> bool {
        self.machine.terminal.is_some()
    }

    pub fn now(&self) -> Moment {
        (self.machine.now)()
    }

    pub fn state(&self) -> StateFolder {
        StateFolder::of(&self.home)
    }

    pub fn os(&self) -> Os {
        Os::current()
    }

    /// Where the programs a command starts write.
    pub fn writers(&self) -> Writers {
        self.machine.writers(self.is_json())
    }

    /// The home folder and a repo, for programs that Ctrl-C ends.
    pub fn place(&self, repo: Repo) -> Place {
        self.place_until(repo, self.machine.interrupt.clone())
    }

    pub fn place_until(&self, repo: Repo, interrupt: Interrupt) -> Place {
        let environment = self.machine.environment.clone();
        Place { home: self.home.clone(), repo, environment, interrupt }
    }

    /// The scheduler and the package managers.
    pub fn programs(
        &self,
        interrupt: &Interrupt,
    ) -> Result<Box<dyn Programs + Send + Sync>, Failure> {
        let make = self.machine.programs.as_ref();
        let make = make.ok_or_else(|| Failure::new("this build cannot run other programs"))?;
        Ok(make(&self.home, &self.machine.environment, interrupt))
    }

    /// The program that checks signatures.
    pub fn ssh_keygen(&self) -> Option<PathBuf> {
        let variable = |name: &str| self.machine.environment.get(name);
        let path = process::tool_path(&self.home, variable);
        process::find(OsStr::new("ssh-keygen"), &path, variable)
    }

    /// Fails once someone interrupted the run.
    pub fn go_on(&self) -> Result<(), Failure> {
        if self.machine.interrupt.is_raised() { Err(Failure::interrupted()) } else { Ok(()) }
    }

    /// Takes the lock that sync holds, so two runs never change the same files. It fails while a
    /// rollback holds this home, since the run would undo it.
    pub fn lock_run(&self) -> Result<Lock, Failure> {
        let state = self.state();
        Ok(lock_to_write(&run_lock(&state), &state)?)
    }

    /// Takes the lock of every run that changes this machine, for a rollback that is about to hold it.
    /// What starts later finds the hold.
    pub fn lock_all(&self) -> Result<[Lock; 6], Failure> {
        let (state, run) = (self.state(), self.lock_run()?);
        let take = |path: &Path, what: &str| {
            Lock::take(path).map_err(|error| match error {
                LockError::Held(_) => {
                    let text = format!("{what} is still at work; run this again when it ends");
                    Failure::new(text).coded(ErrorCode::LockHeld)
                }
                LockError::Io { .. } => error.into(),
            })
        };
        Ok([
            run,
            take(&upgrade_lock(&state), "an upgrade")?,
            take(&extensions_lock(&state), "an extension or a report")?,
            take(&state.skills_lock(), "a skill install")?,
            take(&state.timer_lock(), "a timer change")?,
            take(&state.report_lock(), "a report")?,
        ])
    }

    pub fn lock_skills(&self) -> Result<Lock, Failure> {
        let state = self.state();
        Ok(lock_to_write(&state.skills_lock(), &state)?)
    }

    pub fn save_rollback_hold(&self, hold: &Hold) -> Result<(), Failure> {
        hold.save(&self.state())
            .map_err(|error| Failure::new(format!("save rollback hold: {error}")))
    }

    pub fn clear_rollback_hold(&self) -> Result<(), Failure> {
        Hold::clear(&self.state())
            .map_err(|error| Failure::new(format!("clear rollback hold: {error}")))
    }

    /// A path as people name it, with `~/` for the home folder.
    pub fn shown(&self, path: &Path) -> String {
        let shown = links::display(path, &self.home);
        shown.strip_suffix('/').unwrap_or(&shown).to_owned()
    }
}

pub fn run_lock(state: &StateFolder) -> PathBuf {
    state.path().join("sync.lock")
}
