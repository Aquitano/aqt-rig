//! Check the actual transaction against ownership rules independently of the Go implementation.

#![allow(clippy::unwrap_used)]

mod common;

use std::cell::RefCell;
use std::rc::Rc;

use common::{Disk, Faults, File, Key, Saved, Value};
use rig_domain::{Address, Authority, Decision, Intent, Mode, Plan, Record, Release};

// Only equality matters. Fix the desired value and allow all four other slots to differ from it
// and from one another. Absence is distinct from every value.
const WANT: Value = Value(0);
const VALUES: [Option<Value>; 6] =
    [None, Some(WANT), Some(Value(1)), Some(Value(2)), Some(Value(3)), Some(Value(4))];

fn records() -> Vec<Option<Record<Value>>> {
    let mut records = vec![None];
    for before in VALUES {
        for base in VALUES {
            for pending in VALUES {
                for enforced in [false, true] {
                    records.push(Some(Record { before, base, pending, enforced }));
                }
            }
        }
    }
    records
}

fn plan(
    disk: &Rc<RefCell<Disk>>,
    intent: &Intent<Key, Value>,
    agreed: Option<Option<Value>>,
) -> Plan<File> {
    let record = disk.borrow().records.get(&0).cloned();
    let address = Address { key: 0, intent: intent.clone(), record, agreed };
    Plan::new(File::read(disk, Faults::default(), false), vec![address], Authority::Normal)
}

fn check(start: &Disk, intent: Intent<Key, Value>, consent: bool) {
    let disk = Rc::new(RefCell::new(start.clone()));
    let live = start.live.get(&0).copied();
    let record = start.records.get(&0);
    let proposed = plan(&disk, &intent, consent.then_some(live));
    let decision = proposed.decided()[0].decision.clone();
    if !consent {
        let stale = Some(live.is_none().then_some(WANT));
        assert_eq!(
            plan(&disk, &intent, stale).decided()[0].decision,
            decision,
            "{start:?} {intent:?}"
        );
    }
    assert_eq!(*disk.borrow(), *start);

    let saved = || Saved { disk: disk.clone(), faults: Faults::default() };
    let claim = proposed.claim(saved()).unwrap();
    let claimed = disk.borrow().clone();
    assert_eq!(claimed.live, start.live);
    if decision.writes() {
        assert!(claimed.saves > 0 && claimed.records.contains_key(&0), "{start:?} {intent:?}");
    }
    if let Decision::Write { .. } = decision {
        assert_eq!(claimed.records[&0].pending, Some(WANT));
    }
    let written = claim.write().unwrap();
    let changed = disk.borrow().clone();
    written.settle().unwrap();
    let end = disk.borrow().clone();
    assert_eq!(changed.live, end.live);
    assert!(end.records.values().all(|r| r.pending.is_none()));

    let ours = record.is_some_and(|r| live == r.base || (live.is_some() && live == r.pending));
    match intent {
        Intent::Declare { mode, .. } => {
            let adopted = mode == Mode::Enforce && record.is_some_and(|r| r.enforced);
            let new = record.is_none() && live.is_none();
            if !ours && !consent && !adopted && !new {
                assert_eq!(end.live, start.live, "{start:?} {intent:?}");
            }
            if decision.writes() || ours || new || adopted {
                assert_eq!(end.live.get(&0), Some(&WANT), "{start:?} {intent:?}");
            }
        }
        Intent::Release(how) => {
            let expected =
                if ours && how == Release::GiveBack { record.unwrap().before } else { live };
            assert_eq!(end.live.get(&0).copied(), expected, "{start:?} {intent:?}");
            assert!(end.records.is_empty());
        }
    }

    // Retry from each durable boundary. No second request for permission or concurrent edit.
    for cut in [claimed, changed, end.clone()] {
        *disk.borrow_mut() = cut.clone();
        plan(&disk, &intent, None).run(saved()).unwrap();
        let retried = disk.borrow();
        let why = || format!("{start:?} {intent:?} consent={consent} after {cut:?}");
        assert_eq!(retried.live, end.live, "{}", why());
        assert_eq!(retried.records, end.records, "{}", why());
    }
}

#[test]
fn normal_runs_preserve_edits_and_recover_at_every_durable_boundary() {
    for record in records() {
        for live in VALUES {
            let start = Disk {
                live: live.map(|v| (0, v)).into_iter().collect(),
                records: record.clone().map(|r| (0, r)).into_iter().collect(),
                ..Disk::default()
            };
            for mode in [Mode::Enforce, Mode::Local] {
                for consent in [false, true] {
                    check(&start, Intent::Declare { value: WANT, mode }, consent);
                }
            }
            for how in [Release::GiveBack, Release::Keep] {
                check(&start, Intent::Release(how), false);
            }
        }
    }
}

/// The declared value of an address that held `live`, with a late edit of an app after the run was cut
/// off and then a run that asks nobody. Nothing tells an edit before the write from one after it, so
/// both keep it, unless an earlier run enforced the address or only the owner's yes allowed the write.
#[test]
fn a_late_edit_after_a_cut_stays_unless_the_address_was_adopted() {
    let (mut kept, mut undone) = (0, 0);
    for record in records() {
        for live in VALUES {
            for (mode, consent) in [
                (Mode::Enforce, false),
                (Mode::Enforce, true),
                (Mode::Local, false),
                (Mode::Local, true),
            ] {
                let intent = Intent::Declare { value: WANT, mode };
                let start = Disk {
                    live: live.map(|v| (0, v)).into_iter().collect(),
                    records: record.clone().map(|r| (0, r)).into_iter().collect(),
                    ..Disk::default()
                };
                let cut = |after_write: bool, edit: Option<Value>| {
                    let disk = Rc::new(RefCell::new(start.clone()));
                    let saved = || Saved { disk: disk.clone(), faults: Faults::default() };
                    let proposed = plan(&disk, &intent, consent.then_some(live));
                    if !proposed.writes() {
                        return None;
                    }
                    let claimed = proposed.claim(saved()).unwrap();
                    if after_write {
                        drop(claimed.write().unwrap());
                    }
                    disk.borrow_mut().live = edit.map(|v| (0, v)).into_iter().collect();
                    // The second one shows that an edit is not only kept once.
                    for _ in 0..2 {
                        plan(&disk, &intent, None).run(saved()).unwrap();
                    }
                    let end = disk.borrow();
                    Some((end.live.get(&0).copied(), end.records.clone()))
                };
                let holds =
                    |r: &Record<Value>| live == r.base || live.is_some() && live == r.pending;
                let unasked = record.as_ref().map_or(live.is_none(), holds);
                let adopted = mode == Mode::Enforce
                    && (record.as_ref().is_some_and(|r| r.enforced) || !unasked);
                for edit in [None, Some(Value(5))] {
                    let Some(before) = cut(false, edit) else { continue };
                    let why = format!("{start:?} {intent:?} consent={consent} edit={edit:?}");
                    assert_eq!(Some(&before), cut(true, edit).as_ref(), "{why}");
                    if edit == live {
                        assert_eq!(before.0, Some(WANT), "no edit: {why}");
                    } else if adopted {
                        assert_eq!(before.0, Some(WANT), "{why}");
                        undone += 1;
                    } else if edit.is_some() {
                        assert_eq!(before.0, edit, "{why}");
                        kept += 1;
                    }
                }
            }
        }
    }
    assert!(kept > 100 && undone > 100, "{kept} kept, {undone} undone");
}
