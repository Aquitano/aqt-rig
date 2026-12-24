//! A Hub on this machine that answers as a test says, and a machine whose worker talks to it.
#![allow(dead_code, clippy::panic, clippy::unwrap_used, reason = "every test uses a part of it")]

use std::fs;
use std::io::{BufRead, BufReader, Read, Write};
use std::net::{TcpListener, TcpStream};
use std::path::{Path, PathBuf};
use std::process::Command;
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::{Arc, Condvar, Mutex};
use std::thread::{self, JoinHandle};
use std::time::{Duration, Instant};

use argus_worker::{Host, Log, Setup, Stop, Timing, Worker};
use rig_system::{Call, CallError, Programs, Why};
use rig_tools::{Environment, Http, Interrupt};
use rig_worker::{Authority, Standalone};
use serde_json::{Value, json};
use tempfile::TempDir;

pub const TOKEN: &str = "worker-token-of-this-machine";
const PATIENCE: Duration = Duration::from_secs(30);

#[derive(Clone, Debug)]
pub struct Request {
    /// What follows `/api/worker/`.
    pub path: String,
    pub token: String,
    pub body: Value,
}

impl Request {
    pub fn is(&self, end: &str) -> bool {
        self.path.rsplit('/').next() == Some(end)
    }
}

pub enum Answer {
    Json(Value),
    Status(u16, &'static str, String),
    /// Closes the connection, as when an answer is lost.
    Lost,
    /// Holds the request open until this is set.
    Once(Arc<AtomicBool>, Value),
}

type Answers = dyn FnMut(&Request) -> Answer + Send;

struct Shared {
    seen: Mutex<Vec<Request>>,
    arrived: Condvar,
    answers: Mutex<Box<Answers>>,
}

pub struct Hub {
    pub address: String,
    shared: Arc<Shared>,
}

impl Hub {
    pub fn start(answers: impl FnMut(&Request) -> Answer + Send + 'static) -> Self {
        let listener = TcpListener::bind("127.0.0.1:0").unwrap();
        let address = format!("http://{}", listener.local_addr().unwrap());
        let shared = Arc::new(Shared {
            seen: Mutex::default(),
            arrived: Condvar::new(),
            answers: Mutex::new(Box::new(answers)),
        });
        let serves = Arc::clone(&shared);
        thread::spawn(move || {
            for stream in listener.incoming() {
                let shared = Arc::clone(&serves);
                thread::spawn(move || serve(stream.unwrap(), &shared));
            }
        });
        Self { address, shared }
    }

    pub fn seen(&self) -> Vec<Request> {
        self.shared.seen.lock().unwrap().clone()
    }

    pub fn of(&self, end: &str) -> Vec<Request> {
        self.seen().into_iter().filter(|request| request.is(end)).collect()
    }

    /// Waits until the requests so far give something.
    pub fn wait<T>(&self, what: &str, found: impl Fn(&[Request]) -> Option<T>) -> T {
        let end = Instant::now() + PATIENCE;
        let mut seen = self.shared.seen.lock().unwrap();
        loop {
            if let Some(found) = found(&seen) {
                return found;
            }
            let left = end.saturating_duration_since(Instant::now());
            assert!(!left.is_zero(), "no {what} in {:#?}", last(&seen));
            seen = self.shared.arrived.wait_timeout(seen, left).unwrap().0;
        }
    }

    /// The body of the first request that ends in `end`.
    pub fn first(&self, end: &str) -> Value {
        self.wait(end, |seen| Some(seen.iter().find(|request| request.is(end))?.body.clone()))
    }

    /// Waits for a heartbeat that comes after the ones so far.
    pub fn next_beat(&self) -> Value {
        let before = self.of("heartbeat").len();
        self.wait("another heartbeat", |seen| {
            let mut beats = seen.iter().filter(|request| request.is("heartbeat")).skip(before);
            Some(beats.next()?.body.clone())
        })
    }

