use std::collections::BTreeMap;
use std::ffi::OsStr;
use std::fmt::{self, Display, Formatter};
use std::fs::{self, File};
use std::io::{self, Write};
use std::path::{Path, PathBuf};
use std::process::ExitStatus;
use std::sync::{Arc, Mutex, PoisonError};
use std::time::{Duration, Instant};

use rig_config::{Action, Command, Download, Exposed, Known, Shell, Waits, Withheld, expand_home};
use rig_native::atomic::{TEMPORARY, make_private_folder};
use rig_native::links::{self, LinkError};
use rig_native::process::{Failure, RunError, Sink, Stream, Streams};
use sha2::{Digest, Sha256};

use crate::http::{Expected, FetchError, Http};
use crate::place::{How, Place};
use crate::values::Audience;
use crate::varlock::exit_status;
use rig_native::{hex, if_there};

/// A step with the values of this machine filled in.
#[derive(Clone, Debug)]
pub struct Step<'c> {
    pub check: &'c Action,
    pub run: &'c Action,
    pub env: Env,
    /// What [`Outcome::Installed`] gave when it last succeeded, for a check that something is
    /// unchanged.
    pub last_hash: Option<String>,
}

/// The public values a check and its command get in their environment.
pub type Env = BTreeMap<String, String>;

#[derive(Debug)]
pub enum Outcome {
    /// The check passed, so nothing ran.
    Present,
    /// The check would start a program of a repo the user did not choose.
    Unchecked,
    /// What a dry run says of a step whose check failed.
    WouldRun(Why),
    Installed {
        why: Why,
        /// What an `unchanged()` check found, for the state to keep.
        hash: Option<String>,
        took: Duration,
    },
    /// The check did not run to its end, so the step did not start.
    CheckFailed(StepError),
    Failed {
        why: Why,
        failed: CommandFailed,
    },
}

/// Why the check of a step failed, so the step runs.
#[derive(Clone, Debug, PartialEq, Eq)]
pub enum Why {
    NotALink(String),
    DoesNotExist(String),
    NotOnPath(String),
    Changed(String),
    NeverSucceeded,
    Missing(String),
    /// -1 for a check that a signal ended.
    Exited(i32),
    CheckFailed(String),
}

#[derive(Debug, thiserror::Error)]
#[error("{error}")]
pub struct CommandFailed {
    #[source]
    pub error: Box<StepError>,
    /// How long the command ran, or `None` when it never started.
    pub took: Option<Duration>,
}

