use std::cell::OnceCell;
use std::ffi::OsString;
use std::io::{self, IsTerminal, Read};
use std::path::{Path, PathBuf};
use std::sync::{Arc, Mutex};
use std::time::SystemTime;

use rig_native::links::resolve;
use rig_state::Moment;
use rig_system::{Programs, SystemPrograms};
use rig_tools::{Asset, Environment, Http, Interrupt, Tool, Writer, Writers, platform};

use crate::terminal::{Console, Person, has_window};

/// Gives the scheduler and the package managers as they run from a home folder, until the interrupt.
pub type MakePrograms =
    dyn Fn(&Path, &Environment, &Interrupt) -> Box<dyn Programs + Send + Sync> + Send + Sync;

/// Tells the time.
pub type Clock = dyn Fn() -> Moment + Send + Sync;

/// Runs another release of aqt-rig in place of this process and returns its exit code.
pub type HandOver = dyn Fn(&Path, &[OsString]) -> io::Result<u8>;

/// Where a command prints.
#[derive(Clone)]
pub struct Streams {
    pub out: Writer,
    pub err: Writer,
    /// They are the streams of this process, so a step can write to them itself.
    pub are_own: bool,
}

/// Everything a command reads from the machine or does to it outside the folders it works on. The
/// program fills it in, and a test puts its own in place.
pub struct Machine {
    /// What `--version` prints.
    pub version: String,
    /// The user's own home folder.
    pub home: PathBuf,
    /// The folder aqt-rig runs in.
    pub folder: Option<PathBuf>,
    /// Names this machine in the commits of sync and in its status.
    pub hostname: String,
    pub environment: Environment,
    pub input: Box<dyn Read>,
    pub streams: Streams,
    /// `None` when standard input is no terminal. No command asks anything then.
    pub terminal: Option<Box<dyn Person>>,
    /// Whether standard output shows colours.
    pub has_color: bool,
    pub now: Arc<Clock>,
    /// `None` runs no scheduler and no package manager.
    pub programs: Option<Box<MakePrograms>>,
    /// The absolute path of this program, which the scheduled job runs.
    pub executable: Option<PathBuf>,
    /// The program tsc asks for the types of a repo.
    pub mapper: PathBuf,
    pub hand_over: Box<HandOver>,
    /// The user launchd runs the agents for.
    pub uid: u32,
    /// Has a file for each user whose systemd starts at boot rather than at login.
    pub linger: Option<PathBuf>,
    pub make_http: Box<dyn Fn(&Environment) -> Http>,
    /// The download of each tool that this system has one of.
    pub download: Box<dyn Fn(Tool) -> Option<Asset>>,
    /// Ends the programs that run and stops the command before its next step.
    pub interrupt: Interrupt,
    pub(crate) http: OnceCell<Http>,
}

impl Machine {
    pub fn of_this_process() -> Self {
        let environment = Environment::current();
        let interrupt = Interrupt::default();
        let is_terminal = io::stdin().is_terminal() && has_window();
        let terminal = || Box::new(Console::new(interrupt.clone())) as Box<dyn Person>;
        Self {
            version: version(),
            home: std::env::home_dir().unwrap_or_default(),
            folder: std::env::current_dir().ok(),
            hostname: gethostname::gethostname().to_string_lossy().into_owned(),
            input: Box::new(io::stdin()),
            streams: Streams {
                out: Arc::new(Mutex::new(io::stdout())),
                err: Arc::new(Mutex::new(io::stderr())),
                are_own: true,
            },
            terminal: is_terminal.then(terminal),
            has_color: io::stdout().is_terminal(),
            now: Arc::new(|| Moment::new(SystemTime::now())),
            programs: Some(Box::new(|home, environment, interrupt| {
                Box::new(SystemPrograms::new(home.into(), environment.clone(), interrupt.clone()))
            })),
            executable: executable(),
            mapper: std::env::current_exe().unwrap_or_default(),
            hand_over: Box::new(run_release),
            uid: uid(),
            linger: Some("/var/lib/systemd/linger".into()),
            make_http: Box::new(Http::new),
            download: Box::new(|tool| tool.download_for(&platform())),
            interrupt,
            http: OnceCell::new(),
            environment,
        }
    }

    pub(crate) fn http(&self) -> &Http {
        self.http.get_or_init(|| (self.make_http)(&self.environment))
    }

    /// A variable that holds a text.
    pub(crate) fn variable(&self, name: &str) -> Option<String> {
        self.environment.get(name)?.into_string().ok().filter(|value| !value.is_empty())
    }

    /// Where a program that a command starts writes. With `--json` standard output is the document's.
    pub(crate) fn writers(&self, is_json: bool) -> Writers {
        let Streams { out, err, are_own } = &self.streams;
        match (is_json, are_own) {
            (true, true) => Writers::OwnStderr,
            (true, false) => Writers::To { out: err.clone(), err: err.clone() },
            (false, true) => Writers::Own,
            (false, false) => Writers::To { out: out.clone(), err: err.clone() },
        }
    }
}

/// The running program, with links resolved.
fn executable() -> Option<PathBuf> {
    let path = std::env::current_exe().ok()?;
    Some(resolve(&path).unwrap_or(path))
}

/// Runs another release with the streams and the whole environment of this process, the token of
/// 1Password that a scheduled job has included.
fn run_release(binary: &Path, args: &[OsString]) -> io::Result<u8> {
    let status = std::process::Command::new(binary).args(args).status()?;
    let code = status.code().and_then(|code| u8::try_from(code).ok());
    Ok(if status.success() { 0 } else { code.unwrap_or(1) })
}

#[cfg(unix)]
fn uid() -> u32 {
    rustix::process::getuid().as_raw()
}

#[cfg(not(unix))]
fn uid() -> u32 {
    0
}

/// The release that was built, with the commit and the day, or `dev`.
fn version() -> String {
    let release = option_env!("AQT_RIG_VERSION").unwrap_or("dev");
    let commit = option_env!("AQT_RIG_COMMIT").map(|commit| format!("commit {commit}"));
    let built = option_env!("AQT_RIG_DATE").map(|date| format!("built {date}"));
    let details: Vec<_> = commit.into_iter().chain(built).collect();
    if details.is_empty() { release.into() } else { format!("{release} ({})", details.join(", ")) }
}

#[cfg(all(test, unix))]
mod tests {
    use super::*;

    #[test]
    fn another_release_ends_this_one_with_its_exit_code() {
        let shell = |script: &str| run_release(Path::new("/bin/sh"), &["-c".into(), script.into()]);
        assert_eq!(shell("exit 0").unwrap(), 0);
        assert_eq!(shell("exit 3").unwrap(), 3);
        assert_eq!(shell("kill -9 $$").unwrap(), 1);
        assert!(run_release(Path::new("/no/such/aqt-rig"), &[]).is_err());
    }
}
