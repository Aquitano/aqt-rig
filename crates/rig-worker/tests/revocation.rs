//! A job that was withdrawn never starts, whichever process gets there first.

#![allow(clippy::unwrap_used)]

use std::fs;
use std::io::{BufRead, BufReader};
use std::path::{Path, PathBuf};
use std::process::{Child, Command, Stdio};
use std::sync::atomic::{AtomicBool, AtomicUsize, Ordering};
use std::time::Duration;
#[cfg(target_os = "linux")]
use std::time::Instant;

use rig_native::lock::Lock;
use rig_native::process::{Containment, Failure, Limits, Streams, Terminal};
use rig_worker::protocol::{Assignment, Offer};
use rig_worker::{
    ActivationError, Admitted, Assigned, Authority, Denied, Digest, Gate, Inactive, Job,
    LaunchError, ManagedWorker, OfferSet, Policy, Refused, Standalone, Started,
};
use serde_json::{Value, json};
use tempfile::TempDir;

const JOBS: [&str; 3] = ["build", "test", "typecheck"];
/// Tells the helper test at the end what to do, and where.
const TASK: &str = "RIG_WORKER_TEST_TASK";
const HOME: &str = "RIG_WORKER_TEST_HOME";

/// A machine with a managed worker.
struct Machine {
    home: PathBuf,
}

impl Machine {
    fn at(home: &Path) -> Self {
        Self { home: home.into() }
    }

    fn new(folder: &TempDir) -> Self {
        let machine = Self::at(folder.path());
        fs::write(machine.home.join("token"), "first\n").unwrap();
        machine.write(&config(&JOBS));
        machine
    }

    fn config(&self) -> PathBuf {
        self.home.join("worker.json")
    }

    fn write(&self, config: &str) {
        fs::write(self.config(), config).unwrap();
    }

    fn worker(&self) -> ManagedWorker {
        ManagedWorker::new(self.config())
    }

    fn binary() -> Digest {
        Digest::of(b"argus-worker")
    }

    fn policy(&self) -> Policy {
        Policy::parse(&fs::read(self.config()).unwrap(), &self.config(), &self.home).unwrap()
    }

    fn gate(&self) -> Gate {
        let authority = Authority::Managed { worker: self.worker(), binary: Self::binary() };
        Gate::new(authority, self.home.clone())
    }

    /// Withdraws, puts `config` in place and publishes, as an apply does.
    fn apply(&self, config: &str) {
        let withdrawn = self.worker().withdraw().unwrap();
        self.write(config);
        withdrawn.publish(&self.policy(), &Self::binary()).unwrap();
    }

    fn offers(&self) -> Result<OfferSet, Denied> {
        self.gate().grant().map(|grant| grant.offer(|_, _| Some("a".repeat(40))))
    }

    fn record(&self) -> PathBuf {
        self.home.join("worker.json.activation")
    }

    fn state(&self) -> Value {
        serde_json::from_slice(&fs::read(self.record()).unwrap()).unwrap()
    }

    fn command(&self, task: &str) -> Command {
        let mut command = Command::new(std::env::current_exe().unwrap());
        command.args(["--exact", "helper", "--nocapture"]).env(TASK, task).env(HOME, &self.home);
        command
    }

    fn helper(&self, task: &str) -> Child {
        self.command(task).stdout(Stdio::piped()).spawn().unwrap()
    }
}

fn config(jobs: &[&str]) -> String {
    let jobs: serde_json::Map<_, _> =
        jobs.iter().map(|job| ((*job).into(), json!({ "command": ["go", job] }))).collect();
    let project = json!({ "aqt-rig": { "repo": "repo", "jobs": jobs } });
    json!({ "url": "https://hub.example.org", "tokenFile": "token", "projects": project })
        .to_string()
}

fn monitoring_only() -> String {
    json!({ "url": "https://hub.example.org", "tokenFile": "token" }).to_string()
}

fn assign(offers: &OfferSet, task: &str) -> Assigned {
    assign_as(&uuid::Uuid::new_v4().to_string(), offers, task)
}

fn assign_as(id: &str, offers: &OfferSet, task: &str) -> Assigned {
    let body = json!({
        "id": id,
        "project": "aqt-rig",
        "task": task,
        "commit": "a".repeat(40),
        "patch": "",
    });
    let job = Assignment::decode(body.to_string().as_bytes()).unwrap().unwrap();
    offers.claim().assigned(job)
}

