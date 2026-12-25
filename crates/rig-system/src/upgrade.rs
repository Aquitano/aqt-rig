//! Upgrades of the tools mise and Homebrew installed, within the versions their own files allow. The
//! installed versions are read before and after, so what is reported is what changed, whatever the
//! package manager printed.

use std::collections::{BTreeMap, BTreeSet};
use std::fmt::{self, Display, Formatter};
use std::path::PathBuf;
use std::time::Duration;

use rig_config::{Manager, Period};
use rig_native::records::{StateError, StateFolder};
use rig_state::{
    ManagerUpgrade, Moment, Remembered, ToolChange, UpgradeOutcome, UpgradeResult, WriterError,
    lock_to_write,
};
use serde::Deserialize;

use crate::programs::{Call, CallError, Level, Programs, Why};

/// How long each call of a package manager may take in a run nobody watches.
pub const UNATTENDED_LIMIT: Duration = Duration::from_hours(1);

/// The lock an install of aqt-rig takes too.
pub fn upgrade_lock(folder: &StateFolder) -> PathBuf {
    folder.path().join("upgrade.lock")
}

/// How a package manager is asked. Every list is its JSON.
struct Commands {
    program: &'static str,
    installed: &'static [&'static str],
    outdated: &'static [&'static str],
    /// Upgrades what the manager's own files leave free to move.
    upgrade: &'static [&'static str],
}

/// `mise upgrade` keeps each tool within the version its file asks for, and never runs with --bump.
/// `brew upgrade` skips pinned formulae.
fn commands(manager: Manager) -> Commands {
    match manager {
        Manager::Mise => Commands {
            program: "mise",
            installed: &["ls", "--current", "--json"],
            outdated: &["outdated", "--json"],
            upgrade: &["upgrade", "--yes"],
        },
        Manager::BrewFormulae => Commands {
            program: "brew",
            installed: &["info", "--json=v2", "--installed"],
            outdated: &["outdated", "--formula", "--json=v2"],
            upgrade: &["upgrade", "--formula"],
        },
    }
}

/// What a person should know of one manager.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct UpgradeNote {
    pub manager: Manager,
    pub step: UpgradeStep,
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub enum UpgradeStep {
    Upgrading,
    Changed(ToolChange),
    NothingChanged,
    WouldUpgrade { tool: String, current: String, latest: String },
    Pinned { tool: String, current: String, latest: String },
    UpToDate,
    Skipped(String),
    Failed(String),
}

impl UpgradeStep {
    pub fn level(&self) -> Level {
        match self {
            Self::Changed(_) | Self::NothingChanged | Self::UpToDate => Level::Ok,
            Self::Upgrading | Self::Pinned { .. } | Self::Skipped(_) => Level::Info,
            Self::WouldUpgrade { .. } => Level::Warn,
            Self::Failed(_) => Level::Fail,
        }
    }
}

impl Display for UpgradeStep {
    fn fmt(&self, f: &mut Formatter<'_>) -> fmt::Result {
        match self {
            Self::Upgrading => f.write_str("upgrading"),
            Self::Changed(ToolChange { tool, from, to }) => match (from.as_str(), to.as_str()) {
                ("", _) => write!(f, "{tool} {to} installed"),
                (_, "") => write!(f, "{tool} {from} removed"),
                (_, _) => write!(f, "{tool} {from} to {to}"),
            },
            Self::NothingChanged => f.write_str("nothing changed"),
            Self::WouldUpgrade { tool, current, latest } => {
                write!(f, "{tool} {current} would become {latest}")
            }
            Self::Pinned { tool, current, latest } => {
                write!(f, "{tool} {current} is pinned and stays; {latest} is available")
            }
            Self::UpToDate => f.write_str("everything is up to date"),
            Self::Skipped(why) => write!(f, "skipped, {why}"),
            Self::Failed(why) => write!(f, "failed: {why}"),
        }
    }
}

