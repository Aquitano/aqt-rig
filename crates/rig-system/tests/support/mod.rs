//! Programs that only record their calls, and dice.
#![allow(dead_code, clippy::panic, clippy::unwrap_used, reason = "every test uses a part of it")]

use std::cell::{Cell, RefCell};
use std::io::Write;
use std::path::{Path, PathBuf};
use std::process::{Command, Stdio};

use rig_system::{Call, CallError, Programs, Why};

/// How a program ends that never starts.
#[derive(Clone, Debug)]
pub enum End {
    Prints(String),
    HangsUntilItsLimit,
}

/// Answers each call with the next end, and starts over after the last.
pub struct Script {
    ends: Vec<End>,
    next: Cell<usize>,
    pub ran: RefCell<Vec<Vec<String>>>,
}

impl Script {
    pub fn new(ends: Vec<End>) -> Self {
        Self { ends, next: Cell::new(0), ran: RefCell::default() }
    }

    pub fn lines(&self) -> Vec<String> {
        self.ran.borrow().iter().map(|call| call.join(" ")).collect()
    }
}

impl Programs for Script {
    fn find(&self, _: &str) -> Option<PathBuf> {
        None
    }

    fn run(&self, call: &Call<'_>) -> Result<Vec<u8>, CallError> {
        let words = [&call.program].into_iter().chain(&call.args);
        self.ran.borrow_mut().push(words.map(|word| word.to_str().unwrap().to_owned()).collect());
        let at = self.next.replace(self.next.get() + 1);
        match &self.ends[at % self.ends.len()] {
            End::Prints(text) => Ok(text.clone().into()),
            End::HangsUntilItsLimit => {
                let why = Why::Deadline(call.limit.unwrap_or_else(|| panic!("{call} would hang")));
                let stderr = "mise ERROR Version: 1".into();
                Err(CallError { command: call.to_string(), why, stderr })
            }
        }
    }
}

pub fn git(folder: &Path, args: &[&str], input: &[u8]) -> String {
    let mut git = Command::new("git");
    git.arg("-C").arg(folder).args(args);
    let names = std::env::vars_os().map(|(name, _)| name);
    for name in names.filter(|name| name.to_string_lossy().starts_with("GIT_")) {
        git.env_remove(name);
    }
    let mut git = git.stdin(Stdio::piped()).stdout(Stdio::piped()).spawn().unwrap();
    git.stdin.take().unwrap().write_all(input).unwrap();
    let output = git.wait_with_output().unwrap();
    assert!(output.status.success(), "git {args:?}");
    String::from_utf8(output.stdout).unwrap().trim().to_owned()
}

pub struct Dice(pub u64);

impl Dice {
    pub fn below(&mut self, most: usize) -> usize {
        self.0 =
            self.0.wrapping_mul(6_364_136_223_846_793_005).wrapping_add(1_442_695_040_888_963_407);
        usize::try_from(self.0 >> 33).unwrap() % most
    }

    pub fn one<T: Clone>(&mut self, from: &[T]) -> T {
        from[self.below(from.len())].clone()
    }
}
