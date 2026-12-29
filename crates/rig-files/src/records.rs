//! What the state folder remembers of a file, in the terms of the rule.

use std::cell::{Cell, RefCell};
use std::path::Path;
use std::rc::Rc;

use rig_config::{FileFormat, Plan, expand_home};
use rig_domain::{Journal, Record, Records};
use rig_native::doc::{self, from_typed, to_typed};
use rig_native::links::{located, same_path, same_place};
use rig_native::records::{self, LinkRecord, StateError, StateFolder, StoreRecords};
use serde_json::value::RawValue;

use crate::decide::Files;
use crate::error::SettingsError;
use crate::store::{Held, Job, is_taken};
use crate::target::TargetFile;

/// The files that the plan no longer declares, or declares in another format, and why the others
/// could not be told: their record files are damaged, so what they cover stays as it is.
#[derive(Default)]
pub struct Released {
    pub files: Vec<TargetFile<'static>>,
    pub unread: Vec<StateError>,
}

/// The records of one file. `kept` are those made for its format, and those of another format
/// belong to another file, except for the mark of a secret, which is the target's.
#[derive(Clone)]
pub(crate) struct Stored {
    pub all: StoreRecords,
    pub kept: StoreRecords,
}

impl Files<'_> {
    /// The files of a run that writes only settings, which are those edited by key. It is refused
    /// while the target of one still holds a link of `links`, or has the records of another format,
    /// since only a whole apply gives those back first.
    pub fn settings<'p>(
        &self,
        plan: &'p Plan,
        links: &[LinkRecord],
    ) -> Result<Vec<TargetFile<'p>>, SettingsError> {
        let mut files = TargetFile::of_plan(plan);
        files.retain(|file| file.format.is_edited_by_key());
        let released = self.released(&files)?.files;
        for file in &files {
            let path = file.path(self.home);
            let at = located(&path)?;
            for link in links {
                if located(&link.path)? == at {
                    return Err(SettingsError::KindChanged(file.target.clone()));
                }
            }
            if released.iter().any(|released| released.path(self.home) == path) {
                return Err(SettingsError::KindChanged(file.target.clone()));
            }
        }
        Ok(files)
    }

    /// The files that have records and are not among `files`, so apply gives back what it wrote
    /// there. A file that only has a mark is among them once it is gone, so apply clears the mark.
    pub fn released(&self, files: &[TargetFile<'_>]) -> Result<Released, StateError> {
        let listing = self.state.all_records()?;
        let mut released = Released { files: Vec::new(), unread: listing.failed };
        for records in listing.read {
            let Some(format) = FileFormat::named(&records.format) else {
                let reason = format!("no file has the format {:?}", records.format);
                released.unread.push(self.damaged(&records.target, reason));
                continue;
            };
            let file = TargetFile { target: records.target, format, parts: Vec::new() };
            let only_marked = records.records.is_empty() && records.moved_to.is_empty();
            let of_its_format = || files.iter().filter(|declared| declared.format == format);
            // Most have the same name, and the disk is slow to ask about every pair.
            let declared = of_its_format().any(|declared| declared.target == file.target) || {
                let path = file.path(self.home);
                of_its_format().any(|declared| is_same_file(&declared.path(self.home), &path))
            };
            if !(declared || only_marked && is_taken(&file.path(self.home))) {
                released.files.push(file);
            }
        }
        Ok(released)
    }

    /// The records of a file, also when they were kept under another target that is the same file,
    /// such as `~/.Foo` for `~/.foo` where names ignore case.
    pub(crate) fn stored(&self, file: &TargetFile<'_>) -> Result<Stored, StateError> {
        let all = match self.state.records(&file.target)? {
            Some(records) => records,
            None => self.respelled(file)?.unwrap_or_default(),
        };
        let kept = if all.format == file.format.to_string() {
            all.clone()
        } else {
            StoreRecords { secret: all.secret, ..StoreRecords::default() }
        };
        Ok(Stored { all, kept })
    }

    /// A record file that cannot be read is another file's failure, which [`Files::released`] tells.
    fn respelled(&self, file: &TargetFile<'_>) -> Result<Option<StoreRecords>, StateError> {
        let path = file.path(self.home);
        if !is_taken(&path) {
            return Ok(None);
        }
        let listing = self.state.all_records()?;
        Ok(listing.read.into_iter().find(|records| {
            records.target != file.target
                && is_same_file(&expand_home(Path::new(&records.target), self.home), &path)
        }))
    }

    /// The error of a record whose value cannot be read. It quotes nothing, since a record can hold
    /// a secret.
    pub(crate) fn damaged(&self, target: &str, reason: String) -> StateError {
        StateError::Damaged { path: self.state.records_path(target), reason }
    }

    pub(crate) fn record_of(
        &self,
        file: &TargetFile<'_>,
        record: &records::Record,
    ) -> Result<Record<Held>, StateError> {
        let read = |raw: &Option<Box<RawValue>>| {
            let Some(raw) = raw else { return Ok(None) };
            let value = from_typed(raw.get().as_bytes()).ok();
            let held = if file.format.is_edited_by_key() {
                value.map(Held::Key)
            } else {
                value.and_then(whole)
            };
            let reason = || "a value in it does not read as one of its format".to_owned();
            held.map(Some).ok_or_else(|| self.damaged(&file.target, reason()))
        };
        Ok(Record {
            before: read(&record.before)?,
            base: read(&record.base)?,
            pending: read(&record.pending)?,
            enforced: record.enforced,
        })
    }
}

