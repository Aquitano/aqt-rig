//! What the commands of a machine do, as root, on that machine.

use std::collections::BTreeSet;
use std::fs;
use std::io;
use std::os::unix::fs::{MetadataExt, PermissionsExt};
use std::path::Path;
use std::process::Command;

use rig_config::{ENTRY_FILE, PinCheck, Rig, check_distro, short_hostname};
use rig_host::{
    Done, Event, Failed, Host, Hosts, How, Origin, Run, RunError, Shell, Source, SourceError,
    Store, Waiting,
};
use rig_native::atomic::stage;
use rig_native::if_there;
use rig_native::lock::Lock;
use serde::{Deserialize, Serialize};

use super::{Task, read};
use crate::outcome::{Exit, Failure};
use crate::session::Session;

const PROGRAM: &str = "/usr/local/bin/aqt-rig";
const SIGNERS: &str = "/etc/aqt-rig/allowed_signers";
const STATE: &str = "/var/lib/aqt-rig/host";
/// Everyone on the machine may read it, so it holds no content of a file.
const STATUS: &str = "/var/lib/aqt-rig/host.json";
const PATH: &str = "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin";
const UNITS: &str = "/etc/systemd/system";
const APPLY: &str = "sudo aqt-rig host apply";
const STOPPED: &str = "nothing after it changes until it works; the next check tries again";
const TIMER: &str = "aqt-rig-host.timer";

/// Exit code 3 says that something waits for a person. A stop lets the change at work end.
const SERVICE_TEXT: &str = "[Unit]
Description=Bring this machine in step with its config repo
Wants=network-online.target
After=network-online.target

[Service]
Type=oneshot
ExecStart=/usr/local/bin/aqt-rig host sync
SuccessExitStatus=3
KillMode=mixed
TimeoutStopSec=5min
";
const TIMER_TEXT: &str = "[Unit]
Description=Bring this machine in step with its config repo every hour

[Timer]
OnCalendar=hourly
RandomizedDelaySec=10min
Persistent=true

[Install]
WantedBy=timers.target
";

/// How the machine stood after its last run.
#[derive(Debug, Default, Serialize, Deserialize)]
pub struct Standing {
    schema_version: u32,
    machine: String,
    commit: String,
    subject: String,
    /// The start of the last run, in UTC.
    checked_at: String,
    problems: Vec<Trouble>,
    waiting: Vec<WaitingModule>,
    failed: Vec<FailedModule>,
    /// The command that applies what waits, or nothing.
    remedy: String,
}

#[derive(Clone, Debug, Serialize, Deserialize)]
struct Trouble {
    code: String,
    message: String,
}

#[derive(Clone, Debug, Serialize, Deserialize)]
struct WaitingModule {
    module: String,
    changes: Vec<String>,
}

#[derive(Clone, Debug, Serialize, Deserialize)]
struct FailedModule {
    module: String,
    why: String,
}

impl From<Waiting> for WaitingModule {
    fn from(Waiting { module, changes }: Waiting) -> Self {
        Self { module, changes }
    }
}

impl From<Failed> for FailedModule {
    fn from(Failed { module, why }: Failed) -> Self {
        Self { module, why: plain(&why) }
    }
}

/// Text without what a terminal would act on. A commit that nobody signed, or a file of the user, could
/// otherwise write to the terminal of root.
fn plain(text: &str) -> String {
    let shown = |char: char| match char {
        '\n' | '\t' => char.to_string(),
        '\u{202a}'..='\u{202e}' | '\u{2066}'..='\u{2069}' => char.escape_unicode().to_string(),
        _ if char.is_control() => char.escape_unicode().to_string(),
        _ => char.to_string(),
    };
    text.chars().map(shown).collect()
}

impl Standing {
    fn trouble(&mut self, code: &str, message: impl ToString) {
        self.problems.push(Trouble { code: code.into(), message: plain(&message.to_string()) });
    }

    fn exit(&self) -> Exit {
        let is = |code: &str| self.problems.iter().any(|problem| problem.code == code);
        if !self.failed.is_empty() || is("config-invalid") {
            Exit::Failed
        } else if !self.waiting.is_empty() || self.problems.iter().any(|one| one.code != "offline")
        {
            Exit::NeedsYou
        } else {
            Exit::Done
        }
    }