fn launch(job: Admitted, command: Command) -> Result<Started, LaunchError> {
    let terminal = Terminal::OwnGroup(Containment::EndsWithProgram);
    job.launch(command, Limits { deadline: None, terminal, output: 0 }, Streams::default())
}

/// Takes a job to its start, which fails because there is no such program.
fn run(job: Assigned) -> Result<Job, Box<Refused>> {
    run_admitted(job.admit()?)
}

fn run_admitted(job: Admitted) -> Result<Job, Box<Refused>> {
    match launch(job, Command::new("no such program")).unwrap_err() {
        LaunchError::Refused(refused) => Err(refused),
        LaunchError::Start { job, .. } => Ok(*job),
    }
}

fn wait_for_line(child: &mut Child, wanted: &str) {
    let lines = BufReader::new(child.stdout.as_mut().unwrap()).lines();
    // The test runner writes the name of the test in front.
    assert!(lines.map_while(Result::ok).any(|line| line.ends_with(wanted)), "no {wanted}");
}

#[test]
fn removed_jobs_are_neither_offered_nor_started() {
    let folder = TempDir::new().unwrap();
    let machine = Machine::new(&folder);
    for (change, left) in [
        (Some(config(&["test", "typecheck"])), Some(2)),
        (Some(monitoring_only()), Some(0)),
        (None, None),
    ] {
        machine.apply(&config(&JOBS));
        let offers = machine.offers().unwrap();
        assert_eq!(offers.offers().len(), 3);
        let old = [assign(&offers, "build"), assign(&offers, "test")];
        let preparing = assign(&offers, "build").admit().unwrap();
        let running = run(assign(&offers, "build")).unwrap();

        if let Some(config) = &change {
            machine.apply(config);
        } else {
            let _ = machine.worker().withdraw().unwrap();
            fs::remove_file(machine.config()).unwrap();
        }

        assert_eq!(machine.offers().ok().map(|offers| offers.offers().len()), left);
        for job in old {
            let refused = job.admit().unwrap_err();
            assert_eq!(refused.grant.token().secret(), "first");
            let completion = serde_json::to_value(refused.completion().unwrap()).unwrap();
            assert_eq!(
                (&completion["state"], &completion["exitCode"]),
                (&json!("failed"), &json!(-1))
            );
        }
        assert!(run_admitted(preparing).is_err(), "a withdrawn job started");
        assert_eq!(running.recipe().args, ["build"]);
        assert_eq!(running.grant().policy().offers().count(), 3);
        if left.is_some() {
            let unknown = run(assign(&machine.offers().unwrap(), "build")).unwrap_err();
            assert!(matches!(unknown.reason, Denied::NotConfigured), "{unknown}");
        }
    }
}

#[test]
fn the_same_policy_activated_again_refuses_old_offers_and_a_repeat_changes_nothing() {
    let folder = TempDir::new().unwrap();
    let machine = Machine::new(&folder);
    machine.apply(&config(&JOBS));
    let offers = machine.offers().unwrap();
    let before = fs::read(machine.record()).unwrap();
    let active = || machine.worker().active(&machine.policy(), &Machine::binary()).unwrap();
    let first = active();
    assert_eq!(active(), first);
    assert_eq!(fs::read(machine.record()).unwrap(), before);
    let _ = run(assign(&offers, "test")).unwrap();

    machine.apply(&config(&JOBS));
    assert_ne!(active(), first);
    let refused = assign(&offers, "test").admit().unwrap_err();
    assert!(matches!(refused.reason, Denied::NewGeneration), "{refused}");
    let _ = run(assign(&machine.offers().unwrap(), "test")).unwrap();
}

