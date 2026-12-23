use std::ffi::{OsStr, OsString};
use std::fmt::{self, Display, Formatter};
use std::path::{Path, PathBuf};
use std::process::Command;
use std::time::Duration;

use rig_native::process::{
    self, Containment, Failure, Input, Limits, RunError, Streams, Terminal, Watch,
};
use rig_tools::{Environment, Interrupt};

/// How a line for people is marked.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Level {
    Ok,
    Info,
    Warn,
    Fail,
}

/// One start of a program.
#[derive(Clone)]
pub struct Call<'a> {
    /// A name on the tool path, or an absolute path.
    pub program: OsString,
    pub args: Vec<OsString>,
    /// How long it may run. Then it ends with everything it started.
    pub limit: Option<Duration>,
    /// Where it runs, or the home folder.
    pub folder: Option<&'a Path>,
    pub variables: Vec<(&'a str, &'a OsStr)>,
    pub input: &'a [u8],
    /// Gets the output while the program runs. The output is then not returned.
    pub watch: Option<Watch>,
}

impl<'a> Call<'a> {
    pub fn new<A: AsRef<OsStr>>(
        program: impl Into<OsString>,
        args: impl IntoIterator<Item = A>,
    ) -> Self {
        Self {
            program: program.into(),
            args: args.into_iter().map(|arg| arg.as_ref().to_owned()).collect(),
            limit: None,
            folder: None,
            variables: Vec::new(),
            input: &[],
            watch: None,
        }
    }

    pub fn within(self, limit: Option<Duration>) -> Self {
        Self { limit, ..self }
    }
}

/// The command as a person would type it, without quotes.
impl Display for Call<'_> {
    fn fmt(&self, f: &mut Formatter<'_>) -> fmt::Result {
        f.write_str(&self.program.to_string_lossy())?;
        self.args.iter().try_for_each(|arg| write!(f, " {}", arg.to_string_lossy()))
    }
}

/// A program that did not succeed.
#[derive(Clone, Debug, PartialEq, Eq, thiserror::Error)]
#[error("{command}: {why}{}", after_colon(.stderr))]
pub struct CallError {
    pub command: String,
    pub why: Why,
    /// What it wrote to its standard error, unless a [`Watch`] got that.
    pub stderr: String,
}

#[derive(Clone, Debug, PartialEq, Eq, thiserror::Error)]
pub enum Why {
    #[error("{0} is not on the tool path")]
    NotFound(String),
    #[error("exit status {0}")]
    Exit(i32),
    #[error("stopped after {}", text_of(*.0))]
    Deadline(Duration),
    #[error("stopped by an interrupt")]
    Interrupted,
    #[error("interrupted before it started")]
    NotStarted,
    #[error("{0}")]
    Other(String),
}

fn after_colon(text: &str) -> String {
    if text.is_empty() { String::new() } else { format!(": {text}") }
}

/// A limit as people read it, such as `2m0s`.
pub(crate) fn text_of(limit: Duration) -> String {
    let seconds = limit.as_secs();
    let (hours, minutes, rest) = (seconds / 3600, seconds / 60 % 60, seconds % 60);
    match (hours, minutes) {
        _ if seconds == 0 => format!("{}ms", limit.as_millis()),
        (0, 0) => format!("{rest}s"),
        (0, _) => format!("{minutes}m{rest}s"),
        (_, _) => format!("{hours}h{minutes}m{rest}s"),
    }
}

/// The programs of a machine.
pub trait Programs {
    fn find(&self, program: &str) -> Option<PathBuf>;
    /// Runs a program to its end and returns what it wrote to its standard output.
    fn run(&self, call: &Call<'_>) -> Result<Vec<u8>, CallError>;
}

/// The programs on the tool path, which a timer gets too, so it finds mise and Homebrew where a
/// terminal does.
pub struct SystemPrograms {
    home: PathBuf,
    environment: Environment,
    path: OsString,
    interrupt: Interrupt,
}

impl SystemPrograms {
    pub fn new(home: PathBuf, environment: Environment, interrupt: Interrupt) -> Self {
        let path = process::tool_path(&home, |name| environment.get(name));
        Self { home, environment, path, interrupt }
    }

    fn start(&self, program: &Path, call: &Call<'_>) -> Result<Vec<u8>, RunError> {
        let mut variables = vec![("PATH", self.path.as_os_str())];
        variables.extend(&call.variables);
        let mut command = Command::new(program);
        command
            .args(&call.args)
            .current_dir(call.folder.unwrap_or(&self.home))
            .env_clear()
            .envs(self.environment.with(&variables));
        let terminal = match call.limit {
            Some(_) => Terminal::OwnGroup(Containment::MayOutlive),
            None => Terminal::Shared,
        };
        let output = if call.watch.is_some() { 0 } else { usize::MAX };
        let limits = Limits { deadline: call.limit, terminal, output };
        let input = match call.input {
            [] => Input::Nothing,
            bytes => Input::Bytes(bytes.into()),
        };
        let streams = Streams { input, watch: call.watch.clone(), ..Streams::default() };
        let output = self.interrupt.wait(process::start(command, limits, streams)?)?;
        Ok(output.stdout.kept)
    }
}

impl Programs for SystemPrograms {
    fn find(&self, program: &str) -> Option<PathBuf> {
        process::find(program.as_ref(), &self.path, |name| self.environment.get(name))
    }

    fn run(&self, call: &Call<'_>) -> Result<Vec<u8>, CallError> {
        let failed = |why, stderr| CallError { command: call.to_string(), why, stderr };
        if self.interrupt.is_raised() {
            return Err(failed(Why::NotStarted, String::new()));
        }
        let found = process::find(&call.program, &self.path, |name| self.environment.get(name));
        let Some(program) = found else {
            let name = call.program.to_string_lossy().into_owned();
            return Err(failed(Why::NotFound(name), String::new()));
        };
        self.start(&program, call).or_else(|error| {
            let why = match error.failure {
                // The program is done. What it left running may hold its output.
                Failure::OutputHeld => return Ok(error.output.stdout.kept),
                Failure::Exit(status) => {
                    status.code().map_or_else(|| Why::Other(status.to_string()), Why::Exit)
                }
                Failure::Deadline(limit) => Why::Deadline(limit),
                Failure::Cancelled => Why::Interrupted,
                failure @ (Failure::Start(_) | Failure::Contain(_) | Failure::Wait(_)) => {
                    Why::Other(failure.to_string())
                }
            };
            let stderr = String::from_utf8_lossy(&error.output.stderr.kept);
            Err(failed(why, stderr.trim().into()))
        })
    }
}
