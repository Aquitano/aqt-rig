//! Reads what Go saved, lets the same runs end on it, and compares the file with Go's, byte for byte.
#![allow(clippy::unwrap_used, clippy::panic)]

use std::fs;
use std::path::{Path, PathBuf};
use std::time::{Duration, SystemTime};

use rig_native::records::{StateError, StateFolder};
use rig_state::{
    ApplyResult, Moment, Remembered, ReportResult, State, SyncRecord, SyncResult, load, update,
};
use serde::Deserialize;
use serde_json::json;

#[derive(Deserialize)]
#[serde(rename_all = "PascalCase")]
struct Run {
    before: String,
    after: String,
    kind: String,
    at: Option<Moment>,
    apply: Option<ApplyResult>,
    sync: Option<SyncResult>,
    repo: PathBuf,
    wanted: String,
}

struct Home(tempfile::TempDir);

impl Home {
    fn holding(text: &str) -> Self {
        let home = Self(tempfile::tempdir().unwrap());
        fs::create_dir_all(home.folder().path()).unwrap();
        fs::write(home.file(), text).unwrap();
        home
    }

    fn folder(&self) -> StateFolder {
        StateFolder::of(self.0.path())
    }

    fn file(&self) -> PathBuf {
        self.folder().path().join("state.json")
    }

    fn text(&self) -> String {
        fs::read_to_string(self.file()).unwrap()
    }
}

/// Saves every part from its type, so none is copied from the file it was read from.
fn save_typed(from: State) -> String {
    let home = Home::holding("{}");
    update(&home.folder(), |state| {
        state.links = from.links;
        state.apply = from.apply;
        state.sync = from.sync;
        state.upgrade = from.upgrade;
        state.self_upgrade = from.self_upgrade;
        state.skills = from.skills;
        state.skill_links = from.skill_links;
        state.report = from.report;
        state.extensions = from.extensions;
        state.unchanged = from.unchanged;
        state.installed = from.installed;
    })
    .unwrap();
    home.text()
}

fn is_all_read(state: &State) -> bool {
    let read = |last: &Remembered<SyncResult>| last.read().is_some();
    state.apply.as_ref().is_none_or(|apply| apply.read().is_some())
        && state.upgrade.as_ref().is_none_or(|upgrade| upgrade.read().is_some())
        && state.sync.as_ref().is_none_or(|sync| read(&sync.last))
        && state.extensions.iter().flat_map(|e| &e.failed).all(|failed| failed.read().is_some())
}

#[test]
fn runs_leave_the_file_go_leaves() {
    let question = json!({"Seed": 7, "Cases": 400}).to_string();
    let answer = rig_oracle::ask("./internal/state", "TestOracleHistory", question.as_bytes());
    let runs: Vec<Run> = serde_json::from_slice(&answer).unwrap();
    assert!(runs.len() >= 1200, "Go answered {} runs", runs.len());
    for run in runs {
        let home = Home::holding(&run.before);
        let state = load(&home.folder()).unwrap();
        assert!(is_all_read(&state), "a word Go uses is unknown in {}", run.before);
        assert_eq!(save_typed(state), run.before);

        update(&home.folder(), |state| match run.kind.as_str() {
            "apply" => state.save_apply(run.apply.clone().unwrap()),
            "start" => {
                state.sync = Some(SyncRecord::started(state.sync.take(), run.at.unwrap()));
            }
            "record" => {
                let result = run.sync.clone().unwrap();
                state.sync = Some(SyncRecord::ended(state.sync.take(), result));
            }
            other => panic!("Go let a run of kind {other} end"),
        })
        .unwrap();
        assert_eq!(home.text(), run.after, "after {} on {}", run.kind, run.before);
        let sync = load(&home.folder()).unwrap().sync;
        let wanted = sync.and_then(|sync| sync.wanted_for(&run.repo)).unwrap_or_default();
        assert_eq!(wanted, run.wanted, "for {} in {}", run.repo.display(), run.after);
    }
}

