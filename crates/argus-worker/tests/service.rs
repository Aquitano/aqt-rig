//! The registration of the worker, and the program itself.
#![cfg(unix)]
#![allow(clippy::unwrap_used)]

mod support;

use std::cell::{Cell, RefCell};
use std::fs;
use std::os::unix::fs::PermissionsExt;
use std::path::{Path, PathBuf};
use std::process::{Command, Stdio};
use std::thread;
use std::time::{Duration, Instant};

use argus_worker::{Manager, Registration, Service};
use rig_native::lock::Lock;
use rig_system::{Call, CallError, Programs, Why};
use serde_json::json;
use support::{Hub, Machine, TOKEN, hands_out};

/// A scheduler whose one service runs once started.
#[derive(Default)]
struct Scheduler {
    is_active: Cell<bool>,
    is_down: Cell<bool>,
    calls: RefCell<Vec<String>>,
}

struct TamperInstalled {
    path: PathBuf,
}

impl Programs for TamperInstalled {
    fn find(&self, _: &str) -> Option<PathBuf> {
        None
    }

    fn run(&self, _call: &Call<'_>) -> Result<Vec<u8>, CallError> {
        fs::write(&self.path, b"tampered").unwrap();
        Ok(Vec::new())
    }
}

impl Programs for Scheduler {
    fn find(&self, _: &str) -> Option<PathBuf> {
        None
    }

    fn run(&self, call: &Call<'_>) -> Result<Vec<u8>, CallError> {
        let command = call.to_string();
        self.calls.borrow_mut().push(command.clone());
        let has = |words: &[&str]| words.iter().any(|word| command.contains(word));
        let is_asked = has(&["is-active", " print "]);
        if self.is_down.get() || is_asked && !self.is_active.get() {
            return Err(CallError { command, why: Why::Exit(3), stderr: String::new() });
        }
        if has(&["bootout", "disable"]) {
            self.is_active.set(false);
        } else if has(&["restart", "--now", "bootstrap"]) {
            self.is_active.set(true);
        }
        Ok(Vec::new())
    }
}

const CONFIG: &str = r#"{"url":"https://hub.example","tokenFile":"pending"}"#;

/// A home folder with a config and a worker to install.
struct Files {
    folder: tempfile::TempDir,
    config: PathBuf,
    binary: PathBuf,
}

impl Files {
    fn new() -> Self {
        let folder = tempfile::tempdir().unwrap();
        let (config, binary) = (folder.path().join("worker.json"), folder.path().join("worker"));
        fs::write(&config, CONFIG).unwrap();
        fs::write(&binary, "worker").unwrap();
        Self { folder, config, binary }
    }

    fn managed<'a>(&'a self, programs: &'a dyn Programs) -> Service<'a> {
        Service {
            home: self.folder.path(),
            config: &self.config,
            binary: &self.binary,
            is_managed: true,
            manager: Manager::current().unwrap(),
            programs,
            expected_policy: None,
        }
    }
}

#[test]
fn install_places_the_worker_and_restarts_only_for_a_new_definition() {
    for manager in [Manager::Systemd, Manager::Launchd(501)] {
        let (files, scheduler) = (Files::new(), Scheduler::default());
        let service = Service { is_managed: false, manager, ..files.managed(&scheduler) };
        let build = |name: &str| {
            fs::write(service.home.join(name), name).unwrap();
            service.home.join(name)
        };
        let manage = |binary: &Path, registration| {
            scheduler.calls.borrow_mut().clear();
            Service { binary, ..service }.manage(registration)
        };
        let restarted = || {
            let calls = scheduler.calls.borrow();
            calls.iter().any(|call| call.contains("start ") || call.contains(" boot"))
        };
        let (first, second) = (build("first"), build("second"));
        let (path, definition) = service.definition().unwrap();
        let read = |path: &Path| fs::read_to_string(path).unwrap();

        scheduler.is_down.set(true);
        manage(&first, Registration::Install).unwrap_err();
        assert!(!path.exists(), "a failed first install left {}", path.display());
        scheduler.is_down.set(false);

        manage(&first, Registration::Install).unwrap();
        assert_eq!((read(&service.installed()), read(&path)), ("first".into(), definition.clone()));
        let mode = fs::metadata(service.installed()).unwrap().permissions().mode();
        assert_eq!(mode & 0o777, 0o700);
        manage(&first, Registration::Status).unwrap();
        manage(&second, Registration::Status).unwrap_err();

        manage(&second, Registration::Install).unwrap();
        assert_eq!(read(&service.installed()), "second");
        assert!(!restarted(), "{:?}", scheduler.calls);
        fs::write(&path, "an older definition").unwrap();
        scheduler.is_down.set(true);
        manage(&second, Registration::Install).unwrap_err();
        scheduler.is_down.set(false);
        manage(&second, Registration::Status).unwrap_err();
        manage(&second, Registration::Install).unwrap();
        assert!(read(&path) == definition && restarted(), "{:?}", scheduler.calls);

        manage(&second, Registration::Uninstall).unwrap();
        assert!(!path.exists() && !scheduler.is_active.get());
        assert_eq!(read(&service.installed()), "second");
        manage(&second, Registration::Uninstall).unwrap();
        assert!(scheduler.calls.borrow().is_empty());
    }
}

