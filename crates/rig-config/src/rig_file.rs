use std::fmt::{self, Display, Formatter};
use std::fs;
use std::io::ErrorKind;
use std::path::Path;
use std::time::Duration;

use serde::{Deserialize, Serialize};

use crate::pin::{Pin, read_pin};
use crate::problem::{ConfigError, Problem, Problems};
use crate::text::{read_file, reason, suggest};
use crate::yaml::{Node, Reader, parse};

/// The file every config repo has at its root.
pub const RIG_FILE: &str = "rig.yaml";

pub fn has_rig_file(folder: &Path) -> bool {
    folder.join(RIG_FILE).is_file()
}

/// The settings a command needs before `rig.ts` runs.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Rig {
    pub pin: Option<Pin>,
    pub sync: SyncSettings,
    pub upgrade: UpgradeSettings,
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub struct SyncSettings {
    pub branch: String,
    pub every: Duration,
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub struct UpgradeSettings {
    pub every: Period,
    /// What the timer's sync upgrades, or `None` when `rig.yaml` does not say.
    pub managers: Option<Vec<Manager>>,
}

/// How long an upgrade stays current before the timer's sync runs the next one.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Period {
    Daily,
    Weekly,
}

/// A package manager that upgrades run.
#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "kebab-case")]
pub enum Manager {
    Mise,
    BrewFormulae,
}

impl Period {
    const ALL: [Self; 2] = [Self::Daily, Self::Weekly];

    pub fn name(self) -> &'static str {
        match self {
            Self::Daily => "daily",
            Self::Weekly => "weekly",
        }
    }

    pub fn duration(self) -> Duration {
        match self {
            Self::Daily => Duration::from_hours(24),
            Self::Weekly => Duration::from_hours(7 * 24),
        }
    }
}

impl Manager {
    /// In the order they run.
    pub const ALL: [Self; 2] = [Self::Mise, Self::BrewFormulae];

    pub fn name(self) -> &'static str {
        match self {
            Self::Mise => "mise",
            Self::BrewFormulae => "brew-formulae",
        }
    }
}

impl UpgradeSettings {
    /// What an upgrade that a person starts runs: every manager, when `rig.yaml` names none.
    pub fn by_hand(&self) -> &[Manager] {
        self.managers.as_deref().unwrap_or(&Manager::ALL)
    }
}

impl Default for Rig {
    fn default() -> Self {
        Self {
            pin: None,
            sync: SyncSettings { branch: "main".into(), every: Duration::from_hours(1) },
            upgrade: UpgradeSettings { every: Period::Weekly, managers: None },
        }
    }
}

const RETIRED: [(&str, &str); 6] = [
    (
        "config",
        "is not read any more, since every repo writes its config in rig.ts; remove this key",
    ),
    (
        "hooks",
        "is not read any more, since aqt-rig always installs its pre-push hook; remove this key",
    ),
    ("profiles", "belongs in rig.ts now: write it in rig({ profiles })"),
    ("default", "belongs in rig.ts now: write it in rig({ default })"),
    ("modules", "belongs in rig.ts now: call each module from a profile in rig({ profiles })"),
    (
        "skills",
        "belongs in rig.ts now: pass skills: { from } to agents(), or call m.skills(dir, from, options)",
    ),
];

const RETIRED_IN_SYNC: [(&str, &str); 3] = [
    (
        "commit",
        "is not read any more, since sync commits the skills in each skills: { from } of rig.ts and the files a link marks with sync: true; remove this key",
    ),
    (
        "manifest",
        "is not read any more, since the manifest of copied skills is always common/agents/upstream-skills.json; move it there and remove this key",
    ),
    (
        "quiet",
        "is not read any more, since sync commits a skill or a marked file once it has not changed for 10 minutes; remove this key",
    ),
];

impl Rig {
    /// Reads the settings of a repo, with the default for each missing or wrong one, and what is
    /// wrong. A repo without the file has the defaults.
    pub fn load(repo: &Path) -> (Self, Problems) {
        let (rig, found, _) = Self::read(repo);
        (rig, found)
    }

