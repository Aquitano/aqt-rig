use std::ffi::{OsStr, OsString};
use std::fs::{self, File, OpenOptions};
use std::io;
use std::path::Path;

use rig_apply::Report as ApplyReport;
use rig_config::{Machine as Remembered, Release, Repo, Rig, same_folder};
use rig_native::atomic::make_private_folder;
use rig_native::lock::{Lock, LockError};
use rig_native::process;
use rig_state::{ApplyResult, Changes, Event, SyncRecord, SyncResult, WantedRelease, load, update};
use rig_status::sync_log;
use rig_sync::{Attendance, Code, Git, Options, Report, State, Stopped, plan, run};
use rig_system::Source;
use rig_tools::Place;
use serde::Serialize;

use crate::applying::{ApplyJson, Decisions};
use crate::checkout::Checkout;
use crate::command::Command;
use crate::outcome::{Answer, Exit, Failure, Json, Outcome};
use crate::screen::Screen;
use crate::session::{Session, run_lock};
use crate::syncing::Syncing;

/// A longer log starts over, and the old one stays beside it.
const LONGEST_LOG: u64 = 1 << 20;

#[derive(clap::Args)]
pub struct Sync {
    #[arg(long, help = "fetch and say what sync would do; change nothing else")]
    dry_run: bool,
    #[arg(long, help = "do everything except pushing")]
    no_push: bool,
    #[arg(long, hide = true, help = "run as the timer does: also upgrade when an upgrade is due")]
    scheduled: bool,
}

impl Command for Sync {
    const USAGE: &'static str = "sync";
    const ABOUT: &'static str =
        "Commit own skills, take in the remote's changes, push own skills, and apply";
    const EXAMPLES: &'static str = "aqt-rig sync --dry-run";

    fn run(self, _: Vec<OsString>, session: &mut Session<'_>) -> Answer {
        let Self { dry_run, scheduled, .. } = self;
        let source = if scheduled { Source::Scheduled } else { Source::Manual };
        if !dry_run {
            session.afterwards(move |session| session.after_run(&[Event::Sync], source));
        }
        let Checkout { repo, remembered } = session.repo_to_use("sync")?;
        if !dry_run {
            let log = open_log(&sync_log(&session.state())).map_err(Failure::new)?;
            session.log_to(log);
        }
        if let Some(hold) = session.rollback_hold()?
            && same_folder(&hold.repo, &repo.path)
        {
            session.screen.fail(
                "rollback",
                format!(
                    "this machine is held at {}; run `aqt-rig resume` before sync continues",
                    hold.target
                ),
            );
            if !dry_run {
                session.afterwards(move |session| session.after_stop(Event::Sync, source));
            }
            return Ok(Box::new(Held));
        }
        let held = if dry_run {
            None
        } else {
            match Lock::take(&run_lock(&session.state())) {
                Ok(held) => Some(held),
                Err(LockError::Held(_)) => {
                    // The other run does the work and the reporting.
                    session.afterwards(|_| {});
                    let text = "another aqt-rig run is in progress; this sync stops";
                    session.screen.info("sync", text);
                    return Ok(Box::new(Busy));
                }
                Err(error) => return Err(error.into()),
            }
        };
        let path = repo.path.clone();
        let synced = self.sync(session, repo, remembered)?;
        drop(held);
        let is_held_for_pin =
            synced.result.report.reason.as_ref().map(|r| r.code) == Some(Code::RigVersion);
        if let Some(newer) = &synced.newer {
            if dry_run {
                let text = format!(
                    "the timer's sync would install {newer} through mise and go on with it"
                );
                session.screen.info("release", text);
            } else if let Some(binary) =
                session.follow_pin(&path, newer, synced.result.wanted.as_ref())
            {
                return Ok(hand_over(session, &binary, synced));
            }
        }
        if !scheduled && !is_held_for_pin {
            session.follow_release(&path, dry_run);
        }
        if scheduled || dry_run {
            let record = SyncRecord::ended(None, synced.result.clone());
            session.afterwards(move |session| {
                let upgraded = session.upgrade_when_due(&path, &record, dry_run);
                let events: &[_] =
                    if upgraded { &[Event::Sync, Event::Upgrade] } else { &[Event::Sync] };
                if !dry_run {
                    session.after_run(events, source);
                }
            });
        }
        Ok(Box::new(synced))
    }
}