    fn advice(&self) -> String {
        let does = if self.remedy == APPLY {
            "makes the first change and names what still waits"
        } else {
            "applies what waits"
        };
        format!("{} {does}", self.remedy)
    }

    fn lines(&self) -> Vec<String> {
        let Self { commit, subject, checked_at, problems, waiting, failed, remedy, .. } = self;
        let mut lines = vec![format!("{} {subject:?}, checked {checked_at}", short(commit))];
        lines.extend(problems.iter().map(|Trouble { message, .. }| message.clone()));
        lines.extend(
            failed.iter().map(|FailedModule { module, why }| format!("{module} failed: {why}")),
        );
        for WaitingModule { module, changes } in waiting {
            lines.push(format!("{module} waits: {}", changes.join(", ")));
        }
        if !failed.is_empty() {
            lines.push(STOPPED.into());
        }
        if !remedy.is_empty() {
            lines.push(self.advice());
        }
        lines
    }
}

fn short(commit: &str) -> &str {
    commit.get(..8).unwrap_or(commit)
}

/// What the last run on this machine left, or `None` when the machine follows no config.
fn standing() -> Result<Option<Standing>, Failure> {
    let failed = |error: &dyn std::fmt::Display| Failure::new(format!("{STATUS}: {error}"));
    let Some(text) = if_there(fs::read(STATUS)).map_err(|error| failed(&error))? else {
        return Ok(None);
    };
    serde_json::from_slice(&text).map(Some).map_err(|error| failed(&error))
}

/// What `aqt-rig status` says about the machine.
pub fn summary() -> Option<String> {
    Some(standing().ok()??.lines().join("\n"))
}

/// The same for `aqt-rig status --json`.
pub fn json() -> Option<serde_json::Value> {
    serde_json::to_value(standing().ok()??).ok()
}

pub fn run(session: &mut Session<'_>, task: Task) -> Result<Exit, Failure> {
    if let Task::Status = task {
        let Some(standing) = standing()? else {
            return Err(Failure::new(
                "this machine follows no config; aqt-rig host setup starts that",
            ));
        };
        session.screen.info("host", standing.lines().join("\n"));
        return Ok(standing.exit());
    }
    check_root(session)?;
    make_public_folder("/var/lib/aqt-rig")?;
    // The hourly check takes seconds, or minutes when it installs something.
    let interrupt = session.machine.interrupt.clone();
    let lock = Lock::wait_until(&Path::new(STATE).join("lock"), || interrupt.is_raised())?;
    let Some(_lock) = lock else { return Err(Failure::interrupted()) };
    let mut store = Store::open(Path::new(STATE)).map_err(Failure::new)?;
    let how = match task {
        Task::Setup { url, branch, signers } => {
            return setup(session, &mut store, url, branch, signers.as_deref());
        }
        Task::Plan => How::Plan,
        Task::Sync | Task::Status => How::Unattended,
        Task::Apply(modules) if modules.is_empty() => How::ByHand,
        Task::Apply(modules) => How::Only(modules.into_iter().collect()),
    };
    follow(session, &mut store, how)
}

/// Programs that root starts read the home folder, so it may not be one that another user writes to.
fn check_root(session: &Session<'_>) -> Result<(), Failure> {
    if !rustix::process::geteuid().is_root() {
        return Err(Failure::usage("it works on the whole machine, so run it with sudo"));
    }
    let home = &session.machine.home;
    match fs::metadata(home) {
        Ok(found) if found.uid() == 0 => Ok(()),
        Ok(_) | Err(_) => Err(Failure::usage(format!(
            "$HOME is {}, which is not root's; run it with sudo -H",
            home.display()
        ))),
    }
}

/// Whether the machine takes in only signed commits. A file that is there and cannot be read stops the
/// run, as does a link that leads nowhere.
fn has_signers() -> Result<bool, Failure> {
    if_there(fs::symlink_metadata(SIGNERS))
        .and_then(|found| found.map(|_| fs::read(SIGNERS)).transpose())
        .map(|found| found.is_some())
        .map_err(|error| Failure::new(format!("{SIGNERS}: {error}")))
}

