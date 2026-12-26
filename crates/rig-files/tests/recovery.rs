//! Ends a run at each point where a process may die, by either program, and has either program go
//! on from there.
#![cfg(unix)]
#![allow(clippy::unwrap_used)]

mod common;

use std::fs;
use std::panic::{AssertUnwindSafe, catch_unwind, resume_unwind};
use std::path::{Path, PathBuf};

use common::{Run, ask_go, snapshot};
use rig_files::Point;
use serde_json::{Value as Json, json};

const SETTINGS: &str = "~/.app/settings.json";
const NOTE: &str = "~/.note";

/// What a home folder went through before the run that is cut off.
struct Scene {
    name: &'static str,
    /// Prepares the folder, also with runs, and gives the run to cut off.
    prepare: fn(&Run) -> Run,
}

fn settings(run: &Run) -> PathBuf {
    run.home.join(".app/settings.json")
}

fn put(path: &Path, text: &str) {
    fs::create_dir_all(path.parent().unwrap()).unwrap();
    fs::write(path, text).unwrap();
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
            Run { overwrite: vec![NOTE.into()], ..ours }.answer();
            run.clone()
        },
    },
    Scene {
        name: "a file of aqt-rig given back",
        prepare: |run| {
            run.declaring("text", NOTE, json!("ours\n")).answer();
            run.clone()
        },
    },
    Scene {
        name: "a key put back",
        prepare: |run| {
            let run = run.declaring("json", SETTINGS, json!({"model": "opus"}));
            put(&settings(&run), "{\"model\": \"opus\", \"own\": 1}");
            run.answer();
            put(&settings(&run), "{\"model\": \"app\", \"own\": 2}");
            run
        },
    },
];

/// Makes each run with the program it is for, Go's all at once.
fn make(runs: &[(Run, bool)]) -> Vec<Json> {
    let for_go: Vec<_> = runs.iter().filter(|(_, go)| *go).map(|(run, _)| run.clone()).collect();
    let answers = if for_go.is_empty() { Vec::new() } else { ask_go(&for_go) };
    let mut from_go = answers.into_iter();
    runs.iter().map(|(run, go)| if *go { from_go.next().unwrap() } else { run.answer() }).collect()
}

#[test]
fn a_run_cut_off_anywhere_ends_as_if_it_was_not() {
    let folder = tempfile::tempdir().unwrap();
    let (mut cut, mut again, mut release, mut expected) = (vec![], vec![], vec![], vec![]);
    for (number, scene) in SCENES.iter().enumerate() {
        let whole = Run::at(&folder.path().join(format!("{number}-whole")));
        let run = (scene.prepare)(&whole);
        run.answer();
        let after = snapshot(whole.home.parent().unwrap());
        Run { calls: Vec::new(), ..whole.clone() }.answer();
        let released = snapshot(whole.home.parent().unwrap());
        for point in 1..=3 {
            for (cut_by_go, resumed_by_go) in [(true, false), (false, true), (false, false)] {
                let what = format!("{number}-{point}-{cut_by_go}-{resumed_by_go}");
                let start = Run::at(&folder.path().join(what));
                let run = (scene.prepare)(&start);
                cut.push((Run { cut: point, ..run.clone() }, cut_by_go));
                again.push((run.clone(), resumed_by_go));
                release.push((Run { calls: Vec::new(), ..start }, resumed_by_go));
                expected.push((scene.name, point, after.clone(), released.clone()));
            }
        }
    }
    let was_cut = make(&cut).iter().filter(|answer| answer["cut"] == true).count();
    make(&again);
    let check = |released: bool| {
        for ((run, _), (name, point, after, at_the_end)) in again.iter().zip(&expected) {
            let root = run.home.parent().unwrap();
            let wanted = if released { at_the_end } else { after };
            assert_eq!(&snapshot(root), wanted, "{name}, cut at {point}: {}", root.display());
        }
    };
    check(false);
    make(&release);
    check(true);
    println!("{was_cut} of {} runs were cut off", cut.len());
    assert!(was_cut >= 60, "only {was_cut} runs were cut off");
}

#[test]
fn either_program_keeps_an_apps_edit_until_the_first_enforced_write_is_settled() {
    let folder = tempfile::tempdir().unwrap();
    let mut cut = Vec::new();
    let mut again = Vec::new();
    for point in 1..=3 {
        for (writer, reader) in [(true, true), (true, false), (false, true), (false, false)] {
            let name = format!("cut-{point}-go-{writer}-to-go-{reader}");
            let run = Run::at(&folder.path().join(name));
            put(&settings(&run), r#"{"keep":1}"#);
            let run = run.declaring("json", SETTINGS, json!({"model": "managed"}));
            cut.push((Run { cut: point, ..run.clone() }, writer));
            again.push((run, reader));
        }
    }
    assert!(make(&cut).iter().all(|answer| answer["cut"] == true));
    let edited = r#"{"keep":1,"model":"app-edit"}"#;
    let data =
        |run: &Run| serde_json::from_slice::<Json>(&fs::read(settings(run)).unwrap()).unwrap();
    let managed = json!({"keep":1, "model":"managed"});
    for (run, _) in &cut {
        if run.cut == 1 {
            assert_eq!(data(run), json!({"keep":1}));
        } else {
            assert_eq!(data(run), managed);
        }
        put(&settings(run), edited);
    }
    for _ in 0..2 {
        make(&again);
        for (run, _) in &cut {
            if run.cut == 3 {
                assert_eq!(data(run), managed, "{}", run.home.display());
            } else {
                let live = fs::read_to_string(settings(run)).unwrap();
                assert_eq!(live, edited, "{}", run.home.display());
            }
        }
    }
}

#[test]
fn what_an_app_writes_after_a_cut_stays() {
    let folder = tempfile::tempdir().unwrap();
    let mut runs = Vec::new();
    for point in 1..=3 {
        for by_go in [false, true] {
            let start = Run::at(&folder.path().join(format!("{point}-{by_go}")));
            put(&start.home.join(".note"), "mine\n");
            let run = start.declaring("text", NOTE, json!("ours\n"));
            Run { overwrite: vec![NOTE.into()], cut: point, ..run.clone() }.answer();
            put(&start.home.join(".note"), "the app's\n");
            runs.push((run, by_go));
            runs.push((start, by_go));
        }
    }
    let (declared, released): (Vec<_>, Vec<_>) =
        runs.into_iter().partition(|(run, _)| !run.calls.is_empty());
    for step in [declared, released] {
        make(&step);
        for (run, _) in &step {
            let note = fs::read_to_string(run.home.join(".note")).unwrap();
            assert_eq!(note, "the app's\n", "{}", run.home.display());
        }
    }
}

#[test]
fn a_folder_moved_aside_by_a_run_that_died_before_it_wrote_comes_back() {
    for resumed_by_go in [false, true] {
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
        make(&[(run, resumed_by_go)]);
        assert!(path.is_file() && aside.join("kept").is_file());
        make(&[(start, resumed_by_go)]);
        assert_eq!(fs::read_to_string(path.join("kept")).unwrap(), "the owner's");
        assert!(!aside.exists());
    }
}
