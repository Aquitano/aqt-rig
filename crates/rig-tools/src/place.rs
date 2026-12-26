use std::collections::BTreeMap;
use std::ffi::{OsStr, OsString};
use std::io::ErrorKind;
use std::path::{Path, PathBuf};
use std::process::Command;
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::{Arc, Mutex, MutexGuard, PoisonError};
use std::time::Duration;

use rig_config::Repo;
use rig_native::process::{
    self, Cancel, Containment, Failure, Limits, Output, RunError, Running, Streams, Terminal,
};

/// The home folder and the repo that programs are started for, and the environment they start from.
pub struct Place {
    pub home: PathBuf,
    pub repo: Repo,
    pub environment: Environment,
    pub interrupt: Interrupt,
}

/// The variables aqt-rig was started with. It has no `Debug`, since they can hold tokens.
#[derive(Clone, Default)]
pub struct Environment(Vec<(OsString, OsString)>);

impl Environment {
    pub fn current() -> Self {
        std::env::vars_os().collect()
    }

    pub fn get(&self, name: &str) -> Option<OsString> {
        let same = |other: &OsStr| {
            other == name || cfg!(windows) && other.eq_ignore_ascii_case(OsStr::new(name))
        };
        self.0.iter().find(|(other, _)| same(other)).map(|(_, value)| value.clone())
    }

    /// The first of `names` that holds a text.
    pub(crate) fn text(&self, names: &[&str]) -> Option<String> {
        let mut values = names.iter().filter_map(|name| self.get(name)?.into_string().ok());
        values.find(|value| !value.is_empty())
    }

    pub(crate) fn without(&self, leave_out: impl Fn(&str) -> bool) -> Self {
        let kept = self.0.iter().filter(|(name, _)| !leave_out(&name.to_string_lossy()));
        kept.cloned().collect()
    }

    /// The variables whose name `matches`.
    pub(crate) fn matching(&self, matches: impl Fn(&str) -> bool) -> Vec<(&str, &OsStr)> {
        let named = self.0.iter().filter_map(|(name, value)| Some((name.to_str()?, &**value)));
        named.filter(|(name, _)| matches(name)).collect()
    }

    /// The variables of a program: these without the service tokens of 1Password, and `set`.
    pub fn with(&self, set: &[(&str, &OsStr)]) -> Vec<(OsString, OsString)> {
        process::environment(self.0.iter().cloned(), set)
    }
}

impl FromIterator<(OsString, OsString)> for Environment {
    fn from_iter<I: IntoIterator<Item = (OsString, OsString)>>(variables: I) -> Self {
        Self(variables.into_iter().collect())
    }
}

/// Ends what runs when someone presses Ctrl-C, and lets nothing start afterwards.
#[derive(Clone, Default)]
pub struct Interrupt(Arc<Shared>);

#[derive(Default)]
struct Shared {
    raised: Arc<AtomicBool>,
    started: Mutex<Started>,
}

#[derive(Default)]
struct Started {
    count: u64,
    running: BTreeMap<u64, Cancel>,
}

impl Interrupt {
    pub fn raise(&self) {
        let started = self.started();
        self.0.raised.store(true, Ordering::Relaxed);
        started.running.values().for_each(Cancel::cancel);
    }

    pub fn is_raised(&self) -> bool {
        self.flag().load(Ordering::Relaxed)
    }

    /// Set once this is raised, for what looks at it between its steps, as sync and `rig.ts` do.
    pub fn flag(&self) -> &Arc<AtomicBool> {
        &self.0.raised
    }

    /// Waits for a program, which an interrupt ends.
    pub fn wait(&self, running: Running) -> Result<Output, RunError> {
        let number = {
            let mut started = self.started();
            let cancel = running.canceller();
            if self.is_raised() {
                cancel.cancel();
            }
            started.count += 1;
            let number = started.count;
            started.running.insert(number, cancel);
            number
        };
        let ended = running.wait();
        self.started().running.remove(&number);
        ended
    }

    fn started(&self) -> MutexGuard<'_, Started> {
        self.0.started.lock().unwrap_or_else(PoisonError::into_inner)
    }
}

/// How a program runs.
#[derive(Clone, Default)]
pub(crate) struct How {
    /// With a limit it ends with its process tree. Without one it shares the terminal, where someone
    /// can stop it.
    pub limit: Option<Duration>,
    pub streams: Streams,
    /// Whether captured output is kept.
    pub capture: bool,
}

impl How {
    pub fn captured(limit: Duration) -> Self {
        Self { limit: Some(limit), streams: Streams::default(), capture: true }
    }
}

impl Place {
    /// Whether the tool path has the program.
    pub fn has_command(&self, program: &str) -> bool {
        self.find(program, &self.tool_path()).is_some()
    }

    pub(crate) fn find(&self, program: &str, path: &OsStr) -> Option<PathBuf> {
        process::find(program.as_ref(), path, |name| self.environment.get(name))
    }

    /// `PATH` with the folders installers add in front.
    pub(crate) fn tool_path(&self) -> OsString {
        process::tool_path(&self.home, |name| self.environment.get(name))
    }

    /// `PATH` with the folders installers add behind it, and `more` last.
    pub(crate) fn path_then_tools(&self, more: Option<&Path>) -> OsString {
        let mut path = self.environment.get("PATH").unwrap_or_default();
        let folders = process::tool_dirs(&self.home, |name| self.environment.get(name));
        for folder in folders.iter().map(PathBuf::as_path).chain(more) {
            path.push(if cfg!(windows) { ";" } else { ":" });
            path.push(folder);
        }
        path
    }

    /// Runs a program in the repo's folder with exactly `variables`.
    pub(crate) fn run(
        &self,
        program: &Path,
        args: &[&OsStr],
        variables: Vec<(OsString, OsString)>,
        how: How,
    ) -> Result<Output, RunError> {
        if self.interrupt.is_raised() {
            return Err(RunError {
                program: program.into(),
                args: args.iter().map(OsString::from).collect(),
                failure: Failure::Start(std::io::Error::new(ErrorKind::Interrupted, "cancelled")),
                output: Box::default(),
            });
        }
        let mut command = Command::new(program);
        command.args(args).current_dir(&self.repo.path).env_clear().envs(variables);
        let limits = Limits {
            deadline: how.limit,
            terminal: match how.limit {
                Some(_) => Terminal::OwnGroup(Containment::MayOutlive),
                None => Terminal::Shared,
            },
            output: if how.capture { usize::MAX } else { 0 },
        };
        self.interrupt.wait(process::start(command, limits, how.streams)?)
    }
}
