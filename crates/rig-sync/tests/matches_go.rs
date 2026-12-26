//! Runs the numbered sync scenarios of the Go package. Each time one syncs a machine, Go asks this
//! program to do the same on a copy and compares the report, both histories and the status.

#![allow(clippy::expect_used, clippy::unwrap_used)]

use std::fs::OpenOptions;
use std::io::{Write, stdin, stdout};
use std::path::PathBuf;
use std::process::ExitCode;
use std::sync::atomic::AtomicBool;
use std::time::{Duration, SystemTime};

use rig_sync::{
    Attendance, Code, Git, Host, Options, RepoPath, Revision, RevisionView, Scope, SharedChange,
    State, Stopped, plan, run,
};
use serde::Deserialize;

/// Names a file that gets a byte for each sync compared, so comparing none is a failure. A dry run
/// has a byte of its own.
const COUNT: &str = "AQT_RIG_SYNC_COUNT";
const DRY_RUN: u8 = b'd';

#[derive(Deserialize)]
struct Change {
    file: String,
    key: String,
    path: String,
    content: String,
    conflict: bool,
    allowed: bool,
}

#[derive(Deserialize)]
struct Input {
    root: PathBuf,
    machine: String,
    version: String,
    signers: PathBuf,
    now: u64,
    no_push: bool,
    scheduled: bool,
    dry_run: bool,
    folders: Option<Vec<String>>,
    marks: Option<Vec<String>>,
    changes: Option<Vec<Change>>,
    keygen: PathBuf,
}

impl Host for Input {
    fn scope(&mut self) -> Result<Scope, Stopped> {
        let paths = |list: &mut Option<Vec<String>>| {
            list.take().unwrap_or_default().into_iter().map(RepoPath::new).collect()
        };
        let (folders, marks) = (paths(&mut self.folders), paths(&mut self.marks));
        Scope::read(&self.root, folders, marks)
            .map_err(|error| Stopped::new(State::Error, Code::Unexpected, error.to_string()))
    }

    /// Enough of a pin for the scenarios. The program has the whole rule.
    fn accepts(&mut self, rig_yaml: Option<&[u8]>) -> Result<(), Stopped> {
        let numbers = |version: &str| -> Option<Vec<u32>> {
            version
                .split(' ')
                .next()?
                .trim_start_matches('v')
                .split('.')
                .map(|part| part.parse().ok())
                .collect()
        };
        let text = String::from_utf8_lossy(rig_yaml.unwrap_or_default()).into_owned();
        let pin = text.lines().find_map(|line| line.strip_prefix("rig:"));
        let (Some(pin), Some(runs)) = (pin, numbers(&self.version)) else { return Ok(()) };
        let pin = pin.trim().trim_matches(['"', '\'']);
        let accepted = match pin.strip_prefix(">=") {
            Some(lowest) => numbers(lowest).is_some_and(|lowest| runs >= lowest),
            None => numbers(pin).is_some_and(|exact| runs == exact),
        };
        if accepted { Ok(()) } else { Err(Stopped::new(State::Blocked, Code::RigVersion, pin)) }
    }

    fn activate(&mut self, _: Option<&Revision>) -> Result<Vec<SharedChange>, Stopped> {
        self.preview(None)
    }

    fn preview(&mut self, _: Option<RevisionView<'_>>) -> Result<Vec<SharedChange>, Stopped> {
        let change = |change: Change| {
            let Change { file, key, path, content, conflict, allowed } = change;
            match (conflict, allowed) {
                (true, _) => SharedChange::Conflict { file, key },
                (false, false) => SharedChange::NotAllowed { file, key },
                (false, true) => SharedChange::Share {
                    file,
                    key,
                    path: RepoPath::new(path),
                    content: content.into_bytes(),
                },
            }
        };
        Ok(self.changes.take().unwrap_or_default().into_iter().map(change).collect())
    }
}

fn sync_once() {
    let mut input: Input = serde_json::from_reader(stdin()).unwrap();
    let keygen = Some(input.keygen.clone()).filter(|path| !path.as_os_str().is_empty());
    let git = Git::new(input.root.clone(), "main".into(), keygen);
    let (root, machine, signers) =
        (input.root.clone(), input.machine.clone(), input.signers.clone());
    let options = Options {
        root: &root,
        machine: &machine,
        signers: (!signers.as_os_str().is_empty()).then_some(&signers),
        now: SystemTime::UNIX_EPOCH + Duration::from_nanos(input.now),
        publish: !input.no_push,
        attendance: if input.scheduled { Attendance::Scheduled } else { Attendance::Unattended },
        stop: &AtomicBool::new(false),
    };
    let (report, kind) = if input.dry_run {
        (plan(&git, &mut input, &options), DRY_RUN)
    } else {
        (run(&git, &mut input, &options), b'.')
    };
    stdout().write_all(&serde_json::to_vec(&report).unwrap()).unwrap();
    let count = std::env::var_os(COUNT).unwrap();
    OpenOptions::new().append(true).open(count).unwrap().write_all(&[kind]).unwrap();
}

fn main() -> ExitCode {
    if std::env::var_os("AQT_RIG_SYNC_ONCE").is_some() {
        sync_once();
        return ExitCode::SUCCESS;
    }
    let count = tempfile::NamedTempFile::new().unwrap();
    let status = rig_oracle::go()
        .args(["test", "-count=1", "-timeout", "30m", "-run", "^Test", "./internal/sync"])
        .env("AQT_RIG_RUST_SYNC", std::env::current_exe().unwrap())
        .env(COUNT, count.path())
        .status()
        .expect("start go, which the tests that compare with Go need on the PATH");
    let compared = std::fs::read(count.path()).unwrap();
    let dry = compared.iter().filter(|kind| **kind == DRY_RUN).count();
    let real = compared.len() - dry;
    println!("compared {real} syncs and {dry} dry runs with Go");
    // Go runs its random syncs, which are most of the dry ones, only on Unix.
    let least_dry = if cfg!(windows) { 10 } else { 30 };
    if status.success() && real > 100 && dry > least_dry {
        ExitCode::SUCCESS
    } else {
        ExitCode::FAILURE
    }
}