#[derive(Debug, thiserror::Error)]
pub enum StepError {
    #[error("bash is required to run install steps")]
    NoBash,
    #[error("PowerShell is required to run pwsh commands")]
    NoPowerShell,
    #[error("{0} is a check, not a command")]
    NotACommand(&'static str),
    #[error("a {0} check cannot tell whether what a step installed is gone")]
    CannotTell(&'static str),
    #[error("{}", exit_status(*.0))]
    Exited(ExitStatus),
    #[error("it did not run to its end: {}", exit_status(*.0))]
    Cut(ExitStatus),
    #[error("stopped after {0:?}")]
    Stopped(Duration),
    #[error(transparent)]
    NotRun(Failure),
    #[error("download {url}: {source}")]
    Installer { url: String, source: FetchError },
    #[error(transparent)]
    Fetch(#[from] FetchError),
    #[error("{target}: {source}")]
    NoWay { target: String, source: LinkError },
    #[error("{0} is not a regular file")]
    NotAFile(String),
    #[error("{0} is not executable")]
    NotExecutable(String),
    #[error("{0} has a different SHA-256, leaving it in place")]
    OtherContent(String),
    #[error("{}: {source}", path.display())]
    Io { path: PathBuf, source: io::Error },
}

impl StepError {
    fn io(path: &Path) -> impl Fn(io::Error) -> Self {
        move |source| Self::Io { path: path.into(), source }
    }

    /// Whether a program was started before this went wrong.
    fn after_start(&self) -> bool {
        match self {
            Self::Exited(_) | Self::Cut(_) | Self::Stopped(_) => true,
            Self::NotRun(failure) => !matches!(failure, Failure::Start(_) | Failure::Contain(_)),
            Self::NoBash
            | Self::NoPowerShell
            | Self::NotACommand(_)
            | Self::CannotTell(_)
            | Self::Installer { .. } => false,
            Self::Fetch(_)
            | Self::NoWay { .. }
            | Self::NotAFile(_)
            | Self::NotExecutable(_)
            | Self::OtherContent(_)
            | Self::Io { .. } => true,
        }
    }
}

/// How long a check and a command may run. Without a limit someone has to be there to stop them.
#[derive(Clone, Copy, Debug)]
pub struct StepLimits {
    pub check: Option<Duration>,
    pub command: Option<Duration>,
}

impl From<&Audience<'_>> for StepLimits {
    fn from(audience: &Audience<'_>) -> Self {
        match audience {
            Audience::Unattended => {
                Self { check: Some(Duration::from_mins(2)), command: Some(Duration::from_mins(30)) }
            }
            Audience::Attended(_) => Self { check: None, command: None },
        }
    }
}

/// Where the output of the commands goes.
#[derive(Clone)]
pub enum Writers {
    /// Straight to the standard output and error of this process. A command is over when it exits,
    /// also when a program it left in the background still writes there.
    Own,
    /// As [`Writers::Own`], but all of it to the standard error of this process.
    OwnStderr,
    /// Through pipes. When both are the same writer, the output keeps its order.
    To { out: Writer, err: Writer },
}

pub type Writer = Arc<Mutex<dyn Write + Send>>;

impl Writers {
    /// Lends `work` what a program that writes to `stream` would write to.
    pub fn with<T>(&self, stream: Stream, work: impl FnOnce(&mut dyn Write) -> T) -> T {
        let to = match (self, stream) {
            (Self::Own, Stream::Stdout) => return work(&mut io::stdout()),
            (Self::Own, Stream::Stderr) | (Self::OwnStderr, _) => return work(&mut io::stderr()),
            (Self::To { out, .. }, Stream::Stdout) => out,
            (Self::To { err, .. }, Stream::Stderr) => err,
        };
        work(&mut *to.lock().unwrap_or_else(PoisonError::into_inner))
    }

    fn streams(&self) -> Streams {
        let (out, err) = match self {
            Self::Own => return Streams { output: Sink::Own, ..Streams::default() },
            Self::OwnStderr => return Streams { output: Sink::OwnStderr, ..Streams::default() },
            Self::To { out, err } => (out, err),
        };
        let is_one = std::ptr::addr_eq(Arc::as_ptr(out), Arc::as_ptr(err));
        let output = if is_one { Sink::Merged } else { Sink::Captured };
        let writers = self.clone();
        let watch = Arc::new(move |stream, bytes: &[u8]| {
            // A terminal that is gone does not stop an install.
            let _ = writers.with(stream, |to| to.write_all(bytes).and_then(|()| to.flush()));
        });
        Streams { output, watch: Some(watch), ..Streams::default() }
    }
}

/// Runs steps in the repo's folder with bash, the extended tool path and `DOTFILES`.
pub struct Runner<'a> {
    pub place: &'a Place,
    pub http: &'a Http,
    pub limits: StepLimits,
    pub writers: Writers,
}

enum Checked {
    Passed,
    Failed { why: Why, hash: Option<String> },
}

impl<'c> Step<'c> {
    /// Fills in the environment. A step takes public values only, so a secret is refused before
    /// anything that is missing.
    pub fn fill(
        step: &'c rig_config::Step,
        known: &Known,
        last_hash: Option<String>,
    ) -> Result<Self, Withheld> {
        let (mut exposed, mut missing): (Vec<String>, Vec<String>) = (Vec::new(), Vec::new());
        let mut env = Env::new();
        for (name, value) in &step.env {
            match known.public_text(value) {
                Ok(text) => {
                    env.insert(name.clone(), text);
                }
                Err(Withheld::Exposes(Exposed(names))) => exposed.extend(names),
                Err(Withheld::Waits(Waits(names))) => missing.extend(names),
            }
        }
        if !exposed.is_empty() {
            return Err(Withheld::Exposes(Exposed(exposed)));
        }
        if !missing.is_empty() {
            return Err(Withheld::Waits(Waits(missing)));
        }
        Ok(Self { check: &step.check, run: &step.run, env, last_hash })
    }
}

impl Runner<'_> {
    /// Runs the step when its check fails.
    pub fn run(&self, step: &Step<'_>, dry_run: bool) -> Outcome {
        if !self.place.repo.is_chosen() && starts_program_of_repo(step.check) {
            return Outcome::Unchecked;
        }
        let (why, hash) = match self.check(step) {
            Err(error) => return Outcome::CheckFailed(error),
            Ok(Checked::Passed) => return Outcome::Present,
            Ok(Checked::Failed { why, .. }) if dry_run => return Outcome::WouldRun(why),
            Ok(Checked::Failed { why, hash }) => (why, hash),
        };
        match self.timed(step.run, &step.env) {
            Ok(took) => Outcome::Installed { why, hash, took },
            Err(failed) => Outcome::Failed { why, failed },
        }
    }