impl Sync {
    /// Syncs once and saves how that ended. The caller holds the run lock, unless it is a dry run.
    fn sync(
        self,
        session: &mut Session<'_>,
        repo: Repo,
        remembered: Remembered,
    ) -> Result<Synced, Failure> {
        let Self { dry_run, no_push, scheduled } = self;
        let at = session.now();
        let folder = session.state();
        let save = |error| Failure::new(format!("save the state: {error}"));
        let mut before = None;
        if dry_run {
            before = load(&folder).ok().and_then(|state| state.sync);
        } else {
            update(&folder, |state| {
                before = state.sync.clone();
                state.sync = Some(SyncRecord::started(state.sync.take(), at));
            })
            .map_err(save)?;
        }
        let root = repo.path.clone();
        let (rig, problems) = Rig::load(&root);
        let keygen = remembered.signers.as_ref().and_then(|_| {
            let variable = |name: &str| session.machine.environment.get(name);
            let path = process::tool_path(&session.home, variable);
            process::find(OsStr::new("ssh-keygen"), &path, variable)
        });
        let git = Git::new(root.clone(), rig.sync.branch.clone(), keygen);
        let signers = remembered.signers.clone();
        let machine = session.machine.hostname.clone();
        let interrupt = session.machine.interrupt.clone();
        let attendance = match (scheduled, session.is_at_terminal()) {
            (true, _) => Attendance::Scheduled,
            (false, true) => Attendance::Terminal,
            (false, false) => Attendance::Unattended,
        };
        let upgrades_itself = remembered.self_upgrade && (scheduled || dry_run);
        let place = session.place(repo);
        let mut host = Syncing::new(session, place, remembered, rig, git.clone(), dry_run);
        host.wanted = before
            .as_ref()
            .and_then(|before| before.wanted_for(&root))
            .map(|release| WantedRelease { release, repo: Some(root.clone()) });
        let options = Options {
            root: &root,
            machine: &machine,
            signers: signers.as_deref(),
            now: at.time(),
            publish: !no_push,
            attendance,
            stop: interrupt.flag(),
        };
        let report = if problems.is_empty() {
            if dry_run { plan(&git, &mut host, &options) } else { run(&git, &mut host, &options) }
        } else {
            let stopped = host.unreadable(&problems.into());
            Report { state: stopped.state, reason: Some(stopped), ..Report::default() }
        };
        if let Some(stopped) = &report.reason {
            tell_stop(&mut host.session.screen, stopped);
        }
        let Syncing { applied, settings, after_share, wanted, place, newer, .. } = host;
        let apply = applied
            .as_ref()
            .filter(|report| report.saved)
            .map(|report| ApplyResult { changes: Changes::default(), ..report.result.clone() });
        let result = SyncResult { at, report, wanted, apply };
        if !dry_run {
            let ended = result.clone();
            update(&folder, |state| state.sync = Some(SyncRecord::ended(state.sync.take(), ended)))
                .map_err(save)?;
        }
        let newer = newer.filter(|_| upgrades_itself);
        Ok(Synced { result, applied, settings, after_share, newer, dry_run, place })
    }
}

/// Lets the release at `binary` run this sync again. That one also runs the extensions and reports.
fn hand_over(session: &mut Session<'_>, binary: &Path, synced: Synced) -> Box<dyn Outcome> {
    // Windows renames no open file, and the other release may move the log aside.
    session.screen.close_log();
    match (session.machine.hand_over)(binary, &session.args) {
        Ok(code) => {
            session.afterwards(|_| {});
            Box::new(HandedOver(code))
        }
        Err(error) => {
            let failure = Failure::new(format!("start {}: {error}", binary.display()));
            Box::new(NotHandedOver { failure, synced })
        }
    }
}

/// Another release ran this sync, printed all of it and ended with this code.
struct HandedOver(u8);

impl Outcome for HandedOver {
    fn tell(&self, _: &mut Screen) {}

    fn json(&self) -> serde_json::Result<Json> {
        Ok(Json::Printed)
    }

    fn end(&self) -> Result<Exit, Failure> {
        Ok(Exit::HandedOver(self.0))
    }
}

/// The release that should have gone on did not start.
struct NotHandedOver {
    failure: Failure,
    synced: Synced,
}

impl Outcome for NotHandedOver {
    fn tell(&self, _: &mut Screen) {}

    fn json(&self) -> serde_json::Result<Json> {
        self.synced.json()
    }

    fn end(&self) -> Result<Exit, Failure> {
        Err(self.failure.clone())
    }
}

/// Says what stopped sync, where no step said it.
fn tell_stop(screen: &mut Screen, stopped: &Stopped) {
    let Stopped { code, message, files, .. } = stopped;
    let files = files.iter().map(ToString::to_string).collect::<Vec<_>>().join(", ");
    match code {
        Code::FetchFailed => screen.warn("fetch", format!("failed, offline: {message}")),
        Code::Conflict => screen.fail("conflict", files),
        Code::UpdateRefused if files.is_empty() => screen.fail("blocked", message),
        Code::UpdateRefused => {
            let text = format!("an incoming update would meet local changes in {files}");
            screen.fail("blocked", text);
        }
        Code::NotOnBranch
        | Code::DetachedHead
        | Code::NoUpstream
        | Code::OperationInProgress
        | Code::RigVersion
        | Code::PushFailed
        | Code::ConfigInvalid
        | Code::ProfileUnknown
        | Code::Unfinished
        | Code::Unexpected => {}
    }
}

fn open_log(path: &Path) -> io::Result<File> {
    if let Some(folder) = path.parent() {
        make_private_folder(folder)?;
    }
    if fs::metadata(path).is_ok_and(|found| found.len() > LONGEST_LOG) {
        fs::rename(path, path.with_added_extension("1"))?;
    }
    let mut options = OpenOptions::new();
    options.create(true).append(true);
    #[cfg(unix)]
    std::os::unix::fs::OpenOptionsExt::mode(&mut options, 0o600);
    options.open(path)
}