#[test]
fn a_job_the_hub_assigns_again_is_refused_and_not_reported() {
    let folder = TempDir::new().unwrap();
    let machine = Machine::new(&folder);
    machine.apply(&config(&JOBS));
    let gate = machine.gate();
    let offers = || gate.grant().unwrap().offer(|_, _| Some("a".repeat(40)));
    let id = "0f8fad5b-d9cb-469f-a165-70867728950e";
    let _ = run(assign_as(id, &offers(), "test")).unwrap();
    for _ in 1..1024 {
        let _ = assign(&offers(), "test").admit().unwrap();
    }
    let _ = machine.worker().withdraw().unwrap();
    machine.apply(&config(&JOBS));
    let refused = run(assign_as(id, &offers(), "test")).unwrap_err();
    assert!(matches!(refused.reason, Denied::AlreadyStarted), "{refused}");
    assert_eq!(refused.completion(), None);

    let _ = assign(&offers(), "test").admit().unwrap();
    let _ = run(assign_as(id, &offers(), "test")).unwrap();
}

#[test]
fn a_replayed_claim_is_refused_after_the_gate_restarts() {
    let folder = TempDir::new().unwrap();
    let machine = Machine::new(&folder);
    machine.apply(&config(&JOBS));
    let first = machine.gate().grant().unwrap().offer(|_, _| Some("a".repeat(40)));
    let id = "0f8fad5b-d9cb-469f-a165-70867728950e";
    let _ = run(assign_as(id, &first, "test")).unwrap();

    // A fresh Gate represents a new worker process. The claim journal keeps the replay refusal.
    let second = machine.gate().grant().unwrap().offer(|_, _| Some("a".repeat(40)));
    let refused = run(assign_as(id, &second, "test")).unwrap_err();
    assert!(matches!(refused.reason, Denied::AlreadyStarted), "{refused}");
}

#[test]
fn independent_gates_preserve_each_others_claims() {
    let folder = TempDir::new().unwrap();
    let machine = Machine::new(&folder);
    machine.apply(&config(&JOBS));
    let first = machine.gate();
    let second = machine.gate();
    let offers = |gate: &Gate| gate.grant().unwrap().offer(|_, _| Some("a".repeat(40)));
    let first_id = "0f8fad5b-d9cb-469f-a165-70867728950e";
    let second_id = "1f8fad5b-d9cb-469f-a165-70867728950e";
    let _ = run(assign_as(first_id, &offers(&first), "test")).unwrap();
    let _ = run(assign_as(second_id, &offers(&second), "test")).unwrap();

    // The first gate had a stale in-memory journal when the second gate admitted its job.
    let third_id = "2f8fad5b-d9cb-469f-a165-70867728950e";
    let _ = run(assign_as(third_id, &offers(&first), "test")).unwrap();
    let replay = run(assign_as(second_id, &offers(&first), "test")).unwrap_err();
    assert!(matches!(replay.reason, Denied::AlreadyStarted), "{replay}");
}

#[test]
fn a_failed_claim_journal_write_does_not_poison_a_retry() {
    let folder = TempDir::new().unwrap();
    let machine = Machine::new(&folder);
    machine.apply(&config(&JOBS));
    let claims = PathBuf::from(format!("{}.claims", machine.config().display()));
    fs::create_dir(&claims).unwrap();
    let offers = machine.gate().grant().unwrap().offer(|_, _| Some("a".repeat(40)));
    let id = "3f8fad5b-d9cb-469f-a165-70867728950e";
    let refused = assign_as(id, &offers, "test").admit().unwrap_err();
    assert!(matches!(refused.reason, Denied::Claims(_)), "{refused}");
    fs::remove_dir(&claims).unwrap();

    let offers = machine.gate().grant().unwrap().offer(|_, _| Some("a".repeat(40)));
    assert!(run(assign_as(id, &offers, "test")).is_ok());
}

#[test]
fn a_corrupt_or_oversized_claim_journal_denies_work() {
    let folder = TempDir::new().unwrap();
    let machine = Machine::new(&folder);
    machine.apply(&config(&JOBS));
    let claims = PathBuf::from(format!("{}.claims", machine.config().display()));
    let offers = || machine.gate().grant().unwrap().offer(|_, _| Some("a".repeat(40)));
    let assignment = || assign_as("4f8fad5b-d9cb-469f-a165-70867728950e", &offers(), "test");

    fs::write(&claims, b"[").unwrap();
    let refused = assignment().admit().unwrap_err();
    assert!(matches!(refused.reason, Denied::Claims(_)), "{refused}");

    fs::write(&claims, vec![b' '; 64 * 1024 + 1]).unwrap();
    let refused = assignment().admit().unwrap_err();
    assert!(matches!(refused.reason, Denied::Claims(_)), "{refused}");
}