    /// Runs the undo of a step, and says how long it ran.
    pub fn undo(&self, undo: &Command, env: &Env) -> Result<Duration, CommandFailed> {
        self.timed(&Action::Command(undo.clone()), env)
    }

    fn timed(&self, action: &Action, env: &Env) -> Result<Duration, CommandFailed> {
        let start = Instant::now();
        match self.command(action, env, self.limits.command, self.writers.streams()) {
            // The command succeeded, and what it left in the background may go on.
            Ok(()) | Err(StepError::NotRun(Failure::OutputHeld)) => Ok(start.elapsed()),
            Err(error) => {
                let took = error.after_start().then(|| start.elapsed());
                Err(CommandFailed { error: error.into(), took })
            }
        }
    }

    /// Whether what a step installed is still there. It says no only when the check ran to its end and
    /// said no, so a check that cannot run never makes a failed undo look done.
    pub fn is_present(&self, check: &Action, env: &Env) -> Result<bool, StepError> {
        let command = match check {
            Action::IsLink(path) | Action::Exists(path) => {
                let path = expand_home(Path::new(path), &self.place.home);
                let info = if_there(fs::symlink_metadata(&path)).map_err(StepError::io(&path))?;
                let counts = |info| matches!(check, Action::Exists(_)) || links::is_link(&info);
                return Ok(info.is_some_and(counts));
            }
            Action::OnPath(name) => &on_path(name),
            Action::Command(_) => check,
            Action::Unchanged(_)
            | Action::Script(_)
            | Action::Installer(_)
            | Action::Download(_) => return Err(StepError::CannotTell(check.name())),
        };
        match self.command(command, env, self.limits.check, Streams::default()) {
            Ok(()) => Ok(true),
            Err(StepError::Exited(status)) if status.code().is_some_and(|code| code > 0) => {
                Ok(false)
            }
            Err(error) => Err(error),
        }
    }

