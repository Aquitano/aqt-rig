//! Interrupt each change, retry it, and verify what the owner gets back.
#![cfg(unix)]
#![allow(clippy::unwrap_used)]

mod common;

use std::fs;
use std::panic::{AssertUnwindSafe, catch_unwind, resume_unwind};
use std::path::PathBuf;

use common::{NOTE, Run, SETTINGS, put, snapshot};
use rig_files::Point;
use serde_json::{Value as Json, json};

/// What a home folder went through before the run that is cut off.
struct Scene {
    name: &'static str,
    /// Prepares the folder, also with runs, and gives the run to cut off.
    prepare: fn(&Run) -> Run,
}

fn settings(run: &Run) -> PathBuf {
    run.home.join(".app/settings.json")
}

const SCENES: [Scene; 8] = [
    Scene {
        name: "a yes to replace the owner's value",
        prepare: |run| {
            put(&settings(run), "{\n  \"model\": \"mine\",\n  \"own\": 1\n}\n");
            Run {
                agree: true,
                ..run.declaring("json", SETTINGS, json!({"model": "opus", "new": 1}))
            }
        },
    },
    Scene {
        name: "a file that was not there",
        prepare: |run| run.declaring("json", SETTINGS, json!({"model": "opus"})),
    },
    Scene {
        name: "the owner's text",
        prepare: |run| {
            put(&run.home.join(".note"), "mine\n");
            Run { overwrite: vec![NOTE.into()], ..run.declaring("text", NOTE, json!("ours\n")) }
        },
    },
    Scene {
        name: "a folder in the way",
        prepare: |run| {
            put(&run.home.join(".note/kept"), "the owner's");
            Run { agree: true, ..run.declaring("text", NOTE, json!("ours\n")) }
        },
    },
    Scene {
        name: "a link into the repo",
        prepare: |run| {
            put(&run.repo.join("old.json"), "{\"model\": \"opus\", \"own\": 1}");
            fs::create_dir_all(run.home.join(".app")).unwrap();
            std::os::unix::fs::symlink(run.repo.join("old.json"), settings(run)).unwrap();
            run.declaring("json", SETTINGS, json!({"model": "opus", "new": true}))
        },
    },
    Scene {
        name: "the owner's text given back",
        prepare: |run| {
            put(&run.home.join(".note"), "mine\n");
            let ours = run.declaring("text", NOTE, json!("ours\n"));
            Run { overwrite: vec![NOTE.into()], ..ours }.apply();
            run.clone()
        },
    },
    Scene {
        name: "a file of aqt-rig given back",
        prepare: |run| {
            run.declaring("text", NOTE, json!("ours\n")).apply();
            run.clone()
        },
    },
    Scene {
        name: "a key put back",
        prepare: |run| {
            let run = run.declaring("json", SETTINGS, json!({"model": "opus"}));
            put(&settings(&run), "{\"model\": \"opus\", \"own\": 1}");
            run.apply();
            put(&settings(&run), "{\"model\": \"app\", \"own\": 2}");
            run
        },
    },
];

#[test]
fn a_run_cut_off_anywhere_ends_as_if_it_was_not() {
    let folder = tempfile::tempdir().unwrap();
    for (number, scene) in SCENES.iter().enumerate() {
        let whole = Run::at(&folder.path().join(format!("{number}-whole")));
        let run = (scene.prepare)(&whole);
        run.apply();
        let after = snapshot(whole.home.parent().unwrap());
        Run { calls: Vec::new(), ..whole.clone() }.apply();
        let released = snapshot(whole.home.parent().unwrap());
        for point in 1..=3 {
            let start = Run::at(&folder.path().join(format!("{number}-{point}")));
            let root = start.home.parent().unwrap();
            let what = format!("{}, cut at {point}: {}", scene.name, root.display());
            let run = (scene.prepare)(&start);
            assert!(Run { cut: point, ..run.clone() }.apply(), "not cut off: {what}");
            run.apply();
            assert_eq!(snapshot(root), after, "{what}");
            Run { calls: Vec::new(), ..start.clone() }.apply();
            assert_eq!(snapshot(root), released, "{what}");
        }
    }
}

#[test]
fn the_run_keeps_an_apps_edit_until_the_first_enforced_write_is_settled() {
    let folder = tempfile::tempdir().unwrap();
    let edited = r#"{"keep":1,"model":"app-edit"}"#;
    let data =
        |run: &Run| serde_json::from_slice::<Json>(&fs::read(settings(run)).unwrap()).unwrap();
    let managed = json!({"keep":1, "model":"managed"});
    for point in 1..=3 {
        let run = Run::at(&folder.path().join(format!("cut-{point}")));
        put(&settings(&run), r#"{"keep":1}"#);
        let run = run.declaring("json", SETTINGS, json!({"model": "managed"}));
        assert!(Run { cut: point, ..run.clone() }.apply());
        if point == 1 {
            assert_eq!(data(&run), json!({"keep":1}));
        } else {
            assert_eq!(data(&run), managed);
        }
        put(&settings(&run), edited);
        for _ in 0..2 {
            run.apply();
            if point == 3 {
                assert_eq!(data(&run), managed, "{}", run.home.display());
            } else {
                let live = fs::read_to_string(settings(&run)).unwrap();
                assert_eq!(live, edited, "{}", run.home.display());
            }
        }
    }
}

#[test]
fn what_an_app_writes_after_a_cut_stays() {
    let folder = tempfile::tempdir().unwrap();
    for point in 1..=3 {
        let start = Run::at(&folder.path().join(format!("{point}")));
        let note = start.home.join(".note");
        put(&note, "mine\n");
        let run = start.declaring("text", NOTE, json!("ours\n"));
        Run { overwrite: vec![NOTE.into()], cut: point, ..run.clone() }.apply();
        put(&note, "the app's\n");
        for step in [run, start] {
            step.apply();
            assert_eq!(fs::read_to_string(&note).unwrap(), "the app's\n", "{}", note.display());
        }
    }
}

#[test]
fn a_folder_moved_aside_by_a_run_that_died_before_it_wrote_comes_back() {
    let folder = tempfile::tempdir().unwrap();
    let start = Run::at(folder.path());
    let (path, aside) = (start.home.join(".note"), start.home.join(".note.pre-aqt-rig"));
    put(&path.join("kept"), "the owner's");
    let run = start.declaring("text", NOTE, json!("ours\n"));
    let died = run.on_files(|mut files, declared| {
        files.consent = rig_files::Consent::to(files.questions(declared));
        let decided = files.decide(&declared[0]);
        catch_unwind(AssertUnwindSafe(|| {
            decided.apply(&mut |point| {
                assert_eq!(point, Point::Claimed);
                fs::rename(&path, &aside).unwrap();
                resume_unwind(Box::new("died"));
            })
        }))
    });
    assert!(died.is_err());
    run.apply();
    assert!(path.is_file() && aside.join("kept").is_file());
    start.apply();
    assert_eq!(fs::read_to_string(path.join("kept")).unwrap(), "the owner's");
    assert!(!aside.exists());
}
