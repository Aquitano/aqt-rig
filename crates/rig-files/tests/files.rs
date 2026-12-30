//! What a person or another program sees of a file that something goes wrong with.
#![allow(clippy::unwrap_used)]

mod common;

use std::fs;
use std::path::{Path, PathBuf};

use common::{Declared, NOTE, Run, SETTINGS, put};
use rig_domain::Kept;
use rig_files::{
    Addresses, Consent, Difference, Effect, FileError, Held, Outcome, Point, SettingsError, State,
    TargetFile,
};
use rig_native::atomic::write_private;
use rig_native::records::{LinkRecord, StateError};
use serde_json::{Value as Json, json};

struct Machine {
    _folder: tempfile::TempDir,
    run: Run,
    settings: PathBuf,
    note: PathBuf,
}

impl Machine {
    fn new() -> Self {
        let folder = tempfile::tempdir().unwrap();
        let run = Run::at(folder.path());
        let (settings, note) = (run.home.join(".app/settings.json"), run.home.join(".note"));
        Self { _folder: folder, run, settings, note }
    }

    fn records(&self) -> Vec<PathBuf> {
        let folder = self.run.home.join(".local/state/aqt-rig/records");
        let entries = fs::read_dir(folder).into_iter().flatten();
        entries.map(|entry| entry.unwrap().path()).collect()
    }
}

fn read(path: &Path) -> String {
    fs::read_to_string(path).unwrap()
}

fn settings(run: &Run, doc: Json) -> Run {
    run.declaring("json", SETTINGS, doc)
}

/// Applies the one file of a run and calls `meanwhile` at each point.
fn apply(run: &Run, meanwhile: &mut dyn FnMut(Point)) -> Outcome {
    run.on_files(|files, declared| files.decide(&declared[0]).apply(meanwhile))
}

fn at_claim(act: impl Fn()) -> impl FnMut(Point) {
    move |point| {
        if point == Point::Claimed {
            act();
        }
    }
}

#[test]
fn a_file_with_a_damaged_record_is_left_alone_and_the_error_names_the_record() {
    for damage in [
        "{ broken",
        "null",
        r#"{"target":"~/.app/settings.json","format":"json","records":[{"address":["model"],"before":{"kind":"hunter2"},"profile":"main"}]}"#,
    ] {
        let machine = Machine::new();
        apply(&settings(&machine.run, json!({"model": "opus"})), &mut |_| {});
        let live = read(&machine.settings);
        let [record] = machine.records().try_into().unwrap();
        write_private(&record, damage.as_bytes()).unwrap();

        let next = settings(&machine.run, json!({"model": "sonnet"}));
        let outcome = apply(&next, &mut |_| {});
        let State::Unreadable(FileError::ReadRecords(StateError::Damaged { path, .. })) =
            &outcome.state
        else {
            panic!("{damage}: {outcome:?}");
        };
        assert_eq!(*path, record);
        assert!(!outcome.error().unwrap().to_string().contains("hunter2"));
        assert_eq!((read(&machine.settings), read(&record)), (live, damage.into()));
        let compared = next.on_files(|files, declared| files.compare(&declared[0]));
        assert!(matches!(compared.difference, Difference::CannotRead(_)), "{compared:?}");
    }
}

#[cfg(unix)]
#[test]
fn a_long_directory_link_stays_when_replacement_is_refused() {
    use std::os::unix::fs::symlink;

    let folder = tempfile::tempdir().unwrap();
    let run = Run::at(folder.path());
    let name = "n".repeat(200);
    let target = format!("~/.app/{name}");
    let path = run.home.join(".app").join(&name);
    let real = run.home.join("real");
    fs::create_dir_all(path.parent().unwrap()).unwrap();
    fs::create_dir_all(&real).unwrap();
    symlink(&real, &path).unwrap();
    let run = run.declaring("text", &target, json!("ours\n"));

    let outcome = run.on_files(|mut files, declared| {
        files.consent = Consent::to(files.questions(declared));
        files.decide(&declared[0]).apply(&mut |_| {})
    });
    assert!(outcome.error().is_some(), "{outcome:?}");
    assert_eq!(fs::read_link(path).unwrap(), real);
}

