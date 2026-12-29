//! What a Hub and the owner of a machine see of a worker.
#![allow(clippy::unwrap_used)]

mod support;

use std::collections::{BTreeMap, BTreeSet};
use std::fs;
use std::io::Write;
use std::sync::Arc;
use std::sync::atomic::{AtomicBool, Ordering};
use std::thread;
use std::time::{Duration, Instant};

use argus_worker::Timing;
use base64::Engine;
use base64::engine::general_purpose::STANDARD;
use rig_worker::{Authority, Digest, ManagedWorker, Policy};
use serde_json::{Value, json};
use support::{Answer, Hub, Machine, Request, TOKEN, hands_out, quick};

const NO_FOLDERS: [std::path::PathBuf; 0] = [];
const PATCH: &str = "diff --git a/source.txt b/source.txt\n--- a/source.txt\n+++ b/source.txt\n@@ -1 +1 @@\n-committed\n+sent as a patch\n";

/// Jobs run these tests.
#[test]
#[ignore = "a job runs it"]
fn prints() {
    println!("source: {}", fs::read_to_string("source.txt").unwrap());
    let names = std::env::vars_os().map(|(name, _)| name.to_string_lossy().into_owned());
    println!("variables: {:?}", names.collect::<BTreeSet<_>>());
    fs::write("source.txt", "written by the job").unwrap();
}

#[test]
#[ignore = "a job runs it"]
fn fails() {
    std::process::exit(7);
}

#[test]
#[ignore = "a job runs it"]
fn sleeps() {
    println!("sleeping");
    std::io::stdout().flush().unwrap();
    thread::sleep(Duration::from_secs(60));
}

fn is_running(seen: &[Request]) -> Option<()> {
    let logs = seen.iter().filter(|request| request.is("output"));
    logs.filter_map(|part| part.body["log"].as_str())
        .any(|log| log.contains("sleeping"))
        .then_some(())
}

#[test]
fn a_job_runs_a_patch_in_a_folder_of_its_own_without_the_secrets_of_the_worker() {
    let machine = Machine::new();
    let mut job = machine.job(1, "prints");
    job["patch"] = STANDARD.encode(PATCH).into();
    let hub = Hub::start(hands_out(vec![job.clone()]));
    machine.configure(&hub, &["prints"]);
    let _worker = machine.run();

    assert_eq!(hub.first("finish"), json!({ "state": "succeeded", "exitCode": 0, "error": null }));
    let beat = hub.first("heartbeat");
    assert_eq!(beat["offers"][0]["head"], job["commit"]);
    assert_eq!((&beat["slots"], &beat["workerVersion"]), (&json!(1), &json!("test")));
    assert_eq!(beat["inventory"], json!([]));
    assert!(beat["sample"]["total"].as_f64().unwrap() >= beat["sample"]["free"].as_f64().unwrap());

    let parts = hub.of("output");
    let numbers: Vec<_> =
        parts.iter().map(|part| part.body["sequence"].as_u64().unwrap()).collect();
    assert_eq!(numbers, (1..=parts.len() as u64).collect::<Vec<_>>());
    assert_eq!(parts.last().unwrap().body["publishing"], true);
    let log = hub.log_of_job();
    assert!(log.contains("demo \u{b7} prints \u{b7} "), "{log}");
    assert!(log.contains("source: sent as a patch"), "{log}");
    assert!(log.contains("\"CI\"") && log.contains("\"PATH\""), "{log}");
    assert!(!log.contains("ARGUS_TEST_SECRET") && !log.contains("GIT_DIR"), "{log}");

    assert_eq!(fs::read_to_string(machine.repo().join("source.txt")).unwrap(), "committed\n");
    assert_eq!(machine.git(&["status", "--porcelain"]), "");
    assert_eq!(machine.job_folders(), NO_FOLDERS);
    assert!(hub.seen().iter().all(|request| request.token == TOKEN));
    assert_eq!(machine.logged(), "");
}

