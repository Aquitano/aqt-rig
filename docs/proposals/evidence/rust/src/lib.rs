//! An in-memory experiment using only the synthetic values from the Go test.
//! A held input has no claim and a written transaction cannot be written again.
//!
//! ```compile_fail,E0599
//! use rig_design_probe::Planned;
//! fn premature(p: Planned) { p.write(); }
//! ```
//!
//! ```compile_fail,E0382
//! use rig_design_probe::Claimed;
//! fn repeat(c: Claimed) { c.write(); c.write(); }
//! ```
//!
//! ```compile_fail,E0599
//! use rig_design_probe::Held;
//! fn release_unknown(h: Held) { h.claim(); }
//! ```
use serde::Deserialize;
use std::io::BufRead;

#[cfg(test)]
mod recovery;

type Value = u8;
const MISSING: Value = 0;

#[derive(Clone, Copy, PartialEq, Debug, Deserialize)]
#[serde(rename_all = "PascalCase")]
struct Record {
    enforced: bool,
    before: Value,
    base: Value,
    pending: Option<Value>,
}

impl Record {
    fn found(live: Value) -> Self {
        Self {
            before: live,
            base: live,
            pending: None,
            enforced: false,
        }
    }
    fn settle(mut self, live: Value) -> Self {
        if self.pending.take() == Some(live) {
            self.base = live
        }
        self
    }
}

#[derive(Clone, Copy, Debug, Deserialize, PartialEq)]
#[serde(rename_all = "lowercase")]
enum Mode {
    Pure,
    File,
    Keep,
    Room,
    Enforce,
    Blocked,
}

#[derive(Debug, Deserialize)]
#[serde(rename_all = "PascalCase")]
struct Input {
    mode: Mode,
    record: Option<Record>,
    live: Value,
    want: Option<Value>,
    yes: Option<Value>,
    overwrite: bool,
    gone: bool,
}

#[derive(Debug, Copy, Clone)]
enum Basis {
    First(Record),
    Existing(Record),
}

#[derive(Debug)]
enum Change {
    Write {
        to: Value,
        basis: Basis,
        reset: bool,
    },
    Found(Record),
    Settle(Option<Value>),
    GiveBack(Value),
    Release,
    InTheWay,
    ChangedOutside,
    Conflict,
    ChangedSince,
}

// The flag layout is used only for comparing results with Go.
#[derive(Debug, PartialEq, Default, Deserialize)]
#[serde(rename_all = "PascalCase")]
struct Decision {
    outcome: u8,
    write: Value,
    writes: bool,
    claim: Option<Record>,
    base: Value,
    rebase: bool,
    drop: bool,
    reset: bool,
}

impl Change {
    fn project(&self) -> Decision {
        use Change::*;
        let rest = Decision::default();
        match *self {
            Write { to, basis, reset } => Decision {
                outcome: 1,
                write: to,
                writes: true,
                claim: match basis {
                    Basis::First(r) => Some(r),
                    Basis::Existing(_) => None,
                },
                base: to,
                rebase: true,
                reset,
                ..rest
            },
            Found(r) => Decision {
                outcome: 2,
                claim: Some(r),
                ..rest
            },
            Settle(base) => Decision {
                outcome: 3,
                base: base.unwrap_or_default(),
                rebase: base.is_some(),
                ..rest
            },
            GiveBack(to) => Decision {
                outcome: 4,
                writes: true,
                write: to,
                drop: true,
                ..rest
            },
            Release => Decision {
                outcome: 5,
                drop: true,
                ..rest
            },
            InTheWay => Decision { outcome: 6, ..rest },
            ChangedOutside => Decision { outcome: 7, ..rest },
            Conflict => Decision { outcome: 8, ..rest },
            ChangedSince => Decision {
                outcome: 9,
                drop: true,
                ..rest
            },
        }
    }
}

fn release(mode: Mode, record: Option<Record>, live: Value) -> Change {
    use Change::*;
    if mode == Mode::Keep
        || mode == Mode::Room && !record.is_some_and(|r| r.before == MISSING && r.base == live)
    {
        return Release;
    }
    match record {
        None => Settle(None),
        Some(r) if r.before == live || r.before == r.base => Release,
        Some(r) if live == r.base => GiveBack(r.before),
        Some(_) => ChangedSince,
    }
}

fn declare(input: &Input, mut record: Option<Record>, to: Value) -> Change {
    use Change::*;
    let live = input.live;
    let yes = input.yes == Some(live);
    let adopt = input.mode == Mode::Enforce;
    let enforced = adopt && record.is_some_and(|r| r.enforced);
    let overwrite = input.overwrite || (input.mode != Mode::Pure && input.gone);
    if adopt && !enforced && yes {
        record = None
    }
    if to == live {
        return if record.is_some() {
            Settle(Some(to))
        } else {
            Found(Record::found(live))
        };
    }
    let Some(r) = record else {
        return if live == MISSING || yes || overwrite {
            Write {
                to,
                basis: Basis::First(Record::found(live)),
                reset: false,
            }
        } else {
            InTheWay
        };
    };
    if live == r.base {
        return Write {
            to,
            basis: Basis::Existing(r),
            reset: false,
        };
    }
    if adopt && !enforced && !overwrite {
        return InTheWay;
    }
    let untouched = !input.gone && r.before == r.base;
    if enforced || overwrite || (yes && untouched && to != r.base) {
        let basis = if untouched {
            Basis::First(Record {
                enforced,
                ..Record::found(live)
            })
        } else {
            Basis::Existing(r)
        };
        Write {
            to,
            basis,
            reset: enforced && !input.gone,
        }
    } else if to == r.base {
        ChangedOutside
    } else if untouched {
        InTheWay
    } else {
        Conflict
    }
}

