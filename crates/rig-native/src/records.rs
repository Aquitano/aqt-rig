//! What aqt-rig remembers of one home folder, in the files the Go program reads and writes too: a
//! record file for each store, and `state.json`.

use std::collections::BTreeSet;
use std::fmt::Display;
use std::fs;
use std::io::{self};
use std::path::{Path, PathBuf};
use std::time::SystemTime;

use serde::{Deserialize, Deserializer, Serialize, Serializer};
use serde_json::value::RawValue;
use serde_json::{Map, Value};
use sha2::{Digest, Sha256};

use crate::atomic::{ChangeError, Whose, is_temporary, remove_private, sweep, write_private};
use crate::lock::{Lock, LockError};
use crate::{hex, if_there};

#[derive(Debug, thiserror::Error)]
pub enum StateError {
    /// The file is there but cannot be trusted, so nothing it covers may be changed.
    #[error("{path} is damaged: {reason}")]
    Damaged { path: PathBuf, reason: String },
    #[error("{doing} {path}: {source}")]
    Io { doing: &'static str, path: PathBuf, source: io::Error },
    #[error("{path} cannot hold this: {source}")]
    Encode { path: PathBuf, source: serde_json::Error },
    #[error(transparent)]
    Lock(#[from] LockError),
}

/// What is remembered of one store: a record for each address aqt-rig manages in it. The values are
/// real, secrets included, so they are never printed.
#[derive(Clone, Default, Serialize, Deserialize)]
pub struct StoreRecords {
    pub target: String,
    #[serde(default)]
    pub format: String,
    /// A run wrote a value from a secret into the store, or was about to.
    #[serde(default, skip_serializing_if = "is_false")]
    pub secret: bool,
    /// The store did not exist before aqt-rig first wrote it.
    #[serde(default, skip_serializing_if = "is_false")]
    pub created: bool,
    /// Where a folder in the way went, or empty.
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub moved_to: String,
    #[serde(default, deserialize_with = "list", serialize_with = "list_or_null")]
    pub records: Vec<Record>,
}

/// What an address held before the first change, what was last written there and what a run was about
/// to write, each as compact JSON and absent for nothing.
#[derive(Clone, Default, Serialize, Deserialize)]
pub struct Record {
    #[serde(default, skip_serializing_if = "is_false")]
    pub enforced: bool,
    #[serde(default, deserialize_with = "list", serialize_with = "list_or_null")]
    pub address: Vec<String>,
    /// How many keys of the address `rig.ts` wrote itself. Those below come from an object of this
    /// machine, so they may be secret. An earlier release saved none.
    #[serde(default, skip_serializing_if = "is_zero")]
    pub named: usize,
    #[serde(default, deserialize_with = "raw", skip_serializing_if = "Option::is_none")]
    pub before: Option<Box<RawValue>>,
    #[serde(default, deserialize_with = "raw", skip_serializing_if = "Option::is_none")]
    pub base: Option<Box<RawValue>>,
    #[serde(default, deserialize_with = "raw", skip_serializing_if = "Option::is_none")]
    pub pending: Option<Box<RawValue>>,
    #[serde(default)]
    pub profile: String,
}

/// A link aqt-rig made. Every path is absolute.
#[derive(Clone, Debug, PartialEq, Eq, Serialize, Deserialize)]
pub struct LinkRecord {
    pub path: PathBuf,
    pub source: PathBuf,
    /// Where the file or folder that was there went, which removing the link moves back.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub moved_to: Option<PathBuf>,
}

/// `state.json`. What it holds beside the links stays as it was read, also what a later release put
/// there.
#[derive(Clone, Debug, Default, PartialEq)]
pub struct State {
    pub links: Vec<LinkRecord>,
    pub skill_links: Vec<LinkRecord>,
    pub other: Map<String, Value>,
}

/// The order in which the Go program writes what `state.json` holds.
const ORDER: [&str; 11] = [
    "links",
    "apply",
    "sync",
    "upgrade",
    "self_upgrade",
    "skills",
    "skill_links",
    "report",
    "extensions",
    "unchanged",
    "installed",
];

/// The records that were read, and why each of the others was not.
#[derive(Default)]
pub struct Listing {
    pub read: Vec<StoreRecords>,
    pub failed: Vec<StateError>,
}

/// The state folder of one home folder.
#[derive(Clone, Debug)]
pub struct StateFolder(PathBuf);

impl StateFolder {
    /// Names the folder under `home`. Nothing is created until something is saved.
    pub fn of(home: &Path) -> Self {
        Self(home.join(".local").join("state").join("aqt-rig"))
    }

    pub fn path(&self) -> &Path {
        &self.0
    }

    pub fn skills_lock(&self) -> PathBuf {
        self.path().join("skills.lock")
    }

    pub fn timer_lock(&self) -> PathBuf {
        self.path().join("timer.lock")
    }

    pub fn report_lock(&self) -> PathBuf {
        self.path().join("report.lock")
    }

    /// The records of the store at `target`, or `None` when it has no record file.
    pub fn records(&self, target: &str) -> Result<Option<StoreRecords>, StateError> {
        let path = self.records_path(target);
        let Some(data) = read(&path)? else { return Ok(None) };
        let records = parse_records(&path, &data)?;
        if records.target != target {
            let reason = format!("it holds the records of {}", records.target);
            return Err(StateError::Damaged { path, reason });
        }
        Ok(Some(records))
    }

    /// Replaces the records of the store at their target. A store without records, without a mark and
    /// without a folder to move back has no file.
    pub fn save_records(&self, records: &StoreRecords) -> Result<(), StateError> {
        let path = self.records_path(&records.target);
        if records.records.is_empty() && !records.secret && records.moved_to.is_empty() {
            return match if_there(remove_private(&path)) {
                Ok(_) => Ok(()),
                Err(source) => Err(StateError::Io { doing: "remove", path, source }),
            };
        }
        save(path, serde_json::to_string(records))
    }

    /// The records of every store that has any.
    pub fn all_records(&self) -> Result<Listing, StateError> {
        let folder = self.0.join("records");
        let failed = |source| StateError::Io { doing: "list", path: folder.clone(), source };
        let Some(entries) = if_there(fs::read_dir(&folder)).map_err(failed)? else {
            return Ok(Listing::default());
        };
        let mut paths = Vec::new();
        for entry in entries {
            let entry = entry.map_err(failed)?;
            let is_file = entry.file_type().map_err(failed)?.is_file();
            if is_file && !is_temporary(&entry.file_name()) {
                paths.push(entry.path());
            }
        }
        paths.sort();
        let mut listing = Listing::default();
        for path in paths {
            match self.listed(&path) {
                Ok(Some(records)) => listing.read.push(records),
                Ok(None) => {}
                Err(error) => listing.failed.push(error),
            }
        }
        Ok(listing)
    }

    /// Removes the temporary files of runs that were cut off, in this folder and beside every file that
    /// has records. A write saves the records first, so there is none it does not find. `reached` gives
    /// the path of a target that aqt-rig may act on.
    pub fn sweep(
        &self,
        now: SystemTime,
        reached: impl Fn(&str) -> Option<PathBuf>,
    ) -> Result<(), ChangeError> {
        let folders = ["records", "runs", "revisions"].map(|name| self.0.join(name));
        let own = [self.0.clone()].into_iter().chain(folders);
        let mut swept = Ok(());
        for folder in own {
            swept = swept.and(sweep(&folder, Whose::Ours, now));
        }
        // A record that does not read is told where it is needed.
        let stores = self.all_records().unwrap_or_default().read;
        let files = stores.iter().filter_map(|store| reached(&store.target));
        let folders: BTreeSet<_> =
            files.filter_map(|file| file.parent().map(Path::to_path_buf)).collect();
        for folder in &folders {
            swept = swept.and(sweep(folder, Whose::Owners, now));
        }
        swept
    }

    fn listed(&self, path: &Path) -> Result<Option<StoreRecords>, StateError> {
        let Some(data) = read(path)? else { return Ok(None) };
        let records = parse_records(path, &data)?;
        if self.records_path(&records.target) != path {
            let reason = format!("its name is not the one of {}", records.target);
            return Err(StateError::Damaged { path: path.into(), reason });
        }
        Ok(Some(records))
    }

    /// The error for a state file that does not read, with what to do about it.
    pub fn damaged_state(&self, why: &dyn Display) -> StateError {
        let reason = format!(
            "{why}; put a copy of it back, or remove it, after which aqt-rig no longer knows which links and steps are its own"
        );
        StateError::Damaged { path: self.state_path(), reason }
    }

    /// Reads the state. A home folder where aqt-rig never ran has an empty one.
    pub fn load(&self) -> Result<State, StateError> {
        let path = self.state_path();
        let Some(data) = read(&path)? else { return Ok(State::default()) };
        let damaged = |error: serde_json::Error| self.damaged_state(&error);
        let mut other: Map<String, Value> = serde_json::from_slice(&data).map_err(damaged)?;
        let mut links = |name| match other.shift_remove(name) {
            None | Some(Value::Null) => Ok(Vec::new()),
            Some(value) => serde_json::from_value(value).map_err(damaged),
        };
        Ok(State { links: links("links")?, skill_links: links("skill_links")?, other })
    }

    /// Changes the state while no other update, in this process or another, can do the same.
    pub fn update(&self, change: impl FnOnce(&mut State)) -> Result<(), StateError> {
        self.try_update(|state| {
            change(state);
            Ok(())
        })
    }

    /// [`Self::update`] with a change that can fail. Then nothing is saved.
    pub fn try_update(
        &self,
        change: impl FnOnce(&mut State) -> Result<(), StateError>,
    ) -> Result<(), StateError> {
        let _held = Lock::wait(&self.0.join("state.lock"))?;
        let mut state = self.load()?;
        change(&mut state)?;
        self.save(&state)
    }

    /// Replaces the state. Only a caller that no other run can meet may use this over `update`.
    pub fn save(&self, state: &State) -> Result<(), StateError> {
        let path = self.state_path();
        let links = |links: &[LinkRecord]| match links {
            [] => Ok(None),
            links => serde_json::to_value(links).map(Some),
        };
        let encode = |source| StateError::Encode { path: path.clone(), source };
        let own = [
            ("links", links(&state.links).map_err(encode)?),
            ("skill_links", links(&state.skill_links).map_err(encode)?),
        ];
        let mut rest = state.other.clone();
        rest.extend(own.into_iter().filter_map(|(name, links)| Some((name.into(), links?))));
        let mut file = Map::new();
        for name in ORDER {
            file.extend(rest.shift_remove_entry(name));
        }
        file.append(&mut rest);
        let text = serde_json::to_string_pretty(&file).map(|text| text + "\n");
        save(path, text)
    }

    fn state_path(&self) -> PathBuf {
        self.0.join("state.json")
    }

    /// The name comes from the target alone, so another target never moves a store's records.
    fn records_path(&self, target: &str) -> PathBuf {
        let sum = Sha256::digest(target.as_bytes());
        let name = hex(&sum[..16]);
        self.0.join("records").join(name)
    }
}

fn read(path: &Path) -> Result<Option<Vec<u8>>, StateError> {
    if_there(fs::read(path)).map_err(|source| StateError::Io {
        doing: "read",
        path: path.into(),
        source,
    })
}

/// The message names no value, since a record can hold a secret.
fn parse_records(path: &Path, data: &[u8]) -> Result<StoreRecords, StateError> {
    let damaged = |reason: String| StateError::Damaged { path: path.into(), reason };
    let records: StoreRecords = serde_json::from_slice(data).map_err(|error| {
        damaged(format!(
            "it does not read as records at line {} column {}",
            error.line(),
            error.column()
        ))
    })?;
    if records.target.is_empty() {
        return Err(damaged("it names no target".into()));
    }
    Ok(records)
}

fn save(path: PathBuf, text: serde_json::Result<String>) -> Result<(), StateError> {
    let text = match text {
        Ok(text) => escaped_as_go(&text),
        Err(source) => return Err(StateError::Encode { path, source }),
    };
    write_private(&path, text.as_bytes()).map_err(|source| StateError::Io {
        doing: "write",
        path,
        source,
    })
}

/// Go escapes these in every string, and JSON has them nowhere else.
fn escaped_as_go(text: &str) -> String {
    let mut out = String::with_capacity(text.len());
    for letter in text.chars() {
        match letter {
            '<' => out.push_str("\\u003c"),
            '>' => out.push_str("\\u003e"),
            '&' => out.push_str("\\u0026"),
            '\u{2028}' => out.push_str("\\u2028"),
            '\u{2029}' => out.push_str("\\u2029"),
            _ => out.push(letter),
        }
    }
    out
}

fn is_false(value: &bool) -> bool {
    !value
}

fn is_zero(value: &usize) -> bool {
    *value == 0
}

fn list<'de, D: Deserializer<'de>, T: Deserialize<'de>>(from: D) -> Result<Vec<T>, D::Error> {
    Ok(Option::deserialize(from)?.unwrap_or_default())
}

/// Go writes a list nothing was added to as null.
fn list_or_null<S: Serializer, T: Serialize>(list: &[T], to: S) -> Result<S::Ok, S::Error> {
    if list.is_empty() { to.serialize_none() } else { list.serialize(to) }
}

/// Keeps a recorded null apart from no value.
fn raw<'de, D: Deserializer<'de>>(from: D) -> Result<Option<Box<RawValue>>, D::Error> {
    Box::<RawValue>::deserialize(from).map(Some)
}

/// Writes paths that are only shown as text, so a name that is not text never keeps the state from
/// being saved.
pub mod path_text {
    use std::path::{Path, PathBuf};

    use serde::Serializer;

    pub fn one<S: Serializer>(path: &Path, to: S) -> Result<S::Ok, S::Error> {
        to.serialize_str(&path.to_string_lossy())
    }

    pub fn optional<S: Serializer>(path: &Option<PathBuf>, to: S) -> Result<S::Ok, S::Error> {
        match path {
            Some(path) => one(path, to),
            None => to.serialize_none(),
        }
    }

    pub fn list<S: Serializer>(paths: &[PathBuf], to: S) -> Result<S::Ok, S::Error> {
        to.collect_seq(paths.iter().map(|path| path.to_string_lossy()))
    }
}
