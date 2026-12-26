use std::time::Duration;

use rig_state::{ExtensionFailure, Moment, Remembered};
use rig_sync::{State, list};
use serde::Serialize;

use crate::document::{
    ApplyState, Difference, Facts, Files, NotLinkedWhy, Skills, Sync, SyncState, TimerState,
    UpgradeState,
};

/// aqt-rig's own verdict on a machine, so that a hub need not work one out.
#[derive(Clone, Debug, PartialEq, Eq, Serialize)]
pub struct Health {
    pub verdict: Verdict,
    /// Worst first, then in the order of the codes.
    pub findings: Vec<Finding>,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize)]
#[serde(rename_all = "lowercase")]
pub enum Verdict {
    Ok,
    Attention,
    Failing,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize)]
#[serde(rename_all = "lowercase")]
pub enum Severity {
    Attention,
    Failing,
}

/// One thing that needs a person. A code never changes its meaning, and a message may.
#[derive(Clone, Debug, PartialEq, Eq, Serialize)]
pub struct Finding {
    pub severity: Severity,
    pub code: Code,
    pub message: String,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize)]
#[serde(rename_all = "kebab-case")]
pub enum Code {
    SyncStopped,
    RigVersionHeld,
    ApplyFailed,
    RepoUnreadable,
    SkillsUnreadable,
    FileFailing,
    PushFailing,
    PushHeld,
    ApplyHeld,
    SyncOverdue,
    InTheWay,
    UndoWaiting,
    WaitingForValues,
    FilesUnchecked,
    TimerOff,
    TimerOutdated,
    TimerUnknown,
    LingerOff,
    ExtensionFailed,
    UpgradeFailed,
    ReportFailed,
}

impl Code {
    /// Worst first.
    const ALL: [Self; 21] = [
        Self::SyncStopped,
        Self::RigVersionHeld,
        Self::ApplyFailed,
        Self::RepoUnreadable,
        Self::SkillsUnreadable,
        Self::FileFailing,
        Self::PushFailing,
        Self::PushHeld,
        Self::ApplyHeld,
        Self::SyncOverdue,
        Self::InTheWay,
        Self::UndoWaiting,
        Self::WaitingForValues,
        Self::FilesUnchecked,
        Self::TimerOff,
        Self::TimerOutdated,
        Self::TimerUnknown,
        Self::LingerOff,
        Self::ExtensionFailed,
        Self::UpgradeFailed,
        Self::ReportFailed,
    ];

    pub fn severity(self) -> Severity {
        match self {
            Self::SyncStopped
            | Self::RigVersionHeld
            | Self::ApplyFailed
            | Self::RepoUnreadable
            | Self::SkillsUnreadable
            | Self::FileFailing => Severity::Failing,
            Self::PushFailing
            | Self::PushHeld
            | Self::ApplyHeld
            | Self::SyncOverdue
            | Self::InTheWay
            | Self::UndoWaiting
            | Self::WaitingForValues
            | Self::FilesUnchecked
            | Self::TimerOff
            | Self::TimerOutdated
            | Self::TimerUnknown
            | Self::LingerOff
            | Self::ExtensionFailed
            | Self::UpgradeFailed
            | Self::ReportFailed => Severity::Attention,
        }
    }

