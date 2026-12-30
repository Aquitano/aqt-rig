//! Fails a run at every point and checks what it says and that nobody's value is lost.

#![allow(clippy::unwrap_used)]

mod common;

use std::cell::RefCell;
use std::rc::Rc;

use common::{Broken, Disk, Faults, File, Key, Saved, Value};
use rig_domain::{Address, Authority, Failure, Intent, Mode, Plan, Release};

const OWNER: Value = Value(1);
const APP: Value = Value(9);

/// Two addresses of one file: one the owner had before and one the run creates.
fn original() -> Disk {
    Disk { live: [(0, OWNER)].into(), ..Disk::default() }
}

fn declared() -> Vec<(Key, Intent<Key, Value>)> {
    [(0, Value(2)), (1, Value(3))]
        .map(|(key, value)| (key, Intent::Declare { value, mode: Mode::Local }))
        .into()
}

fn released() -> Vec<(Key, Intent<Key, Value>)> {
    vec![(0, Intent::Release(Release::GiveBack)), (1, Intent::Release(Release::GiveBack))]
}

struct Machine {
    disk: Rc<RefCell<Disk>>,
}

impl Machine {
    fn new() -> Self {
        Self { disk: Rc::new(RefCell::new(original())) }
    }

    fn plan(&self, intents: Vec<(Key, Intent<Key, Value>)>, faults: Faults) -> Plan<File> {
        let addresses = intents
            .into_iter()
            .map(|(key, intent)| Address {
                key,
                intent,
                record: self.disk.borrow().records.get(&key).cloned(),
                agreed: Some(Some(OWNER)),
            })
            .collect();
        self.disk.borrow_mut().saves = 0;
        Plan::new(File::read(&self.disk, faults, false), addresses, Authority::Normal)
    }

    fn journal(&self, faults: Faults) -> Saved {
        Saved { disk: self.disk.clone(), faults }
    }

    fn run(
        &self,
        intents: Vec<(Key, Intent<Key, Value>)>,
        faults: Faults,
    ) -> Result<(), Failure<Broken, Broken>> {
        self.plan(intents, faults).run(self.journal(faults)).map(drop)
    }

    fn live(&self) -> Vec<(Key, Value)> {
        self.disk.borrow().live.iter().map(|(k, v)| (*k, *v)).collect()
    }

    fn gives_back(&self) {
        self.run(released(), Faults::default()).unwrap();
        assert_eq!(self.live(), [(0, OWNER)]);
        assert!(self.disk.borrow().records.is_empty());
    }
}

#[test]
fn each_failure_says_what_it_left_behind() {
    let saving = |save| Faults { save: Some(save), ..Faults::default() };
    let writing = Faults { write: true, ..Faults::default() };
    let race = Faults { race: Some((0, APP)), ..Faults::default() };
    let unwritten = vec![(0, OWNER)];
    let raced = vec![(0, APP)];
    let written = vec![(0, Value(2)), (1, Value(3))];
    let cases = [
        (saving(1), Failure::Claim(Broken), unwritten.clone(), false),
        (writing, Failure::Write(Broken), unwritten.clone(), false),
        (race, Failure::Raced, raced.clone(), false),
        (
            Faults { save: Some(2), ..writing },
            Failure::ClaimLeft { write: Some(Broken), journal: Broken },
            unwritten,
            true,
        ),
        (
            Faults { save: Some(2), ..race },
            Failure::ClaimLeft { write: None, journal: Broken },
            raced,
            true,
        ),
        (saving(2), Failure::Settle(Broken), written, true),
    ];
    for (faults, failure, live, claimed) in cases {
        let machine = Machine::new();
        assert_eq!(machine.run(declared(), faults), Err(failure), "{faults:?}");
        assert_eq!(machine.live(), live, "{faults:?}");
        assert_eq!(!machine.disk.borrow().records.is_empty(), claimed, "{faults:?}");
        if faults.race.is_none() {
            machine.gives_back();
        }
    }
}