    pub fn log_of_job(&self) -> String {
        self.of("output").iter().map(|part| part.body["log"].as_str().unwrap()).collect()
    }
}

fn last(seen: &[Request]) -> &[Request] {
    &seen[seen.len().saturating_sub(5)..]
}

fn serve(mut stream: TcpStream, shared: &Shared) {
    let mut reader = BufReader::new(stream.try_clone().unwrap());
    let mut line = String::new();
    if reader.read_line(&mut line).unwrap_or_default() == 0 {
        return;
    }
    let (mut length, mut token) = (0, String::new());
    loop {
        let mut header = String::new();
        if reader.read_line(&mut header).unwrap_or_default() == 0 {
            return;
        }
        let Some((name, value)) = header.trim().split_once(": ") else { break };
        match name.to_lowercase().as_str() {
            "content-length" => length = value.parse().unwrap(),
            "authorization" => token = value.strip_prefix("Bearer ").unwrap().into(),
            _ => {}
        }
    }
    let mut body = vec![0; length];
    reader.read_exact(&mut body).unwrap();
    let path = line.split(' ').nth(1).unwrap();
    let path = path.strip_prefix("/api/worker/").unwrap_or(path).to_owned();
    let request = Request { path, token, body: serde_json::from_slice(&body).unwrap() };
    let answer = shared.answers.lock().unwrap()(&request);
    shared.seen.lock().unwrap().push(request);
    shared.arrived.notify_all();
    let (status, headers, body) = match answer {
        Answer::Lost => return,
        Answer::Json(body) => (200, "", body.to_string()),
        Answer::Status(status, headers, body) => (status, headers, body),
        Answer::Once(is_time, body) => {
            while !is_time.load(Ordering::SeqCst) {
                thread::sleep(Duration::from_millis(5));
            }
            (200, "", body.to_string())
        }
    };
    let length = body.len();
    let _ = write!(
        stream,
        "HTTP/1.1 {status} Said\r\n{headers}Content-Length: {length}\r\nConnection: close\r\n\r\n{body}"
    );
}

/// The answers of a Hub that hands out `jobs` one after the other and otherwise has nothing to say.
pub fn hands_out(mut jobs: Vec<Value>) -> impl FnMut(&Request) -> Answer + Send {
    move |request| {
        Answer::Json(if request.is("claim") {
            if jobs.is_empty() { Value::Null } else { jobs.remove(0) }
        } else if request.is("heartbeat") {
            json!({ "cancel": [], "reserved": false, "queued": !jobs.is_empty() })
        } else {
            json!({ "cancel": false })
        })
    }
}

/// Programs that are all missing, so no test asks a scheduler or a graphics card.
pub struct Nothing;

impl Programs for Nothing {
    fn find(&self, _: &str) -> Option<PathBuf> {
        None
    }

    fn run(&self, call: &Call<'_>) -> Result<Vec<u8>, CallError> {
        let name = call.program.to_string_lossy().into_owned();
        Err(CallError {
            command: call.to_string(),
            why: Why::NotFound(name),
            stderr: String::new(),
        })
    }
}

/// A home folder with a repository, a config and a token.
pub struct Machine {
    folder: TempDir,
    pub log: Arc<Mutex<Vec<String>>>,
}

pub fn quick() -> Timing {
    Timing {
        beat: Duration::from_millis(300),
        scan: Duration::from_millis(500),
        lease: Duration::from_secs(20),
        replay: Duration::from_secs(20),
    }
}

impl Machine {
    pub fn new() -> Self {
        let machine = Self { folder: TempDir::new().unwrap(), log: Arc::default() };
        fs::create_dir(machine.repo()).unwrap();
        machine.git(&["init", "-q"]);
        fs::write(machine.repo().join("source.txt"), "committed\n").unwrap();
        machine.git(&["add", "."]);
        machine.git(&["commit", "-qm", "base"]);
        fs::write(machine.home().join("token"), format!("{TOKEN}\n")).unwrap();
        machine
    }

    pub fn home(&self) -> &Path {
        self.folder.path()
    }

    pub fn repo(&self) -> PathBuf {
        self.home().join("repo")
    }

    pub fn config(&self) -> PathBuf {
        self.home().join("worker.json")
    }

    pub fn git(&self, args: &[&str]) -> String {
        let mut git = Command::new("git");
        for (name, _) in std::env::vars_os() {
            if rig_sync::points_elsewhere(&name.to_string_lossy()) {
                git.env_remove(name);
            }
        }
        let identity = ["-c", "user.name=sample", "-c", "user.email=sample@example.org"];
        let config = ["-c", "commit.gpgSign=false", "-c", "core.autocrlf=false"];
        let output =
            git.args(identity).args(config).args(args).current_dir(self.repo()).output().unwrap();
        assert!(output.status.success(), "{args:?}: {}", String::from_utf8_lossy(&output.stderr));
        String::from_utf8(output.stdout).unwrap()
    }

