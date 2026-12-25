#![allow(clippy::unwrap_used)]

use std::collections::BTreeMap;
use std::fs;
use std::path::Path;
use std::thread;

use rig_native::records::{LinkRecord, Record, StateError, StateFolder, StoreRecords};
use serde_json::json;
use serde_json::value::RawValue;

fn raw(text: &str) -> Option<Box<RawValue>> {
    Some(RawValue::from_string(text.into()).unwrap())
}

fn stores() -> Vec<StoreRecords> {
    let record = |address: &[&str],
                  before: Option<&str>,
                  base: Option<&str>,
                  pending: Option<&str>| Record {
        enforced: base == Some("1.50"),
        address: address.iter().map(ToString::to_string).collect(),
        named: 0,
        before: before.and_then(raw),
        base: base.and_then(raw),
        pending: pending.and_then(raw),
        profile: "desk & <lab>".into(),
    };
    let records = vec![
        record(&["theme", "a\"b\\c\u{8}\u{1f}\u{7f}\u{2028}é"], None, Some("1.50"), None),
        record(&[], Some("null"), Some(r#"{"z":[1e400,-0.0],"a":"<&>"}"#), Some("\"\\n\"")),
    ];
    let store = |target: &str| StoreRecords { target: target.into(), ..Default::default() };
    vec![
        StoreRecords {
            format: "json".into(),
            secret: true,
            records,
            ..store("~/.config/<a> & b.json")
        },
        StoreRecords { format: "text".into(), secret: true, ..store("~/marked") },
        StoreRecords {
            created: true,
            moved_to: "/home/me/x.pre-aqt-rig".into(),
            ..store("~/moved")
        },
    ]
}

fn files(home: &Path) -> BTreeMap<String, String> {
    let read = |entry: fs::DirEntry| {
        let text = fs::read_to_string(entry.path()).unwrap();
        (entry.file_name().into_string().unwrap(), text)
    };
    let folder = StateFolder::of(home).path().join("records");
    fs::read_dir(folder).unwrap().map(|entry| read(entry.unwrap())).collect()
}

#[test]
fn go_and_rust_write_the_same_record_files_and_read_each_others_state() {
    let homes = [(); 3].map(|()| tempfile::tempdir().unwrap());
    let [ours, theirs, back] = homes.each_ref().map(|home| StateFolder::of(home.path()));
    for store in stores() {
        ours.save_records(&store).unwrap();
    }
    ours.update(|state| {
        let link = |name: &str, moved_to| LinkRecord {
            path: homes[0].path().join(name),
            source: homes[1].path().join("a & b"),
            moved_to,
        };
        state.links = vec![link("one", None), link("two", Some(homes[2].path().join("copy")))];
        state.skill_links = vec![link("skill", None)];
        let apply = json!({"at": "2026-12-23T10:00:00.120000001+01:00", "unattended": true, "failed": ["<x>"]});
        state.other.insert("apply".into(), apply);
        state.other.insert("unchanged".into(), json!({"step": "abc"}));
    })
    .unwrap();

    let question = json!({"from": homes[0].path(), "to": homes[1].path()}).to_string();
    rig_oracle::ask("./internal/state", "TestOracleState", question.as_bytes());

    assert_eq!(files(homes[0].path()), files(homes[1].path()));
    assert_eq!(ours.load().unwrap(), theirs.load().unwrap());
    let listing = theirs.all_records().unwrap();
    assert!(listing.failed.is_empty() && listing.read.len() == 3);
    for store in &listing.read {
        back.save_records(store).unwrap();
        back.save_records(&StoreRecords { target: store.target.clone(), ..Default::default() })
            .unwrap();
        assert!(back.records(&store.target).unwrap().is_none(), "an empty store kept its file");
        back.save_records(store).unwrap();
    }
    assert_eq!(files(homes[1].path()), files(homes[2].path()));

    #[cfg(unix)]
    for entry in fs::read_dir(ours.path().join("records")).unwrap() {
        use std::os::unix::fs::PermissionsExt;
        assert_eq!(entry.unwrap().metadata().unwrap().permissions().mode() & 0o777, 0o600);
    }
}

#[test]
fn a_damaged_record_file_is_an_error_that_names_it_and_hides_no_other() {
    let home = tempfile::tempdir().unwrap();
    let folder = StateFolder::of(home.path());
    assert!(folder.all_records().unwrap().read.is_empty());
    for store in stores() {
        folder.save_records(&store).unwrap();
    }
    let before = files(home.path());
    let file_of = |target: &str| {
        let (name, _) = before.iter().find(|(_, text)| text.contains(target)).unwrap();
        folder.path().join("records").join(name)
    };
    let (marked, moved) = (file_of("~/marked"), file_of("~/moved"));
    fs::write(&marked, r#"{"target":"~/marked","records":[{"address":["secret-key"#).unwrap();
    fs::write(&moved, r#"{"target":"~/other","records":null}"#).unwrap();
    fs::write(folder.path().join("records").join(".tmp-1"), "half").unwrap();

    for (target, file) in [("~/marked", &marked), ("~/moved", &moved)] {
        let Err(StateError::Damaged { path, reason }) = folder.records(target) else {
            panic!("the damaged records of {target} were read")
        };
        assert_eq!(&path, file);
        assert!(!reason.contains("secret-key"), "{reason}");
    }
    let listing = folder.all_records().unwrap();
    assert_eq!(listing.read.len(), 1);
    assert_eq!(listing.failed.len(), 2);
}

#[test]
fn the_state_keeps_what_it_does_not_know_and_updates_take_turns() {
    let home = tempfile::tempdir().unwrap();
    let folder = StateFolder::of(home.path());
    let file = folder.path().join("state.json");
    fs::create_dir_all(folder.path()).unwrap();
    fs::write(&file, r#"{"later":{"b":1.50,"a":[12345678901234567890]},"links":null,"count":[]}"#)
        .unwrap();
    thread::scope(|scope| {
        for writer in 0..8 {
            let folder = &folder;
            scope.spawn(move || {
                for _ in 0..5 {
                    folder
                        .update(|state| {
                            let count = state.other["count"].as_array_mut().unwrap();
                            count.push(writer.into());
                        })
                        .unwrap();
                }
            });
        }
    });
    let state = folder.load().unwrap();
    assert_eq!(state.other["count"].as_array().unwrap().len(), 40);
    assert_eq!(state.other["later"].to_string(), r#"{"b":1.50,"a":[12345678901234567890]}"#);

    fs::write(&file, r#"{"links":[{"path":3}]}"#).unwrap();
    assert!(matches!(folder.update(|_| {}), Err(StateError::Damaged { path, .. }) if path == file));
    assert_eq!(fs::read_to_string(&file).unwrap(), r#"{"links":[{"path":3}]}"#);
}
