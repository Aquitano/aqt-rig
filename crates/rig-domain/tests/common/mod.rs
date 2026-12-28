//! One store with a few addresses, its journal, and the places where a run can fail.

use std::cell::RefCell;
use std::collections::BTreeMap;
use std::rc::Rc;

use rig_domain::{Content, Failure, Journal, Observation, Plan, Records, Store, WriteError};

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub struct Value(pub u8);

impl Content for Value {
    fn same(&self, other: &Self) -> bool {
        self == other
    }
}

pub type Key = u8;

/// What is on disk: the store, its records, and how often each was written.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct Disk {
    pub live: BTreeMap<Key, Value>,
    pub records: Records<Key, Value>,
    pub writes: u8,
    pub saves: u8,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub struct Broken;

/// What goes wrong in a run. A save is counted from 1.
#[derive(Clone, Copy, Debug, Default, PartialEq, Eq)]
pub struct Faults {
    pub save: Option<u8>,
    pub write: bool,
    /// An app changes this address between the read and the write.
    pub race: Option<(Key, Value)>,
}

pub struct File {
    disk: Rc<RefCell<Disk>>,
    faults: Faults,
    read: BTreeMap<Key, Value>,
    staged: BTreeMap<Key, Option<Value>>,
    blocked: bool,
}

impl File {
    pub fn read(disk: &Rc<RefCell<Disk>>, faults: Faults, blocked: bool) -> Self {
        let read = disk.borrow().live.clone();
        Self { disk: disk.clone(), faults, read, staged: BTreeMap::new(), blocked }
    }
}

impl Store for File {
    type Key = Key;
    type Value = Value;
    type Error = Broken;

    fn look(&self, key: &Key) -> Observation<Value> {
        let live = match self.staged.get(key) {
            Some(staged) => *staged,
            None => self.read.get(key).copied(),
        };
        match live {
            live if self.blocked => Observation::Blocked(live),
            Some(value) => Observation::Present(value),
            None => Observation::Vacant,
        }
    }

    fn blocked_without(&self, _: &Key, _: &[Key]) -> bool {
        self.blocked
    }

    fn stage(&mut self, key: &Key, to: Option<&Value>) {
        self.staged.insert(*key, to.copied());
    }

    fn write(&mut self) -> Result<(), WriteError<Broken>> {
        let mut disk = self.disk.borrow_mut();
        if let Some((key, value)) = self.faults.race {
            disk.live.insert(key, value);
        }
        if self.faults.write {
            return Err(WriteError::Failed(Broken));
        }
        if self.staged.keys().any(|key| disk.live.get(key) != self.read.get(key)) {
            return Err(WriteError::Raced);
        }
        for (key, value) in &self.staged {
            match value {
                Some(value) => disk.live.insert(*key, *value),
                None => disk.live.remove(key),
            };
        }
        disk.writes += 1;
        Ok(())
    }
}

pub struct Saved {
    pub disk: Rc<RefCell<Disk>>,
    pub faults: Faults,
}

impl Journal<Key, Value> for Saved {
    type Error = Broken;

    fn save(&mut self, records: &Records<Key, Value>) -> Result<(), Broken> {
        let mut disk = self.disk.borrow_mut();
        disk.saves += 1;
        if self.faults.save == Some(disk.saves) {
            return Err(Broken);
        }
        disk.records = records.clone();
        Ok(())
    }
}

pub fn run(plan: Plan<File>, journal: Saved) -> Result<(), Failure<Broken, Broken>> {
    plan.claim(journal)?.write()?.settle()
}
