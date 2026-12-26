//! Runs every test of the Go package `internal/apply`. Each time one applies a config, Go asks this
//! program to do the same on a copy of the home folder and the repo, at the same paths, and compares
//! the lines, the questions, the report and everything that is on disk afterwards.

#![allow(clippy::expect_used, clippy::panic, clippy::unwrap_used)]

use std::cell::{Cell, RefCell};
use std::collections::BTreeMap;
use std::ffi::OsStr;
use std::fs::OpenOptions;
use std::io::{self, BufRead, Write, stdin, stdout};
use std::path::PathBuf;
use std::process::ExitCode;
use std::sync::{Arc, Mutex};

use rig_apply::{
    Attendance, Attended, Env, Extent, Level, Options, Point, Questions, Report, Source, run,
};
use rig_config::{Config, Machine, NamedBy, Os, Repo, Secret, Tree};
use rig_native::process;
use rig_script::{Built, Limits, evaluate};
use rig_state::Moment;
use rig_sync::Git;
use rig_tools::{Environment, Http, Interrupt, Place, Prompter, Writers};
use serde::Deserialize;
use serde_json::value::RawValue;
use serde_json::{Value, json};

/// Names a file that gets a byte for each run compared, so comparing none is a failure.
const COUNT: &str = "AQT_RIG_APPLY_COUNT";
/// A run that stopped before its end counts only as that.
const KINDS: [(u8, &str, usize); 6] = [
    (b'r', "runs", 1000),
    (b'd', "dry runs", 1000),
    (b'u', "unattended runs", 500),
    (b's', "runs of settings", 1000),
    (b'x', "runs that stopped early", 10),
    (b'c', "runs cut off", 20),
];

#[derive(Deserialize)]
struct Plan {
    plan: Box<RawValue>,
    files: Vec<String>,
}

#[derive(Deserialize)]
struct Input {
    home: PathBuf,
    repo: PathBuf,
    profile: String,
    env: BTreeMap<String, String>,
    terminal: bool,
    unattended: bool,
    dry_run: bool,
    settings: bool,
    replace: bool,
    overwrite: Vec<String>,
    now: Moment,
    /// What `rig.ts` gives, for a test that made that up.
    built: Option<Plan>,
    not_chosen: bool,
    interrupt_on_output: bool,
    /// The point to end at, counted from 1, or 0 for none.
    cut: usize,
    /// The kind of point to end at.
    cut_at: String,
}

#[derive(Deserialize)]
struct Answer {
    #[serde(default)]
    interrupt: bool,
    #[serde(default)]
    text: Option<String>,
}

/// Tells Go what happens and waits for what it says to it.
fn tell(event: &Value) -> Answer {
    println!("{event}");
    stdout().flush().unwrap();
    let mut line = String::new();
    stdin().lock().read_line(&mut line).unwrap();
    serde_json::from_str(&line).unwrap()
}

struct Terminal;

impl Terminal {
    fn ask(question: &str) -> io::Result<String> {
        tell(&json!({"ask": question})).text.ok_or(io::ErrorKind::UnexpectedEof.into())
    }
}

impl Prompter for Terminal {
    fn line(&mut self, prompt: &str) -> io::Result<String> {
        Self::ask(prompt)
    }

    fn secret(&mut self, prompt: &str) -> io::Result<Secret<String>> {
        Self::ask(prompt).map(|answer| Secret::new(Vec::new(), answer))
    }
}

impl Questions for Terminal {
    fn confirm(&mut self, question: &str) -> io::Result<bool> {
        Self::ask(question).map(|answer| answer == "y")
    }
}

/// Takes the output of the steps, and may interrupt the run when some comes.
struct Output(Option<Interrupt>);

impl Write for Output {
    fn write(&mut self, bytes: &[u8]) -> io::Result<usize> {
        self.0.iter().for_each(Interrupt::raise);
        Ok(bytes.len())
    }

    fn flush(&mut self) -> io::Result<()> {
        Ok(())
    }
}