#[cfg(unix)]
#[test]
fn a_dangling_activation_marker_still_blocks_a_standalone_worker() {
    use std::os::unix::fs::symlink;

    let folder = TempDir::new().unwrap();
    let machine = Machine::new(&folder);
    machine.apply(&config(&JOBS));
    fs::remove_file(machine.record()).unwrap();
    symlink("missing-activation", machine.record()).unwrap();
    let authority = Authority::Standalone(Standalone::new(machine.config()));
    let refused = Gate::new(authority, machine.home.clone()).grant().unwrap_err();
    assert!(matches!(refused, Denied::Inactive(Inactive::Managed)), "{refused}");
}

#[test]
fn a_standalone_worker_refuses_a_managed_activation() {
    let folder = TempDir::new().unwrap();
    let machine = Machine::new(&folder);
    machine.apply(&config(&JOBS));
    let authority = Authority::Standalone(Standalone::new(machine.config()));
    let refused = Gate::new(authority, machine.home.clone()).grant().unwrap_err();
    assert!(matches!(refused, Denied::Inactive(Inactive::Managed)), "{refused}");
}

#[test]
fn an_offer_says_what_the_config_says() {
    let folder = TempDir::new().unwrap();
    let machine = Machine::new(&folder);
    let projects = json!({
        "fetched": { "repo": "a", "fetch": true, "jobs": { "slow": { "command": ["x"], "timeout": 90 } } },
        "no-commit": { "repo": "b", "jobs": { "t": { "command": ["x"] } } },
        "plain": { "repo": "c", "jobs": { "t": { "command": ["x"] } } },
    });
    machine.apply(
        &json!({ "url": "https://hub.example.org", "tokenFile": "token", "projects": projects })
            .to_string(),
    );
    let offers = machine.gate().grant().unwrap().offer(|id, project| {
        (id != "no-commit").then(|| format!("{id} {}", project.repo.file_name().unwrap().display()))
    });
    let offer = |project: &str, task: &str, head: &str, timeout, fetch| Offer {
        project: project.into(),
        task: task.into(),
        head: head.into(),
        timeout,
        fetch,
    };
    assert_eq!(
        offers.offers(),
        [
            offer("fetched", "slow", "fetched a", 90, true),
            offer("plain", "t", "plain c", 1200, false),
        ]
    );
}

#[test]
fn a_claim_cannot_admit_a_project_that_was_not_offered() {
    let folder = TempDir::new().unwrap();
    let machine = Machine::new(&folder);
    machine.apply(&config(&["test"]));
    let offers =
        machine.gate().grant().unwrap().offer(|id, _| (id == "missing").then(|| "a".repeat(40)));
    let body = json!({
        "id": uuid::Uuid::new_v4().to_string(),
        "project": "aqt-rig",
        "task": "test",
        "commit": "a".repeat(40),
        "patch": "",
    });
    let assignment = Assignment::decode(body.to_string().as_bytes()).unwrap().unwrap();
    let refused = offers.claim().assigned(assignment).admit().unwrap_err();
    assert!(matches!(refused.reason, Denied::NotOffered));
}

/// A power cut can undo renames, so every file that was ever the record has to deny work.
#[test]
fn a_withdrawal_suspends_the_file_that_was_active_and_a_torn_one_denies() {
    let folder = TempDir::new().unwrap();
    let machine = Machine::new(&folder);
    machine.apply(&config(&JOBS));
    let active = fs::read(machine.record()).unwrap();
    let replaced = machine.home.join("replaced");
    fs::hard_link(machine.record(), &replaced).unwrap();
    machine.apply(&config(&JOBS));
    let suspended = fs::read(&replaced).unwrap();
    for cut in 0..=suspended.len() {
        for torn in [[&suspended[..cut], &active[cut..]].concat(), suspended[..cut].to_vec()] {
            if torn != active {
                fs::write(machine.record(), &torn).unwrap();
                assert!(machine.offers().is_err(), "{}", String::from_utf8_lossy(&torn));
            }
        }
    }
    fs::rename(&replaced, machine.record()).unwrap();
    assert!(matches!(machine.offers(), Err(Denied::Inactive(Inactive::Suspended))));
}

