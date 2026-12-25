//! Every decision for one address, compared with what the Go engine does.

#![allow(clippy::unwrap_used)]

mod common;

use std::cell::RefCell;
use std::rc::Rc;

use common::{Disk, Faults, File, Saved, Value};
use rig_domain::{Address, Authority, Decision, Intent, Kept, Mode, Plan, Record, Release};
use serde::Deserialize;

#[derive(Clone, Copy, Debug, Deserialize)]
#[serde(rename_all = "PascalCase")]
struct GoRecord {
    enforced: bool,
    before: u8,
    base: u8,
    pending: Option<u8>,
}

#[derive(Clone, Copy, Debug, Deserialize, PartialEq)]
#[serde(rename_all = "kebab-case")]
enum Policy {
    Enforce,
    Local,
    Blocked,
    GiveBack,
    Keep,
    MakeRoom,
}

#[derive(Clone, Copy, Debug, Deserialize)]
#[serde(rename_all = "kebab-case")]
enum GoAuthority {
    Normal,
    Overwrite,
    StoreMissing,
}

#[derive(Debug, Deserialize)]
struct Question {
    policy: Policy,
    record: Option<GoRecord>,
    live: u8,
    want: u8,
    yes: Option<u8>,
    authority: GoAuthority,
}

#[derive(Debug, Deserialize)]
struct Moment {
    live: u8,
    record: Option<GoRecord>,
    saves: u8,
    writes: u8,
}

#[derive(Debug, Deserialize)]
struct Answer {
    question: Question,
    outcome: String,
    reset: bool,
    moments: [Moment; 3],
}

fn value(number: u8) -> Option<Value> {
    (number != 0).then_some(Value(number))
}

fn record(go: GoRecord) -> Record<Value> {
    Record {
        before: value(go.before),
        base: value(go.base),
        pending: go.pending.map(Value),
        enforced: go.enforced,
    }
}

fn outcome(decision: &Decision<Value>) -> &'static str {
    match decision {
        Decision::Write { .. } => "wrote",
        Decision::Adopt(_) => "found, already as declared",
        Decision::InStep(_) | Decision::Nothing => "settled",
        Decision::GiveBack(_) => "gave back what was there before",
        Decision::Release => "released, left as it is",
        Decision::Abandon => "kept, changed since aqt-rig wrote it",
        Decision::Keep(Kept::InTheWay | Kept::Blocked) => "kept, something else is in the way",
        Decision::Keep(Kept::ChangedOutside) => "kept, changed outside aqt-rig",
        Decision::Keep(Kept::Conflict) => "kept, changed outside aqt-rig and in the config",
    }
}

fn address(question: &Question) -> Address<u8, Value> {
    let declare = |mode| Intent::Declare { value: Value(question.want), mode };
    Address {
        key: 0,
        intent: match question.policy {
            Policy::Enforce => declare(Mode::Enforce),
            Policy::Local | Policy::Blocked => declare(Mode::Local),
            Policy::GiveBack => Intent::Release(Release::GiveBack),
            Policy::Keep => Intent::Release(Release::Keep),
            Policy::MakeRoom => Intent::Release(Release::MakeRoom { needed_by: 1 }),
        },
        record: question.record.map(record),
        agreed: question.yes.map(value),
    }
}

/// The intended differences from Go are asserted here and explained in docs/adr/0001.
fn compare(answer: &Answer) {
    let question = &answer.question;
    let start = Disk {
        live: value(question.live).map(|v| (0, v)).into_iter().collect(),
        records: question.record.map(|r| (0, record(r))).into_iter().collect(),
        ..Disk::default()
    };
    let disk = Rc::new(RefCell::new(start.clone()));
    let blocked = question.policy == Policy::Blocked;
    let authority = match question.authority {
        GoAuthority::Normal => Authority::Normal,
        GoAuthority::Overwrite => Authority::Overwrite,
        GoAuthority::StoreMissing => Authority::StoreMissing,
    };
    let file = File::read(&disk, Faults::default(), blocked);
    let plan = Plan::new(file, vec![address(question)], authority);
    assert_eq!(*disk.borrow(), start, "a plan changed something: {answer:?}");
    let decision = plan.decided()[0].decision.clone();
    assert_eq!(outcome(&decision), answer.outcome, "{answer:?}");
    assert_eq!(matches!(decision, Decision::Write { reset: true, .. }), answer.reset, "{answer:?}");

    let claimed = plan.claim(Saved { disk: disk.clone(), faults: Faults::default() }).unwrap();
    let after_claim = disk.borrow().clone();
    let written = claimed.write().unwrap();
    let after_write = disk.borrow().clone();
    written.settle().unwrap();
    let after_settle = disk.borrow().clone();

    if blocked {
        assert_eq!(after_settle, start, "a blocked address keeps its record as it was: {answer:?}");
        return;
    }
    for (rust, go) in [after_claim, after_write, after_settle].iter().zip(&answer.moments) {
        let mut wanted = go.record.map(record);
        let mut saves = go.saves;
        if matches!(decision, Decision::Adopt(_)) && question.policy == Policy::Enforce {
            // Go saves an adopted record twice, first without its mode.
            wanted = wanted.map(|r| Record { enforced: true, ..r });
            saves = 1;
        }
        if question.record.is_none() && decision == Decision::Release {
            // Go saves once more to drop a record that is not there.
            saves = 0;
        }
        assert_eq!(rust.live.get(&0).copied(), value(go.live), "{answer:?}");
        assert_eq!(rust.records.get(&0), wanted.as_ref(), "{answer:?}");
        assert_eq!((rust.saves, rust.writes), (saves, go.writes), "{answer:?}");
    }
}

#[test]
fn every_decision_for_one_address_matches_go() {
    let answers = rig_oracle::ask("./internal/engine", "TestOracleDecisions", &[]);
    let answers: Vec<Answer> =
        serde_json::Deserializer::from_slice(&answers).into_iter().map(Result::unwrap).collect();
    // 55 records, 3 live values with 2 authorities and one with a missing store, 4 answers, and
    // 2 wanted values for each of 3 declaring policies and none for each of 3 releasing ones.
    assert_eq!(answers.len(), 55 * 7 * 4 * 9);
    answers.iter().for_each(compare);
}
