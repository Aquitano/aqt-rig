//! How a file differs from what its parts want, for the status and the diff.

use rig_config::{Available, Given, Known, Value};
use rig_domain::Kept;
use rig_native::doc;
use rig_native::links::Found;
use similar::TextDiff;

use crate::decide::{Decided, Files};
use crate::error::FileError;
use crate::facts::Facts;
use crate::outcome::{Address, Effect, State, Why, Withheld};
use crate::render::Wants;
use crate::store::with_newlines;
use crate::target::TargetFile;

#[derive(Debug)]
pub struct Comparison {
    pub target: String,
    pub difference: Difference,
}

#[derive(Debug)]
pub enum Difference {
    /// Apply has nothing to write, give back or keep.
    Same,
    /// There is no file yet.
    NotGenerated,
    WaitsForValues(Vec<String>),
    CannotRender(FileError),
    CannotRead(FileError),
    /// A link to somewhere else, or a folder, is at the target.
    Obstructed {
        found: Found,
        waits: Vec<String>,
    },
    /// The keys of a file edited by key.
    Keys(Vec<KeyDifference>),
    /// A unified diff of a file written whole.
    Text(String),
    /// Apply gives a file written whole back.
    GivesBack(Option<Why>),
    /// The file holds a secret, so neither its content nor its keys are shown.
    Secret(Vec<Address<Withheld>>),
}

/// A key that apply would write, give back or keep.
#[derive(Debug)]
pub struct KeyDifference {
    pub address: Address<doc::Path>,
    /// aqt-rig holds a record for the key.
    pub recorded: bool,
    pub values: Values,
}

#[derive(Debug)]
pub enum Values {
    /// What the parts want and what the file holds, `None` for nothing.
    Shown { wants: Option<doc::Value>, holds: Option<doc::Value> },
    /// One of them holds a value this machine keeps secret.
    Hidden,
    /// Apply puts back a value of the records, which is never shown.
    FromRecords,
}

impl Files<'_> {
    /// Says how a file differs and what apply would do about it. It writes nothing.
    pub fn compare(&self, file: &TargetFile<'_>) -> Comparison {
        let Decided { outcome, facts, .. } = self.decide(file);
        let difference = match (outcome.state, facts) {
            (State::NeedsValues(names), _) => Difference::WaitsForValues(names),
            (State::BrokenLive(error) | State::Unreadable(error), _) => {
                Difference::CannotRead(error)
            }
            (State::BrokenRendering(error), _) => Difference::CannotRender(error),
            (State::InTheWay(way), _) => {
                Difference::Obstructed { found: way.found, waits: way.waits }
            }
            (
                State::Created
                | State::InStep
                | State::Updated
                | State::GaveBack
                | State::AppEdited
                | State::KeptLeaves
                | State::Waiting
                | State::Overwritten
                | State::Raced
                | State::NotApplied,
                Some(facts),
            ) => facts.difference(self.known),
            (
                State::Created
                | State::InStep
                | State::Updated
                | State::GaveBack
                | State::AppEdited
                | State::KeptLeaves
                | State::Waiting
                | State::Overwritten
                | State::Raced
                | State::NotApplied,
                None,
            ) => Difference::Same,
        };
        Comparison { target: file.target.clone(), difference }
    }
}

