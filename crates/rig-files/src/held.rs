//! Which values of a file aqt-rig holds, by its records.

use rig_config::{Decision, FileFormat, Known};
use rig_native::doc::{self, Format};
use rig_native::records::{Record, StateError};
use serde::Serialize;

use crate::decide::Files;
use crate::render::{Wants, render};
use crate::store::{Held as Content, with_newlines};
use crate::target::TargetFile;

/// Who put a declared value where it is. It never says what was there before.
#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize)]
#[serde(rename_all = "kebab-case")]
pub enum Held {
    Wrote,
    /// The file already held it when aqt-rig first came to it.
    Found,
    NotYet,
}

/// What the records of one file say of its keys.
pub struct HeldKeys(Kept);

enum Kept {
    Keys(Format, Vec<(doc::Path, Held)>),
    /// The file has one record, which stands for every key of it.
    Whole(Held),
}

impl HeldKeys {
    /// What is held of a key that a part sets. `holds` is what the conditions of that part come to.
    pub fn of(&self, key: &doc::Path, holds: &Decision<'_>) -> Held {
        match &self.0 {
            Kept::Keys(format, held) => {
                let same = held.iter().find(|(address, _)| doc::same_leaf(*format, key, address));
                same.map_or(Held::NotYet, |(_, held)| *held)
            }
            Kept::Whole(held) => match holds {
                Decision::Holds => *held,
                Decision::DoesNotHold(_) | Decision::Undecided(_) | Decision::Exposes(_) => {
                    Held::NotYet
                }
            },
        }
    }
}

impl Files<'_> {
    /// Reads which keys of a file aqt-rig holds. One written whole is held while it renders to what
    /// aqt-rig last wrote or found there.
    pub fn held(&self, file: &TargetFile<'_>) -> Result<HeldKeys, StateError> {
        let records = self.stored(file)?.kept.records;
        let held = |record: &Record| {
            let [before, base] =
                [&record.before, &record.base].map(|value| value.as_ref().map(|json| json.get()));
            if before == base { Held::Found } else { Held::Wrote }
        };
        Ok(HeldKeys(match file.format {
            FileFormat::Keys(format) if file.format.is_edited_by_key() => {
                let keys =
                    records.iter().map(|record| (doc::Path(record.address.clone()), held(record)));
                Kept::Keys(format, keys.collect())
            }
            FileFormat::Keys(_) | FileFormat::Text => Kept::Whole(match &records[..] {
                [only] if self.renders_as_kept(file, only)? => held(only),
                _ => Held::NotYet,
            }),
        }))
    }

    fn renders_as_kept(&self, file: &TargetFile<'_>, record: &Record) -> Result<bool, StateError> {
        let base = self.record_of(file, record)?.base;
        Ok(match (base, wanted(self.known, file)) {
            (Some(Content::Whole(base)), Some(text)) => {
                with_newlines(&base) == with_newlines(&text)
            }
            (Some(Content::Whole(_) | Content::Key(_)) | None, _) => false,
        })
    }
}

fn wanted(known: &Known, file: &TargetFile<'_>) -> Option<Vec<u8>> {
    match render(known, file).ok()?.wants {
        Wants::Whole(text) => Some(text),
        Wants::Nothing | Wants::Keys(_) => None,
    }
}
