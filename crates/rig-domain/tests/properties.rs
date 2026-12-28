//! Histories of one store with several addresses: runs that finish, fail or are cut off, and edits of the
//! owner between them. `invariants.rs` checks every state of a single address. This checks what one run
//! leaves for the next, by a model that never looks at a record. Each case has its own fixed seed.

#![allow(clippy::unwrap_used)]

mod common;

use std::cell::RefCell;
use std::collections::BTreeMap;
use std::ops::Range;
use std::rc::Rc;

use common::{Disk, Faults, File, Key, Saved, Value, run};
use fastrand::Rng;
use rig_domain::{Address, Authority, Decision, Intent, Kept, Mode, Plan, Release};

const CASES: u64 = 2_000;
const RUNS: usize = 8;
const KEYS: Range<Key> = 0..4;
/// The config declares lower values, and the owner writes each value from here on only once.
const OWNERS: u8 = 100;

/// What the owner can expect of an address that a run wrote or found as declared.
#[derive(Clone, Copy, Debug)]
struct Managed {
    /// What a give-back restores.
    original: Option<Value>,
    wrote: Value,
    enforced: bool,
}

#[derive(Clone, Copy, Debug)]
enum Break {
    CutAfterClaim,
    CutAfterWrite,
    Fails(Faults),
}

/// What one run is asked to do, also when it is made again.
#[derive(Clone, Debug, Default)]
struct Asked {
    /// The store was not there. A run that empties it leaves it there.
    is_missing: bool,
    intents: BTreeMap<Key, Intent<Key, Value>>,
    /// The value at each address that the owner agreed to replace.
    agreed: BTreeMap<Key, Option<Value>>,
}

impl Asked {
    fn plan(&self, disk: &Rc<RefCell<Disk>>, faults: Faults) -> Plan<File> {
        let start = disk.borrow().clone();
        let addresses = self.intents.iter().map(|(key, intent)| Address {
            key: *key,
            intent: intent.clone(),
            record: start.records.get(key).cloned(),
            agreed: self.agreed.get(key).copied(),
        });
        let authority = if self.is_missing && start.live.is_empty() {
            Authority::StoreMissing
        } else {
            Authority::Normal
        };
        Plan::new(File::read(disk, faults, false), addresses.collect(), authority)
    }

    /// The addresses whose decision is of the kind that `is` names, with what they hold.
    fn decided(&self, disk: &Disk, is: fn(&Decision<Value>) -> bool) -> Vec<(Key, Option<Value>)> {
        let plan = self.plan(&Rc::new(RefCell::new(disk.clone())), Faults::default());
        let found = plan.decided().iter().filter(|d| is(&d.decision));
        found.map(|d| (d.key, d.seen.live().copied())).collect()
    }

    fn run(&self, start: &Disk, breaks: Option<Break>) -> Disk {
        let disk = Rc::new(RefCell::new(Disk { saves: 0, writes: 0, ..start.clone() }));
        let faults = match breaks {
            Some(Break::Fails(faults)) => faults,
            Some(Break::CutAfterClaim | Break::CutAfterWrite) | None => Faults::default(),
        };
        let plan = self.plan(&disk, faults);
        let journal = Saved { disk: disk.clone(), faults };
        match breaks {
            None => run(plan, journal).unwrap(),
            Some(Break::Fails(_)) => drop(run(plan, journal)),
            Some(Break::CutAfterClaim) => drop(plan.claim(journal).unwrap()),
            Some(Break::CutAfterWrite) => drop(plan.claim(journal).unwrap().write().unwrap()),
        }
        disk.borrow().clone()
    }
}

struct History {
    rng: Rng,
    steps: Vec<String>,
    disk: Disk,
    managed: BTreeMap<Key, Managed>,
    next: u8,
}

/// How often a case came to what the checks are about.
#[derive(Default)]
struct Met {
    broken: usize,
    kept: usize,
    replaced: usize,
    undone: usize,
    given_back: usize,
}

/// A failed check shows the steps that led to it.
impl Drop for History {
    fn drop(&mut self) {
        if std::thread::panicking() {
            println!("{}", self.steps.join("\n"));
        }
    }
}

impl History {
    fn new(case: u64) -> Self {
        Self {
            rng: Rng::with_seed(case),
            steps: vec![format!("case {case}")],
            disk: Disk::default(),
            managed: BTreeMap::new(),
            next: OWNERS,
        }
    }

    fn owners(&mut self) -> Value {
        self.next += 1;
        Value(self.next)
    }

    fn edit(&mut self) {
        if self.rng.u8(..12) == 0 {
            return self.disk.live.clear();
        }
        for key in KEYS {
            match self.rng.u8(..8) {
                0 | 1 => {
                    let value = self.owners();
                    self.disk.live.insert(key, value);
                }
                2 => drop(self.disk.live.remove(&key)),
                _ => {}
            }
        }
    }

    fn ask(&mut self) -> Asked {
        let mut asked = Asked { is_missing: self.disk.live.is_empty(), ..Asked::default() };
        for key in KEYS {
            let mode = if self.rng.bool() { Mode::Enforce } else { Mode::Local };
            let intent = match self.rng.u8(..8) {
                0..6 => Intent::Declare { value: Value(self.rng.u8(..3)), mode },
                // A caller releases what has a record and is no longer declared.
                _ if !self.disk.records.contains_key(&key) => continue,
                6 => Intent::Release(Release::GiveBack),
                _ => Intent::Release(Release::Keep),
            };
            asked.intents.insert(key, intent);
        }
        // Only what is in the way is asked about.
        let mut agreed = asked.decided(&self.disk, |d| *d == Decision::Keep(Kept::InTheWay));
        agreed.retain(|_| self.rng.bool());
        asked.agreed = agreed.into_iter().collect();
        asked
    }

