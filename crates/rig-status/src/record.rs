//! The parts of a status that come from what earlier runs wrote down.

use std::path::{Path, PathBuf};
use std::time::Duration;

use rig_config::{Pin, PinCheck, Release};
use rig_native::links::{canonical, clean, display, same_path};
use rig_native::records::StateFolder;
use rig_state::{
    ApplyResult, Changes, Extensions as Installed, Moment, Remembered, SyncRecord, SyncResult,
    UpgradeOutcome, UpgradeResult,
};
use rig_sync::{Code, Report, State};

use crate::document::{
    Apply, ApplyState, Commit, Extensions, Reason, Sync, SyncState, Upgrade, UpgradeState,
};

const LATER: &str = "a later aqt-rig release wrote down how it ended, in words this release cannot read; the next run replaces them";

/// How the running aqt-rig, whose `--version` prints `version`, stands to the release it has to run
/// for `repo`: the one the last sync of it held for while it holds, else the one rig.yaml pins.
pub fn pin_check(
    sync: Option<&SyncRecord>,
    repo: &Path,
    pin: Option<&Pin>,
    version: &str,
) -> PinCheck {
    let wanted = sync.and_then(|sync| sync.wanted_for(repo)).filter(|wanted| !wanted.is_empty());
    let wanted = wanted.map(|text| Pin::parse(&text).unwrap_or(Pin::Unreadable(text)));
    PinCheck::new(wanted.or_else(|| pin.cloned()), Release::of_version_line(version))
}

/// Whether the release the last sync held for, or the one the checkout pins, is not this aqt-rig.
pub fn held_back(sync: Option<&SyncRecord>, repo: &Path, pin: Option<&Pin>, version: &str) -> bool {
    pin_check(sync, repo, pin, version).holds() || pin_check(None, repo, pin, version).holds()
}

/// Where sync writes its log.
pub fn sync_log(state: &StateFolder) -> PathBuf {
    state.path().join("sync.log")
}

fn unless_never(at: Moment) -> Option<Moment> {
    (!at.is_never()).then_some(at)
}

fn in_checkout(repo: &Path, path: &str) -> PathBuf {
    clean(&repo.join(path))
}

impl Sync {
    /// The last sync of record, with its paths in `repo`.
    pub fn new(record: Option<&SyncRecord>, every: Duration, repo: &Path) -> Self {
        let mut sync = Self {
            state: SyncState::Never,
            last_attempt_at: None,
            last_ok_at: record.and_then(|record| record.last_ok_at),
            first_attempt_at: record.and_then(|record| unless_never(record.first_attempt_at)),
            push_failing_since: record.and_then(|record| record.push_failing_since),
            held_since: record.and_then(|record| record.held_since),
            interval_seconds: every.as_secs(),
            reason: None,
            committed: Vec::new(),
            pushed: 0,
            held: 0,
            shared: Vec::new(),
            hint: None,
        };
        match record.map(|record| &record.last) {
            None => {}
            Some(Remembered::Later(_)) => {
                sync.state = SyncState::Ended(State::Error);
                let message = LATER.into();
                sync.reason = Some(Reason { code: Code::Unexpected, message, files: Vec::new() });
                sync.hint = Some(UNEXPECTED);
            }
            Some(Remembered::Read(SyncResult { at, report, .. })) => sync.read(*at, report, repo),
        }
        sync
    }

    fn read(&mut self, at: Moment, report: &Report, repo: &Path) {
        self.state = SyncState::Ended(report.state);
        self.last_attempt_at = unless_never(at);
        self.reason = report.reason.as_ref().map(|reason| Reason {
            code: reason.code,
            message: reason.message.clone(),
            files: reason.files.iter().map(|file| clean(&file.local(repo))).collect(),
        });
        let committed = report.committed.iter().cloned();
        self.committed = committed
            .map(|commit| Commit { skill: commit.skill, file: commit.file, hash: commit.hash })
            .collect();
        self.pushed = report.pushed;
        self.held = report.held;
        self.shared.clone_from(&report.settings);
        self.hint = hint(report);
    }

    /// Whether the last sync stopped for the release that the repo pins.
    pub(crate) fn held_for_pin(&self) -> bool {
        self.reason.as_ref().is_some_and(|reason| reason.code == Code::RigVersion)
    }
}

const UNEXPECTED: &str = "sync stopped on something it did not expect; the next sync tries again";