/// `~/.bash_profile` is often a link to `~/.bashrc`. Each has its own text from before.
#[cfg(unix)]
#[test]
fn a_declared_link_takes_no_records_of_the_file_it_leads_to() {
    let folder = tempfile::tempdir().unwrap();
    let declare = |target: &str, text: &str| Declared {
        target: target.into(),
        format: "text".into(),
        doc: json!(text),
    };
    let file = declare("~/.bashrc", "ours\n");
    let mut cases =
        vec![("both", ".bash_profile", true), ("the file alone", ".bash_profile", false)];
    // Where names tell case apart, these two are as different as any others.
    put(&folder.path().join("case"), "");
    if !folder.path().join("CASE").exists() {
        cases.push(("another case", ".Bashrc", false));
    }
    for (name, link_name, is_declared) in cases {
        let link = declare(&format!("~/{link_name}"), "login\n");
        let mut first = vec![file.clone()];
        first.extend(is_declared.then(|| link.clone()));
        let run = Run { agree: true, ..Run::at(&folder.path().join(name)) };
        let (bashrc, profile) = (run.home.join(".bashrc"), run.home.join(link_name));
        put(&bashrc, "owner\n");
        std::os::unix::fs::symlink(".bashrc", &profile).unwrap();
        let first = Run { calls: first, ..run.clone() };
        first.apply();
        first.apply();
        assert_eq!(read(&bashrc), "ours\n", "{name}");

        let last = Run { calls: vec![link], ..run };
        last.apply();
        // The first run changed what the link leads to, so the yes no longer covers it.
        last.apply();
        assert_eq!((&*read(&bashrc), &*read(&profile)), ("owner\n", "login\n"), "{name}");
    }
}

/// Two hard links can have names that differ only in case, and only their folder tells.
#[cfg(unix)]
#[test]
fn a_file_stays_when_nothing_can_tell_whether_it_is_declared_under_another_spelling() {
    use std::os::unix::fs::PermissionsExt;

    let machine = Machine::new();
    let folder = machine.run.home.join(".app");
    machine.run.declaring("text", "~/.app/Settings", json!("ours\n")).apply();
    if !folder.join("settings").exists() {
        return;
    }
    fs::hard_link(folder.join("Settings"), folder.join("other")).unwrap();
    for (format, doc) in [("text", json!("new\n")), ("json", json!({"model": "opus"}))] {
        let run = machine.run.declaring(format, "~/.app/settings", doc);
        let allow = |mode| fs::set_permissions(&folder, fs::Permissions::from_mode(mode));
        allow(0o300).unwrap();
        let released = run.on_files(|files, declared| files.released(declared).unwrap());
        run.apply();
        allow(0o700).unwrap();
        let targets: Vec<_> = released.files.iter().map(|file| &file.target).collect();
        assert_eq!((targets.len(), released.unread.len()), (0, 1), "{format}: {targets:?}");
        assert_eq!(read(&folder.join("Settings")), "ours\n", "{format}");
        assert_eq!(machine.records().len(), 1, "{format}");
    }

    // Under its own name there is no doubt, whatever else is declared.
    std::os::unix::fs::symlink(".app", machine.run.home.join(".alias")).unwrap();
    for (format, doc) in [("text", json!("new\n")), ("json", json!({"model": "opus"}))] {
        let mut run = machine.run.declaring("json", "~/.app/Settings", json!({"model": "opus"}));
        run.calls.extend(machine.run.declaring(format, "~/.alias/settings", doc).calls);
        let allow = |mode| fs::set_permissions(&folder, fs::Permissions::from_mode(mode));
        allow(0o300).unwrap();
        let released = run.on_files(|files, declared| files.released(declared).unwrap());
        allow(0o700).unwrap();
        let targets: Vec<_> = released.files.iter().map(|file| file.target.as_str()).collect();
        assert_eq!((targets, released.unread.len()), (vec!["~/.app/Settings"], 0), "{format}");
    }
}

