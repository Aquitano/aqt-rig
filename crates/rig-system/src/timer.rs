//! The job that keeps a machine in step without anyone watching: sync at the interval of `rig.yaml`.

use std::fs;
use std::io::{self};
use std::path::{Path, PathBuf};
use std::time::Duration;

use rig_config::Os;
use rig_native::atomic::write_private;
use rig_native::if_there;
use rig_native::lock::{Lock, LockError};

use crate::programs::{Call, CallError, Programs, Why};

mod scheduler;

pub use scheduler::escape_xml;
use scheduler::{JobFile, Scheduler, is_other_command, show_command};

/// Names the job aqt-rig-sync.
pub const DEFAULT_TIMER_NAME: &str = "aqt-rig";

/// Marks the timer's sync, the only one that also upgrades.
pub const SCHEDULED_FLAG: &str = "--scheduled";

/// What the timer runs and how often.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Job {
    binary: String,
    home: String,
    repo: String,
    every: Duration,
}

/// A path that not every scheduler can be told.
#[derive(Clone, Debug, PartialEq, Eq, thiserror::Error)]
#[error("{0:?} cannot be scheduled: its path is not text, or holds a line break")]
pub struct JobError(PathBuf);

impl Job {
    /// `binary` is the absolute path of aqt-rig.
    pub fn new(binary: &Path, home: &Path, repo: &Path, every: Duration) -> Result<Self, JobError> {
        let text = |path: &Path| {
            let text = path.to_str().filter(|text| !text.contains(['\n', '\r', '\0']));
            text.map(str::to_owned).ok_or_else(|| JobError(path.into()))
        };
        Ok(Self { binary: text(binary)?, home: text(home)?, repo: text(repo)?, every })
    }

    pub fn binary(&self) -> &Path {
        Path::new(&self.binary)
    }

    fn args(&self) -> [&str; 7] {
        [&self.binary, "--home", &self.home, "--repo", &self.repo, "sync", SCHEDULED_FLAG]
    }
}

/// The machine the job is scheduled on.
#[derive(Clone, Debug)]
pub struct Host {
    pub os: Os,
    pub home: PathBuf,
    /// The user launchd runs the agents for.
    pub uid: u32,
    /// The Windows folder, where conhost.exe is.
    pub system_root: String,
    /// aqt-rig's state folder.
    pub state: PathBuf,
    /// Has a file for each user whose systemd starts at boot rather than at login.
    pub linger: Option<PathBuf>,
    /// The account the job runs as.
    pub user: Option<String>,
    /// `home` is not the user's own, so its job gets a name of its own and never replaces the user's.
    pub other_home: bool,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum TimerState {
    Off,
    /// It is scheduled, but not as it would be now.
    Outdated,
    On,
}

#[derive(Debug, thiserror::Error)]
pub enum TimerError {
    #[error("{0:?} cannot name a scheduled job: use letters, digits, dots, dashes and underscores")]
    Name(String),
    #[error("systemd runs no timer for a home that is not your own")]
    OtherHome,
    #[error("{} holds no job id; remove it and run aqt-rig timer on again", .0.display())]
    BadId(PathBuf),
    #[error("make a random job id: {0}")]
    Random(getrandom::Error),
    #[error(transparent)]
    Lock(#[from] LockError),
    #[error("{}: {source}", path.display())]
    Io { path: PathBuf, source: io::Error },
    /// The scheduler could not be asked.
    #[error(transparent)]
    Ask(CallError),
    #[error("schedule {job}: {source}")]
    Load { job: String, source: CallError },
    #[error("remove {job}: {source}")]
    Unload { job: String, source: CallError },
    #[error("{failed}\n{restore}")]
    NotRestored { failed: Box<TimerError>, restore: Box<TimerError> },
}

impl TimerError {
    fn io(path: &Path) -> impl FnOnce(io::Error) -> Self {
        move |source| Self::Io { path: path.into(), source }
    }
}

type Result<T, E = TimerError> = std::result::Result<T, E>;

#[derive(Clone, Debug)]
enum Name {
    Known(String),
    /// Another home's job, which turning it on names with a random id in this file. Every spelling of
    /// the folder then reads the same id.
    Unnamed(PathBuf),
    /// systemd loads user units only from the user's own home.
    Never,
}

/// Turns the job on and off and reads whether it is on.
pub struct Timer<'a> {
    programs: &'a dyn Programs,
    scheduler: Scheduler,
    base: String,
    name: Name,
    linger: Option<PathBuf>,
}

impl<'a> Timer<'a> {
    /// Names the job `<name>-sync`, or `<name>-sync-<id>` for a home that is not the user's own.
    pub fn new(name: &str, host: &Host, programs: &'a dyn Programs) -> Result<Self> {
        let is_plain = |b: u8| b.is_ascii_alphanumeric();
        let is_valid = name.bytes().next().is_some_and(is_plain)
            && name.bytes().all(|b| is_plain(b) || b"._-".contains(&b));
        if !is_valid {
            return Err(TimerError::Name(name.into()));
        }
        let base = format!("{name}-sync");
        let folder = host.state.join("timer");
        let name = match host.os {
            _ if !host.other_home => Name::Known(base.clone()),
            Os::Linux => Name::Never,
            Os::Mac | Os::Windows => {
                let file = folder.join("job-id");
                match read_id(&file)? {
                    Some(id) => Name::Known(format!("{base}-{id}")),
                    None => Name::Unnamed(file),
                }
            }
        };
        let (scheduler, linger) = match host.os {
            Os::Linux => {
                let user = host.user.as_ref().filter(|user| !user.is_empty() && !host.other_home);
                let linger = host.linger.as_ref().zip(user).map(|(folder, user)| folder.join(user));
                let units = host.home.join(".config").join("systemd").join("user");
                (Scheduler::Systemd { units }, linger)
            }
            Os::Mac => {
                let agents = host.home.join("Library").join("LaunchAgents");
                (Scheduler::Launchd { agents, domain: format!("gui/{}", host.uid) }, None)
            }
            Os::Windows => {
                let root = host.system_root.trim_end_matches(['\\', '/']);
                let conhost = format!(r"{root}\System32\conhost.exe");
                (Scheduler::WindowsTasks { folder, conhost }, None)
            }
        };
        Ok(Self { programs, scheduler, base, name, linger })
    }