fn apply_once() {
    let mut line = String::new();
    stdin().lock().read_line(&mut line).unwrap();
    let mut input: Input = serde_json::from_str(&line).unwrap();
    let inherited = std::env::vars_os().filter(|(name, _)| name != "LOGNAME");
    let set: Vec<_> = input.env.iter().map(|(n, value)| (n.as_str(), OsStr::new(value))).collect();
    let environment: Environment = process::environment(inherited, &set).into_iter().collect();
    let named_by = if input.not_chosen { NamedBy::Folder } else { NamedBy::Flag };
    let place = Place {
        home: input.home.clone(),
        repo: Repo { path: input.repo.clone(), named_by, skipped: None },
        environment: environment.clone(),
        interrupt: Interrupt::default(),
    };
    let interrupt = place.interrupt.clone();
    let output = Output(input.interrupt_on_output.then(|| interrupt.clone()));
    let output = Arc::new(Mutex::new(output));
    let built = RefCell::new(input.built.take());
    let mut config = || {
        Config::read(Tree::on_disk(&input.repo), || match built.take() {
            Some(Plan { plan, files }) => {
                let read = |file: String| {
                    let data = std::fs::read(input.repo.join(&file)).ok();
                    (file, data)
                };
                Ok(Built { plan, files: files.into_iter().map(read).collect() })
            }
            None => evaluate(&input.repo, Some(&input.home), &Limits::default(), &mut |_| {}),
        })
    };
    let mut print = |level: Level, label: &'static str, text: &str| {
        let level = level as u8;
        if tell(&json!({"line": {"level": level, "label": label, "text": text}})).interrupt {
            interrupt.raise();
        }
    };
    let passed = Cell::new(0);
    let mut passed = |point: Point| {
        passed.set(passed.get() + 1);
        let name = format!("{point:?}");
        if passed.get() == input.cut || name == input.cut_at {
            count(b'c');
            println!("{}", json!({"cut": name}));
            std::process::exit(0);
        }
    };
    let mut terminal = Terminal;
    let attendance = if input.unattended {
        Attendance::Unattended
    } else {
        Attendance::Attended(Attended {
            terminal: input.terminal.then_some(&mut terminal as &mut dyn Questions),
            replace_in_the_way: input.replace,
            overwrite: input.overwrite.clone(),
        })
    };
    let kind = match (input.settings, input.unattended, input.dry_run) {
        (true, _, _) => b's',
        (_, true, _) => b'u',
        (_, _, true) => b'd',
        (false, false, false) => b'r',
    };
    let extent = if input.settings { Extent::Settings } else { Extent::Everything };
    let git = Git::new(input.repo.clone(), "main".into(), None);
    let report = run(
        Env {
            place: &place,
            http: &Http::new(&environment),
            os: Os::current(),
            machine: &Machine::default(),
            profile: Some(input.profile.clone()).filter(|profile| !profile.is_empty()),
            writers: Writers::To { out: output.clone(), err: output },
            source: &git,
            head: place.repo.is_chosen().then(|| Source::head(&git)).flatten(),
            is_exact: true,
            config: &mut config,
            now: &|| input.now,
            print: &mut print,
            passed: &mut passed,
        },
        Options { attendance, extent, dry_run: input.dry_run },
    );
    count(if report.stopped.is_none() { kind } else { b'x' });
    println!("{}", json!({"done": told(&report)}));
}

fn told(report: &Report) -> Value {
    let changed = report.app_changed.iter().map(|changed| {
        let value = rig_native::doc::to_json(&changed.value).unwrap();
        json!({
            "target": changed.target, "key": changed.key.to_string(), "allowed": changed.allowed,
            "conflict": changed.conflict, "value": serde_json::from_str::<Value>(&value).unwrap(),
        })
    });
    json!({
        "result": report.result, "saved": report.saved, "profile": report.profile,
        "kept": report.kept, "app_changed": changed.collect::<Vec<_>>(), "items": report.items,
        "incomplete": report.incomplete,
        "stopped": report.stopped.as_ref().map(ToString::to_string),
    })
}

fn count(kind: u8) {
    let count = std::env::var_os(COUNT).unwrap();
    OpenOptions::new().append(true).open(count).unwrap().write_all(&[kind]).unwrap();
}

fn main() -> ExitCode {
    if std::env::var_os("AQT_RIG_APPLY_ONCE").is_some() {
        apply_once();
        return ExitCode::SUCCESS;
    }
    let only = std::env::args().skip(1).find(|arg| !arg.starts_with('-'));
    let tests = only.clone().unwrap_or_else(|| "^Test".into());
    let counted = tempfile::NamedTempFile::new().unwrap();
    let status = rig_oracle::go()
        .args(["test", "-count=1", "-timeout", "30m", "-run", &tests, "./internal/apply"])
        .env("AQT_RIG_RUST_APPLY", std::env::current_exe().unwrap())
        .env(COUNT, counted.path())
        .status()
        .expect("start go, which the tests that compare with Go need on the PATH");
    let compared = std::fs::read(counted.path()).unwrap();
    let mut enough = true;
    for (kind, name, least) in KINDS {
        let n = compared.iter().filter(|other| **other == kind).count();
        // The random stories make half of the runs, and Windows does not allow the links they need.
        let least = if cfg!(windows) { least / 2 } else { least };
        println!("compared {n} {name} with Go, of at least {least}");
        enough &= n >= least;
    }
    if status.success() && (enough || only.is_some()) {
        ExitCode::SUCCESS
    } else {
        ExitCode::FAILURE
    }
}