#[test]
fn a_key_kept_for_another_format_is_not_held() {
    let machine = Machine::new();
    let model = json!({"model": "opus"});
    let held = |format| {
        let run = machine.run.declaring(format, SETTINGS, model.clone());
        run.on_files(|files, declared| {
            files.held(&declared[0]).unwrap().of(&["model"].into(), &rig_config::Decision::Holds)
        })
    };
    assert_eq!(held("json"), Held::NotYet);
    apply(&settings(&machine.run, model.clone()), &mut |_| {});
    assert_eq!((held("json"), held("toml")), (Held::Wrote, Held::NotYet));
}

#[test]
fn a_damaged_record_of_one_file_does_not_hide_another_that_is_released() {
    let machine = Machine::new();
    apply(&settings(&machine.run, json!({"model": "opus"})), &mut |_| {});
    let [damaged] = machine.records().try_into().unwrap();
    apply(&machine.run.declaring("text", NOTE, json!("ours\n")), &mut |_| {});
    fs::write(&damaged, "{").unwrap();
    let released = machine.run.on_files(|files, declared| files.released(declared).unwrap());
    let targets: Vec<_> = released.files.iter().map(|file| file.target.as_str()).collect();
    assert_eq!(targets, [NOTE]);
    let [StateError::Damaged { path, .. }] = released.unread.as_slice() else {
        panic!("{:?}", released.unread)
    };
    assert_eq!(*path, damaged);
}

#[test]
fn a_file_that_changes_during_the_run_keeps_what_the_app_wrote() {
    let text = |run: &Run, text: &str| run.declaring("text", NOTE, json!(text));
    let machine = Machine::new();
    let (run, note, live) = (&machine.run, &machine.note, &machine.settings);
    let raced = |outcome: &Outcome| {
        matches!(outcome.state, State::Raced) && !outcome.written && outcome.error().is_none()
    };

    // Nothing was there, and an app makes the file.
    let outcome = apply(&text(run, "ours\n"), &mut at_claim(|| put(note, "app\n")));
    assert!(raced(&outcome), "{outcome:?}");
    assert_eq!((read(note).as_str(), machine.records().len()), ("app\n", 0));

    // The change is to a key that aqt-rig would not touch, so the whole file is decided again.
    apply(&settings(run, json!({"model": "opus"})), &mut |_| {});
    let [record] = machine.records().try_into().unwrap();
    let before = read(&record);
    let app = "{\"model\": \"opus\", \"own\": 1}";
    let sonnet = settings(run, json!({"model": "sonnet"}));
    let outcome = apply(&sonnet, &mut at_claim(|| put(live, app)));
    assert!(raced(&outcome), "{outcome:?}");
    assert_eq!((read(live).as_str(), read(&record)), (app, before));
    let outcome = apply(&sonnet, &mut |_| {});
    assert!(matches!(outcome.state, State::Updated), "{outcome:?}");
    assert_eq!(read(live), "{\n  \"model\": \"sonnet\",\n  \"own\": 1\n}\n");

    // A give-back would remove the file.
    fs::remove_file(note).unwrap();
    apply(&text(run, "ours\n"), &mut |_| {});
    let outcome = run.on_files(|files, _| {
        let released = files.released(&[]).unwrap().files;
        let file = released.iter().find(|file| file.target == NOTE).unwrap();
        files.decide(file).apply(&mut at_claim(|| put(note, "app\n")))
    });
    assert!(raced(&outcome) && !outcome.removed, "{outcome:?}");
    assert_eq!(read(note), "app\n");
}

#[test]
fn a_failed_claim_writes_nothing() {
    let machine = Machine::new();
    put(&machine.run.home.join(".local/state/aqt-rig/records"), "a file where the folder goes");
    put(&machine.settings, "{}");
    let run = settings(&machine.run, json!({"model": "opus"}));
    let outcome = run.on_files(|files, declared| {
        let decided = files.decide(&declared[0]);
        decided.apply(&mut |point| panic!("{point:?} was passed"))
    });
    assert!(outcome.error().is_some() && !outcome.written, "{outcome:?}");
    assert_eq!(read(&machine.settings), "{}");
}

