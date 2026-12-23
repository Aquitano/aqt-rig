//! Programs that only record their calls, and dice.
#![allow(dead_code, clippy::panic, clippy::unwrap_used, reason = "every test uses a part of it")]

use std::cell::{Cell, RefCell};
use std::path::PathBuf;

use rig_system::{Call, CallError, Programs, Why};

/// How a program ends that never starts.
#[derive(Clone, Debug)]
pub enum End {
    Prints(String),
    Exits(i32, String),
    IsMissing,
    HangsUntilItsLimit,
}

/// Answers each call with the next end, and starts over after the last.
pub struct Script {
    ends: Vec<End>,
    next: Cell<usize>,
    pub ran: RefCell<Vec<Vec<String>>>,
    pub found: Option<PathBuf>,
}

impl Script {
    pub fn new(ends: Vec<End>) -> Self {
        Self { ends, next: Cell::new(0), ran: RefCell::default(), found: None }
    }

    pub fn lines(&self) -> Vec<String> {
        self.ran.borrow().iter().map(|call| call.join(" ")).collect()
    }
}

impl Programs for Script {
    fn find(&self, _: &str) -> Option<PathBuf> {
        self.found.clone()
    }

    fn run(&self, call: &Call<'_>) -> Result<Vec<u8>, CallError> {
        let words = [&call.program].into_iter().chain(&call.args);
        self.ran.borrow_mut().push(words.map(|word| word.to_str().unwrap().to_owned()).collect());
        let at = self.next.replace(self.next.get() + 1);
        let failed = |why, stderr: &str| {
            Err(CallError { command: call.to_string(), why, stderr: stderr.trim().into() })
        };
        match &self.ends[at % self.ends.len()] {
            End::Prints(text) => Ok(text.clone().into()),
            End::Exits(code, stderr) => failed(Why::Exit(*code), stderr),
            End::IsMissing => failed(Why::NotFound(call.program.to_str().unwrap().to_owned()), ""),
            End::HangsUntilItsLimit => match call.limit {
                Some(limit) => failed(Why::Deadline(limit), "mise ERROR Version: 1"),
                None => panic!("{call} would hang"),
            },
        }
    }
}

pub struct Dice(pub u64);

impl Dice {
    pub fn below(&mut self, most: usize) -> usize {
        self.0 =
            self.0.wrapping_mul(6_364_136_223_846_793_005).wrapping_add(1_442_695_040_888_963_407);
        usize::try_from(self.0 >> 33).unwrap() % most
    }

    pub fn hits(&mut self, one_in: usize) -> bool {
        self.below(one_in) == 0
    }

    pub fn one<T: Clone>(&mut self, from: &[T]) -> T {
        from[self.below(from.len())].clone()
    }
}