    /// Also gives the bytes the settings came from.
    pub(crate) fn read(repo: &Path) -> (Self, Problems, Option<Vec<u8>>) {
        let data = match read_file(&repo.join(RIG_FILE)) {
            Ok(data) => data,
            Err(error) if error.kind() == ErrorKind::NotFound => return Default::default(),
            Err(error) => {
                let message = format!("cannot be read: {}", reason(&error));
                return (Self::default(), Problems(vec![Problem::new(RIG_FILE, 0, message)]), None);
            }
        };
        let (rig, found) = Self::parse(&data);
        (rig, found, Some(data))
    }

    /// Reads the settings from the bytes of the file, such as a commit holds it.
    pub fn parse(data: &[u8]) -> (Self, Problems) {
        let mut found = Problems::default();
        let mut reader = Reader::new(RIG_FILE, &mut found);
        let documents = reader.parse(data);
        let top = reader.settings(documents);
        (Self::from_node(top.as_ref(), &mut reader), found)
    }

    fn from_node(top: Option<&Node>, reader: &mut Reader<'_>) -> Self {
        let fields = reader.mapping_without(top, &["rig", "sync", "upgrade"], &RETIRED);
        let mut rig = Self::default();
        if let Some(node) = fields.get("rig") {
            rig.pin = read_pin(node, &mut reader.within("rig"));
        }
        rig.sync.read(fields.get("sync").copied(), &mut reader.within("sync"));
        rig.upgrade.read(fields.get("upgrade").copied(), &mut reader.within("upgrade"));
        rig
    }

    /// The pin of a repo, also when this release cannot read the rest of `rig.yaml`. It fails when it
    /// cannot tell whether the file pins a release.
    pub fn pin_of(repo: &Path) -> Result<Option<Pin>, ConfigError> {
        let (rig, problems) = Self::load(repo);
        if problems.is_empty() || rig.pin.is_some() {
            return Ok(rig.pin);
        }
        let first = fs::read(repo.join(RIG_FILE)).ok().and_then(|data| parse(&data).ok());
        let unpinned = first.and_then(|documents| documents.first).is_none_or(|top| {
            top.is_null() || top.members().is_some() && top.is_settled() && top.get("rig").is_none()
        });
        if unpinned && fs::read(repo.join(RIG_FILE)).is_ok_and(|data| parse(&data).is_ok()) {
            Ok(None)
        } else {
            Err(problems.into())
        }
    }
}

impl SyncSettings {
    fn read(&mut self, node: Option<&Node>, reader: &mut Reader<'_>) {
        let fields = reader.mapping_without(node, &["branch", "every"], &RETIRED_IN_SYNC);
        if let Some(branch) = reader.within("branch").text(fields.get("branch").copied()) {
            self.branch = branch;
        }
        let Some(node) = fields.get("every") else { return };
        let mut reader = reader.within("every");
        let Some(text) = reader.text(Some(node)).filter(|text| !text.is_empty()) else { return };
        match Span::parse(&text) {
            None => {
                reader.add(node.line, format_args!("{text} is not a duration such as 10m or 1h"));
            }
            Some(span) => match u64::try_from(span.0).map(Duration::from_nanos) {
                Ok(every) if every >= Duration::from_mins(1) => self.every = every,
                Ok(_) | Err(_) => {
                    reader.add(node.line, format_args!("{span} is shorter than a minute"));
                }
            },
        }
    }
}