impl Facts {
    fn difference(&self, known: &Known) -> Difference {
        let mut addresses = self.addresses();
        let writes = addresses.iter().any(|address| address.effect.writes());
        if self.live.is_none() && !self.rendering.is_nothing() && writes {
            return Difference::NotGenerated;
        }
        addresses.retain(|address| match address.effect {
            Effect::Wrote { .. } | Effect::GaveBack => true,
            Effect::Kept(
                Kept::InTheWay | Kept::ChangedOutside | Kept::Conflict | Kept::Blocked,
            ) => true,
            Effect::FoundAsDeclared
            | Effect::Released
            | Effect::ChangedSince
            | Effect::Raced
            | Effect::NotApplied => false,
        });
        let Some(first) = addresses.first() else { return Difference::Same };
        if self.hides {
            return Difference::Secret(addresses.iter().map(Address::withheld).collect());
        }
        let secrets = secret_texts(known);
        let text = match &self.rendering.wants {
            Wants::Whole(text) => text,
            Wants::Nothing if self.tree.is_none() => return Difference::GivesBack(first.why),
            Wants::Nothing | Wants::Keys(_) => {
                let difference = |address| self.key_difference(address, &secrets);
                return Difference::Keys(addresses.into_iter().map(difference).collect());
            }
        };
        let live = with_newlines(self.live.as_deref().unwrap_or_default());
        let (live, text) = (String::from_utf8_lossy(&live), String::from_utf8_lossy(text));
        if holds_any(&secrets, &[live.to_string(), text.to_string()]) {
            return Difference::Secret(addresses.iter().map(Address::withheld).collect());
        }
        let diff = TextDiff::from_lines(live.as_ref(), text.as_ref());
        Difference::Text(diff.unified_diff().header("current", "new").to_string())
    }

    fn key_difference(&self, address: Address<doc::Path>, secrets: &[String]) -> KeyDifference {
        let key = &address.name;
        let recorded = self.recorded.contains(key);
        let wants = match &self.rendering.wants {
            Wants::Keys(leaves) => leaves.iter().find(|leaf| leaf.path == *key),
            Wants::Nothing | Wants::Whole(_) => None,
        };
        let values = match wants {
            None => Values::FromRecords,
            Some(leaf) => {
                let holds = self.tree.as_ref().and_then(|tree| doc::lookup(tree, key)).cloned();
                let mut shown = texts(&leaf.value);
                shown.extend(holds.iter().flat_map(texts));
                if holds_any(secrets, &shown) {
                    Values::Hidden
                } else {
                    Values::Shown { wants: Some(leaf.value.clone()), holds }
                }
            }
        };
        KeyDifference { address, recorded, values }
    }
}

/// The text of every secret of this machine, and every text inside one that is a list or an object.
fn secret_texts(known: &Known) -> Vec<String> {
    let mut out: Vec<_> = known.hidden.iter().map(|secret| secret.expose().clone()).collect();
    for available in known.values.values() {
        let Available::Sensitive(Given::Value(secret)) = available else { continue };
        out.push(Value::from(secret.expose().clone()).plain());
        strings(secret.expose(), &mut out);
    }
    out.retain(|text| !text.is_empty());
    out
}

fn strings(value: &doc::Value, out: &mut Vec<String>) {
    match value {
        doc::Value::String(text) => out.push(text.clone()),
        doc::Value::Array(items) => items.iter().for_each(|item| strings(item, out)),
        doc::Value::Object(members) => members.iter().for_each(|(_, value)| strings(value, out)),
        doc::Value::Bytes(_)
        | doc::Value::Integer(_)
        | doc::Value::Float(_)
        | doc::Value::Bool(_)
        | doc::Value::Null
        | doc::Value::Datetime(_) => {}
    }
}

/// Every text in a value, the names of keys too, and each value as the JSON a diff prints, since JSON
/// escapes a newline or a quote that a secret holds.
fn texts(value: &doc::Value) -> Vec<String> {
    let mut out: Vec<String> = doc::to_json(value).into_iter().collect();
    match value {
        doc::Value::String(text) | doc::Value::Datetime(text) => out.push(text.clone()),
        doc::Value::Integer(number) | doc::Value::Float(number) => out.push(number.text.clone()),
        doc::Value::Bytes(text) => out.push(String::from_utf8_lossy(text).into_owned()),
        doc::Value::Array(items) => out.extend(items.iter().flat_map(texts)),
        doc::Value::Object(members) => {
            for (key, value) in members {
                out.push(key.clone());
                out.extend(texts(value));
            }
        }
        doc::Value::Bool(_) | doc::Value::Null => {}
    }
    out
}

fn holds_any(secrets: &[String], texts: &[String]) -> bool {
    secrets.iter().any(|secret| texts.iter().any(|text| text.contains(secret)))
}
