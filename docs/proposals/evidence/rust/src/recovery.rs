//! Model one file with two independent addresses. The record array and
//! the live array each change atomically. No filesystem durability is assumed.
use super::*;

#[derive(Clone, Copy, PartialEq, Debug)]
struct Store {
    raw: [Value; 2],
    saved: [Option<Record>; 2],
}

const ORIGINAL: Store = Store {
    raw: [1, MISSING],
    saved: [None, None],
};
const DESIRED: [Option<Value>; 2] = [Some(2), Some(1)];

#[derive(Clone, Copy, PartialEq, Debug)]
enum Fault {
    None,
    SaveClaim,
    AfterClaim,
    Write,
    Race,
    Restore,
    AfterWrite,
    SaveBase,
    AfterBase,
}

impl Store {
    fn run(&mut self, wanted: [Option<Value>; 2], fault: Fault) -> Result<(), Fault> {
        let before = self.saved;
        let plans = [0, 1].map(|i| {
            plan(Ok(&Input {
                mode: Mode::File,
                record: before[i],
                live: self.raw[i],
                want: wanted[i],
                yes: Some(ORIGINAL.raw[i]),
                overwrite: false,
                gone: false,
            }))
            .unwrap()
        });

        if fault == Fault::SaveClaim {
            return Err(fault);
        }
        let claims = plans.map(Planned::claim);
        self.saved = claims.each_ref().map(|c| c.0.state.record);
        match fault {
            Fault::AfterClaim | Fault::Restore => return Err(fault),
            Fault::Write | Fault::Race => {
                if fault == Fault::Race {
                    self.raw[0] = 3;
                }
                self.saved = before;
                return Err(fault);
            }
            _ => {}
        }
        let written = claims.map(Claimed::write);
        self.raw = written.each_ref().map(|c| c.0.state.value);
        if matches!(fault, Fault::AfterWrite | Fault::SaveBase) {
            return Err(fault);
        }
        self.saved = written.map(|w| w.base().record);
        if fault == Fault::AfterBase {
            return Err(fault);
        }
        Ok(())
    }
}

#[test]
fn retry_and_give_back_after_interruption() {
    for point in [Fault::AfterClaim, Fault::AfterWrite, Fault::AfterBase] {
        let mut store = ORIGINAL;
        assert_eq!(store.run(DESIRED, point), Err(point));
        store.run(DESIRED, Fault::None).unwrap();
        assert_eq!(store.raw, [2, 1]);
        store.run([None, None], Fault::None).unwrap();
        assert_eq!(store, ORIGINAL);
    }
}

#[test]
fn failed_save_or_write_preserves_the_original() {
    for fault in [
        Fault::SaveClaim,
        Fault::Write,
        Fault::Race,
        Fault::Restore,
        Fault::SaveBase,
    ] {
        let mut store = ORIGINAL;
        assert_eq!(store.run(DESIRED, fault), Err(fault));
        match fault {
            Fault::SaveBase | Fault::Restore => {
                assert_eq!(
                    store.raw,
                    if fault == Fault::SaveBase {
                        [2, 1]
                    } else {
                        ORIGINAL.raw
                    }
                );
                assert_eq!(store.saved.map(|r| r.unwrap().pending), DESIRED);
                store.run([None, None], Fault::None).unwrap();
                assert_eq!(store, ORIGINAL);
            }
            Fault::Race => assert_eq!(
                store,
                Store {
                    raw: [3, MISSING],
                    ..ORIGINAL
                }
            ),
            _ => assert_eq!(store, ORIGINAL),
        }
    }
}