#[cfg(unix)]
#[test]
fn a_failed_publish_leaves_the_worker_suspended() {
    use std::os::unix::fs::PermissionsExt;
    let folder = TempDir::new().unwrap();
    let machine = Machine::new(&folder);
    for mode in [0o300, 0o500] {
        let withdrawn = machine.worker().withdraw().unwrap();
        fs::set_permissions(&machine.home, fs::Permissions::from_mode(mode)).unwrap();
        let published = withdrawn.publish(&machine.policy(), &Machine::binary());
        fs::set_permissions(&machine.home, fs::Permissions::from_mode(0o700)).unwrap();
        assert_eq!(published.is_ok(), machine.offers().is_ok(), "{mode:o}: {published:?}");
    }
}

#[test]
fn suspension_supersedes_a_pending_publish() {
    let folder = TempDir::new().unwrap();
    let machine = Machine::new(&folder);
    machine.apply(&config(&JOBS));
    let withdrawn = machine.worker().withdraw().unwrap();
    machine.worker().suspend().unwrap();
    assert!(matches!(
        withdrawn.publish(&machine.policy(), &Machine::binary()),
        Err(ActivationError::Superseded)
    ));
    assert!(matches!(machine.offers(), Err(Denied::Inactive(Inactive::Suspended))));
}

#[test]
fn withdrawal_does_not_overwrite_a_non_regular_activation() {
    let folder = TempDir::new().unwrap();
    let machine = Machine::new(&folder);
    machine.apply(&config(&JOBS));
    fs::remove_file(machine.record()).unwrap();
    fs::create_dir(machine.record()).unwrap();
    assert!(matches!(machine.worker().withdraw(), Err(ActivationError::Write(_))));
    fs::remove_dir(machine.record()).unwrap();
}

#[cfg(unix)]
#[test]
fn withdrawal_does_not_follow_an_activation_symlink() {
    use std::os::unix::fs::symlink;

    let folder = TempDir::new().unwrap();
    let machine = Machine::new(&folder);
    machine.apply(&config(&JOBS));
    let target = machine.home.join("activation-target");
    let active = fs::read(machine.record()).unwrap();
    fs::rename(machine.record(), &target).unwrap();
    symlink(&target, machine.record()).unwrap();
    assert!(matches!(machine.offers(), Err(Denied::Inactive(Inactive::Malformed))));
    assert!(matches!(machine.worker().withdraw(), Err(ActivationError::Write(_))));
    assert_eq!(fs::read(&target).unwrap(), active);
}

#[test]
fn everything_but_a_matching_activation_denies_work_and_says_why() {
    let folder = TempDir::new().unwrap();
    let machine = Machine::new(&folder);
    let reason = || machine.offers().unwrap_err();
    assert!(matches!(reason(), Denied::Inactive(Inactive::Missing)));
    machine.apply(&config(&JOBS));
    let good = fs::read_to_string(machine.record()).unwrap();
    let offers = machine.offers().unwrap();
    let refusal = || run(assign(&offers, "test")).unwrap_err().reason;

    for damaged in [
        "",
        "{",
        "[]",
        "null",
        r#"{"version":1}"#,
        &good.replace("active", "enabled"),
        &good.replace("\"version\":1", "\"version\":1,\"more\":1"),
        &good.replace("policy\":\"", "policy\":\"x"),
    ] {
        fs::write(machine.record(), damaged).unwrap();
        assert!(matches!(refusal(), Denied::Inactive(Inactive::Malformed)), "{damaged}");
    }
    fs::write(machine.record(), good.replace("\"version\":1", "\"version\":2")).unwrap();
    assert!(matches!(refusal(), Denied::Inactive(Inactive::UnknownVersion(2))));
    fs::write(machine.record(), good.replace(Machine::binary().as_str(), Digest::of(b"").as_str()))
        .unwrap();
    assert!(matches!(refusal(), Denied::Inactive(Inactive::OtherBinary)));
    fs::write(machine.record(), &good).unwrap();
    let _ = run(assign(&offers, "test")).unwrap();

    machine.write(&format!("{} ", config(&JOBS)));
    assert!(matches!(refusal(), Denied::Inactive(Inactive::OtherPolicy)));
    machine.write("{");
    assert!(matches!(refusal(), Denied::Policy(_)));
    fs::remove_file(machine.config()).unwrap();
    assert!(matches!(refusal(), Denied::Config(_)));
    machine.write(&config(&JOBS));
    fs::write(machine.home.join("token"), "second").unwrap();
    assert!(matches!(refusal(), Denied::TokenChanged));
    fs::write(machine.home.join("token"), "\nfirst").unwrap();
    assert!(matches!(refusal(), Denied::Token(_)));
    fs::write(machine.home.join("token"), " first \r\nmore").unwrap();
    let _ = run(assign(&offers, "test")).unwrap();

    let _ = machine.worker().withdraw().unwrap();
    assert!(matches!(refusal(), Denied::Inactive(Inactive::Suspended)));
}