fn make_public_folder(path: &str) -> Result<(), Failure> {
    fs::create_dir_all(path)
        .and_then(|()| fs::set_permissions(path, fs::Permissions::from_mode(0o755)))
        .map_err(|error| Failure::new(format!("{path}: {error}")))
}

fn install(path: &str, data: &[u8], mode: u32) -> Result<(), Failure> {
    let path = Path::new(path);
    let write = || -> io::Result<()> { Ok(stage(path, data, mode)?.persist(path)?) };
    write().map_err(|error| Failure::new(format!("write {}: {error}", path.display())))
}

fn systemctl(args: &[&str]) -> Result<(), Failure> {
    let status = Command::new("systemctl").args(args).status();
    match status {
        Ok(status) if status.success() => Ok(()),
        Ok(status) => Err(Failure::new(format!("systemctl {}: {status}", args.join(" ")))),
        Err(error) => Err(Failure::new(format!("systemctl: {error}"))),
    }
}

fn setup(
    session: &mut Session<'_>,
    store: &mut Store,
    url: Option<String>,
    branch: Option<String>,
    signers: Option<&Path>,
) -> Result<Exit, Failure> {
    for program in ["/usr/bin/apt-get", "/usr/bin/git", "/run/systemd/system"] {
        if !Path::new(program).exists() {
            return Err(Failure::new(format!(
                "{program} is missing; a machine needs Ubuntu or Debian with systemd and git"
            )));
        }
    }
    let origin = match (url, &store.state.origin) {
        (Some(url), old) => {
            let old = old.as_ref().map(|old| old.branch.clone());
            Origin { url, branch: branch.or(old).unwrap_or_else(|| "main".into()) }
        }
        (None, Some(old)) => {
            Origin { url: old.url.clone(), branch: branch.unwrap_or_else(|| old.branch.clone()) }
        }
        (None, None) => return Err(Failure::operands("the first setup takes the URL of the repo")),
    };
    make_public_folder("/etc/aqt-rig")?;
    if let Some(signers) = signers {
        let keys = fs::read(signers)
            .map_err(|error| Failure::new(format!("{}: {error}", signers.display())))?;
        install(SIGNERS, &keys, 0o644)?;
    }
    store.state.origin = Some(origin);
    store.save().map_err(Failure::new)?;
    let program = session.machine.executable.clone().unwrap_or_default();
    if program != Path::new(PROGRAM) {
        let data = fs::read(&program)
            .map_err(|error| Failure::new(format!("{}: {error}", program.display())))?;
        install(PROGRAM, &data, 0o755)?;
    }
    install(&format!("{UNITS}/aqt-rig-host.service"), SERVICE_TEXT.as_bytes(), 0o644)?;
    install(&format!("{UNITS}/{TIMER}"), TIMER_TEXT.as_bytes(), 0o644)?;
    // A first config that does not work is an error of this command, and not one of the timer later.
    let exit = follow(session, store, How::Unattended)?;
    if store.state.commit.is_none() {
        return Ok(exit);
    }
    systemctl(&["daemon-reload"])?;
    systemctl(&["enable", "--now", TIMER])?;
    let what = if has_signers()? { "signed commits" } else { "every commit" };
    session.screen.ok("host", format!("{TIMER} checks every hour and takes in {what}"));
    if !store.state.is_adopted {
        session.screen.info("host", "sudo aqt-rig host plan shows the differences, and sudo aqt-rig host apply makes the first change");
    }
    Ok(Exit::Done)
}

/// The config of one commit, for this machine.
struct Config {
    host: Host,
    files: BTreeSet<String>,
}

/// Why the machine does not follow a commit.
struct Refused {
    code: &'static str,
    why: String,
}