#[derive(Clone, Copy, Debug, PartialEq, Deserialize)]
#[serde(rename_all = "PascalCase")]
struct Snapshot {
    value: Value,
    record: Option<Record>,
    saves: u8,
    writes: u8,
}

#[derive(Debug, PartialEq)]
pub enum Held {
    Unknown,
    Unreadable,
    Waiting,
    Refused,
    ShapeBlocked,
}

pub struct Planned {
    state: Snapshot,
    change: Change,
    enforce: bool,
}
pub struct Claimed(Planned);
pub struct Written(Planned);

fn plan(ready: Result<&Input, Held>) -> Result<Planned, Held> {
    let input = ready?;
    if input.mode == Mode::Blocked {
        return Err(Held::ShapeBlocked);
    }
    let settled = input.record.map(|r| r.settle(input.live));
    let change = match input.want {
        None => release(input.mode, settled, input.live),
        Some(want) => declare(input, settled, want),
    };
    Ok(Planned {
        state: Snapshot {
            value: input.live,
            record: input.record,
            saves: 0,
            writes: 0,
        },
        change,
        enforce: input.mode == Mode::Enforce,
    })
}

impl Planned {
    pub fn claim(mut self) -> Claimed {
        let s = &mut self.state;
        let old = s.record;
        s.record = s.record.map(|r| r.settle(s.value));
        let writes = matches!(self.change, Change::Write { .. } | Change::GiveBack(_));
        match self.change {
            Change::Write { to, basis, .. } => {
                let (Basis::First(mut r) | Basis::Existing(mut r)) = basis;
                r.pending = Some(to);
                r.enforced = self.enforce;
                s.record = Some(r);
            }
            Change::Found(r) => s.record = Some(r),
            _ => {}
        }
        if writes || matches!(self.change, Change::Found(_)) || old != s.record {
            s.saves += 1
        }
        Claimed(self)
    }
}

impl Claimed {
    pub fn write(self) -> Written {
        let mut p = self.0;
        if let Change::Write { to, .. } | Change::GiveBack(to) = p.change {
            p.state.value = to;
            p.state.writes += 1;
        }
        Written(p)
    }
}

impl Written {
    fn base(self) -> Snapshot {
        use Change::*;
        let mut p = self.0;
        let old = p.state.record;
        let drop = matches!(p.change, GiveBack(_) | Release | ChangedSince);
        if drop {
            p.state.record = None
        } else if let Some(r) = &mut p.state.record {
            match p.change {
                Write { to, .. } | Settle(Some(to)) => {
                    r.base = to;
                    r.pending = None;
                    r.enforced = p.enforce;
                }
                Found(_) => r.enforced = p.enforce,
                InTheWay | ChangedOutside | Conflict if !p.enforce => r.enforced = false,
                _ => {}
            }
        }
        if drop || old != p.state.record {
            p.state.saves += 1
        }
        p.state
    }
}

#[derive(Deserialize)]
#[serde(rename_all = "PascalCase")]
struct Row {
    input: Input,
    decision: Decision,
    blocked: bool,
    stages: Option<[Snapshot; 3]>,
}

pub fn compare(rows: impl BufRead) {
    let mut count = 0;
    for line in rows.lines() {
        let row: Row = serde_json::from_str(&line.unwrap()).unwrap();
        let input = &row.input;
        count += 1;
        match plan(Ok(input)) {
            Err(Held::ShapeBlocked) => {
                // Today's engine still settles pending state on blocked declarations.
                let settled = input.record.map(|r| r.settle(input.live));
                let claimed = Snapshot {
                    value: input.live,
                    record: settled,
                    saves: u8::from(settled != input.record),
                    writes: 0,
                };
                let mut based = claimed;
                if let Some(r) = &mut based.record {
                    based.saves += u8::from(r.enforced);
                    r.enforced = false;
                }
                assert!(row.blocked);
                assert_eq!(row.decision, Change::InTheWay.project());
                assert_eq!(row.stages, Some([claimed, claimed, based]), "{input:?}");
            }
            Err(other) => panic!("unexpected hold {other:?}"),
            Ok(p) => {
                assert!(!row.blocked);
                assert_eq!(row.decision, p.change.project(), "{input:?}");
                if input.mode == Mode::Pure {
                    assert!(row.stages.is_none());
                    continue;
                }
                let claimed = p.claim();
                let a = claimed.0.state;
                let written = claimed.write();
                let b = written.0.state;
                assert_eq!(row.stages, Some([a, b, written.base()]), "{input:?}");
            }
        }
    }
    assert!(count > 0);
    println!("Rust matched {count} Go cases");
}

#[test]
fn uncertain_inputs_do_not_plan() {
    for h in [
        Held::Unknown,
        Held::Unreadable,
        Held::Waiting,
        Held::Refused,
        Held::ShapeBlocked,
    ] {
        assert!(plan(Err(h)).is_err());
    }
}