#[test]
fn only_the_last_withdrawal_can_publish_and_only_the_config_on_disk() {
    let folder = TempDir::new().unwrap();
    let machine = Machine::new(&folder);
    let policy = machine.policy();
    let publish = |withdrawn: rig_worker::Withdrawn| withdrawn.publish(&policy, &Machine::binary());
    let first = machine.worker().withdraw().unwrap();
    let second = machine.worker().withdraw().unwrap();
    assert!(matches!(publish(first), Err(ActivationError::Superseded)));
    machine.write(&monitoring_only());
    assert!(matches!(publish(second), Err(ActivationError::ConfigDiffers)));
    assert!(matches!(machine.offers(), Err(Denied::Inactive(Inactive::Suspended))));
    machine.write(&config(&JOBS));
    assert!(matches!(machine.offers(), Err(Denied::Inactive(Inactive::Suspended))));
    publish(machine.worker().withdraw().unwrap()).unwrap();
    assert_eq!(machine.offers().unwrap().offers().len(), 3);
}

#[test]
fn a_standalone_worker_follows_its_config_alone() {
    let folder = TempDir::new().unwrap();
    let machine = Machine::new(&folder);
    let gate =
        Gate::new(Authority::Standalone(Standalone::new(machine.config())), machine.home.clone());
    let offers = gate.grant().unwrap().offer(|_, _| Some("a".repeat(40)));
    assert!(matches!(machine.offers(), Err(Denied::Inactive(Inactive::Missing))));
    let _ = run(assign(&offers, "test")).unwrap();
    machine.write(&config(&["test"]));
    let refused = run(assign(&offers, "test")).unwrap_err();
    assert!(matches!(refused.reason, Denied::PolicyChanged), "{refused}");
}

#[test]
fn an_apply_that_dies_after_any_step_never_leaves_old_jobs_startable() {
    for (step, startable, left) in [
        ("begin", true, Some(3)),
        ("withdrawn", false, None),
        ("replaced", false, None),
        ("published", false, Some(2)),
    ] {
        let folder = TempDir::new().unwrap();
        let machine = Machine::new(&folder);
        machine.apply(&config(&JOBS));
        let offers = machine.offers().unwrap();
        let died = machine.helper(&format!("die after {step}")).wait_with_output().unwrap();
        assert!(!died.status.success(), "{step}");
        assert_eq!(run(assign(&offers, "test")).is_ok(), startable, "{step}");
        assert_eq!(machine.offers().ok().map(|offers| offers.offers().len()), left, "{step}");
        machine.apply(&config(&["test"]));
        assert_eq!(machine.offers().unwrap().offers().len(), 1, "{step}");
    }
}

#[test]
fn an_apply_killed_at_any_moment_never_leaves_old_jobs_startable_after_its_withdrawal() {
    let folder = TempDir::new().unwrap();
    let machine = Machine::new(&folder);
    for round in 0..30 {
        machine.apply(&config(&JOBS));
        let offers = machine.offers().unwrap();
        let before = fs::read(machine.record()).unwrap();
        let mut child = machine.helper("apply forever");
        wait_for_line(&mut child, "ready");
        std::thread::sleep(Duration::from_micros(round * 150));
        child.kill().unwrap();
        child.wait().unwrap();
        let untouched = fs::read(machine.record()).unwrap() == before;
        assert_eq!(run(assign(&offers, "test")).is_ok(), untouched);
    }
}

