//! The scheduled task that runs the worker on Windows, with a Task Scheduler that only a test sees.
#![allow(clippy::unwrap_used)]

use std::cell::RefCell;
use std::fs;
use std::path::{Path, PathBuf};
use std::thread;
use std::time::Duration;

use argus_worker::{Manager, Registration, Service, ServiceError};
use rig_native::lock::Lock;
use rig_system::{Call, CallError, Programs, Why};
use serde_json::json;

/// Holds the lock of the worker while its task runs, as the worker does.
struct TaskScheduler {
    installed: PathBuf,
    lock: PathBuf,
    running: RefCell<Option<Lock>>,
    is_registered: RefCell<bool>,
    fails_to: Option<&'static str>,
    calls: RefCell<Vec<String>>,
}

impl TaskScheduler {
    fn new(home: &Path) -> Self {
        Self {
            installed: home.join(".local/share/argus").join(if cfg!(windows) {
                "argus-worker.exe"
            } else {
                "argus-worker"
            }),
            lock: home.join("worker.json.lock"),
            running: RefCell::default(),
            is_registered: RefCell::new(false),
            fails_to: None,
            calls: RefCell::default(),
        }
    }

    fn placed(&self) -> String {
        fs::read_to_string(&self.installed).unwrap_or_default()
    }
}

impl Programs for TaskScheduler {
    fn find(&self, _: &str) -> Option<PathBuf> {
        None
    }

    fn run(&self, call: &Call<'_>) -> Result<Vec<u8>, CallError> {
        let command = call.to_string();
        let exit = |code| {
            Err(CallError { command: String::new(), why: Why::Exit(code), stderr: String::new() })
        };
        let step = ["Unregister-", "Stop-", "Register-", "exit 2", "exit 1"]
            .into_iter()
            .find(|step| command.contains(step))
            .unwrap();
        self.calls.borrow_mut().push(format!("{step} {}", self.placed()));
        if self.fails_to == Some(step) {
            return exit(1);
        }
        match step {
            "Unregister-" => {
                self.running.take();
                self.is_registered.replace(false);
            }
            "Stop-" => {
                // The worker reports the jobs it ends before it lets go of its lock.
                if let Some(lock) = self.running.take() {
                    thread::spawn(move || {
                        thread::sleep(Duration::from_millis(300));
                        drop(lock);
                    });
                }
            }
            "Register-" => {
                self.is_registered.replace(true);
                self.running.replace(Some(Lock::take(&self.lock).unwrap()));
            }
            "exit 2" if !*self.is_registered.borrow() => return exit(2),
            "exit 1" if self.running.borrow().is_none() => return exit(1),
            _ => {}
        }
        Ok(Vec::new())
    }
}

fn manage(
    home: &Path,
    build: &str,
    tasks: &TaskScheduler,
    registration: Registration,
) -> Result<(), ServiceError> {
    let (config, binary) = (home.join("worker.json"), home.join(build));
    let text = json!({ "url": "https://hub.example", "tokenFile": "pending" });
    fs::write(&config, text.to_string()).unwrap();
    fs::write(&binary, build).unwrap();
    tasks.calls.borrow_mut().clear();
    let manager = Manager::TaskScheduler;
    Service {
        home,
        config: &config,
        binary: &binary,
        is_managed: false,
        manager,
        programs: tasks,
        expected_policy: None,
    }
    .manage(registration)
}

#[test]
fn install_replaces_the_worker_only_after_it_exited() {
    let home = tempfile::tempdir().unwrap();
    let home = home.path();
    let tasks = TaskScheduler::new(home);
    manage(home, "first", &tasks, Registration::Install).unwrap();
    manage(home, "second", &tasks, Registration::Install).unwrap();
    assert_eq!(*tasks.calls.borrow(), ["exit 2 first", "Stop- first", "Register- second"]);
    assert!(tasks.running.borrow().is_some());

    manage(home, "second", &tasks, Registration::Install).unwrap();
    assert_eq!(*tasks.calls.borrow(), ["exit 1 second"], "a current task was restarted");
    manage(home, "second", &tasks, Registration::Status).unwrap();
    manage(home, "third", &tasks, Registration::Status).unwrap_err();
}

#[test]
fn a_failed_first_install_unregisters_its_task_and_a_failed_upgrade_keeps_it() {
    let home = tempfile::tempdir().unwrap();
    let home = home.path();
    let mut tasks = TaskScheduler::new(home);
    tasks.fails_to = Some("Register-");
    manage(home, "first", &tasks, Registration::Install).unwrap_err();
    assert!(tasks.calls.borrow().last().unwrap().starts_with("Unregister-"));

    tasks.fails_to = None;
    manage(home, "first", &tasks, Registration::Install).unwrap();
    tasks.fails_to = Some("Stop-");
    manage(home, "second", &tasks, Registration::Install).unwrap_err();
    assert!(*tasks.is_registered.borrow() && tasks.running.borrow().is_some());
    assert_eq!(tasks.placed(), "first", "replaced a worker that could not be stopped");

    tasks.fails_to = None;
    let staged = format!("{}.new", tasks.installed.display());
    let _ = fs::remove_file(&staged);
    fs::create_dir(&staged).unwrap();
    manage(home, "third", &tasks, Registration::Install).unwrap_err();
    assert!(tasks.running.borrow().is_some(), "stopped a worker without having another one");
}
