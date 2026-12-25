//! Runs every test of the Go package `internal/cli`. Each time one runs a command line, Go asks this
//! program to run it too, on what the folders held before, and compares the exit code, the output,
//! the questions, the programs and requests, and everything on disk with the history of each repository.

#![allow(clippy::expect_used, clippy::panic, clippy::unwrap_used)]

use std::collections::{BTreeMap, HashMap};
use std::ffi::{OsStr, OsString};
use std::io::{self, BufRead, Write, stdin, stdout};
use std::net::SocketAddr;
use std::path::PathBuf;
use std::process::ExitCode;
use std::sync::{Arc, Mutex};

use aqt_rig::{Machine, Person, Streams, run};
use rig_apply::Questions;
use rig_config::Secret;
use rig_state::Moment;
use rig_system::{Call, CallError, Programs, SystemPrograms, Why};
use rig_tools::{Asset, Http, Packing, Prompter, Tool};
use serde::Deserialize;
use serde_json::{Value, json};

/// Names the file that gets a line for each run.
const RUNS: &str = "AQT_RIG_RUST_CLI_RUNS";

/// How many runs of each finished command have to be compared, so comparing none is a failure.
const LEAST: &[(&str, usize)] = &[
    ("plan", 10),
    ("profiles", 4),
    ("validate", 40),
    ("status", 40),
    ("apply", 100),
    ("sync", 40),
    ("diff", 20),
    ("why", 15),
    ("hook", 20),
    ("init", 40),
    ("timer", 20),
    ("upgrade", 10),
    ("self-upgrade", 20),
    ("new", 40),
    ("module", 50),
    ("skill", 30),
    ("env", 20),
    ("tools", 10),
    ("pin", 15),
];

#[derive(Deserialize)]
struct Download {
    url: String,
    sha256: String,
    size: u64,
    program: String,
    packing: String,
}

#[derive(Deserialize)]
struct Input {
    args: Vec<String>,
    version: String,
    home: PathBuf,
    dir: PathBuf,
    hostname: String,
    env: BTreeMap<String, String>,
    terminal: bool,
    color: bool,
    now: Moment,
    executable: PathBuf,
    mapper: PathBuf,
    uid: u32,
    linger: PathBuf,
    has_programs: bool,
    interrupted: bool,
    server: SocketAddr,
    #[serde(deserialize_with = "base64")]
    root: Vec<u8>,
    downloads: HashMap<String, Download>,
    #[serde(deserialize_with = "base64")]
    stdin: Vec<u8>,
}

fn base64<'de, D: serde::Deserializer<'de>>(from: D) -> Result<Vec<u8>, D::Error> {
    use base64::Engine;
    let text = String::deserialize(from)?;
    base64::engine::general_purpose::STANDARD.decode(text).map_err(serde::de::Error::custom)
}

/// Tells Go what happens and waits for what it says to it. The scheduler is asked on a thread of its
/// own.
fn tell(event: &Value) -> Value {
    static ONE_AT_A_TIME: Mutex<()> = Mutex::new(());
    let _one = ONE_AT_A_TIME.lock().unwrap();
    println!("{event}");
    stdout().flush().unwrap();
    let mut line = String::new();
    stdin().lock().read_line(&mut line).unwrap();
    serde_json::from_str(&line).unwrap()
}

struct Terminal;