    /// Writes a config whose jobs are the ignored tests of this program with these names.
    pub fn configure(&self, hub: &Hub, jobs: &[&str]) {
        let program = std::env::current_exe().unwrap();
        let command = |job: &str| json!([program, "--exact", job, "--ignored", "--nocapture"]);
        let jobs = jobs.iter().map(|job| ((*job).to_owned(), json!({ "command": command(job) })));
        let jobs: serde_json::Map<_, _> = jobs.collect();
        self.write(hub, &json!({ "projects": { "demo": { "repo": "repo", "jobs": jobs } } }));
    }

    pub fn write(&self, hub: &Hub, more: &Value) {
        let mut config = json!({
            "url": hub.address, "tokenFile": "token", "reserveGiB": 0, "onBattery": true,
        });
        config.as_object_mut().unwrap().extend(more.as_object().unwrap().clone());
        // A worker that reads while this writes would see half a config.
        let new = self.home().join("worker.json.new");
        fs::write(&new, config.to_string()).unwrap();
        fs::rename(new, self.config()).unwrap();
    }

    pub fn job(&self, id: u32, task: &str) -> Value {
        let commit = self.git(&["rev-parse", "HEAD"]);
        json!({
            "id": format!("{id:08}-0000-4000-8000-000000000000"),
            "project": "demo", "task": task, "commit": commit.trim(), "patch": "",
        })
    }

    pub fn standalone(&self) -> Authority {
        Authority::Standalone(Standalone::new(self.config()))
    }

    pub fn setup(&self, authority: Authority, timing: Timing) -> Setup {
        let mut variables: Vec<_> = std::env::vars_os().collect();
        variables.push(("ARGUS_TEST_SECRET".into(), "a-secret-of-the-service".into()));
        variables.push(("GIT_DIR".into(), self.home().join("elsewhere").into()));
        let environment: Environment = variables.into_iter().collect();
        let lines = Arc::clone(&self.log);
        let log: Log = Arc::new(move |line| lines.lock().unwrap().push(line.into()));
        Setup {
            config: self.config(),
            authority,
            host: Host::new(self.home().into(), environment.clone()),
            http: Http::new(&environment),
            programs: Box::new(Nothing),
            version: "test".into(),
            binary: std::env::current_exe().unwrap(),
            timing,
            log,
            interrupt: Interrupt::default(),
        }
    }

    pub fn start(&self, setup: Setup) -> Running {
        let (send, receive) = std::sync::mpsc::channel();
        let thread = thread::spawn(move || {
            let (worker, stop) = Worker::new(setup).unwrap();
            send.send(stop).unwrap();
            worker.run();
        });
        Running { stop: receive.recv().unwrap(), thread: Some(thread) }
    }

    pub fn run(&self) -> Running {
        self.start(self.setup(self.standalone(), quick()))
    }

    pub fn logged(&self) -> String {
        self.log.lock().unwrap().join("\n")
    }

    /// The job folders that are still there.
    pub fn job_folders(&self) -> Vec<PathBuf> {
        let configs = fs::read_dir(self.home().join(".argus-jobs")).unwrap();
        let folders = configs.flat_map(|config| fs::read_dir(config.unwrap().path()).unwrap());
        folders.map(|folder| folder.unwrap().path()).collect()
    }
}

/// A worker on a thread of its own, which ends with the test.
pub struct Running {
    pub stop: Stop,
    thread: Option<JoinHandle<()>>,
}

impl Running {
    /// Waits for a worker that ends by itself.
    pub fn join(mut self) {
        self.thread.take().unwrap().join().unwrap();
    }

    pub fn is_over(&self) -> bool {
        self.thread.as_ref().is_none_or(JoinHandle::is_finished)
    }
}

impl Drop for Running {
    fn drop(&mut self) {
        self.stop.stop();
        if let Some(thread) = self.thread.take() {
            let _ = thread.join();
        }
    }
}