#[test]
fn a_yes_covers_only_what_it_was_given_for() {
    let machine = Machine::new();
    put(&machine.settings, "{\"model\": \"mine\"}");
    settings(&machine.run, json!({"model": "opus"})).on_files(|mut files, declared| {
        files.consent = Consent::to(files.questions(declared));
        assert_eq!(
            files.decide(&declared[0]).outcome().addresses.effects(),
            [Effect::Wrote { reset: false }]
        );
        put(&machine.settings, "{\"model\": \"newer\"}");
        let kept = [Effect::Kept(Kept::InTheWay)];
        assert_eq!(files.decide(&declared[0]).outcome().addresses.effects(), kept);
    });

    put(&machine.note.join("kept"), "the owner's");
    machine.run.declaring("text", NOTE, json!("ours\n")).on_files(|mut files, declared| {
        files.consent = Consent::to(files.questions(declared));
        let aside = machine.run.home.join(".note.pre-aqt-rig");
        let outcome = files.decide(&declared[0]).apply(&mut at_claim(|| put(&aside, "taken")));
        assert!(matches!(outcome.failure, Some(FileError::AsideTaken(_))), "{outcome:?}");
        assert_eq!(
            (read(&machine.note.join("kept")).as_str(), read(&aside).as_str()),
            ("the owner's", "taken")
        );

        fs::remove_dir_all(&machine.note).unwrap();
        put(&machine.note.join("another"), "the owner's");
        let outcome = files.decide(&declared[0]).apply(&mut |_| {});
        assert!(matches!(outcome.state, State::InTheWay(_)), "{outcome:?}");
    });
    assert_eq!(machine.records().len(), 0);
}

#[test]
fn nothing_about_a_file_with_a_secret_names_a_key_or_shows_a_value() {
    let machine = Machine::new();
    let mut run =
        settings(&machine.run, json!({"accounts": {"$rig": {"env": "ACCOUNTS"}}, "model": "opus"}));
    run.raw.insert("ACCOUNTS".into(), json!({"private-name": "hunter2"}));
    run.sensitive = vec!["ACCOUNTS".into()];
    put(&machine.settings, "{\"accounts\": {\"private-name\": \"other\"}}");
    let hides = |text: String| {
        for told in ["private-name", "hunter2", "accounts", "other"] {
            assert!(!text.contains(told), "{told} is told: {text}");
        }
    };
    let look = |run: &Run| {
        run.on_files(|files, declared| {
            let compared = files.compare(&declared[0]);
            hides(format!("{compared:?}"));
            for question in files.questions(declared) {
                hides(format!("{:?}", question.about));
            }
            let outcome = files.decide(&declared[0]).apply(&mut |_| {});
            hides(format!("{outcome:?}"));
            hides(outcome.error().map(ToString::to_string).unwrap_or_default());
            outcome
        })
    };
    let outcome = look(&run);
    let Addresses::Secret(addresses) = &outcome.addresses else { panic!("{outcome:?}") };
    assert_eq!(addresses.len(), 2);
    look(&Run { overwrite: vec![SETTINGS.into()], ..run.clone() });
    assert!(read(&machine.settings).contains("hunter2"));

    // The mark stays when no line uses the secret any more, also for the message of the parser.
    put(&machine.settings, "{\"private-name\": hunter2}");
    let outcome = look(&settings(&machine.run, json!({"model": "opus"})));
    assert!(matches!(outcome.state, State::BrokenLive(_)), "{outcome:?}");
}

