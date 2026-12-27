//! Plays a change with something else going on at each of its steps.

use std::cell::{Cell, RefCell};
use std::panic::resume_unwind;
use std::rc::Rc;
use std::sync::mpsc::{Sender, channel};
use std::thread;

type AtStep = Box<dyn FnMut()>;

thread_local! {
    static AT_STEP: RefCell<Option<AtStep>> = const { RefCell::new(None) };
}

pub fn pass() {
    AT_STEP.with_borrow_mut(|at_step| {
        if let Some(at_step) = at_step {
            at_step();
        }
    });
}

/// Never comes, as a step to be killed at.
pub const NEVER: usize = usize::MAX;

/// A run that was killed. It ends when this is dropped, which has to wait until its folder is gone: only
/// then can its destructors tidy up nothing.
pub type Dead = Sender<()>;

/// Runs `change` with `at` called at each step, counted from 0, and gives how many there were. At the
/// step `killed` the run ends as one that was killed does: nothing it has yet to do happens.
#[allow(clippy::unwrap_used)]
pub fn play(
    killed: usize,
    mut at: impl FnMut(usize) + Send + 'static,
    change: impl FnOnce() + Send + 'static,
) -> (usize, Dead) {
    let (tell, told) = channel();
    let (dead, is_gone) = channel();
    let run = move || {
        let steps = Rc::new(Cell::new(0));
        let (step, killed_at) = (Rc::clone(&steps), tell.clone());
        AT_STEP.set(Some(Box::new(move || {
            at(step.get());
            if step.get() == killed {
                killed_at.send(killed).unwrap();
                let _ = is_gone.recv();
                resume_unwind(Box::new(()));
            }
            step.set(step.get() + 1);
        })));
        change();
        AT_STEP.set(None);
        tell.send(steps.get()).unwrap();
    };
    thread::spawn(run);
    (told.recv().unwrap(), dead)
}

/// The steps of a run at which the app saves, and the one at which the run is killed.
#[derive(Clone, Debug)]
pub struct Fate {
    pub saves: Vec<usize>,
    pub killed: usize,
}

pub const UNDISTURBED: Fate = Fate { saves: Vec::new(), killed: NEVER };

/// Calls `each` with every fate of a run in which an app saves at most `saves` times. `steps` plays the
/// run and says how many steps it had, since a save adds some.
pub fn fates(saves: usize, steps: &dyn Fn(&Fate) -> usize, each: &mut dyn FnMut(Fate)) {
    fn go(fate: Fate, left: usize, steps: &dyn Fn(&Fate) -> usize, each: &mut dyn FnMut(Fate)) {
        let count = steps(&fate);
        let last = fate.saves.last().copied().unwrap_or_default();
        // A kill before the last save would be the fate without it.
        for killed in (last..count).chain([NEVER]) {
            each(Fate { killed, ..fate.clone() });
        }
        for at in (last..count).filter(|_| left > 0) {
            let saves = [&fate.saves[..], &[at]].concat();
            go(Fate { saves, killed: NEVER }, left - 1, steps, each);
        }
    }
    go(UNDISTURBED, saves, steps, each);
}