    fn check(&self, step: &Step<'_>) -> Result<Checked, StepError> {
        let looked = |passed, why| {
            Ok(if passed { Checked::Passed } else { Checked::Failed { why, hash: None } })
        };
        let info =
            |path: &str| fs::symlink_metadata(expand_home(Path::new(path), &self.place.home));
        match step.check {
            Action::IsLink(path) => looked(
                info(path).is_ok_and(|info| links::is_link(&info)),
                Why::NotALink(path.clone()),
            ),
            Action::Exists(path) => looked(info(path).is_ok(), Why::DoesNotExist(path.clone())),
            // `has_command` takes any absolute path as found, and on Windows it and bash disagree.
            Action::OnPath(name)
                if cfg!(unix) && !name.contains('/') && self.place.has_command(name) =>
            {
                Ok(Checked::Passed)
            }
            Action::OnPath(name) => {
                match self.command(
                    &on_path(name),
                    &Env::new(),
                    self.limits.check,
                    Streams::default(),
                ) {
                    Err(error) if self.ended_early(&error) => Err(error),
                    found => looked(found.is_ok(), Why::NotOnPath(name.clone())),
                }
            }
            Action::Unchanged(path) => {
                let hash = hash(&self.in_repo(path))?;
                if step.last_hash.as_ref() == Some(&hash) {
                    return Ok(Checked::Passed);
                }
                let changed = || Why::Changed(path.clone());
                let why = step.last_hash.as_ref().map_or(Why::NeverSucceeded, |_| changed());
                Ok(Checked::Failed { why, hash: Some(hash) })
            }
            Action::Download(file) => {
                looked(self.has_download(file)?, Why::Missing(file.target.clone()))
            }
            Action::Command(_) | Action::Script(_) | Action::Installer(_) => {
                match self.command(step.check, &step.env, self.limits.check, Streams::default()) {
                    Ok(()) => Ok(Checked::Passed),
                    Err(error) if self.ended_early(&error) => Err(error),
                    Err(StepError::Exited(status)) => match status.code() {
                        Some(code) => looked(false, Why::Exited(code)),
                        // A signal ended it, such as the system's when memory runs out.
                        None => Err(StepError::Cut(status)),
                    },
                    Err(error) => looked(false, Why::CheckFailed(error.to_string())),
                }
            }
        }
    }

    /// Whether the check was stopped, so it says nothing of the step.
    fn ended_early(&self, error: &StepError) -> bool {
        matches!(error, StepError::Stopped(_)) || self.place.interrupt.is_raised()
    }

    fn in_repo(&self, path: &str) -> PathBuf {
        links::clean(&self.place.repo.path.join(path))
    }

    fn command(
        &self,
        action: &Action,
        env: &Env,
        limit: Option<Duration>,
        streams: Streams,
    ) -> Result<(), StepError> {
        let how = How { limit, streams, capture: false };
        let began = Instant::now();
        match action {
            Action::Command(Command { shell: Shell::Bash, text }) => {
                self.start(&self.bash()?, &["-c".as_ref(), text.as_ref()], env, how)
            }
            Action::Command(Command { shell: Shell::PowerShell, text }) => {
                let path = self.place.tool_path();
                let shell = ["pwsh", "powershell"].iter().find_map(|s| self.place.find(s, &path));
                let shell = shell.ok_or(StepError::NoPowerShell)?;
                let args = ["-NoProfile", "-NonInteractive", "-Command", text];
                self.start(&shell, &args.map(OsStr::new), env, how)
            }
            Action::Script(path) => {
                self.start(&self.bash()?, &[self.in_repo(path).as_os_str()], env, how)
            }
            Action::Installer(url) => {
                let script = self.http.script(url, limit, &self.place.interrupt);
                let script =
                    script.map_err(|source| StepError::Installer { url: url.clone(), source })?;
                let temporary = std::env::temp_dir();
                let file = tempfile::Builder::new()
                    .prefix("aqt-rig-installer-")
                    .suffix(".sh")
                    .tempfile()
                    .and_then(|mut file| file.write_all(&script).map(|()| file.into_temp_path()))
                    .map_err(|source| StepError::Installer {
                        url: url.clone(),
                        source: FetchError::Save { url: temporary.display().to_string(), source },
                    })?;
                // The limit is one for the download and the run.
                let limit = limit.map(|limit| limit.saturating_sub(began.elapsed()));
                self.start(&self.bash()?, &[file.as_os_str()], env, How { limit, ..how })
            }
            Action::Download(file) => self.download(file),
            Action::IsLink(_) | Action::Exists(_) | Action::OnPath(_) | Action::Unchanged(_) => {
                Err(StepError::NotACommand(action.name()))
            }
        }
    }