#[test]
fn an_error_of_writing_a_secret_into_a_file_names_no_key() {
    let machine = Machine::new();
    let secret = json!({"accounts": {"$rig": {"env": "ACCOUNTS"}}});
    let mut run = machine.run.declaring("toml", "~/.tool/config.toml", secret);
    run.raw.insert("ACCOUNTS".into(), json!({"private-name": null}));
    run.sensitive = vec!["ACCOUNTS".into()];
    let outcome = apply(&run, &mut |_| {});
    assert!(matches!(outcome.state, State::BrokenRendering(_)), "{outcome:?}");
    let told = format!("{outcome:?} {}", outcome.error().unwrap());
    assert!(!told.contains("private-name"), "{told}");
}

#[test]
fn a_secret_found_as_declared_stays_hidden_once_its_line_is_gone() {
    let with_token = |run: Run| {
        let mut run = run;
        run.values.insert("TOKEN".into(), "hunter2".into());
        run.sensitive = vec!["TOKEN".into()];
        run
    };
    let stays_hidden = |run: &Run| {
        let compared = run.on_files(|files, declared| files.compare(&declared[0]));
        let told = format!("{compared:?}");
        assert!(matches!(compared.difference, Difference::Secret(_)), "{told}");
        assert!(!told.contains("hunter2"), "{told}");
    };

    let machine = Machine::new();
    put(&machine.note, "key = hunter2\n");
    let secret = json!({"$rig": {"fmt": ["key = ", {"$rig": {"env": "TOKEN"}}, "\n"]}});
    let outcome = apply(&with_token(machine.run.declaring("text", NOTE, secret)), &mut |_| {});
    assert_eq!(outcome.addresses.effects(), [Effect::FoundAsDeclared]);
    stays_hidden(&machine.run.declaring("text", NOTE, json!("key = none\n")));

    // The value was in the config before it became a secret, so its records have no mark yet.
    apply(&settings(&machine.run, json!({"token": "hunter2", "model": "opus"})), &mut |_| {});
    let secret = json!({"token": {"$rig": {"env": "TOKEN"}}, "model": "opus"});
    let outcome = apply(&with_token(settings(&machine.run, secret)), &mut |_| {});
    assert!(matches!(outcome.state, State::InStep) && !outcome.written, "{outcome:?}");
    stays_hidden(&settings(&machine.run, json!({"token": "none", "model": "opus"})));
}

#[test]
fn a_run_of_settings_takes_only_files_edited_by_key_and_waits_for_a_change_of_kind() {
    let machine = Machine::new();
    let mut run = settings(&machine.run, json!({"model": "opus"}));
    let note = Declared { target: NOTE.into(), format: "text".into(), doc: json!("") };
    run.calls.push(note);
    let plan = run.plan();
    let targets = |links: &[LinkRecord]| {
        run.on_files(|files, _| {
            let files = files.settings(&plan, links)?;
            Ok::<_, SettingsError>(files.into_iter().map(|file| file.target).collect::<Vec<_>>())
        })
    };
    assert_eq!(targets(&[]).unwrap(), [SETTINGS]);
    let link = LinkRecord {
        path: machine.settings.clone(),
        source: machine.run.repo.join("settings.json"),
        moved_to: None,
    };
    assert!(
        matches!(targets(&[link]), Err(SettingsError::KindChanged(target)) if target == SETTINGS)
    );
    apply(&machine.run.declaring("text", SETTINGS, json!("{}")), &mut |_| {});
    assert!(matches!(targets(&[]), Err(SettingsError::KindChanged(target)) if target == SETTINGS));
}

#[test]
fn a_file_is_found_by_the_names_a_person_types() {
    let machine = Machine::new();
    let run = settings(&machine.run, json!({}));
    run.on_files(|files, declared| {
        let named = |name: &str| TargetFile::named(declared, name, files.home).is_some();
        assert!(named(SETTINGS) && named(machine.settings.to_str().unwrap()));
        assert!(!named("~/.app/../.app/settings.json") && !named("settings.json"));
    });
}

#[cfg(unix)]
mod unix {
    use std::os::unix::fs::{PermissionsExt, symlink};

    use super::*;