#[derive(Debug, thiserror::Error)]
pub enum UpgradeError {
    #[error(transparent)]
    Writer(#[from] WriterError),
    #[error("save the state: {0}")]
    Save(#[source] StateError),
}

/// An upgrade of some package managers, in turn.
pub struct Upgrade<'a> {
    pub programs: &'a dyn Programs,
    pub managers: &'a [Manager],
    /// How long each call may take.
    pub limit: Option<Duration>,
}

type Tell<'t> = &'t mut dyn FnMut(UpgradeNote);

/// Why a manager's turn ended early.
enum Ended {
    NotInstalled,
    Failed(String),
}

impl From<CallError> for Ended {
    fn from(error: CallError) -> Self {
        match error.why {
            Why::NotFound(_) => Self::NotInstalled,
            Why::Exit(_)
            | Why::Deadline(_)
            | Why::Interrupted
            | Why::NotStarted
            | Why::Other(_) => Self::Failed(cause(&error)),
        }
    }
}

impl Upgrade<'_> {
    /// Upgrades and saves the result under `at`, the time the run started. A manager that is not
    /// installed is skipped.
    pub fn run(
        &self,
        folder: &StateFolder,
        at: Moment,
        tell: Tell<'_>,
    ) -> Result<UpgradeResult, UpgradeError> {
        let _held = lock_to_write(&upgrade_lock(folder), folder)?;
        let managers = self.managers.iter().map(|manager| self.upgrade(*manager, tell)).collect();
        let result = UpgradeResult { at, managers };
        let saved = Some(Remembered::Read(result.clone()));
        rig_state::update(folder, |state| state.upgrade = saved).map_err(UpgradeError::Save)?;
        Ok(result)
    }

    /// Lists what an upgrade would change, and changes and saves nothing.
    pub fn preview(&self, tell: Tell<'_>) -> Vec<ManagerUpgrade> {
        let mut preview = |manager: &Manager| {
            let mut say = |step| tell(UpgradeNote { manager: *manager, step });
            match self.outdated(*manager) {
                Ok(outdated) => {
                    if outdated.is_empty() {
                        say(UpgradeStep::UpToDate);
                    }
                    outdated.into_iter().for_each(&mut say);
                    ended(*manager, UpgradeOutcome::Ran, None, Vec::new())
                }
                Err(why) => stopped(*manager, why, Vec::new(), &mut say),
            }
        };
        self.managers.iter().map(&mut preview).collect()
    }

    fn upgrade(&self, manager: Manager, tell: Tell<'_>) -> ManagerUpgrade {
        let mut say = |step| tell(UpgradeNote { manager, step });
        let before = match self.installed(manager) {
            Ok(before) => before,
            Err(why) => return stopped(manager, why, Vec::new(), &mut say),
        };
        say(UpgradeStep::Upgrading);
        let upgraded = self.ask(manager, |commands| commands.upgrade).map_err(Ended::from);
        let after = match self.installed(manager) {
            Ok(after) => after,
            Err(why) => {
                let why = match (upgraded.err(), why) {
                    (Some(Ended::Failed(first)), Ended::Failed(then)) => {
                        Ended::Failed(format!("{first}\n{then}"))
                    }
                    (None, why) => why,
                    (Some(Ended::NotInstalled), _) | (Some(_), Ended::NotInstalled) => {
                        Ended::NotInstalled
                    }
                };
                return stopped(manager, why, Vec::new(), &mut say);
            }
        };
        let changed = changes(&before, &after);
        changed.iter().cloned().map(UpgradeStep::Changed).for_each(&mut say);
        match upgraded {
            Err(why) => stopped(manager, why, changed, &mut say),
            Ok(_) => {
                if changed.is_empty() {
                    say(UpgradeStep::NothingChanged);
                }
                ended(manager, UpgradeOutcome::Ran, None, changed)
            }
        }
    }