impl Terminal {
    fn ask(question: &str) -> io::Result<String> {
        let answer = tell(&json!({"ask": question}));
        answer["text"].as_str().map(str::to_owned).ok_or(io::ErrorKind::UnexpectedEof.into())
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

impl Person for Terminal {
    fn pick(&mut self, _: &str, answers: &[String]) -> io::Result<usize> {
        let picked = tell(&json!({"pick": answers}));
        let picked =
            picked["text"].as_str().and_then(|text| answers.iter().position(|a| a == text));
        picked.ok_or(io::ErrorKind::Interrupted.into())
    }

    fn mark(&mut self, _: &str, answers: &[String], _: &[bool]) -> io::Result<Vec<usize>> {
        let marked = tell(&json!({"pick": answers}));
        let marked = marked["text"].as_str().ok_or(io::ErrorKind::Interrupted)?;
        let marked = marked.lines().map(|text| answers.iter().position(|a| a == text).unwrap());
        Ok(marked.collect())
    }
}

/// The scheduler and the package managers of the Go test. Only node is the one of this machine.
struct Scripted {
    is_there: bool,
    real: SystemPrograms,
}

impl Programs for Scripted {
    fn find(&self, program: &str) -> Option<PathBuf> {
        self.real.find(program)
    }

    fn run(&self, call: &Call<'_>) -> Result<Vec<u8>, CallError> {
        if PathBuf::from(&call.program).file_stem() == Some(OsStr::new("node")) {
            return self.real.run(call);
        }
        let failed = |why, stderr: &str| {
            Err(CallError { command: call.to_string(), why, stderr: stderr.into() })
        };
        let missing = || Why::NotFound(call.program.to_string_lossy().into_owned());
        if !self.is_there {
            return failed(missing(), "");
        }
        let reply = tell(&json!({"run": call.to_string()}));
        if reply["not_found"] == true {
            return failed(missing(), "");
        }
        match reply["code"].as_i64() {
            Some(0) => Ok(reply["stdout"].as_str().unwrap_or_default().into()),
            code => {
                let code = i32::try_from(code.unwrap()).unwrap();
                failed(Why::Exit(code), reply["stderr"].as_str().unwrap_or_default())
            }
        }
    }
}

fn run_once() {
    let mut line = String::new();
    stdin().lock().read_line(&mut line).unwrap();
    let input: Input = serde_json::from_str(&line).unwrap();
    let mut machine = Machine::of_this_process();
    let (out, err) = (Arc::new(Mutex::new(Vec::new())), Arc::new(Mutex::new(Vec::new())));
    let Input { server, root, now, downloads, .. } = input;
    machine.version = input.version;
    machine.home = input.home;
    machine.folder = Some(input.dir);
    machine.hostname = input.hostname;
    machine.environment = input.env.into_iter().map(|(n, v)| (n.into(), v.into())).collect();
    machine.input = Box::new(io::Cursor::new(input.stdin));
    machine.streams = Streams { out: out.clone(), err: err.clone(), are_own: false };
    machine.terminal = input.terminal.then(|| Box::new(Terminal) as Box<dyn Person>);
    machine.has_color = input.color;
    machine.now = Arc::new(move || now);
    let is_there = input.has_programs;
    machine.programs = Some(Box::new(move |home, environment, interrupt| {
        let real = SystemPrograms::new(home.into(), environment.clone(), interrupt.clone());
        Box::new(Scripted { is_there, real })
    }));
    machine.executable = Some(input.executable).filter(|path| !path.as_os_str().is_empty());
    machine.hand_over = Box::new(|binary, args| {
        let args = args.iter().map(|arg| format!(" {}", arg.to_string_lossy()));
        let line = format!("{}{}", binary.display(), args.collect::<String>());
        let answer = tell(&json!({"hand": line}));
        match answer["error"].as_str() {
            Some(error) => Err(io::Error::other(error.to_owned())),
            None => Ok(answer["code"].as_u64().unwrap() as u8),
        }
    });
    machine.mapper = input.mapper;
    machine.uid = input.uid;
    machine.linger = Some(input.linger).filter(|path| !path.as_os_str().is_empty());
    machine.make_http = Box::new(move |_| Http::answered_by(server, &root));
    machine.download = Box::new(move |tool: Tool| {
        let download = downloads.get(tool.name())?;
        let named = || format!("{}{}", tool.name(), std::env::consts::EXE_SUFFIX);
        let program = Some(download.program.clone()).filter(|program| !program.is_empty());
        Some(Asset {
            url: download.url.clone(),
            sha256: download.sha256.clone(),
            size: download.size,
            packing: if download.packing == "zip" { Packing::Zip } else { Packing::TarGz },
            program: program.unwrap_or_else(named),
        })
    });
    if input.interrupted {
        machine.interrupt.raise();
    }
    let args = input.args.into_iter().map(OsString::from).collect();
    let exit = run(args, &mut machine);
    let kept = |bytes: &Mutex<Vec<u8>>| {
        use base64::Engine;
        base64::engine::general_purpose::STANDARD.encode(&*bytes.lock().unwrap())
    };
    let done = json!({"exit": exit, "stdout": kept(&out), "stderr": kept(&err)});
    println!("{}", json!({ "done": done }));
}

fn main() -> ExitCode {
    // tsc starts the program of the repo it checks, which is this one here.
    if let Some(ended) = aqt_rig::answer_typescript(&Machine::of_this_process()) {
        return ended;
    }
    if std::env::var_os("AQT_RIG_CLI_ONCE").is_some() {
        run_once();
        return ExitCode::SUCCESS;
    }
    let only = std::env::args().skip(1).find(|arg| !arg.starts_with('-'));
    let tests = only.clone().unwrap_or_else(|| "^Test".into());
    let runs = tempfile::NamedTempFile::new().unwrap();
    let status = rig_oracle::go()
        .args(["test", "-count=1", "-timeout", "30m", "-run", &tests, "./internal/cli"])
        .env("AQT_RIG_RUST_CLI", std::env::current_exe().unwrap())
        .env(RUNS, runs.path())
        .status()
        .expect("start go, which the tests that compare with Go need on the PATH");
    let mut counts: BTreeMap<String, usize> = BTreeMap::new();
    for line in std::fs::read_to_string(runs.path()).unwrap().lines() {
        *counts.entry(line.into()).or_default() += 1;
    }
    let total = |kind: &str| {
        counts.iter().filter(|(line, _)| line.starts_with(kind)).map(|(_, n)| n).sum::<usize>()
    };
    let (compared, others) = (total("compared"), total("not"));
    println!("compared {compared} runs with Go, and {others} were not compared");
    counts.iter().for_each(|(line, n)| println!("{n:>5}  {line}"));
    let mut has_enough = true;
    for (name, least) in LEAST {
        let n = counts.get(&format!("compared: {name}")).copied().unwrap_or_default();
        if only.is_none() && n < *least {
            println!("compared only {n} runs of {name}, of at least {least}");
            has_enough = false;
        }
    }
    // Git started the program there, so no Go test failed for it.
    let is_same = total("differs") == 0;
    if status.success() && is_same && has_enough { ExitCode::SUCCESS } else { ExitCode::FAILURE }
}