    fn start(&self, program: &Path, args: &[&OsStr], env: &Env, how: How) -> Result<(), StepError> {
        let path = self.place.tool_path();
        let own: [(&str, &OsStr); 3] = [
            ("PATH", &path),
            ("DOTFILES", self.place.repo.path.as_os_str()),
            ("HOME", self.place.home.as_os_str()),
        ];
        let is_own = |name: &str| own.iter().any(|(other, _)| *other == name);
        let mut set: Vec<(&str, &OsStr)> = env
            .iter()
            .filter(|(name, _)| !is_own(name))
            .map(|(name, value)| (name.as_str(), value.as_ref()))
            .collect();
        set.extend(own);
        match self.place.run(program, args, self.place.environment.with(&set), how) {
            Ok(_) => Ok(()),
            Err(RunError { failure, .. }) => Err(match failure {
                Failure::Exit(status) => StepError::Exited(status),
                Failure::Deadline(after) => StepError::Stopped(after),
                other @ (Failure::Start(_)
                | Failure::Contain(_)
                | Failure::Cancelled
                | Failure::OutputHeld
                | Failure::Wait(_)) => StepError::NotRun(other),
            }),
        }
    }

    /// The shell steps run in. On Windows it is the one of Git, since outside Git Bash the first bash
    /// on `PATH` is usually the launcher of WSL.
    fn bash(&self) -> Result<PathBuf, StepError> {
        let path = self.place.environment.get("PATH").unwrap_or_default();
        if cfg!(windows)
            && let Some(git) = self.place.find("git", &path)
        {
            // git.exe is in Git\cmd, Git\bin or Git\mingw64\bin.
            let above = git.ancestors().skip(1).take(3);
            let mut shells = above.map(|folder| folder.join("bin").join("bash.exe"));
            if let Some(bash) = shells.find(|bash| bash.is_file()) {
                return Ok(bash);
            }
        }
        self.place.find("bash", &path).ok_or(StepError::NoBash)
    }

    /// Whether the file is there with the content it should have. Another file there is not aqt-rig's
    /// to replace.
    fn has_download(&self, file: &Download) -> Result<bool, StepError> {
        let path = self.reached(file)?;
        let info = if_there(fs::symlink_metadata(&path)).map_err(StepError::io(&path))?;
        let Some(info) = info else { return Ok(false) };
        if !info.is_file() {
            return Err(StepError::NotAFile(file.target.clone()));
        }
        #[cfg(unix)]
        if file.executable
            && std::os::unix::fs::PermissionsExt::mode(&info.permissions()) & 0o100 == 0
        {
            return Err(StepError::NotExecutable(file.target.clone()));
        }
        let mut sum = Sha256::new();
        File::open(&path)
            .and_then(|mut content| io::copy(&mut content, &mut Hashing(&mut sum)))
            .map_err(StepError::io(&path))?;
        if hex(&sum.finalize()) == file.sha256 {
            Ok(true)
        } else {
            Err(StepError::OtherContent(file.target.clone()))
        }
    }

    /// Where the file goes, when no link leads there and it is not in the repo.
    fn reached(&self, file: &Download) -> Result<PathBuf, StepError> {
        let home = &self.place.home;
        let path = expand_home(Path::new(&file.target), home);
        links::reach(&path, home, home, &self.place.repo.path)
            .map_err(|source| StepError::NoWay { target: file.target.clone(), source })?;
        Ok(path)
    }

    fn download(&self, file: &Download) -> Result<(), StepError> {
        if self.has_download(file)? {
            return Ok(());
        }
        let path = self.reached(file)?;
        let folder = path.parent().unwrap_or(&self.place.home);
        make_private_folder(folder).map_err(StepError::io(folder))?;
        let mut temporary = tempfile::Builder::new()
            .prefix(TEMPORARY)
            .tempfile_in(folder)
            .map_err(StepError::io(folder))?;
        let expected = Expected { url: &file.url, sha256: &file.sha256, size: None };
        self.http.fetch(expected, &self.place.interrupt, temporary.as_file_mut())?;
        #[cfg(unix)]
        if file.executable {
            let mode = std::os::unix::fs::PermissionsExt::from_mode(0o700);
            temporary.as_file().set_permissions(mode).map_err(StepError::io(&path))?;
        }
        // A folder can have become a link, and a file have appeared, while the download ran. Such a
        // file belongs to someone else.
        self.reached(file)?;
        let placed = temporary.persist_noclobber(&path);
        placed.map(drop).map_err(|error| StepError::io(&path)(error.error))
    }
}