#[test]
fn a_managed_service_is_suspended_until_install_succeeds_and_stays_suspended_after_uninstall() {
    let (files, scheduler) = (Files::new(), Scheduler::default());
    let service = files.managed(&scheduler);
    let Service { home, config, .. } = service;
    let managed = rig_worker::ManagedWorker::new(files.config.clone());
    let policy = rig_worker::Policy::parse(&fs::read(config).unwrap(), config, home).unwrap();
    let digest = rig_worker::Digest::of(b"worker");

    scheduler.is_down.set(true);
    service.manage(Registration::Install).unwrap_err();
    assert!(matches!(managed.active(&policy, &digest), Err(rig_worker::Inactive::Suspended)));

    scheduler.is_down.set(false);
    service.manage(Registration::Install).unwrap();
    assert!(managed.active(&policy, &digest).is_ok());

    service.manage(Registration::Uninstall).unwrap();
    assert!(matches!(managed.active(&policy, &digest), Err(rig_worker::Inactive::Suspended)));
}

#[test]
fn managed_status_requires_the_current_activation() {
    let (files, scheduler) = (Files::new(), Scheduler::default());
    let service = files.managed(&scheduler);

    service.manage(Registration::Install).unwrap();
    service.manage(Registration::Status).unwrap();
    let unmanaged = Service { is_managed: false, ..service };
    for action in [Registration::Status, Registration::Install] {
        assert!(matches!(
            unmanaged.manage(action),
            Err(argus_worker::ServiceError::Inactive(rig_worker::Inactive::Managed))
        ));
    }
    let _ = rig_worker::ManagedWorker::new(files.config.clone()).withdraw().unwrap();
    assert!(matches!(
        service.manage(Registration::Status),
        Err(argus_worker::ServiceError::Inactive(rig_worker::Inactive::Suspended))
    ));

    service.manage(Registration::Install).unwrap();
    fs::write(
        &files.config,
        json!({ "url": "https://hub.example", "tokenFile": "pending", "onBattery": true })
            .to_string(),
    )
    .unwrap();
    assert!(matches!(
        service.manage(Registration::Status),
        Err(argus_worker::ServiceError::Inactive(rig_worker::Inactive::OtherPolicy))
    ));
}

#[test]
fn service_status_requires_the_exact_profile_policy_when_supplied() {
    let (files, scheduler) = (Files::new(), Scheduler::default());
    let expected_policy = Some(CONFIG.as_bytes());
    let service = Service { is_managed: false, expected_policy, ..files.managed(&scheduler) };
    service.manage(Registration::Install).unwrap();
    service.manage(Registration::Status).unwrap();

    let wrong = br#"{"url":"https://wrong.example"}"#;
    let service = Service { expected_policy: Some(wrong), ..service };
    assert!(matches!(
        service.manage(Registration::Status),
        Err(argus_worker::ServiceError::PolicyMismatch)
    ));
}

#[test]
fn managed_install_does_not_publish_when_the_installed_worker_changes() {
    let files = Files::new();
    let tamper =
        TamperInstalled { path: files.folder.path().join(".local/share/argus/argus-worker") };
    let expected_policy = Some(CONFIG.as_bytes());
    let service = Service { manager: Manager::Systemd, expected_policy, ..files.managed(&tamper) };
    assert!(matches!(
        service.manage(Registration::Install),
        Err(argus_worker::ServiceError::OtherWorker { .. })
    ));
    let Service { home, config, .. } = service;
    let policy = rig_worker::Policy::parse(&fs::read(config).unwrap(), config, home).unwrap();
    assert!(matches!(
        rig_worker::ManagedWorker::new(config.into())
            .active(&policy, &rig_worker::Digest::of(b"worker")),
        Err(rig_worker::Inactive::Suspended)
    ));
}