fn load(session: &Session<'_>, source: &Source<'_>, commit: &str) -> Result<Config, Refused> {
    let invalid = |why: String| Refused { code: "config-invalid", why };
    source
        .check_out(commit)
        .map_err(|error| Refused { code: "checkout-failed", why: error.to_string() })?;
    let (rig, problems) = Rig::load(&source.checkout);
    if !problems.is_empty() {
        return Err(invalid(problems.to_string()));
    }
    if let Some(why) = PinCheck::new(rig.pin, session.release()).why_held() {
        let why = format!("{why}; run sudo <the new aqt-rig> host setup to install it");
        return Err(Refused { code: "rig-version", why });
    }
    let Hosts { mut machines, files } = read(session, &source.checkout)
        .map_err(|error| invalid(error.message.unwrap_or_default()))?;
    let name = &short_hostname();
    let all = machines.keys().cloned().collect::<Vec<_>>().join(", ");
    let host = machines.remove(name);
    let host = host
        .ok_or_else(|| invalid(format!("{ENTRY_FILE} has no {name} under hosts; it has {all}")))?;
    check_distro(&host.distro).map_err(|why| invalid(format!("{name} is for {why}")))?;
    Ok(Config { host, files })
}

fn follow(session: &mut Session<'_>, store: &mut Store, how: How) -> Result<Exit, Failure> {
    let Some(origin) = store.state.origin.clone() else {
        return Err(Failure::new("this machine follows no config; aqt-rig host setup starts that"));
    };
    let signers = has_signers()?.then_some(Path::new(SIGNERS));
    let source = Source { checkout: store.checkout(), origin: &origin, signers };
    let is_plan = matches!(how, How::Plan);
    let mut standing = Standing {
        schema_version: 1,
        machine: session.machine.hostname.clone(),
        checked_at: session.now().in_utc().to_the_second().to_string(),
        ..Standing::default()
    };
    if matches!(how, How::Unattended) {
        match source.fetch() {
            Ok(()) => {}
            Err(error @ SourceError::Fetch { .. }) => standing.trouble("offline", error),
            Err(error) => standing.trouble("fetch-failed", error),
        }
    }
    session.go_on()?;
    let config = choose(session, store, &source, &mut standing)?;
    let Some(Config { host, files }) = config else {
        report(session, &mut standing, is_plan)?;
        return Ok(Exit::Failed);
    };
    let commit = store.state.commit.clone().unwrap_or_default();
    if standing.problems.iter().all(|problem| problem.code == "offline") {
        match source.unsigned(&commit, &files) {
            Ok(None) => {}
            Ok(Some(unsigned)) => standing.trouble(
                "unsigned",
                format!(
                    "{} {:?} changes {}, and no key in {SIGNERS} signed it or a commit after it, so this machine stays as it is; sign a commit on top of it and push",
                    short(&unsigned.commit),
                    unsigned.subject,
                    unsigned.files.join(", ")
                ),
            ),
            Err(error) => standing.trouble("fetch-failed", error),
        }
    }
    standing.subject = plain(&source.subject(&commit).unwrap_or_default());
    standing.commit = commit;
    let is_partial = matches!(how, How::Only(_));
    let done = bring(session, store, &host, how, true)?;
    let Done { changed, waiting, failed } = if is_partial {
        // The rest of the machine may still wait, which the status would forget otherwise.
        let mut rest = bring(session, store, &host, How::Plan, false)?;
        rest.failed.retain(|other| done.failed.iter().all(|own| own.module != other.module));
        rest.failed.splice(..0, done.failed);
        rest
    } else {
        done
    };
    standing.waiting = waiting.into_iter().map(Into::into).collect();
    standing.failed = failed.into_iter().map(Into::into).collect();
    standing.remedy = remedy(&standing.waiting, store.state.is_adopted);
    if is_plan {
        let differences: usize = standing.waiting.iter().map(|waiting| waiting.changes.len()).sum();
        for problem in &standing.problems {
            session.screen.warn("host", &problem.message);
        }
        let text = match differences {
            0 => "no differences".to_owned(),
            1 => "1 difference".to_owned(),
            n => format!("{n} differences"),
        };
        session.screen.ok("host", text);
        return Ok(if standing.failed.is_empty() { Exit::Done } else { Exit::Failed });
    }
    if changed == 0 && standing.waiting.is_empty() && standing.failed.is_empty() {
        session.screen.ok("host", "no differences");
    }
    report(session, &mut standing, false)?;
    Ok(standing.exit())
}

