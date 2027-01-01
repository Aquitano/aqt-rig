//! How a program runs on the machine: as root or as its user, with an environment of its own.

use std::cell::OnceCell;
use std::ffi::OsString;
use std::process::Command;
use std::time::Duration;

use rig_native::process::{
    Containment, Failure, Input, Limits, RunError, Sink, Streams, Terminal, start,
};

const CHECK: Duration = Duration::from_mins(2);
const WORK: Duration = Duration::from_mins(30);
/// Bytes of output that are kept. A file aqt-rig manages is smaller.
const OUTPUT: usize = 16 << 20;
/// Lines of a failed program that are shown, from its end.
const SHOWN: usize = 15;

/// Runs programs, so a test can put its own on the path.
#[derive(Clone, Debug)]
pub struct Shell {
    path: OsString,
    user: String,
    /// The ids of the user, once the account is there.
    ids: OnceCell<(String, String)>,
}

#[derive(Clone, Debug, thiserror::Error)]
pub enum ShellError {
    #[error("{0}")]
    Failed(String),
    #[error("the account {0} is not there yet")]
    NoUser(String),
    #[error("the account {user} has the home folder {home}, and hosts.ts needs /home/{user}")]
    OtherHome { user: String, home: String },
}

/// What a script that ran to its end gave.
pub struct Ran {
    pub code: i32,
    pub stdout: Vec<u8>,
    said: String,
}

impl Shell {
    /// `path` is where programs are, and `user` the name of the machine's user.
    pub fn new(path: OsString, user: String) -> Self {
        Self { path, user, ids: OnceCell::new() }
    }

    /// Runs a question, which changes nothing.
    pub(crate) fn ask(
        &self,
        as_user: bool,
        script: &str,
        args: &[&str],
    ) -> Result<Ran, ShellError> {
        let terminal = Terminal::Detached(Containment::EndsWithProgram);
        let limits = Limits { deadline: Some(CHECK), terminal, output: OUTPUT };
        self.run(as_user, script, args, Streams::default(), limits)
    }

    /// Runs a change, which has to succeed.
    pub(crate) fn work(
        &self,
        as_user: bool,
        script: &str,
        args: &[&str],
        input: Vec<u8>,
    ) -> Result<(), ShellError> {
        // A service that it starts goes on.
        let terminal = Terminal::Detached(Containment::MayOutlive);
        let limits = Limits { deadline: Some(WORK), terminal, output: OUTPUT };
        let streams = Streams { input: Input::Bytes(input), output: Sink::Merged, watch: None };
        let ran = self.run(as_user, script, args, streams, limits)?;
        if ran.code == 0 { Ok(()) } else { Err(ran.failed()) }
    }

    fn run(
        &self,
        as_user: bool,
        script: &str,
        args: &[&str],
        streams: Streams,
        limits: Limits,
    ) -> Result<Ran, ShellError> {
        let mut command = if as_user { self.as_user()? } else { self.command("bash") };
        command.args(["-euc", script, "aqt-rig"]).args(args);
        let ended = start(command, limits, streams).and_then(rig_native::process::Running::wait);
        let (code, output) = match ended {
            Ok(output) => (0, output),
            // The program itself is done. What it left running may hold its output for as long as it likes.
            Err(RunError { failure: Failure::OutputHeld, output, .. }) => (0, *output),
            Err(error) => match error.code() {
                Some(code) => (code, *error.output),
                None => return Err(ShellError::Failed(error.failure.to_string())),
            },
        };
        let said = [&output.stdout.kept[..], &output.stderr.kept[..]].concat();
        Ok(Ran {
            code,
            stdout: output.stdout.kept,
            said: last_lines(&String::from_utf8_lossy(&said)),
        })
    }

    fn command(&self, program: &str) -> Command {
        let mut command = Command::new(program);
        command.env_clear().current_dir("/").envs([
            ("PATH", self.path.clone()),
            ("HOME", "/root".into()),
            ("LC_ALL", "C.UTF-8".into()),
            ("DEBIAN_FRONTEND", "noninteractive".into()),
            // An unrelated install would otherwise restart Docker or the agents.
            ("NEEDRESTART_SUSPEND", "1".into()),
        ]);
        command
    }

    fn ids(&self) -> Result<&(String, String), ShellError> {
        if let Some(ids) = self.ids.get() {
            return Ok(ids);
        }
        let user = &self.user;
        let found = self.ask(false, r#"getent passwd -- "$1""#, &[user])?;
        let line = String::from_utf8_lossy(&found.stdout).trim_end().to_owned();
        let [_, _, uid, gid, _, home, _] = line.split(':').collect::<Vec<_>>()[..] else {
            return Err(ShellError::NoUser(user.clone()));
        };
        if home != format!("/home/{user}") {
            return Err(ShellError::OtherHome { user: user.clone(), home: home.into() });
        }
        Ok(self.ids.get_or_init(|| (uid.into(), gid.into())))
    }

    /// A shell with the rights of the user alone, so that a link an agent left in the home folder leads
    /// nowhere the agent could not go.
    fn as_user(&self) -> Result<Command, ShellError> {
        let user = &self.user;
        let (uid, gid) = self.ids()?;
        let is_self = *uid == rustix::process::geteuid().as_raw().to_string();
        let mut command = if is_self {
            self.command("bash")
        } else {
            let mut command = self.command("setpriv");
            command.args([&format!("--reuid={uid}"), &format!("--regid={gid}")]);
            command.args(["--init-groups", "--", "bash"]);
            command
        };
        let runtime = format!("/run/user/{uid}");
        command
            .env("HOME", format!("/home/{user}"))
            .env("USER", user)
            .env("LOGNAME", user)
            .env("DBUS_SESSION_BUS_ADDRESS", format!("unix:path={runtime}/bus"))
            .env("XDG_RUNTIME_DIR", runtime);
        Ok(command)
    }
}

impl Ran {
    pub(crate) fn failed(&self) -> ShellError {
        let Self { code, said, .. } = self;
        ShellError::Failed(if said.is_empty() {
            format!("exit code {code}")
        } else {
            format!("exit code {code}\n{said}")
        })
    }
}

fn last_lines(text: &str) -> String {
    let lines: Vec<_> = text.trim().lines().collect();
    lines[lines.len().saturating_sub(SHOWN)..].join("\n")
}
