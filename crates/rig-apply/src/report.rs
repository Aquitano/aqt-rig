use std::path::PathBuf;

use rig_config::{PinCheck, ProfilePlan};
use rig_files::AppChanged;
use rig_state::ApplyResult;
use serde::Serialize;

use crate::item::Item;
use crate::run::Stopped;

/// How a printed line reads.
#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize)]
#[serde(rename_all = "lowercase")]
pub enum Level {
    Info,
    Ok,
    Warn,
    Fail,
}

/// Prints one line: its level, its label and its text.
pub type Printer<'a> = dyn FnMut(Level, &'static str, &str) + 'a;

/// How a run ended. A single step, file or link that failed is in `result`.
#[must_use]
#[derive(Debug, Default)]
pub struct Report {
    /// What the state keeps of the run.
    pub result: ApplyResult,
    /// Whether the state holds `result`. A dry run, a run of settings, one that was asked for a file it
    /// does not know and one that would change a worker policy save none.
    pub saved: bool,
    /// The profile the run applied, once it chose one.
    pub profile: Option<String>,
    /// What that profile declares. `None` when the run stopped or held back before it applied it, for a
    /// dry run and for a run of settings.
    pub plan: Option<ProfilePlan>,
    /// Whether a file that plan was read from is not what HEAD holds. Git can hide that: it lists no
    /// ignored file, and no edit in one it was told to skip. Told only of a checkout that is otherwise
    /// exact.
    pub has_drafts: bool,
    /// The files that keep values of their own where the profile wants others.
    pub kept: Vec<String>,
    /// The keys that `sync()` wraps whose value an app changed.
    pub app_changed: Vec<AppChanged>,
    /// What was decided for each target, in that order.
    pub items: Vec<Item>,
    /// The parts of the run that were not evaluated, so `items` does not say all.
    pub incomplete: Vec<Gap>,
    /// Why the run stopped before its end.
    pub stopped: Option<Stopped>,
}

/// A part of a run that was not evaluated.
#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize)]
#[serde(rename_all = "kebab-case")]
pub enum Gap {
    /// Varlock gave no values, so what waits for values may not have to.
    ValuesUnread,
    /// A check did not run in a repo the user did not choose.
    ChecksNotRun,
    /// An unattended run held back and linked skills only.
    HeldBack,
    RecordsUnread,
    SkillsUnread,
    Stopped,
}

/// Says why the pin holds a run back and how to install the release it asks for, or warns of a
/// development build.
pub fn is_held_by_pin(print: &mut Printer<'_>, check: &PinCheck) -> bool {
    if let Some(why) = check.why_held() {
        print(Level::Fail, "pin", &why);
        if let Some(install) = check.want.as_ref().and_then(rig_config::Pin::how_to_install) {
            print(Level::Info, "", &install);
        }
    } else if let Some(warning) = check.dev_warning() {
        print(Level::Warn, "pin", &warning);
    }
    check.holds()
}

/// Where a run says and keeps what it did.
pub struct Ledger<'a> {
    pub print: &'a mut Printer<'a>,
    pub report: Report,
}

impl Ledger<'_> {
    pub fn say(&mut self, level: Level, label: &'static str, text: impl AsRef<str>) {
        (self.print)(level, label, text.as_ref());
    }

    pub fn fail(&mut self, name: impl Into<String>) {
        self.report.result.failed.push(name.into());
    }

    pub fn wait(&mut self, name: impl Into<String>) {
        self.report.result.waiting.push(name.into());
    }

    pub fn in_the_way(&mut self, path: impl Into<PathBuf>) {
        self.report.result.in_the_way.push(path.into());
    }

    pub fn item(&mut self, item: Item) {
        self.report.items.push(item);
    }

    pub fn gap(&mut self, gap: Gap) {
        if !self.report.incomplete.contains(&gap) {
            self.report.incomplete.push(gap);
        }
    }
}