/// The newest config this machine may follow, or else the one it follows.
fn choose(
    session: &Session<'_>,
    store: &mut Store,
    source: &Source<'_>,
    standing: &mut Standing,
) -> Result<Option<Config>, Failure> {
    let followed = store.state.commit.clone();
    let newest = match source.choose(followed.as_deref()) {
        Ok(newest) => newest,
        Err(error) => {
            standing.trouble("update-refused", error);
            followed.clone()
        }
    };
    let Some(newest) = newest else {
        if standing.problems.is_empty() {
            let Origin { branch, .. } = source.origin;
            standing.trouble(
                "unsigned",
                format!("no commit of {branch} is signed by a key in {SIGNERS}"),
            );
        }
        return Ok(None);
    };
    let refused = match load(session, source, &newest) {
        Ok(config) => {
            if followed.as_ref() != Some(&newest) {
                store.state.commit = Some(newest);
                store.save().map_err(Failure::new)?;
            }
            return Ok(Some(config));
        }
        Err(refused) => refused,
    };
    session.go_on()?;
    standing.trouble(refused.code, format!("{}: {}", short(&newest), refused.why));
    match followed.filter(|followed| *followed != newest) {
        Some(followed) => Ok(load(session, source, &followed).ok()),
        None => Ok(None),
    }
}

fn bring(
    session: &mut Session<'_>,
    store: &mut Store,
    host: &Host,
    how: How,
    is_told: bool,
) -> Result<Done, Failure> {
    let shell = Shell::new(PATH.into(), host.user.clone(), Path::new(STATE).join("work.lock"));
    let is_plan = matches!(how, How::Plan);
    let interrupt = session.machine.interrupt.clone();
    let screen = &mut session.screen;
    let mut say = |event: Event<'_>| match event {
        _ if !is_told => {}
        Event::Changes { module, change, .. } => screen.ok(module, change),
        Event::Waits { module, change, detail } if is_plan => {
            let gap = if detail.is_empty() { "" } else { "\n" };
            screen.info(module, plain(&format!("{change}{gap}{}", detail.trim_end())));
        }
        Event::Waits { module, change, .. } => screen.warn(module, format!("waits: {change}")),
        Event::Failed { module, why } => screen.fail(module, plain(why)),
        Event::Notes { module, note } => screen.info(module, note),
    };
    let run =
        Run { shell: &shell, store, how, say: &mut say, is_stopped: &|| interrupt.is_raised() };
    run.go(host).map_err(|error| match error {
        RunError::NoModule { .. } => Failure::usage(error),
        RunError::Interrupted
        | RunError::Store(_)
        | RunError::Busy(_)
        | RunError::OtherUser { .. } => Failure::new(error),
    })
}

/// The first `host apply` names no module, since that is what turns the machine loose.
fn remedy(waiting: &[WaitingModule], is_adopted: bool) -> String {
    let names = waiting.iter().filter(|_| is_adopted).map(|waiting| waiting.module.as_str());
    match waiting {
        [] => String::new(),
        _ => [APPLY].into_iter().chain(names).collect::<Vec<_>>().join(" "),
    }
}

/// Says what needs a person and writes the status.
fn report(
    session: &mut Session<'_>,
    standing: &mut Standing,
    is_plan: bool,
) -> Result<(), Failure> {
    for problem in &standing.problems {
        session.screen.warn("host", &problem.message);
    }
    if !standing.failed.is_empty() && !is_plan {
        session.screen.info("host", STOPPED);
    }
    if !standing.remedy.is_empty() {
        session.screen.info("host", standing.advice());
    }
    if is_plan {
        return Ok(());
    }
    let text = serde_json::to_vec_pretty(standing).map_err(Failure::new)?;
    install(STATUS, &text, 0o644)
}

#[cfg(test)]
mod tests {
    use super::plain;

    #[test]
    fn what_others_wrote_cannot_steer_the_terminal() {
        assert_eq!(plain("a\tb\nc \u{1b}[2J\r\u{202e}"), "a\tb\nc \\u{1b}[2J\\u{d}\\u{202e}");
    }
}
