//! What a run decided for each target, as `plan --json` gives it. It names paths, keys and value
//! names, never a value.

use std::path::PathBuf;

use rig_domain::Kept;
use rig_files::{Address, Addresses, Effect, Outcome, State, Why};
use rig_native::doc;
use rig_native::links::{self, Action as LinkAction, Found};
use rig_native::records::path_text;
use serde::Serialize;

/// The action a run takes for one file, link, skill link, step or clean call, or would take in a dry
/// run, and why when that is not a plain write.
#[derive(Clone, Debug, PartialEq, Eq, Serialize)]
pub struct Item {
    pub kind: Kind,
    /// The path as `rig.ts` writes it, or the name of a step.
    pub target: String,
    #[serde(skip_serializing_if = "Option::is_none", serialize_with = "path_text::optional")]
    pub path: Option<PathBuf>,
    /// The agent whose skills folder holds a skill link.
    #[serde(skip_serializing_if = "Option::is_none")]
    pub agent: Option<String>,
    /// The folders a clean call names, as `rig.ts` writes them.
    #[serde(skip_serializing_if = "Vec::is_empty")]
    pub folders: Vec<String>,
    pub action: Action,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub reason: Option<Reason>,
    /// The values the target waits for.
    #[serde(skip_serializing_if = "Vec::is_empty")]
    pub missing: Vec<String>,
    /// The keys of a file that are not quietly in step.
    #[serde(skip_serializing_if = "Vec::is_empty")]
    pub keys: Vec<Key>,
}

/// What the rule decided for one address of a file.
#[derive(Clone, Debug, PartialEq, Eq, Serialize)]
pub struct Key {
    /// Empty for the whole content of a file, and for a withheld key.
    pub path: String,
    #[serde(skip_serializing_if = "Vec::is_empty")]
    pub segments: Vec<String>,
    /// The file holds a secret, so its keys are not named.
    #[serde(skip_serializing_if = "std::ops::Not::not")]
    pub withheld: bool,
    pub outcome: KeyOutcome,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub reason: Option<Reason>,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize)]
#[serde(rename_all = "kebab-case")]
pub enum Kind {
    File,
    Link,
    Skill,
    /// A skills folder as a whole, which fails before any of its links.
    SkillsFolder,
    Step,
    Clean,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize)]
#[serde(rename_all = "kebab-case")]
pub enum Action {
    None,
    Create,
    Update,
    Keep,
    GiveBack,
    Remove,
    Forget,
    Run,
    Undo,
    Skip,
    Wait,
    Fail,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize)]
#[serde(rename_all = "kebab-case")]
pub enum Reason {
    ChangedOutside,
    Reset,
    Conflict,
    OwnValue,
    Blocked,
    InTheWay,
    Overwrite,
    WaitsForValues,
    ConditionFalse,
    ExposesValue,
    CheckFailed,
    CheckNotRun,
    UndoByHand,
    SourceMissing,
    CannotRender,
    Unreadable,
    Raced,
    NotApplied,
    LineGone,
    OtherProfile,
    NotDeclared,
    DeadLink,
    OutsideHome,
    KindUnsettled,
    CommandMissing,
    FolderIsLink,
    Error,
}

/// The outcome of one address, by the names that `diff --json` uses too.
#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize)]
#[serde(rename_all = "kebab-case")]
pub enum KeyOutcome {
    Wrote,
    Found,
    GaveBack,
    Released,
    OwnValue,
    ChangedOutside,
    Conflict,
    ChangedSince,
    Failed,
    Raced,
    Blocked,
}