    /// The scheduler's name for the job. Another home's job that was never on has none.
    pub fn name(&self) -> Option<&str> {
        match &self.name {
            Name::Known(name) => Some(name),
            Name::Unnamed(_) | Name::Never => None,
        }
    }

    /// Writes the job's definition and registers it in place of a loaded version, so the scheduler
    /// runs what the files say however an earlier call ended. When a loaded job could not be replaced
    /// the files get their old text back, so [`Self::state`] does not call the old job this one.
    pub fn turn_on(&mut self, job: &Job) -> Result<()> {
        let name = match &self.name {
            Name::Known(name) => name.clone(),
            Name::Unnamed(file) => format!("{}-{}", self.base, new_id(file)?),
            Name::Never => return Err(TimerError::OtherHome),
        };
        self.name = Name::Known(name.clone());
        let files = self.scheduler.files(&name, job);
        let is_loaded = self.is_loaded(&name)?;
        let mut before = Vec::new();
        for file in &files {
            before.extend(read(&file.path).ok().flatten());
            write(file).map_err(|failed| restored(failed, &before))?;
        }
        self.run(self.scheduler.load(&name, &files, is_loaded)).map_err(|source| {
            let failed = TimerError::Load { job: name.clone(), source };
            if is_loaded { restored(failed, &before) } else { failed }
        })
    }

    /// Removes the job and its files and says whether that changed anything.
    pub fn turn_off(&self) -> Result<bool> {
        let Some(name) = self.name() else { return Ok(false) };
        let is_loaded = self.is_loaded(name)?;
        let paths = self.paths(name);
        if is_loaded || paths.iter().any(|path| path.exists()) {
            self.run(self.scheduler.unload(name, is_loaded))
                .map_err(|source| TimerError::Unload { job: name.into(), source })?;
        }
        let mut removed = false;
        for path in &paths {
            removed |= if_there(fs::remove_file(path)).map_err(TimerError::io(path))?.is_some();
        }
        if removed {
            self.run(self.scheduler.forget()).map_err(TimerError::Ask)?;
        }
        Ok(removed || is_loaded)
    }

    /// Whether the job is on, and as `want` says when that is given.
    pub fn state(&self, want: Option<&Job>) -> Result<TimerState> {
        let Some(name) = self.name() else { return Ok(TimerState::Off) };
        Ok(if !self.is_loaded(name)? {
            TimerState::Off
        } else if want.is_some_and(|want| !self.is_written(name, want)) {
            TimerState::Outdated
        } else {
            TimerState::On
        })
    }

    /// A disabled job can return on login. Check the saved definition too, without starting
    /// another executable named there to find out which release it is.
    pub fn absent_or_matches(&self, job: &Job) -> Result<bool> {
        let Some(name) = self.name() else { return Ok(true) };
        let expected = self.scheduler.files(name, job);
        let mut present = 0;
        for file in &expected {
            if let Some(info) =
                if_there(file.path.symlink_metadata()).map_err(TimerError::io(&file.path))?
            {
                if !info.is_file() || read(&file.path)?.as_ref() != Some(file) {
                    return Ok(false);
                }
                present += 1;
            }
        }
        if present == 0 {
            return Ok(true);
        }
        if present != expected.len() {
            return Ok(false);
        }
        self.command_matches(name, job)
    }