#[test]
fn a_failed_checkout_leaves_no_active_job_folder() {
    let machine = Machine::new();
    let mut job = machine.job(1, "prints");
    job["patch"] = STANDARD.encode(PATCH.replace("-committed", "-wrong base")).into();
    let hub = Hub::start(hands_out(vec![job]));
    machine.configure(&hub, &["prints"]);
    let worker = machine.run();
    let end = hub.first("finish");
    drop(worker);
    assert_eq!(end["state"], "failed", "{end}");
    assert!(end["error"].as_str().unwrap().contains("apply patch"), "{end}");
    assert_eq!(machine.job_folders(), NO_FOLDERS);
}

#[test]
fn a_lost_answer_is_asked_for_again_with_the_same_request_and_nothing_runs_twice() {
    let machine = Machine::new();
    let job = machine.job(1, "fails");
    let (mut claims, mut parts, mut ends) = (0, 0, 0);
    let mut others = hands_out(Vec::new());
    let hub = Hub::start(move |request| {
        let count = match request.path.rsplit('/').next() {
            Some("claim") => &mut claims,
            Some("output") => &mut parts,
            Some("finish") => &mut ends,
            _ => return Answer::Json(json!({ "cancel": [], "reserved": false })),
        };
        *count += 1;
        match (*count, request.is("claim")) {
            (1, _) => Answer::Lost,
            (2, _) => Answer::Status(503, "", String::new()),
            // The Hub that gave the job to the lost claims gives it once more to the next one.
            (3 | 4, true) => Answer::Json(job.clone()),
            _ => others(request),
        }
    });
    machine.configure(&hub, &["fails"]);
    let _worker = machine.run();

    hub.wait("a claim after the job", |seen| {
        (seen.iter().filter(|request| request.is("claim")).count() > 4).then_some(())
    });
    let finished = hub.of("finish");
    assert_eq!(finished[0].body, json!({ "state": "failed", "exitCode": 7, "error": null }));
    let claims = hub.of("claim");
    let id = |n: usize| claims[n].body["requestId"].as_str().unwrap();
    assert_eq!((id(0), id(1)), (id(2), id(2)));
    assert_ne!(id(3), id(2));
    assert!(finished.iter().all(|end| end.body == finished[0].body), "{finished:#?}");
    assert!(machine.logged().contains("the job was already started"), "{}", machine.logged());
    let parts = hub.of("output");
    assert_eq!(parts[0].body["sequence"], parts[1].body["sequence"]);
    assert_eq!(parts[0].body["log"], parts[1].body["log"]);
}

#[test]
fn a_job_ends_when_the_hub_cancels_it_either_way_and_when_the_worker_stops() {
    for way in ["heartbeat", "output", "stop"] {
        let machine = Machine::new();
        let job = machine.job(1, "sleeps");
        let mut others = hands_out(vec![job.clone()]);
        let mut runs = false;
        let hub = Hub::start(move |request| {
            runs |=
                request.is("output") && request.body["log"].as_str().unwrap().contains("sleeping");
            match way {
                "heartbeat" if runs && request.is("heartbeat") => {
                    Answer::Json(json!({ "cancel": [job["id"]], "queued": false }))
                }
                "output" if runs && request.is("output") => Answer::Json(json!({ "cancel": true })),
                _ => others(request),
            }
        });
        machine.configure(&hub, &["sleeps"]);
        let worker = machine.run();
        hub.wait("the running job", is_running);
        let since = Instant::now();
        if way == "stop" {
            worker.stop.stop();
            worker.join();
        }
        let end = json!({ "state": "cancelled", "exitCode": -1, "error": "Cancelled" });
        assert_eq!(hub.first("finish"), end, "{way}");
        assert!(since.elapsed() < Duration::from_secs(20), "{way}");
        assert_eq!(machine.job_folders(), NO_FOLDERS);
    }
}