/// Whether the check runs a command the repo wrote. `onPath` only asks the shell for a name.
fn starts_program_of_repo(check: &Action) -> bool {
    match check {
        Action::Command(_) | Action::Script(_) | Action::Installer(_) => true,
        Action::IsLink(_)
        | Action::Exists(_)
        | Action::OnPath(_)
        | Action::Unchanged(_)
        | Action::Download(_) => false,
    }
}

fn on_path(name: &str) -> Action {
    let quoted = format!("'{}'", name.replace('\'', r#"'"'"'"#));
    Action::Command(Command { shell: Shell::Bash, text: format!("command -v {quoted}") })
}

struct Hashing<'a>(&'a mut Sha256);

impl Write for Hashing<'_> {
    fn write(&mut self, bytes: &[u8]) -> io::Result<usize> {
        self.0.update(bytes);
        Ok(bytes.len())
    }

    fn flush(&mut self) -> io::Result<()> {
        Ok(())
    }
}

/// The SHA-256 of a file or folder: each path below it with its kind and its content, or the target of
/// a link. Go wrote the hashes the state holds, so the kinds are spelled as Go prints them.
pub fn hash(path: &Path) -> Result<String, StepError> {
    fn add(path: &Path, name: &[u8], sum: &mut Sha256) -> Result<(), StepError> {
        let info = fs::symlink_metadata(path).map_err(StepError::io(path))?;
        let kind = kind(info.file_type());
        sum.update(if name.is_empty() { b"." } else { name });
        sum.update(format!("\0{kind}---------\0"));
        if info.is_symlink() {
            let target = fs::read_link(path).map_err(StepError::io(path))?;
            sum.update(target.as_os_str().as_encoded_bytes());
        } else if info.is_file() {
            let data = fs::read(path).map_err(StepError::io(path))?;
            let mut rest = data.as_slice();
            while let Some(at) = rest.windows(2).position(|pair| pair == b"\r\n") {
                sum.update(rest.get(..at).unwrap_or_default());
                sum.update(b"\n");
                rest = rest.get(at + 2..).unwrap_or_default();
            }
            sum.update(rest);
        }
        sum.update(b"\0");
        if info.is_dir() {
            let entries = fs::read_dir(path).and_then(Iterator::collect::<io::Result<Vec<_>>>);
            let mut names: Vec<_> =
                entries.map_err(StepError::io(path))?.iter().map(fs::DirEntry::file_name).collect();
            names.sort_by(|a, b| a.as_encoded_bytes().cmp(b.as_encoded_bytes()));
            for child in names {
                let above = if name.is_empty() { Vec::new() } else { [name, b"/"].concat() };
                add(&path.join(&child), &[&above, child.as_encoded_bytes()].concat(), sum)?;
            }
        }
        Ok(())
    }
    let mut sum = Sha256::new();
    add(path, b"", &mut sum)?;
    Ok(hex(&sum.finalize()))
}

fn kind(kind: fs::FileType) -> &'static str {
    #[cfg(unix)]
    {
        use std::os::unix::fs::FileTypeExt;
        if kind.is_fifo() {
            return "p";
        } else if kind.is_socket() {
            return "S";
        } else if kind.is_block_device() {
            return "D";
        } else if kind.is_char_device() {
            return "Dc";
        }
    }
    if kind.is_dir() {
        "d"
    } else if kind.is_symlink() {
        "L"
    } else {
        "-"
    }
}

impl Display for Why {
    fn fmt(&self, f: &mut Formatter<'_>) -> fmt::Result {
        match self {
            Self::NotALink(path) => write!(f, "{path} is not a link"),
            Self::DoesNotExist(path) => write!(f, "{path} does not exist"),
            Self::NotOnPath(name) => write!(f, "{name} is not on the tool path"),
            Self::Changed(path) => write!(f, "{path} changed since the step last succeeded"),
            Self::NeverSucceeded => f.write_str("the step has not succeeded here yet"),
            Self::Missing(target) => write!(f, "{target} is missing"),
            Self::Exited(code) => write!(f, "the check exited {code}"),
            Self::CheckFailed(error) => write!(f, "the check failed: {error}"),
        }
    }
}