    /// The binary the job runs when it is on and differs from `want` in nothing but that. A job the
    /// owner edited has none.
    pub fn other_binary(&self, want: &Job) -> Result<Option<PathBuf>> {
        let Some(name) = self.name() else { return Ok(None) };
        if !self.is_loaded(name)? {
            return Ok(None);
        }
        let binary = self.written_binary(name, want);
        Ok(binary.filter(|binary| *binary != want.binary).map(PathBuf::from))
    }

    /// Whether systemd runs the job with another command than its unit file names, as a drop-in that
    /// replaces ExecStart makes it. Such a job keeps its command when the file is written again.
    pub fn is_overridden(&self, job: &Job) -> Result<bool> {
        let Some(name) = self.name() else { return Ok(false) };
        match self.scheduler {
            Scheduler::Systemd { .. } => {}
            Scheduler::Launchd { .. } | Scheduler::WindowsTasks { .. } => return Ok(false),
        }
        let Some(binary) = self.written_binary(name, job) else { return Ok(false) };
        let job = Job { binary, ..job.clone() };
        Ok(!self.command_matches(name, &job)?)
    }

    fn command_matches(&self, name: &str, job: &Job) -> Result<bool> {
        if !matches!(self.scheduler, Scheduler::Systemd { .. }) {
            return Ok(true);
        }
        let shown = self.programs.run(&show_command(name)).map_err(TimerError::Ask)?;
        Ok(!is_other_command(&String::from_utf8_lossy(&shown), job))
    }

    /// Whether systemd starts the user's timers at boot, so the job runs without a login. `None` off
    /// Linux and when that cannot be told.
    pub fn lingers(&self) -> Option<bool> {
        self.linger.as_ref()?.try_exists().ok()
    }

    fn is_loaded(&self, name: &str) -> Result<bool> {
        let (question, is_no_such_job) = self.scheduler.ask(name);
        match self.programs.run(&question) {
            Ok(_) => Ok(true),
            Err(CallError { why: Why::Exit(code), .. }) if is_no_such_job(code) => Ok(false),
            Err(error) => Err(TimerError::Ask(error)),
        }
    }

    fn run(&self, calls: Vec<Call<'_>>) -> Result<(), CallError> {
        calls.iter().try_for_each(|call| self.programs.run(call).map(drop))
    }

    fn paths(&self, name: &str) -> Vec<PathBuf> {
        let any = Job {
            binary: String::new(),
            home: String::new(),
            repo: String::new(),
            every: Duration::ZERO,
        };
        self.scheduler.files(name, &any).into_iter().map(|file| file.path).collect()
    }

    fn on_disk(&self, name: &str) -> Option<Vec<JobFile>> {
        self.paths(name).iter().map(|path| read(path).ok().flatten()).collect()
    }

    fn is_written(&self, name: &str, job: &Job) -> bool {
        self.on_disk(name).is_some_and(|found| found == self.scheduler.files(name, job))
    }

    fn written_binary(&self, name: &str, job: &Job) -> Option<String> {
        self.scheduler.binary(name, job, &self.on_disk(name)?)
    }
}

fn read(path: &Path) -> Result<Option<JobFile>> {
    let data = if_there(fs::read(path)).map_err(TimerError::io(path))?;
    Ok(data.map(|data| JobFile { path: path.into(), data }))
}

fn write(file: &JobFile) -> Result<()> {
    write_private(&file.path, &file.data).map_err(TimerError::io(&file.path))
}

fn restored(failed: TimerError, before: &[JobFile]) -> TimerError {
    match before.iter().try_for_each(write) {
        Ok(()) => failed,
        Err(restore) => TimerError::NotRestored { failed: failed.into(), restore: restore.into() },
    }
}

fn read_id(file: &Path) -> Result<Option<String>> {
    let Some(JobFile { data, .. }) = read(file)? else { return Ok(None) };
    let id = String::from_utf8_lossy(&data).trim().to_owned();
    let is_digit = |b: u8| b.is_ascii_digit() || (b'a'..=b'f').contains(&b);
    if id.len() == 16 && id.bytes().all(is_digit) {
        Ok(Some(id))
    } else {
        Err(TimerError::BadId(file.into()))
    }
}

/// Stores a random id before anything is scheduled under it, or takes the one that another first run
/// stored meanwhile.
fn new_id(file: &Path) -> Result<String> {
    let lock = file.with_added_extension("lock");
    let _held = Lock::wait(&lock)?;
    if let Some(id) = read_id(file)? {
        return Ok(id);
    }
    let id = getrandom::u64().map_err(TimerError::Random)?;
    let id = format!("{id:016x}");
    write_private(file, format!("{id}\n").as_bytes()).map_err(TimerError::io(file))?;
    Ok(id)
}