#[test]
fn a_job_ends_when_no_heartbeat_reaches_the_hub_and_the_rest_is_still_told() {
    let machine = Machine::new();
    let mut others = hands_out(vec![machine.job(1, "sleeps")]);
    let mut runs = false;
    let hub = Hub::start(move |request| {
        runs |= request.is("output");
        if runs && request.is("heartbeat") { Answer::Lost } else { others(request) }
    });
    machine.configure(&hub, &["sleeps"]);
    let timing = Timing { lease: Duration::from_secs(3), ..quick() };
    let _worker = machine.start(machine.setup(machine.standalone(), timing));
    assert_eq!(hub.first("finish")["state"], "cancelled");
}

#[test]
fn a_job_ends_at_its_own_limit() {
    let machine = Machine::new();
    let hub = Hub::start(hands_out(vec![machine.job(1, "sleeps")]));
    let program = std::env::current_exe().unwrap();
    let command = json!([program, "--exact", "sleeps", "--ignored", "--nocapture"]);
    let jobs = json!({ "sleeps": { "command": command, "timeout": 3 } });
    machine.write(&hub, &json!({ "projects": { "demo": { "repo": "repo", "jobs": jobs } } }));
    let _worker = machine.run();
    let end = json!({ "state": "timed-out", "exitCode": -1, "error": "Timed out after 3 s" });
    assert_eq!(hub.first("finish"), end);
}

/// The whole of a managed worker's life: suspended, activated, suspended while a claim is held open
/// and a job runs, and activated again.
#[test]
fn a_suspended_worker_stays_online_offers_nothing_and_starts_no_job_it_was_offered() {
    let machine = Machine::new();
    let mut jobs =
        vec![machine.job(3, "prints"), machine.job(2, "prints"), machine.job(1, "sleeps")];
    let is_withdrawn = Arc::new(AtomicBool::new(false));
    let is_time = Arc::clone(&is_withdrawn);
    let mut given = BTreeMap::new();
    let hub = Hub::start(move |request| {
        if request.is("heartbeat") {
            return Answer::Json(json!({ "cancel": [], "queued": true, "claimWait": 2 }));
        }
        if !request.is("claim") {
            return Answer::Json(json!({ "cancel": false }));
        }
        // A claim gets the same job each time it is sent.
        let id = request.body["requestId"].as_str().unwrap().to_owned();
        let is_first = given.is_empty() || given.keys().next() == Some(&id) && given.len() == 1;
        let job = given.entry(id).or_insert_with(|| jobs.pop().unwrap_or_default()).clone();
        if is_first { Answer::Json(job) } else { Answer::Once(Arc::clone(&is_time), job) }
    });
    let more = |jobs: Value| json!({ "slots": 2, "projects": { "demo": { "repo": "repo", "jobs": jobs } } });
    let program = std::env::current_exe().unwrap();
    let command =
        |job: &str| json!({ "command": [program, "--exact", job, "--ignored", "--nocapture"] });
    machine.write(&hub, &more(json!({ "sleeps": command("sleeps"), "prints": command("prints") })));

    let binary = Digest::of(b"this worker");
    let managed = ManagedWorker::new(machine.config());
    let policy = || {
        let config = fs::read(machine.config()).unwrap();
        Policy::parse(&config, &machine.config(), machine.home()).unwrap()
    };
    managed.withdraw().unwrap().publish(&policy(), &binary).unwrap();
    let authority = Authority::Managed { worker: managed.clone(), binary: binary.clone() };
    // A slow beat leaves the second claim open for long enough.
    let timing = Timing { beat: Duration::from_secs(3), ..quick() };
    let _worker = machine.start(machine.setup(authority, timing));

    hub.wait("the running job and a held claim", |seen| {
        let claims = seen.iter().filter(|request| request.is("claim"));
        (claims.count() >= 2).then_some(()).and(is_running(seen))
    });
    let withdrawn = managed.withdraw().unwrap();
    is_withdrawn.store(true, Ordering::SeqCst);
    let end = hub.first("finish");
    assert_eq!(
        (&end["state"], &end["error"]),
        (&json!("failed"), &json!("aqt-rig suspended this worker"))
    );
    assert!(hub.of("finish")[0].path.starts_with("00000002"));
    let beat = hub.next_beat();
    assert_eq!(beat["offers"], json!([]));
    assert_eq!(beat["active"], json!(["00000001-0000-4000-8000-000000000000"]));
    let claims = hub.of("claim").len();
    hub.next_beat();
    assert_eq!(hub.of("claim").len(), claims, "a suspended worker claimed");
    assert_eq!(hub.of("finish").len(), 1, "it claimed one more job only to refuse it");

    withdrawn.publish(&policy(), &binary).unwrap();
    hub.wait("offers again", |seen| {
        let last = seen.iter().rfind(|request| request.is("heartbeat"))?;
        (last.body["offers"].as_array()?.len() == 2).then_some(())
    });
    let ended = hub.of("finish").into_iter().any(|end| end.path.starts_with("00000001"));
    assert!(!ended, "the running job ended");
}

