//! The programs of the machine as the worker starts them.

use std::ffi::{OsStr, OsString};
use std::path::{Path, PathBuf};
use std::process::Command;
use std::time::{Duration, Instant};

use rig_native::process::{self, Containment, Failure, Input, Limits, RunError, Streams, Terminal};
use rig_sync::{points_elsewhere, without_logins};
use rig_tools::{Environment, Interrupt};

const GIT_LIMIT: Duration = Duration::from_mins(1);
const GIT_MESSAGE: usize = 4096;
const NO_PROMPT: (&str, &str) = ("GIT_TERMINAL_PROMPT", "0");

/// What a job gets of the worker's own environment. It leaves out every credential there.
const PASSED_ON: &[&str] = &[
    "ALLUSERSPROFILE",
    "APPDATA",
    "COMMONPROGRAMFILES",
    "COMMONPROGRAMFILES(X86)",
    "COMMONPROGRAMW6432",
    "COMSPEC",
    "HOME",
    "HOMEDRIVE",
    "HOMEPATH",
    "LANG",
    "LOCALAPPDATA",
    "NUMBER_OF_PROCESSORS",
    "OS",
    "PATHEXT",
    "PROCESSOR_ARCHITECTURE",
    "PROCESSOR_ARCHITEW6432",
    "PROGRAMDATA",
    "PROGRAMFILES",
    "PROGRAMFILES(X86)",
    "PROGRAMW6432",
    "SHELL",
    "SYSTEMDRIVE",
    "SYSTEMROOT",
    "TEMP",
    "TMP",
    "TMPDIR",
    "USER",
    "USERNAME",
    "USERPROFILE",
];

/// The home folder, the environment and the tool path that programs start with.
#[derive(Clone)]
pub struct Host {
    pub home: PathBuf,
    environment: Environment,
    path: OsString,
}

/// Until when a piece of work may go on.
#[derive(Clone)]
pub struct Allowed {
    pub until: Instant,
    pub interrupt: Interrupt,
}

impl Allowed {
    pub fn within(limit: Duration, interrupt: &Interrupt) -> Self {
        Self { until: Instant::now() + limit, interrupt: interrupt.clone() }
    }

    pub fn left(&self) -> Duration {
        self.until.saturating_duration_since(Instant::now())
    }
}

/// Why git gave no answer.
#[derive(Debug, thiserror::Error)]
pub enum GitError {
    #[error("cancelled")]
    Cancelled,
    #[error("out of time")]
    OutOfTime,
    /// Without the user part of any URL, which can be a token.
    #[error("{text}")]
    Failed { code: Option<i32>, text: String },
}

impl Host {
    pub fn new(home: PathBuf, environment: Environment) -> Self {
        let path = process::tool_path(&home, |name| environment.get(name));
        Self { home, environment, path }
    }

    /// A program by its name on the tool path, or by a path, which starts at `folder` when it is
    /// relative.
    pub fn find(&self, program: &str, folder: &Path) -> Option<PathBuf> {
        let is_path = program.contains(std::path::is_separator);
        if is_path && !Path::new(program).is_absolute() {
            return Some(folder.join(program));
        }
        process::find(program.as_ref(), &self.path, |name| self.environment.get(name))
    }

    pub fn job_environment(&self) -> Vec<(OsString, OsString)> {
        let set = [
            ("PATH", self.path.as_os_str()),
            ("CI", "true".as_ref()),
            (NO_PROMPT.0, NO_PROMPT.1.as_ref()),
        ];
        let mut variables = self.environment.with(&set);
        variables.retain(|(name, _)| {
            let name = name.to_string_lossy();
            PASSED_ON.iter().any(|kept| name.eq_ignore_ascii_case(kept))
                || set.iter().any(|(kept, _)| name == *kept)
        });
        variables
    }

    /// Runs git in `folder`, whatever repository the worker's own environment names, and gives what it
    /// printed.
    pub fn git(
        &self,
        folder: &Path,
        args: &[&OsStr],
        input: Vec<u8>,
        allowed: &Allowed,
    ) -> Result<Vec<u8>, GitError> {
        let words = args.iter().map(|arg| arg.to_string_lossy()).collect::<Vec<_>>().join(" ");
        let failed = |code, why: String| {
            let text = without_logins(&format!("git {words}: {why}"));
            GitError::Failed { code, text }
        };
        let program = self
            .find("git", folder)
            .ok_or_else(|| failed(None, "it is not on the tool path".into()))?;
        let mut variables = self
            .environment
            .with(&[("PATH", self.path.as_os_str()), (NO_PROMPT.0, NO_PROMPT.1.as_ref())]);
        variables.retain(|(name, _)| !points_elsewhere(&name.to_string_lossy()));
        let mut command = Command::new(program);
        command.args(args).current_dir(folder).env_clear().envs(variables);
        let left = allowed.left();
        let limits = Limits {
            deadline: Some(left.min(GIT_LIMIT)),
            terminal: Terminal::OwnGroup(Containment::MayOutlive),
            output: usize::MAX,
        };
        let streams = Streams { input: Input::Bytes(input), ..Streams::default() };
        let ran = process::start(command, limits, streams)
            .and_then(|running| allowed.interrupt.wait(running));
        let RunError { failure, output, .. } = match ran {
            Ok(output) => return Ok(output.stdout.kept),
            Err(error) => error,
        };
        match failure {
            // Git is done. What it left running, such as an ssh, may hold its output.
            Failure::OutputHeld => Ok(output.stdout.kept),
            Failure::Cancelled => Err(GitError::Cancelled),
            Failure::Deadline(_) if left <= GIT_LIMIT => Err(GitError::OutOfTime),
            Failure::Exit(status) => {
                let said = String::from_utf8_lossy(&output.stderr.kept);
                let said = said.trim();
                let said = &said[..said.floor_char_boundary(GIT_MESSAGE)];
                let why =
                    if said.is_empty() { status.to_string() } else { format!("{status}: {said}") };
                Err(failed(status.code(), why))
            }
            failure @ (Failure::Start(_)
            | Failure::Contain(_)
            | Failure::Deadline(_)
            | Failure::Wait(_)) => Err(failed(None, failure.to_string())),
        }
    }

    /// The commit a repository has checked out, when it can be read.
    pub fn head(&self, repo: &Path, allowed: &Allowed) -> Option<String> {
        let args = ["rev-parse", "--verify", "HEAD"].map(OsStr::new);
        let head = String::from_utf8(self.git(repo, &args, Vec::new(), allowed).ok()?).ok()?;
        let head = head.trim();
        let is_commit =
            matches!(head.len(), 40 | 64) && head.bytes().all(|byte| byte.is_ascii_hexdigit());
        is_commit.then(|| head.into())
    }
}
