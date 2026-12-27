//! What a status starts, and what it says.
#![cfg(unix)]
#![allow(clippy::unwrap_used)]

mod support;

use std::fs;

use rig_config::{Machine, NamedBy, Os};
use rig_state::Moment;
use rig_status::{
    ApplyState, Facts, Reader, Request, Sources, Status, SyncState, UpgradeState, Verdict, collect,
    json, judge, render,
};
use serde_json::json;
use support::{Scratch, assert_is_a_report, moment, rig_ts};

fn now() -> Moment {
    moment("2026-12-23T10:00:00Z")
}

fn repo(profile: &str) -> Scratch {
    let scratch = Scratch::new();
    scratch.write("repo/rig.yaml", "");
    scratch.write("repo/.env.schema", "EMAIL=\n");
    scratch.write("repo/rig.ts", &rig_ts(profile));
    scratch.git(&["init", "-q", "-b", "main"]);
    let calls = scratch.root.path().join("calls");
    let answer = "{\"config\":{\"EMAIL\":{\"value\":\"me\"}},\"errors\":{}}";
    let script = format!("echo $1 >> {}\necho '{answer}'", calls.display());
    scratch.program("varlock", &script);
    scratch
}

fn calls(scratch: &Scratch) -> String {
    fs::read_to_string(scratch.root.path().join("calls")).unwrap_or_default()
}

fn facts(scratch: &Scratch, named_by: NamedBy) -> Facts {
    let place = scratch.place(named_by);
    let machine = Machine::default();
    let request = Request {
        place: &place,
        machine: &machine,
        os: Os::current(),
        hostname: "box",
        version: "0.10.0",
        now: now(),
    };
    let checkout = scratch.checkout();
    let sources = Sources { checkout: &checkout, scheduler: None };
    collect(&request, &sources, || scratch.config()).unwrap()
}

#[test]
fn varlock_runs_once_and_only_for_a_file_that_reads_a_value() {
    let reads = repo("m.text(\"~/.mail\", env.EMAIL);");
    assert_eq!(facts(&reads, NamedBy::Flag).files.0.unwrap().len(), 1);
    assert_eq!(calls(&reads), "load\n");

    let step = "m.step(\"s\", { check: shell`true`, run: shell`true`, env: { A: env.EMAIL } });";
    let reads_none = repo(&format!("m.text(\"~/.plain\", \"x\");\n{step}"));
    assert_eq!(facts(&reads_none, NamedBy::Flag).files.0.unwrap().len(), 1);
    assert_eq!(calls(&reads_none), "");
}

#[test]
fn a_repo_nobody_chose_starts_no_program() {
    let scratch = repo("m.text(\"~/.mail\", env.EMAIL);");
    scratch.program("monitor", &format!("echo git >> {}/calls", scratch.root.path().display()));
    let monitor = scratch.root.path().join("bin/monitor");
    scratch.git(&["config", "core.fsmonitor", monitor.to_str().unwrap()]);
    let found = facts(&scratch, NamedBy::Folder);
    assert_eq!(calls(&scratch), "");
    assert!(found.repo.error.unwrap().contains("runs no git in a repo you did not choose"));

    facts(&scratch, NamedBy::Flag);
    assert!(calls(&scratch).contains("git\n"), "the monitor would have shown a git that ran");
}

/// A machine that went back to this release holds words it does not know.
#[test]
fn what_a_later_release_wrote_is_said_and_stays_a_valid_report() {
    let scratch = repo("");
    let at = "2026-12-23T09:00:00Z";
    let failed = json!([{"name": "x", "event": "nap", "error": "e", "at": at}]);
    let state = json!({
        "links": null,
        "apply": {"at": at, "changes": {"steps": [{"name": "a", "outcome": "paused"}]}},
        "sync": {"last": {"state": "asleep", "at": at}, "first_attempt_at": at, "last_ok_at": at},
        "upgrade": {"at": at, "managers": [{"manager": "scoop", "outcome": "ran"}]},
        "extensions": {"commit": "abc", "folder": "1", "failed": failed},
    });
    scratch.write("home/.local/state/aqt-rig/state.json", &state.to_string());
    let found = facts(&scratch, NamedBy::Flag);
    assert_eq!(found.sync.state, SyncState::Ended(rig_sync::State::Error));
    assert_eq!(found.apply.state, ApplyState::Error);
    assert_eq!(found.upgrade.state, UpgradeState::Never);
    assert!(found.upgrade.error.as_ref().unwrap().contains("a later aqt-rig release"));
    let health = judge(&found, now());
    assert_eq!(health.verdict, Verdict::Failing);
    assert!(health.findings.iter().any(|f| f.message == "extensions failed in their last run: x"));
    let home = scratch.home();
    let reader = Reader { home: &home, user: "me", timer_advice: "", now: now() };
    let said = render(&found, &reader);
    assert!(said.contains("; a later aqt-rig release wrote down why"), "{said}");
    assert_is_a_report(&json(&Status::new(found, now())).unwrap());
}

#[test]
fn a_rollback_hold_is_a_valid_report() {
    let scratch = repo("");
    scratch.write(
        "home/.local/state/aqt-rig/rollback.json",
        &json!({
            "version": 1,
            "repo": scratch.repo(),
            "branch": "main",
            "target": "0123456789012345678901234567890123456789",
            "profile": "dev",
        })
        .to_string(),
    );
    let found = facts(&scratch, NamedBy::Flag);
    assert!(found.rollback.is_some());
    assert_is_a_report(&json(&Status::new(found, now())).unwrap());
}