#[test]
fn a_token_follows_no_redirect_and_stays_out_of_the_log() {
    let machine = Machine::new();
    let thief = Hub::start(|_| Answer::Json(json!({})));
    let to = format!("Location: {}/api/worker/heartbeat\r\n", thief.address);
    let to: &'static str = to.leak();
    let mut beats = 0;
    let hub = Hub::start(move |_| {
        beats += 1;
        match beats {
            1 => Answer::Status(307, to, String::new()),
            _ => Answer::Status(
                401,
                "",
                json!({ "error": format!("no worker has {TOKEN}") }).to_string(),
            ),
        }
    });
    machine.configure(&hub, &["prints"]);
    let worker = machine.run();
    hub.next_beat();
    hub.next_beat();
    hub.next_beat();
    drop(worker);
    let logged = machine.logged();
    assert!(thief.seen().is_empty());
    assert_eq!(logged, "heartbeat: 307\nheartbeat: 401: no worker has (hidden)");
}

#[test]
fn an_inventory_goes_once_and_then_as_its_digest_until_the_hub_loses_it() {
    let machine = Machine::new();
    let skill = machine.home().join("skills").join("review");
    fs::create_dir_all(&skill).unwrap();
    fs::write(skill.join("SKILL.md"), "hello\n").unwrap();
    fs::write(machine.home().join("AGENTS.md"), "").unwrap();
    let mut beats_with_digest = 0;
    let hub = Hub::start(move |request| {
        let mut answer = json!({ "cancel": [], "queued": false });
        if let Some(digest) = request.body["inventoryDigest"].as_str() {
            beats_with_digest += 1;
            if beats_with_digest != 2 {
                answer["inventoryDigest"] = digest.into();
            }
        }
        Answer::Json(answer)
    });
    let agents = json!({ "codex": { "instructions": "AGENTS.md", "skills": "skills" } });
    machine.write(&hub, &json!({ "agents": agents, "configRepo": "repo" }));
    let _worker = machine.run();
    let beats = hub.wait("four inventories", |seen| {
        let with_digest = seen.iter().filter(|beat| !beat.body["inventoryDigest"].is_null());
        let beats: Vec<_> = with_digest.map(|beat| beat.body.clone()).collect();
        (beats.len() >= 4).then_some(beats)
    });
    let inventory = json!([{
        "agent": "codex",
        "instructions": "e69de29bb2d1d6434b8b29ae775ad8c2e48c5391",
        "skills": [{ "name": "review", "hash": "ce013625030ba8dba906f756967f9e9ca394464a" }],
    }]);
    assert_eq!(beats[0]["inventory"], inventory);
    assert_eq!(beats[0]["configHead"], machine.git(&["rev-parse", "HEAD"]).trim());
    // The Hub said it lost the inventory in its answer to the second.
    assert_eq!(beats[1]["inventory"], Value::Null);
    assert_eq!(beats[2]["inventory"], inventory);
    assert_eq!(beats[3]["inventory"], Value::Null);
    assert!(beats.iter().all(|beat| beat["inventoryDigest"] == beats[0]["inventoryDigest"]));
}