fn hint(report: &Report) -> Option<&'static str> {
    let code = report.reason.as_ref().map(|reason| reason.code);
    match report.state {
        State::Conflict => Some(
            "this machine and the remote changed the same files; merge them with git, then the next sync continues",
        ),
        State::Blocked if code == Some(Code::RigVersion) => Some(
            "sync took in nothing and applied nothing, and its commits stay local; install the release the repo pins and start a sync by hand, which continues and can move the timer to it; if status still says the timer is outdated, turn it on again",
        ),
        State::Blocked => {
            Some("sync changed nothing; fix what the reason names, then the next sync continues")
        }
        State::Offline => Some("the remote could not be reached; the next sync tries again"),
        State::PushFailed => Some("the commits stay local; the next sync tries the push again"),
        State::Error => Some(match code {
            Some(Code::ConfigInvalid) => {
                "the config does not load, so nothing was applied; aqt-rig validate lists the problems"
            }
            Some(Code::ProfileUnknown) => {
                "the profile this machine should use does not exist; fix machines.yaml or machine.yaml, or add the profile"
            }
            Some(
                Code::NotOnBranch
                | Code::DetachedHead
                | Code::NoUpstream
                | Code::OperationInProgress
                | Code::FetchFailed
                | Code::Conflict
                | Code::UpdateRefused
                | Code::RigVersion
                | Code::PushFailed
                | Code::Unfinished
                | Code::Unexpected,
            )
            | None => UNEXPECTED,
        }),
        State::Ok => (report.held > 0).then_some(
            "some commits change files outside own skills; sync never pushes those, push them yourself",
        ),
    }
}

impl Apply {
    /// The apply last saved, with its paths in `repo` and the folders of skills as people name them.
    pub fn new(last: Option<&Remembered<ApplyResult>>, repo: &Path, home: &Path) -> Self {
        let empty = |state, error| Self {
            state,
            started_at: None,
            at: None,
            unattended: false,
            head: None,
            failed: Vec::new(),
            held_back: Vec::new(),
            held_back_since: None,
            in_the_way: Vec::new(),
            undo_waiting: Vec::new(),
            error,
            changes: Changes::default(),
        };
        let last = match last {
            None => return empty(ApplyState::Never, None),
            Some(Remembered::Later(_)) => return empty(ApplyState::Error, Some(LATER.into())),
            Some(Remembered::Read(last)) => last.clone(),
        };
        let state = if last.error.is_some() {
            ApplyState::Error
        } else if !last.failed.is_empty() {
            ApplyState::Failed
        } else if !last.held_back.is_empty() {
            ApplyState::HeldBack
        } else {
            ApplyState::Ok
        };
        let is_here = |of: &PathBuf| canonical(repo).is_ok_and(|repo| same_path(of, &repo));
        let mut changes =
            if last.repo.as_ref().is_some_and(is_here) { last.changes } else { Changes::default() };
        for change in &mut changes.skills {
            // Before schema version 7 this was the name of the agent, such as claude.
            let is_agent = |name: &String| !name.is_empty() && !name.starts_with("~/");
            if change.agent.as_ref().is_some_and(is_agent)
                && let Some(folder) = change.path.parent()
            {
                change.agent = Some(display(folder, home));
            }
        }
        Self {
            state,
            started_at: last.started_at,
            at: unless_never(last.at),
            unattended: last.unattended,
            head: last.head,
            failed: last.failed,
            held_back: last.held_back.iter().map(|path| in_checkout(repo, path)).collect(),
            held_back_since: last.held_back_since,
            in_the_way: last.in_the_way,
            undo_waiting: last.undo_waiting,
            error: last.error,
            changes,
        }
    }
}

impl Upgrade {
    /// The last upgrade. `scheduled` says whether the timer's sync runs them.
    pub fn new(last: Option<&Remembered<UpgradeResult>>, scheduled: bool) -> Self {
        let never = |error| Self {
            state: UpgradeState::Never,
            at: None,
            failed: Vec::new(),
            managers: Vec::new(),
            error,
            scheduled,
        };
        let run = match last {
            None => return never(None),
            Some(Remembered::Later(_)) => return never(Some(LATER.into())),
            Some(Remembered::Read(run)) => run,
        };
        let failed: Vec<_> = run
            .managers
            .iter()
            .filter(|run| run.outcome == UpgradeOutcome::Failed)
            .map(|run| run.manager)
            .collect();
        let state = if failed.is_empty() { UpgradeState::Ok } else { UpgradeState::Failed };
        let managers = run.managers.clone();
        Self { state, at: unless_never(run.at), failed, managers, error: None, scheduled }
    }
}

impl Extensions {
    pub(crate) fn new(installed: Option<&Installed>, off: bool) -> Self {
        Self {
            commit: installed.map(|installed| installed.commit.clone()),
            failed: installed.map(|installed| installed.failed.clone()).unwrap_or_default(),
            off,
        }
    }
}