    fn permit(path: &Path, mode: u32) {
        fs::set_permissions(path, fs::Permissions::from_mode(mode)).unwrap();
    }

    #[test]
    fn a_link_that_changes_during_the_run_stays() {
        let machine = Machine::new();
        let (first, second) = (machine.run.repo.join("first"), machine.run.repo.join("second"));
        let same = "{\"model\": \"opus\"}";
        put(&first, same);
        put(&second, same);
        let relink = |to: &Path| {
            let _ = fs::remove_file(&machine.settings);
            fs::create_dir_all(machine.settings.parent().unwrap()).unwrap();
            symlink(to, &machine.settings).unwrap();
        };
        // The link would only become a file in the first run, and a value would change in the second.
        for model in ["opus", "sonnet"] {
            relink(&first);
            let run = settings(&machine.run, json!({"model": model}));
            let outcome = apply(&run, &mut at_claim(|| relink(&second)));
            assert!(matches!(outcome.state, State::Raced) && !outcome.written, "{outcome:?}");
            assert_eq!(fs::read_link(&machine.settings).unwrap(), second);
        }

        // A file becomes a link to the same content.
        relink(&first);
        fs::remove_file(&machine.settings).unwrap();
        put(&machine.settings, same);
        let run = settings(&machine.run, json!({"model": "sonnet"}));
        let outcome = apply(&run, &mut at_claim(|| relink(&first)));
        assert!(matches!(outcome.state, State::Raced) && outcome.copy.is_none(), "{outcome:?}");
        assert_eq!(fs::read_link(&machine.settings).unwrap(), first);
    }

    #[test]
    fn records_that_cannot_be_put_back_are_told_with_the_claim_they_hold() {
        let machine = Machine::new();
        put(&machine.note, "mine\n");
        let run = machine.run.declaring("text", NOTE, json!("ours\n"));
        let run = Run { overwrite: vec![NOTE.into()], ..run };
        let folder = machine.run.home.join(".local/state/aqt-rig/records");
        let outcome = apply(
            &run,
            &mut at_claim(|| {
                put(&machine.note, "app\n");
                permit(&folder, 0o500);
            }),
        );
        permit(&folder, 0o700);
        let failure = outcome.failure.as_ref();
        assert!(matches!(failure, Some(FileError::ClaimLeft { write: None, .. })), "{outcome:?}");
        assert!(failure.unwrap().to_string().contains("the records still say"));
        apply(&machine.run.declaring("text", NOTE, json!("ours\n")), &mut |_| {});
        assert_eq!(read(&machine.note), "app\n");
    }

    #[test]
    fn a_file_that_cannot_be_read_is_kept() {
        let machine = Machine::new();
        put(&machine.settings, "{\"model\": \"mine\"}");
        permit(&machine.settings, 0o000);
        let run = settings(&machine.run, json!({"model": "opus"}));
        let run = Run { overwrite: vec![SETTINGS.into()], ..run };
        // Root reads every file.
        if fs::read(&machine.settings).is_err() {
            let outcome = apply(&run, &mut |_| {});
            assert!(
                matches!(outcome.state, State::Unreadable(FileError::Io { .. })),
                "{outcome:?}"
            );
        }
        permit(&machine.settings, 0o600);
        assert_eq!(read(&machine.settings), "{\"model\": \"mine\"}");
        assert!(machine.records().is_empty());
    }

    #[test]
    fn a_file_that_cannot_be_copied_is_not_written() {
        let machine = Machine::new();
        put(&machine.settings, "{\"own\": 1}");
        let folder = machine.settings.parent().unwrap();
        let run = settings(&machine.run, json!({"model": "opus"}));
        let outcome = apply(&run, &mut at_claim(|| permit(folder, 0o500)));
        permit(folder, 0o700);
        assert!(matches!(outcome.state, State::NotApplied), "{outcome:?}");
        assert!(outcome.error().is_some() && outcome.copy.is_none());
        assert_eq!(fs::read_dir(folder).unwrap().count(), 1);
        assert!(machine.records().is_empty());
    }
}