impl From<Effect> for KeyOutcome {
    fn from(effect: Effect) -> Self {
        match effect {
            Effect::Wrote { .. } => Self::Wrote,
            Effect::FoundAsDeclared => Self::Found,
            Effect::GaveBack => Self::GaveBack,
            Effect::Released => Self::Released,
            Effect::ChangedSince => Self::ChangedSince,
            Effect::Kept(Kept::InTheWay) => Self::OwnValue,
            Effect::Kept(Kept::ChangedOutside) => Self::ChangedOutside,
            Effect::Kept(Kept::Conflict) => Self::Conflict,
            Effect::Kept(Kept::Blocked) => Self::Blocked,
            Effect::Raced => Self::Raced,
            Effect::NotApplied => Self::Failed,
        }
    }
}

impl From<Why> for Reason {
    fn from(why: Why) -> Self {
        match why {
            Why::LineGone => Self::LineGone,
            Why::ConditionFalse => Self::ConditionFalse,
            Why::OtherProfile => Self::OtherProfile,
        }
    }
}

impl Item {
    pub(crate) fn new(kind: Kind, target: impl Into<String>, action: Action) -> Self {
        Self {
            kind,
            target: target.into(),
            path: None,
            agent: None,
            folders: Vec::new(),
            action,
            reason: None,
            missing: Vec::new(),
            keys: Vec::new(),
        }
    }

    pub(crate) fn because(self, reason: impl Into<Option<Reason>>) -> Self {
        Self { reason: reason.into(), ..self }
    }

    pub(crate) fn at(self, path: impl Into<PathBuf>) -> Self {
        Self { path: Some(path.into()), ..self }
    }

    pub(crate) fn of_agent(self, agent: Option<&str>) -> Self {
        Self { agent: agent.map(String::from), ..self }
    }

    pub(crate) fn of_file(outcome: &Outcome, is_preview: bool) -> Self {
        let failed = outcome.error().is_some();
        let writes = outcome.written || is_preview && outcome.changes;
        let (action, reason) = if outcome.removed || is_preview && outcome.removes {
            (Action::Remove, given_why(&outcome.addresses))
        } else {
            match file_action(outcome) {
                (_, reason) if matches!(outcome.state, State::KeptLeaves) && writes => {
                    (Action::Update, reason)
                }
                decided => decided,
            }
        };
        let (action, reason) = if failed && action != Action::Fail {
            (Action::Fail, Some(Reason::Error))
        } else {
            (action, reason)
        };
        // A release is done only once the records without it are saved.
        let unsaved = failed && !is_preview;
        let missing = match &outcome.state {
            State::NeedsValues(names) => names.clone(),
            // What a yes to replacing a link does says this itself.
            State::InTheWay(way) if way.found == Found::RealFolder => way.waits.clone(),
            State::Created
            | State::InStep
            | State::Updated
            | State::GaveBack
            | State::AppEdited
            | State::KeptLeaves
            | State::Waiting
            | State::Overwritten
            | State::Raced
            | State::NotApplied
            | State::BrokenLive(_)
            | State::BrokenRendering(_)
            | State::Unreadable(_)
            | State::InTheWay(_) => Vec::new(),
        };
        let keys = keys_of(outcome, unsaved);
        let item = Self::new(Kind::File, &outcome.target, action).because(reason);
        Self { missing, keys, ..item.at(&outcome.path) }
    }

    pub(crate) fn of_link(kind: Kind, outcome: &links::Outcome) -> Self {
        let (action, reason) = match &outcome.entry.action {
            LinkAction::Create => (Action::Create, None),
            LinkAction::InPlace => (Action::None, None),
            LinkAction::Relink => (Action::Update, None),
            LinkAction::InTheWay(_) if outcome.replaced => (Action::Update, Some(Reason::InTheWay)),
            LinkAction::InTheWay(_) => (Action::Keep, Some(Reason::InTheWay)),
            LinkAction::SourceMissing => (Action::Fail, Some(Reason::SourceMissing)),
            LinkAction::RemoveDead => (Action::Remove, Some(Reason::DeadLink)),
            LinkAction::RemoveStale => (Action::Remove, Some(Reason::NotDeclared)),
            LinkAction::MoveBack => (Action::GiveBack, Some(Reason::NotDeclared)),
            LinkAction::Forget => (Action::Forget, Some(Reason::NotDeclared)),
            LinkAction::Unreadable(_) => (Action::Fail, Some(Reason::Error)),
        };
        let (action, reason) = if outcome.error().is_some() && action != Action::Fail {
            (Action::Fail, Some(Reason::Error))
        } else {
            (action, reason)
        };
        Self::new(kind, &outcome.entry.target, action).because(reason).at(&outcome.entry.path)
    }
}