    fn breaks(&mut self, asked: &Asked) -> Break {
        let none = Faults::default();
        match self.rng.u8(..7) {
            0 => Break::CutAfterClaim,
            1 => Break::CutAfterWrite,
            2 => Break::Fails(Faults { save: Some(1), ..none }),
            3 => Break::Fails(Faults { save: Some(2), ..none }),
            4 => Break::Fails(Faults { write: true, ..none }),
            5 => Break::Fails(Faults { write: true, save: Some(2), ..none }),
            // A store only has to notice an edit of an address that it writes.
            _ => match self.rng.choice(asked.decided(&self.disk, Decision::writes)) {
                Some((key, _)) => Break::Fails(Faults { race: Some((key, self.owners())), ..none }),
                None => Break::CutAfterClaim,
            },
        }
    }

    fn step(&mut self, met: &mut Met) {
        self.edit();
        let asked = self.ask();
        let breaks = self.breaks(&asked);
        self.steps.push(format!("{asked:?} {breaks:?} on {:?}", self.disk));

        let broken = asked.run(&self.disk, Some(breaks));
        if let Break::Fails(Faults { race: Some((key, value)), .. }) = breaks {
            assert_eq!(broken.live.get(&key), Some(&value), "the run wrote over an edit");
            self.disk.live.insert(key, value);
        }
        let again = asked.run(&broken, None);
        let whole = asked.run(&self.disk, None);
        assert_eq!(
            (&again.live, &again.records),
            (&whole.live, &whole.records),
            "a broken run and the next do not end as one"
        );
        met.broken += usize::from(broken.records != whole.records || broken.live != whole.live);

        let idle = asked.run(&whole, None);
        assert_eq!((&idle.live, &idle.records), (&whole.live, &whole.records));
        assert_eq!((idle.saves, idle.writes), (0, 0), "a run with nothing to do wrote");

        let was = std::mem::replace(&mut self.disk, whole);
        for key in KEYS {
            self.check(key, &was, &asked, met);
        }
        assert!(self.disk.records.values().all(|record| record.pending.is_none()));
        assert!(self.disk.records.keys().eq(self.managed.keys()), "{:?}", self.managed);
    }

    /// Follows one address through a run that ended, and checks what the owner finds there.
    fn check(&mut self, key: Key, was: &Disk, asked: &Asked, met: &mut Met) {
        let is_missing = asked.is_missing && was.live.is_empty();
        let (was, is) = (was.live.get(&key).copied(), self.disk.live.get(&key).copied());
        let before = self.managed.get(&key).copied();
        let why = format!("address {key} went from {was:?} to {is:?}, {before:?}");
        let (want, mode) = match asked.intents.get(&key) {
            None => return assert_eq!(is, was, "nobody asked: {why}"),
            Some(Intent::Release(how)) => {
                let holds = |m: &Managed| *how == Release::GiveBack && was == Some(m.wrote);
                let owed = self.managed.remove(&key).filter(holds);
                met.given_back += usize::from(owed.is_some());
                return assert_eq!(is, owed.map_or(was, |m| m.original), "given back: {why}");
            }
            Some(Intent::Declare { value, mode }) => (*value, *mode),
        };
        let is_enforced = mode == Mode::Enforce && before.is_some_and(|m| m.enforced);
        let is_ours = before.map_or(was.is_none(), |m| was == Some(m.wrote));
        if is_ours || is_enforced || is_missing {
            assert_eq!(is, Some(want), "not as declared: {why}");
            met.undone += usize::from(!is_ours);
        } else if is != was {
            assert_eq!(asked.agreed.get(&key), Some(&was), "nobody agreed: {why}");
            assert_eq!(is, Some(want), "{why}");
            met.replaced += 1;
        } else if is != Some(want) {
            met.kept += 1;
            if let (Mode::Local, Some(managed)) = (mode, self.managed.get_mut(&key)) {
                managed.enforced = false;
            }
            return;
        }
        // An app's value that is undone is no original, unless no run had changed anything there yet.
        let is_changed = |m: &Managed| m.original != Some(m.wrote);
        let original = match before {
            Some(m) if is_ours || is_missing || is_enforced && is_changed(&m) => m.original,
            Some(_) | None => was,
        };
        let enforced = mode == Mode::Enforce;
        self.managed.insert(key, Managed { original, wrote: want, enforced });
    }
}

#[test]
fn broken_runs_lose_no_value_and_end_as_whole_ones() {
    let mut met = Met::default();
    for case in 0..CASES {
        let mut history = History::new(case);
        for _ in 0..RUNS {
            history.step(&mut met);
        }
        let intents =
            history.disk.records.keys().map(|key| (*key, Intent::Release(Release::GiveBack)));
        let asked = Asked { intents: intents.collect(), ..Asked::default() };
        let was = std::mem::take(&mut history.disk);
        history.disk = asked.run(&was, None);
        for key in KEYS {
            history.check(key, &was, &asked, &mut met);
        }
        assert!(history.disk.records.is_empty());
    }
    let Met { broken, kept, replaced, undone, given_back } = met;
    let counts = [broken, kept, replaced, undone, given_back];
    assert!(counts.iter().all(|count| *count > CASES as usize / 2), "too rare: {counts:?}");
}