#[test]
fn the_program_checks_its_config_and_ends_well_when_it_is_told_to() {
    let machine = Machine::new();
    let hub = Hub::start(hands_out(Vec::new()));
    let program = |args: &[&str]| {
        let mut command = Command::new(env!("CARGO_BIN_EXE_argus-worker"));
        command.args(args).env("HOME", machine.home()).current_dir(machine.home());
        command
    };
    let check = || program(&["--config", "worker.json", "check"]).output().unwrap();
    assert_eq!(check().status.code(), Some(1));
    machine.write(&hub, &json!({ "projects": {} }));
    let output = check();
    let said = String::from_utf8(output.stdout).unwrap();
    assert!(output.status.success() && said.starts_with("argus-worker dev: check OK ("), "{said}");
    let managed = program(&["--config", "worker.json", "--managed", "check"]).output().unwrap();
    let said = String::from_utf8(managed.stderr).unwrap();
    assert_eq!(said, "aqt-rig has not activated this worker\n");
    assert_eq!(program(&["dance"]).output().unwrap().status.code(), Some(2));
    assert!(hub.seen().is_empty());

    let run = || {
        let mut run = program(&["--config", "worker.json", "run"]);
        run.stdout(Stdio::piped()).stderr(Stdio::piped()).spawn().unwrap()
    };
    let worker = run();
    hub.first("heartbeat");
    let second = run().wait_with_output().unwrap();
    assert!(String::from_utf8(second.stderr).unwrap().contains("another run holds the lock"));
    let id = i32::try_from(worker.id()).unwrap();
    let id = rustix::process::Pid::from_raw(id).unwrap();
    rustix::process::kill_process(id, rustix::process::Signal::TERM).unwrap();
    let output = worker.wait_with_output().unwrap();
    let said = [output.stdout, output.stderr].concat();
    assert!(output.status.success(), "{}", output.status);
    assert!(!String::from_utf8(said).unwrap().contains(TOKEN));

    fs::write(machine.home().join("worker.json.activation"), "{").unwrap();
    let unmanaged = check();
    assert_eq!(unmanaged.status.code(), Some(1));
    assert!(String::from_utf8(unmanaged.stderr).unwrap().contains("--managed"));
}

/// The Task Scheduler can stop conhost without the worker below it.
#[test]
fn a_scheduled_worker_ends_with_the_program_that_started_it() {
    let machine = Machine::new();
    let hub = Hub::start(hands_out(Vec::new()));
    machine.write(&hub, &json!({}));
    let mut host = Command::new("sh")
        .args(["-c", "\"$0\" --config worker.json service run; exit"])
        .arg(env!("CARGO_BIN_EXE_argus-worker"))
        .env("HOME", machine.home())
        .current_dir(machine.home())
        .stdout(Stdio::null())
        .stderr(Stdio::null())
        .spawn()
        .unwrap();
    hub.first("heartbeat");
    let lock = machine.home().join("worker.json.lock");
    let is_running = || Lock::take(&lock).is_err();
    assert!(is_running());
    host.kill().unwrap();
    host.wait().unwrap();
    let end = Instant::now() + Duration::from_secs(20);
    while is_running() {
        assert!(Instant::now() < end, "the worker outlived its host");
        thread::sleep(Duration::from_millis(20));
    }
}

#[cfg(target_os = "linux")]
#[test]
fn a_full_disk_under_the_log_ends_no_worker() {
    let machine = Machine::new();
    let hub = Hub::start(hands_out(Vec::new()));
    machine.write(&hub, &json!({ "projects": { "demo": { "repo": "missing", "jobs": {} } } }));
    let mut worker = Command::new(env!("CARGO_BIN_EXE_argus-worker"))
        .args(["--config", "worker.json", "run"])
        .env("HOME", machine.home())
        .current_dir(machine.home())
        .stderr(fs::File::create("/dev/full").unwrap())
        .spawn()
        .unwrap();
    // It says that the project has no commit before it sends this.
    hub.first("heartbeat");
    worker.kill().unwrap();
    worker.wait().unwrap();
}