fn file_action(outcome: &Outcome) -> (Action, Option<Reason>) {
    match &outcome.state {
        State::Created => (Action::Create, None),
        State::InStep => (Action::None, None),
        State::Updated => (Action::Update, None),
        State::Overwritten => (Action::Update, Some(Reason::Overwrite)),
        State::GaveBack => (Action::GiveBack, given_why(&outcome.addresses)),
        State::AppEdited => (Action::Keep, Some(Reason::ChangedOutside)),
        State::KeptLeaves | State::Waiting => (Action::Keep, Some(kept_reason(outcome))),
        State::InTheWay(_) => (Action::Keep, Some(Reason::InTheWay)),
        State::Raced => (Action::Keep, Some(Reason::Raced)),
        State::NeedsValues(_) => (Action::Wait, Some(Reason::WaitsForValues)),
        State::BrokenRendering(_) => (Action::Fail, Some(Reason::CannotRender)),
        State::BrokenLive(_) | State::Unreadable(_) => (Action::Fail, Some(Reason::Unreadable)),
        State::NotApplied => (Action::Fail, Some(Reason::NotApplied)),
    }
}

/// The one reason a file gives back for, or none when its keys do for several.
fn given_why(addresses: &Addresses) -> Option<Reason> {
    fn of<N>(list: &[Address<N>]) -> Option<Reason> {
        let mut given = list.iter().filter(|address| address.effect == Effect::GaveBack);
        let first = given.next()?.why?;
        given.all(|address| address.why == Some(first)).then(|| first.into())
    }
    match addresses {
        Addresses::Open(list) => of(list),
        Addresses::Secret(list) => of(list),
    }
}

/// The reason of the kept address that most needs a person.
fn kept_reason(outcome: &Outcome) -> Reason {
    let effects = outcome.addresses.effects();
    let ranked = [
        (Kept::Conflict, Reason::Conflict),
        (Kept::InTheWay, Reason::OwnValue),
        (Kept::Blocked, Reason::Blocked),
    ];
    let found = ranked.into_iter().find(|(kept, _)| effects.contains(&Effect::Kept(*kept)));
    found.map_or(Reason::ChangedOutside, |(_, reason)| reason)
}

fn keys_of(outcome: &Outcome, unsaved: bool) -> Vec<Key> {
    let key = |path: Option<&doc::Path>, effect: Effect, why: Option<Why>| Key {
        path: path.map(ToString::to_string).unwrap_or_default(),
        segments: path.map(|path| path.0.clone()).unwrap_or_default(),
        withheld: path.is_none() && outcome.format.is_edited_by_key(),
        outcome: if effect == Effect::Released && unsaved {
            KeyOutcome::Failed
        } else {
            effect.into()
        },
        reason: match effect {
            Effect::Wrote { reset: true } => Some(Reason::Reset),
            Effect::Wrote { reset: false }
            | Effect::FoundAsDeclared
            | Effect::GaveBack
            | Effect::Released
            | Effect::ChangedSince
            | Effect::Kept(_)
            | Effect::Raced
            | Effect::NotApplied => why.map(Reason::from),
        },
    };
    match &outcome.addresses {
        Addresses::Open(list) => list
            .iter()
            .map(|address| key(Some(&address.name), address.effect, address.why))
            .collect(),
        Addresses::Secret(list) => {
            list.iter().map(|address| key(None, address.effect, address.why)).collect()
        }
    }
}