    fn ask(
        &self,
        manager: Manager,
        args: impl Fn(&Commands) -> &'static [&'static str],
    ) -> Result<Vec<u8>, CallError> {
        let commands = commands(manager);
        self.programs.run(&Call::new(commands.program, args(&commands)).within(self.limit))
    }

    fn installed(&self, manager: Manager) -> Result<BTreeMap<String, String>, Ended> {
        let list = self.ask(manager, |commands| commands.installed)?;
        match manager {
            Manager::Mise => Ok(read::<Tools<Vec<MiseVersion>>>("mise ls", &list)?
                .into_iter()
                .filter_map(|(tool, versions)| {
                    let active: Vec<_> = versions
                        .unwrap_or_default()
                        .into_iter()
                        .filter(|version| version.installed && version.active)
                        .map(|version| version.version)
                        .collect();
                    (!active.is_empty()).then(|| (tool, active.join(", ")))
                })
                .collect()),
            // The linked version, or the newest installed one when none is linked.
            Manager::BrewFormulae => Ok(read::<Brew<BrewInstalled>>("brew info", &list)?
                .formulae
                .unwrap_or_default()
                .into_iter()
                .filter_map(|formula| {
                    let newest = formula.installed.unwrap_or_default().pop();
                    let version = formula.linked_keg.or(newest.map(|newest| newest.version))?;
                    Some((formula.name, version))
                })
                .collect()),
        }
    }

    fn outdated(&self, manager: Manager) -> Result<Vec<UpgradeStep>, Ended> {
        let list = self.ask(manager, |commands| commands.outdated)?;
        Ok(match manager {
            Manager::Mise => read::<Tools<MiseOutdated>>("mise outdated", &list)?
                .into_iter()
                .map(|(tool, versions)| {
                    let MiseOutdated { current, latest } = versions.unwrap_or_default();
                    let (current, latest) =
                        (current.unwrap_or_default(), latest.unwrap_or_default());
                    UpgradeStep::WouldUpgrade { tool, current, latest }
                })
                .collect(),
            Manager::BrewFormulae => read::<Brew<BrewOutdated>>("brew outdated", &list)?
                .formulae
                .unwrap_or_default()
                .into_iter()
                .map(|formula| {
                    let current = formula.installed_versions.unwrap_or_default().join(", ");
                    let (tool, latest) = (formula.name, formula.current_version);
                    if formula.pinned {
                        UpgradeStep::Pinned { tool, current, latest }
                    } else {
                        UpgradeStep::WouldUpgrade { tool, current, latest }
                    }
                })
                .collect(),
        })
    }
}

fn ended(
    manager: Manager,
    outcome: UpgradeOutcome,
    message: Option<String>,
    changed: Vec<ToolChange>,
) -> ManagerUpgrade {
    ManagerUpgrade { manager, outcome, message, changed }
}

fn stopped(
    manager: Manager,
    why: Ended,
    changed: Vec<ToolChange>,
    say: &mut dyn FnMut(UpgradeStep),
) -> ManagerUpgrade {
    let (outcome, message, step): (_, _, fn(String) -> _) = match why {
        Ended::NotInstalled => {
            let message = format!("{} is not installed", commands(manager).program);
            (UpgradeOutcome::Skipped, message, UpgradeStep::Skipped)
        }
        Ended::Failed(message) => (UpgradeOutcome::Failed, message, UpgradeStep::Failed),
    };
    say(step(message.clone()));
    ended(manager, outcome, Some(message), changed)
}

fn changes(before: &BTreeMap<String, String>, after: &BTreeMap<String, String>) -> Vec<ToolChange> {
    let tools: BTreeSet<_> = before.keys().chain(after.keys()).collect();
    let version = |list: &BTreeMap<String, String>, tool: &String| {
        list.get(tool).cloned().unwrap_or_default()
    };
    let change = |tool: &String| ToolChange {
        tool: tool.clone(),
        from: version(before, tool),
        to: version(after, tool),
    };
    tools.into_iter().map(change).filter(|change| change.from != change.to).collect()
}