impl UpgradeSettings {
    fn read(&mut self, node: Option<&Node>, reader: &mut Reader<'_>) {
        let fields = reader.mapping(node, &["every", "managers"]);
        if let Some(node) = fields.get("every") {
            let mut reader = reader.within("every");
            if let Some(every) = reader.text(Some(node)) {
                match Period::ALL.into_iter().find(|period| period.name() == every) {
                    Some(period) => self.every = period,
                    None => {
                        let hint = suggest(&every, Period::ALL.map(Period::name));
                        reader.add(
                            node.line,
                            format_args!("{every} is neither daily nor weekly{hint}"),
                        );
                    }
                }
            }
        }
        let Some(node) = fields.get("managers") else { return };
        let mut reader = reader.within("managers");
        let mut managers = Vec::new();
        for (name, line) in reader.items(Some(node)) {
            match Manager::ALL.into_iter().find(|manager| manager.name() == name) {
                Some(manager) => managers.push(manager),
                None => {
                    let known = Manager::ALL.map(Manager::name);
                    let hint = suggest(&name, known);
                    let known = known.join(", ");
                    reader.add(line, format_args!("unknown manager {name} (known: {known}){hint}"));
                }
            }
        }
        self.managers = Some(managers);
    }
}

/// A length of time as `rig.yaml` writes it, such as `1h30m`, in nanoseconds.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
struct Span(i64);

const SECOND: i64 = 1_000_000_000;

impl Span {
    fn parse(text: &str) -> Option<Self> {
        let (negative, mut rest) = match text.strip_prefix('-') {
            Some(rest) => (true, rest),
            None => (false, text.strip_prefix('+').unwrap_or(text)),
        };
        if rest == "0" {
            return Some(Self(0));
        }
        if rest.is_empty() {
            return None;
        }
        let mut total: i128 = 0;
        while !rest.is_empty() {
            let end = rest.find(|c: char| !c.is_ascii_digit() && c != '.').unwrap_or(rest.len());
            let (number, after) = rest.split_at(end);
            let end = after.find(|c: char| c.is_ascii_digit() || c == '.').unwrap_or(after.len());
            let (unit, after) = after.split_at(end);
            let unit: i64 = match unit {
                "ns" => 1,
                "us" | "\u{b5}s" | "\u{3bc}s" => 1_000,
                "ms" => 1_000_000,
                "s" => SECOND,
                "m" => 60 * SECOND,
                "h" => 3600 * SECOND,
                _ => return None,
            };
            let (whole, fraction) = number.split_once('.').unwrap_or((number, ""));
            if whole.is_empty() && fraction.is_empty() || fraction.contains('.') {
                return None;
            }
            let digits =
                |text: &str| if text.is_empty() { Some(0) } else { text.parse::<i64>().ok() };
            total += i128::from(digits(whole)?) * i128::from(unit);
            // No unit has more than thirteen digits, so the rest of a fraction does not count.
            let fraction = &fraction[..fraction.len().min(18)];
            let scale = 10_i128.pow(u32::try_from(fraction.len()).ok()?);
            total += i128::from(digits(fraction)?) * i128::from(unit) / scale;
            rest = after;
        }
        i64::try_from(if negative { -total } else { total }).ok().map(Self)
    }
}

impl Display for Span {
    fn fmt(&self, f: &mut Formatter<'_>) -> fmt::Result {
        let nanos = self.0.unsigned_abs();
        let second = SECOND.unsigned_abs();
        let sign = if self.0 < 0 { "-" } else { "" };
        let decimal = |unit: u64| {
            let width = unit.ilog10() as usize;
            let text = format!("{}.{:0width$}", nanos / unit, nanos % unit);
            text.trim_end_matches('0').trim_end_matches('.').to_owned()
        };
        match nanos {
            0 => f.write_str("0s"),
            1..1_000 => write!(f, "{sign}{nanos}ns"),
            1_000..1_000_000 => write!(f, "{sign}{}\u{b5}s", decimal(1_000)),
            1_000_000..1_000_000_000 => write!(f, "{sign}{}ms", decimal(1_000_000)),
            _ => {
                let (minutes, rest) = (nanos / second / 60, nanos % (60 * second));
                let text = format!("{}.{:09}", rest / second, rest % second);
                let seconds = text.trim_end_matches('0').trim_end_matches('.');
                match (minutes / 60, minutes % 60) {
                    (0, 0) => write!(f, "{sign}{seconds}s"),
                    (0, minutes) => write!(f, "{sign}{minutes}m{seconds}s"),
                    (hours, minutes) => write!(f, "{sign}{hours}h{minutes}m{seconds}s"),
                }
            }
        }
    }
}