fn whole(value: doc::Value) -> Option<Held> {
    match value {
        doc::Value::String(text) => Some(Held::Whole(text.into_bytes())),
        doc::Value::Bytes(text) => Some(Held::Whole(text)),
        doc::Value::Object(_)
        | doc::Value::Array(_)
        | doc::Value::Integer(_)
        | doc::Value::Float(_)
        | doc::Value::Bool(_)
        | doc::Value::Null
        | doc::Value::Datetime(_) => None,
    }
}

/// An address in the order its record is saved in.
#[derive(Clone)]
pub(crate) struct Kept {
    pub key: doc::Path,
    /// As the records name it. A file written whole has one address, whatever they call it.
    pub address: Vec<String>,
    pub named: usize,
    pub profile: String,
}

/// Saves the records of one file around its write.
pub(crate) struct FileJournal<'a> {
    pub state: &'a StateFolder,
    /// The records without their addresses.
    pub file: StoreRecords,
    pub addresses: Vec<Kept>,
    /// The target the records were kept under before, when it is another spelling of this one.
    pub respelled: Option<String>,
    pub job: Rc<RefCell<Job<'a>>>,
    pub saves: Rc<Cell<usize>>,
}

impl Journal<doc::Path, Held> for FileJournal<'_> {
    type Error = StateError;

    fn save(&mut self, records: &Records<doc::Path, Held>) -> Result<(), StateError> {
        let mut file = self.file.clone();
        {
            let job = self.job.borrow();
            file.secret = job.marks(file.secret);
            if let (true, Some(to)) = (file.moved_to.is_empty(), job.moved_to()) {
                file.moved_to = to.to_string_lossy().into_owned();
            }
        }
        for Kept { key, address, named, profile } in &self.addresses {
            let Some(record) = records.get(key) else { continue };
            let raw = |held: &Option<Held>| held.as_ref().map(encoded).transpose();
            let encode = || {
                Ok(records::Record {
                    enforced: record.enforced,
                    address: address.clone(),
                    named: *named,
                    before: raw(&record.before)?,
                    base: raw(&record.base)?,
                    pending: raw(&record.pending)?,
                    profile: profile.clone(),
                })
            };
            file.records.push(encode().map_err(|source| StateError::Encode {
                path: self.state.path().join("records"),
                source,
            })?);
        }
        self.state.save_records(&file)?;
        if let Some(target) = self.respelled.take() {
            self.state.save_records(&StoreRecords { target, ..StoreRecords::default() })?;
        }
        self.saves.set(self.saves.get() + 1);
        Ok(())
    }
}

fn encoded(held: &Held) -> Result<Box<RawValue>, serde_json::Error> {
    RawValue::from_string(match held {
        Held::Key(value) => to_typed(value),
        Held::Whole(text) => to_typed(&doc::Value::text(text.clone())),
    })
}

/// Whether two targets are one file under two spellings. A link is not the file it leads to: each has
/// its own content from before, so each needs its own records.
fn is_same_file(a: &Path, b: &Path) -> bool {
    let is_one = match (a.is_symlink(), b.is_symlink()) {
        (false, false) => same_place(a, b),
        (true, true) => matches!((located(a), located(b)), (Ok(a), Ok(b)) if same_path(&a, &b)),
        (true, false) | (false, true) => false,
    };
    is_one && !are_listed_apart(a, b)
}

/// Whether a folder on the way lists both spellings. macOS and Windows have volumes that tell case
/// apart, and only the listing says so. Without one the two count as apart, so neither takes the
/// records of the other.
fn are_listed_apart(a: &Path, b: &Path) -> bool {
    let (Ok(a), Ok(b)) = (located(a), located(b)) else { return false };
    a.ancestors().zip(b.ancestors()).any(|(a, b)| {
        let (Some(folder), Some(a), Some(b)) = (a.parent(), a.file_name(), b.file_name()) else {
            return false;
        };
        let has = |name| {
            std::fs::read_dir(folder).map_or(true, |mut listed| {
                listed.any(|entry| entry.map_or(true, |entry| entry.file_name() == name))
            })
        };
        a != b && has(a) && has(b)
    })
}
