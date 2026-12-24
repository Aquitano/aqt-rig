//! Which repo a command works on, its config, and what a clone needs before it is applied.

use std::path::{Path, PathBuf};
use std::sync::{Arc, PoisonError};

use rig_apply::{Level, is_held_by_pin};
use rig_config::{
    Config, FindRepoError, Machine as Remembered, PinCheck, Plan, Release, Repo, Rig, Search, Tree,
    quote, same_folder, shell_path,
};
use rig_native::links::clean;
use rig_script::{BuildError, Built, Limits, evaluate};
use rig_sync::Git;
use rig_system::ensure_hook;
use rig_tools::{Interrupt, Place, Writer};

use crate::editor;
use crate::outcome::{ErrorCode, Exit, Failure};
use crate::session::Session;

/// A repo, and what machine.yaml said when it was found.
pub struct Checkout {
    pub repo: Repo,
    pub remembered: Remembered,
}

/// Git in a checkout, with the branch that its rig.yaml names.
pub fn git_of(repo: &Path) -> Git {
    Git::new(repo.into(), Rig::load(repo).0.sync.branch, None)
}

impl Session<'_> {
    /// The repo that a command which only reads works on. One the user did not choose is read without
    /// the programs it names, and a line on standard error says so.
    pub fn repo_to_read(&self) -> Result<Checkout, Failure> {
        let found = self.find_repo()?;
        if !found.repo.is_chosen() {
            let what = self.not_chosen(&found);
            let flag = shell_path(&found.repo.path.to_string_lossy());
            self.screen.note(Level::Warn, "repo", format!("{what}, so aqt-rig starts no program it names, such as Varlock or a step check; --repo {flag} runs them"));
        }
        Ok(found)
    }

    /// The repo that a command which changes the machine works on. It refuses one the user did not
    /// choose.
    pub fn repo_to_use(&self, command: &str) -> Result<Checkout, Failure> {
        let found = self.find_repo()?;
        if found.repo.is_chosen() { Ok(found) } else { Err(self.refusal(command, &found)) }
    }

    /// The repo that init sets this machine up from. It chooses one found around the current folder
    /// only while machine.yaml remembers none.
    pub fn repo_to_set_up(&self) -> Result<Checkout, Failure> {
        let found = self.find_repo()?;
        if found.repo.is_chosen() || found.remembered.repo.is_none() {
            Ok(found)
        } else {
            Err(self.refusal("init", &found))
        }
    }

    /// Where a command writes a repo that need not exist yet.
    pub fn new_repo(&self) -> Result<PathBuf, Failure> {
        let remembered = Remembered::load(&self.home)?;
        let (flag, environment) = self.named_repo();
        let search = Search {
            flag: flag.as_deref(),
            environment: environment.as_deref(),
            current_folder: None,
            machine: &remembered,
            home: &self.home,
        };
        Ok(clean(&self.absolute(&search.new_repo())))
    }

    fn refusal(&self, command: &str, found: &Checkout) -> Failure {
        let repo = shell_path(&found.repo.path.to_string_lossy());
        let what = match command {
            "module add" => "module add rewrites imports only in a repo you chose".into(),
            _ => format!("{command} changes this machine only from a repo you chose"),
        };
        let fix = match command {
            "init" => format!("pass --repo {repo} to set this machine up from it instead"),
            _ => format!("pass --repo {repo} to this command"),
        };
        let failure = Failure::new(format!("{what}, and found {}\n{fix}", self.not_chosen(found)));
        failure.coded(ErrorCode::NotChosen).ending(Exit::NeedsYou)
    }

    pub(crate) fn find_repo(&self) -> Result<Checkout, Failure> {
        let remembered = Remembered::load(&self.home)?;
        let (flag, environment) = self.named_repo();
        let found = self.search(&remembered, flag.as_deref(), environment.as_deref());
        let hint = |skipped: &Path| {
            let flag = shell_path(&skipped.to_string_lossy());
            format!("To choose {}, pass --repo {flag}", printable(skipped))
        };
        let repo = found.map_err(|error| match &error {
            FindRepoError::NotOwned { skipped } => {
                let message = format!("{error}\n{}", hint(skipped));
                Failure { message: Some(message), ..Failure::from(error) }
            }
            FindRepoError::NoRigFile { .. } | FindRepoError::None { .. } => error.into(),
        })?;
        if let Some(skipped) = repo.skipped.as_ref().filter(|at| !same_folder(at, &repo.path)) {
            self.screen.note(
                Level::Warn,
                "repo",
                format!(
                    "skipped {} because ownership could not be confirmed, using {} instead. {}",
                    printable(skipped),
                    printable(&repo.path),
                    hint(skipped)
                ),
            );
        }
        Ok(Checkout { repo, remembered })
    }

    pub(crate) fn search(
        &self,
        remembered: &Remembered,
        flag: Option<&Path>,
        environment: Option<&Path>,
    ) -> Result<Repo, FindRepoError> {
        let current_folder = self.machine.folder.as_deref();
        Search { flag, environment, current_folder, machine: remembered, home: &self.home }.find()
    }

    fn not_chosen(&self, found: &Checkout) -> String {
        let folder = printable(&found.repo.path);
        match &found.remembered.repo {
            None => format!("{folder} from the current folder, which machine.yaml does not name"),
            Some(repo) => format!(
                "{folder} from the current folder, not {} that machine.yaml remembers",
                printable(&clean(repo))
            ),
        }
    }

    /// Runs `rig.ts` and reads what the repo declares. What is wrong with it is in the config.
    pub fn read_config(&self, repo: &Path) -> Result<Config, Failure> {
        let errors = &self.machine.streams.err;
        let config = read_config(errors, repo, &self.home, &self.machine.interrupt);
        self.go_on()?;
        Ok(config)
    }

    /// Runs `rig.ts` and reads what the profile this machine takes declares.
    pub fn read_plan(&self, found: &Checkout) -> Result<Plan, Failure> {
        let config = self.read_config(&found.repo.path)?;
        let os = self.os();
        let choice = config.choose_profile(&found.remembered, os)?;
        let choice = choice.ok_or_else(|| config.no_default(os))?;
        Ok(config.plan(&choice.profile, os)?)
    }

    /// Runs `rig.ts` for its plan alone.
    pub fn build_plan(&self, repo: &Path) -> Result<Built, BuildError> {
        build(&self.machine.streams.err, repo, &self.home, &self.machine.interrupt)
    }

    /// Says how this release stands to the pin of the repo, and fails when that holds a run back.
    pub fn hold_for_pin(&mut self, rig: &Rig) -> Result<(), Failure> {
        let check = PinCheck::new(rig.pin.clone(), self.release());
        if is_held_by_pin(&mut |level, label, text| self.screen.line(level, label, text), &check) {
            return Err(Failure::quiet(Exit::NeedsYou).coded(ErrorCode::Pinned));
        }
        Ok(())
    }

    /// The running release, or `None` for a development build.
    pub fn release(&self) -> Option<Release> {
        Release::of_version_line(&self.machine.version)
    }

    /// The release, or the name of a build that is none.
    pub fn release_name(&self) -> &str {
        self.machine.version.split(' ').next().unwrap_or_default()
    }

    /// Installs the pre-push hook of the clone and brings the editor files up to date.
    pub fn prepare_clone(&mut self, place: &Place) -> Result<(), Failure> {
        self.ensure_hook(&place.repo.path);
        if editor::has_settings(&place.repo.path) {
            let written = editor::refresh(place, &self.machine.mapper);
            self.go_on()?;
            written.map_err(Failure::new)?;
        }
        Ok(())
    }

    pub fn ensure_hook(&mut self, repo: &Path) {
        if repo.join(".git").symlink_metadata().is_err() {
            return;
        }
        match ensure_hook(repo) {
            Err(error) => self.screen.warn("hook", error.to_string()),
            Ok(hook) => {
                let level = if hook.needs_owner() { Level::Warn } else { Level::Info };
                if let Some(message) = hook.message() {
                    self.screen.line(level, "hook", message);
                }
            }
        }
    }
}

/// Runs `rig.ts`, whose output goes to `errors`, until `until` is raised.
pub fn read_config(errors: &Writer, repo: &Path, home: &Path, until: &Interrupt) -> Config {
    Config::read(Tree::on_disk(repo), || build(errors, repo, home, until))
}

pub fn build(
    errors: &Writer,
    repo: &Path,
    home: &Path,
    until: &Interrupt,
) -> Result<Built, BuildError> {
    let mut print = |line: &str| {
        let mut errors = errors.lock().unwrap_or_else(PoisonError::into_inner);
        // A reader that is gone stops no command.
        let _ = writeln!(errors, "{line}");
    };
    let limits = Limits { stop: Arc::clone(until.flag()), ..Limits::default() };
    evaluate(repo, Some(home), &limits, &mut print)
}

/// A path for a line of text, quoted when a terminal would not show it as it is.
fn printable(path: &Path) -> String {
    let text = path.to_string_lossy();
    match shell_path(&text).as_str() {
        "<path>" => quote(&text),
        _ => text.into_owned(),
    }
}