#[test]
fn a_withdrawal_does_not_wait_for_a_job_that_runs() {
    let folder = TempDir::new().unwrap();
    let machine = Machine::new(&folder);
    machine.apply(&config(&JOBS));
    // The lock a worker holds while it runs is another one.
    let _lifetime = Lock::take(&machine.home.join("worker.json.lock")).unwrap();
    let job = assign(&machine.offers().unwrap(), "test").admit().unwrap();
    let started = launch(job, machine.command("sleep")).unwrap();
    assert!(machine.helper("withdraw").wait().unwrap().success());
    assert!(!machine.state()["state"]["suspended"].is_null());
    started.process.canceller().cancel();
    let error = started.process.wait().unwrap_err();
    assert!(matches!(error.failure, Failure::Cancelled), "the job ended first: {error}");
}

/// Linux does not start a program someone has open for writing, and the start tries again for 200 ms.
#[cfg(target_os = "linux")]
#[test]
fn a_withdrawal_waits_for_a_start() {
    use std::os::unix::fs::OpenOptionsExt;

    let folder = TempDir::new().unwrap();
    let machine = Machine::new(&folder);
    let program = machine.home.join("program");
    let mut open = fs::OpenOptions::new();
    let _open = open.write(true).create_new(true).mode(0o755).open(&program).unwrap();
    loop {
        machine.apply(&config(&JOBS));
        let job = assign(&machine.offers().unwrap(), "test").admit().unwrap();
        let began = Instant::now();
        let launched = std::thread::spawn({
            let command = Command::new(&program);
            move || launch(job, command)
        });
        std::thread::sleep(Duration::from_millis(50));
        let _ = machine.worker().withdraw().unwrap();
        let withdrawn = began.elapsed();
        match launched.join().unwrap().unwrap_err() {
            // The withdrawal was first.
            LaunchError::Refused(_) => {}
            LaunchError::Start { .. } => {
                assert!(withdrawn >= Duration::from_millis(200), "it did not wait: {withdrawn:?}");
                return;
            }
        }
    }
}

#[test]
fn nothing_starts_once_a_withdrawal_has_returned() {
    let folder = TempDir::new().unwrap();
    let machine = Machine::new(&folder);
    let starts = AtomicUsize::new(0);
    for _ in 0..20 {
        machine.apply(&config(&JOBS));
        let (withdrawn, done) = (AtomicBool::new(false), AtomicBool::new(false));
        let before = starts.load(Ordering::SeqCst);
        std::thread::scope(|scope| {
            for _ in 0..4 {
                scope.spawn(|| {
                    while !done.load(Ordering::SeqCst) {
                        let Ok(offers) = machine.offers() else { continue };
                        let Ok(admitted) = assign(&offers, "test").admit() else { continue };
                        let late = withdrawn.load(Ordering::SeqCst);
                        if run_admitted(admitted).is_ok() {
                            assert!(!late, "started after withdrawal");
                            starts.fetch_add(1, Ordering::SeqCst);
                        }
                    }
                });
            }
            while starts.load(Ordering::SeqCst) < before + 5 {
                std::thread::yield_now();
            }
            let proof = machine.worker().withdraw().unwrap();
            withdrawn.store(true, Ordering::SeqCst);
            std::thread::sleep(Duration::from_millis(5));
            done.store(true, Ordering::SeqCst);
            drop(proof);
        });
    }
}

/// Not a test of its own: the other process of the tests above.
#[test]
fn helper() {
    let Ok(task) = std::env::var(TASK) else { return };
    let machine = Machine::at(Path::new(&std::env::var_os(HOME).unwrap()));
    let die_after = |step: &str| {
        if task == format!("die after {step}") {
            std::process::abort();
        }
    };
    println!("\nready");
    match task.as_str() {
        "withdraw" => drop(machine.worker().withdraw().unwrap()),
        "sleep" => std::thread::sleep(Duration::from_secs(60)),
        "apply forever" => loop {
            machine.apply(&config(&["test", "typecheck"]));
        },
        _ => {
            die_after("begin");
            let withdrawn = machine.worker().withdraw().unwrap();
            die_after("withdrawn");
            machine.write(&config(&["test", "typecheck"]));
            die_after("replaced");
            withdrawn.publish(&machine.policy(), &Machine::binary()).unwrap();
            die_after("published");
        }
    }
}
