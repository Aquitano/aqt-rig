//! Histories of one machine that rolls back, is killed on the way and resumes, with a model of what the hold,
//! the checkout and the home folder are after each step. The seeds are fixed, so a case that fails does so
//! again.
#![cfg(unix)]
#![allow(clippy::unwrap_used)]

use std::collections::BTreeSet;
use std::fs;

mod common;

use common::Machine;
use fastrand::Rng;
use rig_native::records::StateFolder;
use rig_state::{Hold, Journal, RunEnd, RunId};

const CASES: u64 = 6;
const STEPS: usize = 9;

#[derive(Clone, Copy, Debug)]
struct Held {
    /// The commit, by its place in the history.
    target: usize,
    is_switching: bool,
    /// The checkout is detached at the target.
    is_away: bool,
}

#[derive(Clone, Copy, Debug, Eq, Ord, PartialEq, PartialOrd)]
enum Step {
    Commit,
    Apply,
    Sync,
    Resume,
    Rollback,
    /// Killed at the checkout of the target or at the one back to the branch, before or after it is made.
    CutRollback {
        on_return: bool,
        is_made: bool,
    },
    CutResume {
        is_made: bool,
    },
}

struct History {
    machine: Machine,
    rng: Rng,
    commits: Vec<String>,
    /// The commit whose content the home folder shows.
    applied: usize,
    held: Option<Held>,
    steps: Vec<String>,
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
        let mut history = Self {
            machine: Machine::new(),
            rng: Rng::with_seed(case),
            commits: Vec::new(),
            applied: 0,
            held: None,
            steps: vec![format!("case {case}")],
        };
        for _ in 0..2 {
            history.commit();
            history.ends(&["apply"], 0);
            history.applied = history.commits.len() - 1;
        }
        history
    }

    fn commit(&mut self) {
        let number = self.commits.len();
        let calls = format!(r#"m.text("~/.greeting", "{number}\n");"#);
        self.commits.push(self.machine.commit(&calls));
    }

    fn ends(&mut self, args: &[&str], code: i32) {
        let ended = self.machine.rig(args);
        assert_eq!(ended.status.code(), Some(code), "{args:?}: {ended:?}");
    }

    /// A run that a rollback can go back to, and the commit it applied.
    fn target(&mut self) -> (RunId, usize) {
        let runs = Journal::of(&StateFolder::of(self.machine.home())).runs().unwrap().runs;
        let whole = runs.iter().filter(|run| {
            run.is_exact && run.ended.is_some_and(|ended| ended.end == RunEnd::Complete)
        });
        let run = self.rng.choice(whole.collect::<Vec<_>>()).unwrap();
        let revision = run.revision.as_ref().unwrap().as_str();
        (run.id.clone(), self.commits.iter().position(|commit| commit == revision).unwrap())
    }

    fn next(&mut self) -> Step {
        let (on_return, is_made) = (self.rng.bool(), self.rng.bool());
        match (self.held, self.rng.u8(..10)) {
            (None, 0 | 1) => Step::Commit,
            (None, 2) => Step::Apply,
            (None, 3) => Step::Resume,
            (None, 4 | 5) => Step::Rollback,
            (None, _) => Step::CutRollback { on_return, is_made },
            (Some(Held { is_away: true, .. }), 0..5) => Step::CutResume { is_made },
            (Some(Held { is_away: false, .. }), 0 | 1) => Step::Commit,
            (Some(_), 4) => Step::Apply,
            (Some(_), 5) => Step::Sync,
            (Some(_), 6) => Step::Rollback,
            (Some(_), _) => Step::Resume,
        }
    }

    fn step(&mut self, step: Step) {
        self.steps.push(format!("{step:?} with {:?}, {} applied", self.held, self.applied));
        let last = self.commits.len() - 1;
        match (step, self.held) {
            (Step::Commit, _) => self.commit(),
            (Step::Apply, None) => {
                self.ends(&["apply"], 0);
                self.applied = last;
            }
            (Step::Apply, Some(_)) => self.ends(&["apply"], 3),
            (Step::Sync, _) => self.ends(&["sync", "--no-push"], 3),
            (Step::Rollback, None) => {
                let (id, target) = self.target();
                self.ends(&["rollback", &id.to_string()], 0);
                self.applied = target;
                self.held = Some(Held { target, is_switching: false, is_away: false });
            }
            (Step::Rollback | Step::CutRollback { .. }, Some(_)) => {
                let (id, _) = self.target();
                self.ends(&["rollback", &id.to_string()], 3);
            }
            (Step::CutRollback { on_return, is_made }, None) => {
                let (id, target) = self.target();
                let detach = format!("--detach {}", self.commits[target]);
                let checkout = if on_return { "main" } else { &detach };
                let args = ["rollback", &id.to_string()];
                self.machine.cut_off(&args, checkout, if is_made { r#""$git" "$@""# } else { ":" });
                if on_return {
                    self.applied = target;
                }
                self.held =
                    Some(Held { target, is_switching: true, is_away: on_return != is_made });
            }
            (Step::CutResume { is_made }, held) => {
                self.machine.cut_off(
                    &["resume"],
                    "main",
                    if is_made { r#""$git" "$@""# } else { ":" },
                );
                self.held = held.map(|held| Held { is_away: !is_made, ..held });
            }
            (Step::Resume, None) => self.ends(&["resume"], 1),
            (Step::Resume, Some(_)) => {
                self.ends(&["resume"], 0);
                (self.applied, self.held) = (last, None);
            }
        }
        self.check();
    }

    fn check(&self) {
        let Self { machine, commits, applied, held, .. } = self;
        let (last, is_away) = (commits.last().unwrap(), held.is_some_and(|held| held.is_away));
        assert_eq!(&machine.git(&["rev-parse", "main"]), last, "the branch moved");
        let (head, branch) = match held {
            Some(held) if is_away => (&commits[held.target], "(detached)"),
            Some(_) | None => (last, "main"),
        };
        // A change of the checkout would add a line, and sync would take it for the owner's.
        let status = machine.git(&["status", "--porcelain=v2", "--branch"]);
        assert_eq!(status, format!("# branch.oid {head}\n# branch.head {branch}"));
        let greeting = fs::read_to_string(machine.home().join(".greeting")).unwrap();
        assert_eq!(greeting, format!("{applied}\n"));
        let hold = Hold::read(&StateFolder::of(machine.home())).unwrap();
        assert_eq!(
            hold.map(|hold| (hold.branch, hold.target, hold.is_switching)),
            held.map(|held| ("main".into(), commits[held.target].clone(), held.is_switching))
        );
    }
}

#[test]
fn a_rollback_holds_until_a_resume_ends_wherever_either_was_killed() {
    let play = |case| {
        let mut history = History::new(case);
        let mut met = Vec::new();
        for _ in 0..STEPS {
            let step = history.next();
            history.step(step);
            met.push(step);
        }
        if history.held.is_some() {
            history.step(Step::Resume);
        }
        history.step(Step::Apply);
        met
    };
    let met: BTreeSet<_> = std::thread::scope(|scope| {
        let cases: Vec<_> = (0..CASES).map(|case| scope.spawn(move || play(case))).collect();
        cases.into_iter().flat_map(|case| case.join().unwrap()).collect()
    });
    // Five steps, a rollback killed at four places and a resume killed at two.
    assert_eq!(met.len(), 11, "a step never came: {met:?}");
}