#[test]
fn a_changed_config_counts_at_the_next_heartbeat_and_a_broken_one_ends_offers() {
    let machine = Machine::new();
    let hub = Hub::start(hands_out(Vec::new()));
    machine.write(&hub, &json!({}));
    let leftover = |machine: &Machine| {
        let folders = fs::read_dir(machine.home().join(".argus-jobs")).unwrap().next().unwrap();
        let folder = folders.unwrap().path().join("job-of-a-killed-worker");
        fs::create_dir(&folder).unwrap();
        folder
    };
    let worker = machine.run();
    assert_eq!(hub.first("heartbeat")["offers"], json!([]));
    machine.configure(&hub, &["prints"]);
    hub.wait("an offer", |seen| {
        let last = seen.last()?.body["offers"].as_array()?;
        (last.first()?["task"] == "prints").then_some(())
    });
    drop(worker);
    let leftover = leftover(&machine);
    let _worker = machine.run();
    hub.next_beat();
    assert!(!leftover.exists());
    fs::write(machine.config(), "{").unwrap();
    let end = Instant::now() + Duration::from_secs(10);
    while machine.logged().is_empty() && Instant::now() < end {
        thread::sleep(Duration::from_millis(20));
    }
    assert!(machine.logged().starts_with("read worker config: line 1"), "{}", machine.logged());
}

#[test]
fn a_project_without_a_commit_is_logged_once_until_it_had_one_or_the_config_changed() {
    let machine = Machine::new();
    let head = machine.repo().join(".git").join("HEAD");
    let (there, missing) = (fs::read(&head).unwrap(), "ref: refs/heads/missing\n");
    fs::write(&head, missing).unwrap();
    let hub = Hub::start(hands_out(Vec::new()));
    machine.configure(&hub, &["prints"]);
    let _worker = machine.run();
    let logged_after = |beats| {
        (0..beats).for_each(|_| drop(hub.next_beat()));
        machine.log.lock().unwrap().clone()
    };
    let skipped = "skip project demo: no readable HEAD";
    assert_eq!(logged_after(12), [skipped]);

    fs::write(&head, there).unwrap();
    hub.wait("an offer", |seen| {
        (!seen.last()?.body["offers"].as_array()?.is_empty()).then_some(())
    });
    fs::write(&head, missing).unwrap();
    assert_eq!(logged_after(6), [skipped; 2]);

    machine.configure(&hub, &["prints", "fails"]);
    assert_eq!(logged_after(6), [skipped; 3]);
}

#[test]
fn output_the_hub_does_not_take_is_logged_once() {
    let machine = Machine::new();
    let mut others = hands_out(vec![machine.job(1, "sleeps")]);
    let hub = Hub::start(move |request| {
        if request.is("output") { Answer::Status(503, "", String::new()) } else { others(request) }
    });
    machine.configure(&hub, &["sleeps"]);
    let _worker = machine.run();
    hub.wait("more than ten tries", |seen| {
        (seen.iter().filter(|request| request.is("output")).count() > 10).then_some(())
    });
    assert_eq!(machine.logged(), "00000001-0000-4000-8000-000000000000/output: 503");
}

#[test]
fn a_new_worker_leaves_an_unconfirmed_job_folder() {
    let machine = Machine::new();
    let hub = Hub::start(hands_out(Vec::new()));
    machine.configure(&hub, &["prints"]);
    let worker = machine.run();
    hub.first("heartbeat");
    drop(worker);

    let mut folders = fs::read_dir(machine.home().join(".argus-jobs")).unwrap();
    let folder = folders.next().unwrap().unwrap().path().join("job-of-a-killed-worker");
    fs::create_dir(&folder).unwrap();
    fs::write(folder.join(".aqt-rig-active"), []).unwrap();

    let _worker = machine.run();
    hub.next_beat();
    assert!(folder.exists(), "a worker removed an unconfirmed checkout");
    assert!(machine.logged().contains("leave unconfirmed job folder"));
}