/// Another run is at work.
struct Busy;

impl Outcome for Busy {
    fn tell(&self, _: &mut Screen) {}
}

/// A durable local rollback owns this home until the owner resumes the branch.
struct Held;

impl Outcome for Held {
    fn tell(&self, _: &mut Screen) {}

    fn end(&self) -> Result<Exit, Failure> {
        Ok(Exit::NeedsYou)
    }
}

/// A sync that ran.
struct Synced {
    result: SyncResult,
    applied: Option<ApplyReport>,
    settings: Option<ApplyReport>,
    after_share: Option<ApplyReport>,
    /// The release to install first, on a machine that upgrades itself.
    newer: Option<Release>,
    dry_run: bool,
    place: Place,
}

impl Synced {
    fn apply_json<'a>(&self, report: &'a ApplyReport) -> ApplyJson<'a> {
        let (result, place) = (&report.result, &self.place);
        let decisions = Decisions::of(report, self.dry_run);
        let (repo, home) = (&place.repo.path, &place.home);
        ApplyJson::new(decisions, Some(result), &result.waiting, repo, home)
    }

    /// How the run ended, for its last line and its exit code.
    fn ended(&self) -> Ended<'_> {
        let Report { state, reason, local_only, .. } = &self.result.report;
        let why = || reason.as_ref().map(|r| format!(": {}", r.message)).unwrap_or_default();
        match state {
            State::Conflict => return Ended::Stopped(format!("conflict{}", why())),
            State::Blocked => return Ended::Stopped(format!("blocked{}", why())),
            State::PushFailed => return Ended::Failed(format!("push-failed{}", why())),
            State::Error => return Ended::Failed(format!("error{}", why())),
            State::Offline => return Ended::Offline,
            State::Ok => {}
        }
        if let Some(failed) = self.result.apply.as_ref().map(|apply| &apply.failed)
            && !failed.is_empty()
        {
            return Ended::Failed(format!("apply failed: {}", failed.join(", ")));
        }
        for report in [&self.settings, &self.after_share].into_iter().flatten() {
            let failed = &report.result.failed;
            if !failed.is_empty() {
                return Ended::Failed(format!("the settings check failed: {}", failed.join(", ")));
            }
        }
        Ended::Well(match (self.dry_run, local_only) {
            (true, true) => "dry run; nothing changed",
            (true, false) => "dry run; fetched, nothing else changed",
            (false, _) => "ok",
        })
    }
}

enum Ended<'a> {
    /// Someone has to act before sync goes on.
    Stopped(String),
    Failed(String),
    Offline,
    Well(&'a str),
}

impl Outcome for Synced {
    fn tell(&self, screen: &mut Screen) {
        match self.ended() {
            Ended::Stopped(why) => {
                screen.fail("stopped", format!("{why}; sync needs you before it continues"));
            }
            Ended::Failed(why) => screen.fail("failed", why),
            Ended::Offline => screen.warn("done", "offline, the next sync tries again"),
            Ended::Well(text) => screen.ok("done", text),
        }
    }

    fn json(&self) -> serde_json::Result<Json> {
        #[derive(Serialize)]
        struct Whole<'a> {
            sync: rig_status::Sync,
            dry_run: bool,
            #[serde(skip_serializing_if = "Option::is_none")]
            apply: Option<ApplyJson<'a>>,
            #[serde(skip_serializing_if = "Option::is_none")]
            settings: Option<ApplyJson<'a>>,
        }
        let Place { home, repo, .. } = &self.place;
        let saved = load(&rig_native::records::StateFolder::of(home)).ok();
        let saved = saved.and_then(|state| state.sync).filter(|_| !self.dry_run);
        let only_this = saved.is_none();
        let record = saved.unwrap_or_else(|| SyncRecord::ended(None, self.result.clone()));
        let (rig, problems) = Rig::load(&repo.path);
        let rig = if problems.is_empty() { rig } else { Rig::default() };
        let mut sync = rig_status::Sync::new(Some(&record), rig.sync.every, &repo.path);
        if only_this {
            // A run that saved nothing has no history.
            sync.last_ok_at = None;
            sync.first_attempt_at = None;
            sync.push_failing_since = None;
            sync.held_since = None;
        }
        let apply = self.applied.as_ref().filter(|report| report.saved);
        Json::result(&Whole {
            sync,
            dry_run: self.dry_run,
            apply: apply.map(|report| self.apply_json(report)),
            settings: self.settings.as_ref().map(|report| self.apply_json(report)),
        })
    }

    fn end(&self) -> Result<Exit, Failure> {
        Ok(match self.ended() {
            Ended::Stopped(_) => Exit::NeedsYou,
            Ended::Failed(_) => Exit::Failed,
            Ended::Offline | Ended::Well(_) => Exit::Done,
        })
    }
}