    /// What to say about it, or `None` when it does not apply.
    fn message(self, facts: &Facts, now: Moment) -> Option<String> {
        let Facts { sync, apply, timer, .. } = facts;
        let when = |applies: bool, message: &str| applies.then(|| message.to_owned());
        match self {
            Self::SyncStopped => {
                let SyncState::Ended(state) = sync.state else { return None };
                let how = stopped(state).filter(|_| !sync.held_for_pin())?;
                Some(format!("sync stopped, {how}, so this machine takes in nothing new"))
            }
            Self::RigVersionHeld => {
                let mut held = facts.machine.pin.why_held()?;
                if let Some(failed) = &facts.self_upgrade {
                    held.push_str("; the timer's sync could not install ");
                    held.push_str(&format!("{}: {}", failed.release, failed.error));
                }
                Some(held)
            }
            Self::ApplyFailed => match apply.state {
                ApplyState::Failed => Some(format!(
                    "the last apply failed for {}, which apply.failed lists",
                    count(apply.failed.len(), "thing")
                )),
                ApplyState::Error => Some("the last apply stopped before it finished".into()),
                ApplyState::Ok | ApplyState::HeldBack | ApplyState::Never => None,
            },
            Self::RepoUnreadable => when(
                facts.repo.error.is_some() || facts.waiting.0.is_err(),
                "the repo could not be read",
            ),
            Self::SkillsUnreadable => when(facts.skills.0.is_err(), "the skills could not be read"),
            Self::FileFailing => {
                let ways = [Difference::Unreadable, Difference::CannotRender];
                match facts.files.count(&ways) {
                    0 => None,
                    1 => Some(
                        "1 generated file cannot be read or rendered, so apply fails on it".into(),
                    ),
                    n => Some(format!(
                        "{n} generated files cannot be read or rendered, so apply fails on them"
                    )),
                }
            }
            Self::PushFailing => when(
                sync.has_lasted(sync.push_failing_since, now),
                "pushing own skills has failed for three sync intervals",
            ),
            Self::PushHeld => {
                let ahead = facts.repo.distance.ahead;
                (ahead > 0 && sync.has_lasted(sync.held_since, now)).then(|| {
                    let commits = count(ahead, "commit");
                    format!("sync has held {commits} for a person to push for three sync intervals")
                })
            }
            Self::ApplyHeld => when(
                apply.state == ApplyState::HeldBack && sync.has_lasted(apply.held_back_since, now),
                "sync has held back the apply for three sync intervals, so this machine does not follow HEAD",
            ),
            Self::SyncOverdue => when(
                sync.has_lasted(sync.last_ok_at.or(sync.first_attempt_at), now),
                "no sync has succeeded for three sync intervals",
            ),
            Self::InTheWay => when(
                !apply.in_the_way.is_empty()
                    || facts.skills.is_in_the_way()
                    || facts.files.count(&[Difference::InTheWay]) > 0,
                "something is in the way of a link or a generated file, which only a person at a terminal replaces",
            ),
            Self::UndoWaiting => waits(apply.undo_waiting.len(), "undo")
                .map(|waits| format!("{waits} for aqt-rig apply run by hand")),
            Self::WaitingForValues => {
                waits(facts.files.count(&[Difference::WaitsForValues]), "generated file")
                    .map(|waits| format!("{waits} for values"))
            }
            Self::FilesUnchecked => when(
                facts.files.0.is_err(),
                "the status could not compare this machine's files with its config",
            ),
            Self::TimerOff => when(
                timer.state == TimerState::Off,
                "the timer is off, so nothing syncs this machine",
            ),
            Self::TimerOutdated => when(
                timer.state == TimerState::Outdated,
                "the timer runs another job than aqt-rig timer on would schedule now",
            ),
            Self::TimerUnknown => when(
                timer.state == TimerState::Unknown && timer.error.is_some(),
                "the scheduler could not say whether the timer is on",
            ),
            Self::LingerOff => {
                when(timer.linger == Some(false), "the timer runs only while the user is logged in")
            }
            Self::ExtensionFailed => {
                let failed: Vec<_> = facts.extensions.failed.iter().map(extension_name).collect();
                (!failed.is_empty())
                    .then(|| format!("extensions failed in their last run: {}", list(&failed)))
            }
            Self::UpgradeFailed => when(
                facts.upgrade.state == UpgradeState::Failed && facts.upgrade.scheduled,
                "the last upgrade failed",
            ),
            Self::ReportFailed => when(
                facts.report.as_ref().is_some_and(|report| report.error.is_some()),
                "the last report did not arrive",
            ),
        }
    }
}

/// Judges a machine at the time `now`.
pub fn judge(facts: &Facts, now: Moment) -> Health {
    let findings: Vec<_> = Code::ALL
        .into_iter()
        .filter_map(|code| {
            let message = code.message(facts, now)?;
            Some(Finding { severity: code.severity(), code, message })
        })
        .collect();
    let verdict = match findings.first().map(|worst| worst.severity) {
        None => Verdict::Ok,
        Some(Severity::Attention) => Verdict::Attention,
        Some(Severity::Failing) => Verdict::Failing,
    };
    Health { verdict, findings }
}

/// The name of an end after which nothing new comes in.
fn stopped(state: State) -> Option<&'static str> {
    match state {
        State::Conflict => Some("conflict"),
        State::Blocked => Some("blocked"),
        State::Error => Some("error"),
        State::Ok | State::Offline | State::PushFailed => None,
    }
}

pub(crate) fn count(n: usize, word: &str) -> String {
    if n == 1 { format!("1 {word}") } else { format!("{n} {word}s") }
}

/// How many wait, or `None` for none.
fn waits(n: usize, word: &str) -> Option<String> {
    let verb = if n == 1 { "waits" } else { "wait" };
    (n > 0).then(|| format!("{} {verb}", count(n, word)))
}

pub(crate) fn extension_name(failure: &Remembered<ExtensionFailure>) -> &str {
    match failure {
        Remembered::Read(failure) => &failure.name,
        Remembered::Later(failure) => {
            failure.get("name").and_then(|name| name.as_str()).unwrap_or("an extension")
        }
    }
}

impl Sync {
    /// Whether something has gone on for three intervals of the timer.
    fn has_lasted(&self, since: Option<Moment>, now: Moment) -> bool {
        let three = Duration::from_secs(self.interval_seconds.saturating_mul(3));
        since.is_some_and(|since| now.since(since) >= three)
    }
}

impl Files {
    fn count(&self, ways: &[Difference]) -> usize {
        self.0.iter().flatten().filter(|file| ways.contains(&file.difference)).count()
    }
}

impl Skills {
    fn is_in_the_way(&self) -> bool {
        self.0.iter().flatten().any(|agent| {
            agent.blocked
                || agent.not_linked.iter().any(|skill| skill.why == NotLinkedWhy::InTheWay)
        })
    }
}