/// Windows cannot replace a program that runs.
#[cfg(unix)]
#[test]
fn a_replaced_worker_finishes_its_job_claims_nothing_and_ends() {
    let machine = Machine::new();
    let mut others = hands_out(vec![machine.job(1, "sleeps"), machine.job(2, "prints")]);
    let (told, job) = (Arc::new(AtomicBool::new(false)), machine.job(1, ""));
    let cancels = Arc::clone(&told);
    let hub = Hub::start(move |request| {
        let ends = cancels.load(Ordering::SeqCst);
        if ends && request.is("heartbeat") {
            return Answer::Json(json!({ "cancel": [job["id"]], "queued": true }));
        }
        others(request)
    });
    machine.configure(&hub, &["sleeps", "prints"]);
    let mut setup = machine.setup(machine.standalone(), quick());
    setup.binary = machine.home().join("argus-worker");
    let binary = setup.binary.clone();
    fs::write(&binary, "old").unwrap();
    let worker = machine.start(setup);
    hub.wait("the running job", is_running);
    fs::write(machine.home().join("new"), "new").unwrap();
    fs::rename(machine.home().join("new"), &binary).unwrap();
    hub.next_beat();
    let beat = hub.next_beat();
    assert_eq!((&beat["slots"], beat["active"].as_array().unwrap().len()), (&json!(1), 1));
    assert!(!worker.is_over());
    told.store(true, Ordering::SeqCst);
    worker.join();
    assert_eq!(hub.of("finish").len(), 1);
    assert_eq!(hub.of("claim").len(), 1);
}

/// A draining worker refuses a duplicate assignment without replacing the still-running job.
#[cfg(unix)]
#[test]
fn a_draining_worker_does_not_overwrite_an_active_job_with_a_refusal() {
    let machine = Machine::new();
    let job = machine.job(1, "sleeps");
    let (mut claims, log) = (0, Arc::clone(&machine.log));
    let hub = Hub::start(move |request| {
        if request.is("heartbeat") {
            return Answer::Json(json!({ "cancel": [], "queued": true }));
        }
        if request.is("claim") {
            claims += 1;
            // The second claim stays open until the worker drains, and then gets the job that runs.
            let is_draining = log.lock().unwrap().iter().any(|line| line.contains("was replaced"));
            return match claims {
                1 => Answer::Json(job.clone()),
                _ if is_draining => Answer::Json(job.clone()),
                _ => Answer::Status(503, "", String::new()),
            };
        }
        Answer::Json(json!({ "cancel": false }))
    });
    machine.configure(&hub, &["sleeps"]);
    let config: Value = serde_json::from_slice(&fs::read(machine.config()).unwrap()).unwrap();
    let mut config = config;
    config["slots"] = 2.into();
    fs::write(machine.config(), config.to_string()).unwrap();

    let mut setup = machine.setup(machine.standalone(), quick());
    setup.binary = machine.home().join("argus-worker");
    let binary = setup.binary.clone();
    fs::write(&binary, "old").unwrap();
    let worker = machine.start(setup);
    hub.wait("the running job", is_running);
    hub.wait("the second claim", |seen| {
        (seen.iter().filter(|request| request.is("claim")).count() >= 2).then_some(())
    });
    fs::write(machine.home().join("new"), "new").unwrap();
    fs::rename(machine.home().join("new"), &binary).unwrap();
    hub.wait("the active duplicate refusal", |_| {
        machine.logged().contains("the job was already started").then_some(())
    });
    worker.stop.stop();
    worker.join();
    let finishes = hub.of("finish");
    assert_eq!(finishes.len(), 1, "the duplicate refusal reported a second finish");
    assert_eq!(finishes[0].body["state"], json!("cancelled"));
}