type Tools<T> = BTreeMap<String, Option<T>>;

#[derive(Default, Deserialize)]
#[serde(default)]
struct MiseVersion {
    version: String,
    installed: bool,
    active: bool,
}

#[derive(Default, Deserialize)]
struct MiseOutdated {
    current: Option<String>,
    latest: Option<String>,
}

/// Casks are left out.
#[derive(Deserialize)]
struct Brew<T> {
    formulae: Option<Vec<T>>,
}

#[derive(Deserialize)]
struct BrewInstalled {
    name: String,
    linked_keg: Option<String>,
    installed: Option<Vec<Keg>>,
}

#[derive(Deserialize)]
struct Keg {
    version: String,
}

#[derive(Deserialize)]
struct BrewOutdated {
    name: String,
    installed_versions: Option<Vec<String>>,
    #[serde(default)]
    current_version: String,
    #[serde(default)]
    pinned: bool,
}

fn read<'de, T: Deserialize<'de>>(list: &str, data: &'de [u8]) -> Result<T, Ended> {
    serde_json::from_slice(data).map_err(|error| Ended::Failed(format!("read {list}: {error}")))
}

const TAIL_LINES: usize = 12;
const TAIL_BYTES: usize = 2000;

/// Why a package manager failed, from the end of what it wrote, since this goes into the terminal, the
/// state and the report.
pub(crate) fn cause(error: &CallError) -> String {
    let text = meaningful(&error.stderr);
    match error.why {
        // The text says more than an exit code.
        Why::Exit(_) if !text.is_empty() => format!("{}: {text}", error.command),
        Why::Exit(_) => error.to_string(),
        Why::NotFound(_)
        | Why::Deadline(_)
        | Why::Interrupted
        | Why::NotStarted
        | Why::Other(_) => CallError { stderr: text, ..error.clone() }.to_string(),
    }
}

/// The last lines, where a manager says why it failed, without empty ones and the footer of mise. The
/// progress lines before them can run to hundreds.
fn meaningful(stderr: &str) -> String {
    const FOOTER: [&str; 2] = ["mise ERROR Version:", "mise ERROR Run with --verbose"];
    let mut size = 0;
    let mut lines: Vec<&str> = stderr
        .lines()
        .rev()
        .map(str::trim)
        .filter(|line| !line.is_empty() && !FOOTER.iter().any(|footer| line.starts_with(footer)))
        .take(TAIL_LINES)
        .enumerate()
        .take_while(|(at, line)| {
            size += line.len() + 1;
            *at == 0 || size <= TAIL_BYTES + 1
        })
        .map(|(_, line)| line)
        .collect();
    lines.reverse();
    let text = lines.join("\n");
    match text.len().checked_sub(TAIL_BYTES) {
        None | Some(0) => text,
        Some(start) => {
            let start = (start..=text.len()).find(|at| text.is_char_boundary(*at));
            format!("...{}", start.and_then(|start| text.get(start..)).unwrap_or_default())
        }
    }
}

/// Whether the timer's sync owes an upgrade: none ran here, or `last` is at least a period old. After
/// one in which a manager failed, as it does offline, the next is owed a day later. `sync_every` is
/// how often the timer fires.
pub fn is_due(
    last: Option<&UpgradeResult>,
    every: Period,
    sync_every: Duration,
    now: Moment,
) -> bool {
    let Some(last) = last else { return true };
    let failed = last.managers.iter().any(|manager| manager.outcome == UpgradeOutcome::Failed);
    let day = Duration::from_hours(24);
    let wait = if failed { every.duration().min(day) } else { every.duration() };
    // The timer fires on a fixed beat on macOS and Windows, and an upgrade starts a few seconds after
    // its firing, sometimes more than the last time. Without this a firing just short of the period
    // would wait a whole interval, and every later upgrade would start that much later.
    let early = Duration::from_mins(5).min(sync_every / 2);
    now.since(last.at) >= wait.saturating_sub(early)
}