#[test]
fn what_a_later_release_wrote_survives_the_runs_of_this_one() {
    let later = json!({
        "links": null,
        "apply": {"at": "2026-12-23T10:00:00Z", "unattended": false, "speed": 1.50,
            "changes": {"steps": [{"name": "a", "outcome": "paused", "duration_ms": 3}]}},
        "sync": {
            "last": {"state": "asleep", "at": "2026-12-23T10:00:00Z",
                "wanted_release": "v2.0.0", "wanted_repo": "/r/a"},
            "first_attempt_at": "2026-12-20T10:00:00Z",
            "naps": 12_345_678_901_234_567_890_u64,
        },
        "extensions": {"commit": "abc", "folder": "1", "signed": true,
            "failed": [{"name": "x", "event": "nap", "error": "e", "at": "2026-12-23T10:00:00Z"}]},
        "installed": [{"name": "s", "profile": "p", "run": {"kind": "wasm", "arg": "x"},
            "undo": {"kind": "wasm", "arg": "y"}, "retries": 2}],
        "dreams": {"b": 1, "a": [2.50]},
    });
    let home = Home::holding(&later.to_string());
    let at = Moment::new(SystemTime::now());
    update(&home.folder(), |state| {
        assert!(state.apply.as_ref().unwrap().read().is_none());
        assert!(state.installed[0].undo.command().is_none());
        state.report = Some(ReportResult { at, error: None });
        state.installed[0].released = true;
        state.extensions.as_mut().unwrap().failed.clear();
        state.sync = Some(SyncRecord::started(state.sync.take(), at));
    })
    .unwrap();

    let saved: serde_json::Value = serde_json::from_str(&home.text()).unwrap();
    assert_eq!(saved["apply"].to_string(), later["apply"].to_string());
    assert_eq!(saved["dreams"].to_string(), later["dreams"].to_string());
    assert_eq!(saved["sync"]["naps"], later["sync"]["naps"]);
    assert_eq!(saved["sync"]["first_attempt_at"], "2026-12-20T10:00:00Z");
    assert_eq!(saved["sync"]["last"]["reason"]["code"], "unfinished");
    assert_eq!(saved["extensions"], json!({"commit": "abc", "folder": "1", "signed": true}));
    assert_eq!(saved["installed"][0]["retries"], 2);
    assert_eq!(saved["installed"][0]["released"], true);
    let sync = load(&home.folder()).unwrap().sync.unwrap();
    assert_eq!(sync.wanted_for(Path::new("/r/a")).as_deref(), Some("v2.0.0"));
    assert_eq!(sync.wanted_for(Path::new("/r/b")), None);
}

#[test]
fn a_part_that_is_damaged_is_an_error_and_the_file_stays() {
    let text = r#"{"installed":[{"name":3}]}"#;
    let home = Home::holding(text);
    let error = update(&home.folder(), |state| state.report = None).unwrap_err();
    assert!(matches!(&error, StateError::Damaged { path, .. } if *path == home.file()), "{error}");
    assert_eq!(home.text(), text);
}

#[test]
fn a_moment_measures_time_and_keeps_its_offset() {
    let read = |text: &str| serde_json::from_value::<Moment>(json!(text)).unwrap();
    let (early, late) = (read("2026-12-23T10:00:00.5+05:45"), read("2026-12-23T04:15:01.75Z"));
    assert_eq!(late.since(early), Duration::from_millis(1250));
    assert_eq!(early.since(late), Duration::ZERO);
    assert_eq!(early.to_string(), "2026-12-23T10:00:00.5+05:45");
    assert_eq!(early.to_the_second(), "2026-12-23T10:00:00+05:45");
    assert_eq!(Moment::default().to_string(), "0001-01-01T00:00:00Z");
    assert_eq!(late.time(), SystemTime::UNIX_EPOCH + Duration::from_millis(1_797_999_301_750));
}
