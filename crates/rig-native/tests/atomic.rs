#![allow(clippy::unwrap_used)]

use std::fs;
use std::path::{Path, PathBuf};
use std::sync::Barrier;
use std::thread;
use std::time::{Duration, Instant, SystemTime};

use rig_native::atomic::{
    ChangeError, Whose, keep_copy, remove_checked, replace_checked, sweep, sweep_except,
};

fn names(folder: &Path) -> Vec<String> {
    let mut names: Vec<_> = fs::read_dir(folder)
        .unwrap()
        .map(|entry| entry.unwrap().file_name().into_string().unwrap())
        .collect();
    names.sort();
    names
}

fn is_raced<T>(done: Result<T, ChangeError>) -> bool {
    matches!(done, Err(ChangeError::Raced(_)))
}

/// Has an app save its file once at about the moment `change` runs, and expects what it saved to be
/// there afterwards, or beside it when both met twice.
fn never_loses_a_save(start: Option<&str>, change: impl Fn(&Path) -> Result<(), ChangeError>) {
    let home = tempfile::tempdir().unwrap();
    let path = home.path().join("settings.json");
    let app_file = home.path().join("app.tmp");
    let mut races = 0;
    for round in 0..600u64 {
        match start {
            Some(text) => fs::write(&path, text).unwrap(),
            None => drop(fs::remove_file(&path)),
        }
        fs::write(&app_file, format!("app {round}")).unwrap();
        let barrier = Barrier::new(2);
        let (done, saved) = thread::scope(|scope| {
            let app = scope.spawn(|| {
                barrier.wait();
                let began = Instant::now();
                while began.elapsed() < Duration::from_micros(round * 3) {
                    std::hint::spin_loop();
                }
                fs::rename(&app_file, &path)
            });
            barrier.wait();
            (change(&path), app.join().unwrap())
        });
        if saved.is_err() && cfg!(windows) {
            // Windows refuses the app's save while the file is open, so there is nothing to lose.
            continue;
        }
        saved.unwrap();
        races += u32::from(done.is_err());
        let kept = match &done {
            Err(ChangeError::Stranded { kept, .. }) => fs::read_to_string(kept).unwrap(),
            Ok(()) | Err(ChangeError::Raced(_) | ChangeError::Failed { .. }) => String::new(),
        };
        let app = format!("app {round}");
        assert!(
            fs::read_to_string(&path).is_ok_and(|text| text == app) || kept == app,
            "round {round} lost the app's save: {done:?}"
        );
        if let Err(ChangeError::Stranded { kept, .. }) = done {
            fs::remove_file(kept).unwrap();
        }
    }
    eprintln!("{races} of 600 rounds met the app's save");
    drop(fs::remove_file(&app_file));
    assert_eq!(names(home.path()), ["settings.json"], "a temporary file was left behind");
}

#[test]
fn an_app_that_saves_during_a_change_keeps_its_save() {
    never_loses_a_save(Some("old"), |path| replace_checked(path, Some(b"old"), b"new"));
    never_loses_a_save(None, |path| replace_checked(path, None, b"new"));
    never_loses_a_save(Some("old"), |path| remove_checked(path, b"old"));
}

#[test]
fn a_change_needs_what_the_run_read() {
    let home = tempfile::tempdir().unwrap();
    let path = home.path().join("deep").join("file");
    replace_checked(&path, None, b"one").unwrap();
    replace_checked(&path, Some(b"one"), b"two").unwrap();
    assert!(is_raced(replace_checked(&path, Some(b"one"), b"three")));
    assert!(is_raced(replace_checked(&path, None, b"three")));
    assert!(is_raced(remove_checked(&path, b"one")));
    assert!(is_raced(keep_copy(&path, b"one")));
    assert_eq!(fs::read(&path).unwrap(), b"two");

    let copies: Vec<PathBuf> = (0..3).map(|_| keep_copy(&path, b"two").unwrap()).collect();
    let copied: Vec<_> = copies.iter().map(|copy| copy.file_name().unwrap()).collect();
    assert_eq!(copied, ["file.pre-aqt-rig", "file.pre-aqt-rig-2", "file.pre-aqt-rig-3"]);
    assert_eq!(fs::read(&copies[2]).unwrap(), b"two");

    remove_checked(&path, b"two").unwrap();
    remove_checked(&path, b"two").unwrap();
    assert!(is_raced(replace_checked(&path, Some(b"two"), b"three")));
    fs::create_dir(&path).unwrap();
    assert!(is_raced(replace_checked(&path, None, b"three")));
    assert_eq!(names(path.parent().unwrap()).len(), 4);
}

#[cfg(unix)]
#[test]
fn a_file_keeps_its_mode_and_a_link_gives_only_its_execute_bit() {
    use std::os::unix::fs::{PermissionsExt, symlink};

    let home = tempfile::tempdir().unwrap();
    let at = |name: &str| home.path().join(name);
    let mode = |path: &Path| fs::symlink_metadata(path).unwrap().permissions().mode() & 0o7777;
    for (name, bits) in [("script", 0o755), ("text", 0o644)] {
        fs::write(at(name), name).unwrap();
        fs::set_permissions(at(name), fs::Permissions::from_mode(bits)).unwrap();
        symlink(name, at(&format!("{name}-link"))).unwrap();
    }
    symlink("gone", at("dead-link")).unwrap();
    for (name, held, bits) in [
        ("script-link", Some("script"), 0o700),
        ("text-link", Some("text"), 0o600),
        ("dead-link", None, 0o600),
        ("fresh", None, 0o600),
        ("script", Some("script"), 0o755),
    ] {
        replace_checked(&at(name), held.map(str::as_bytes), b"new").unwrap();
        assert!(fs::symlink_metadata(at(name)).unwrap().is_file(), "{name} is still a link");
        assert_eq!(mode(&at(name)), bits, "{name}");
    }
    assert_eq!(fs::read(at("text")).unwrap(), b"text", "the link's source was written");
    assert_eq!(mode(&keep_copy(&at("script"), b"new").unwrap()), 0o755);
}

/// A run that is killed between the two steps of a change on Windows, or of a removal anywhere, leaves
/// the owner's file under this name alone, with the time it was last saved.
#[test]
fn a_file_that_was_moved_aside_goes_back_when_nothing_took_its_place() {
    let folder = tempfile::tempdir().unwrap();
    let at = |name: &str| folder.path().join(name);
    fs::write(at(".aqt-rig-tmp-a.old.settings.json"), "mine").unwrap();
    fs::write(at(".aqt-rig-tmp-b.old.taken.json"), "earlier").unwrap();
    fs::write(at("taken.json"), "now").unwrap();
    fs::write(at("taken.json.pre-aqt-rig"), "original").unwrap();
    for (name, text, age) in [("c", "older", 30), ("d", "newest", 20), ("e", "oldest", 40)] {
        let aside = at(&format!(".aqt-rig-tmp-{name}.old.twice.json"));
        fs::write(&aside, text).unwrap();
        let saved = SystemTime::now() - Duration::from_mins(age);
        fs::File::options().write(true).open(aside).unwrap().set_modified(saved).unwrap();
    }
    let later = SystemTime::now() + Duration::from_mins(11);
    let told = sweep(folder.path(), Whose::Owners, later);
    assert!(told.iter().all(|one| matches!(one, ChangeError::Stranded { .. })), "{told:?}");
    assert_eq!(told.len(), 3, "each that was kept beside its path is told");
    assert!(sweep(folder.path(), Whose::Owners, later).is_empty());
    assert_eq!(names(folder.path()).len(), 7);
    assert_eq!(fs::read(at("taken.json.pre-aqt-rig")).unwrap(), b"original");
    assert_eq!(fs::read(at("taken.json.pre-aqt-rig-2")).unwrap(), b"earlier");
    let mut kept = ["twice.json.pre-aqt-rig", "twice.json.pre-aqt-rig-2"]
        .map(|name| fs::read_to_string(at(name)).unwrap());
    kept.sort();
    assert_eq!(kept, ["older", "oldest"]);
    assert_eq!(fs::read(at("twice.json")).unwrap(), b"newest");
    assert_eq!(fs::read(at("settings.json")).unwrap(), b"mine");
    assert_eq!(fs::read(at("taken.json")).unwrap(), b"now");
}

#[test]
fn only_what_a_run_that_was_cut_off_left_is_swept() {
    let folder = tempfile::tempdir().unwrap();
    let all = [".aqt-rig-tmp-a", ".tmp-b", "settings.json", "settings.json.pre-aqt-rig"];
    let fill = || {
        for name in all {
            fs::write(folder.path().join(name), "").unwrap();
        }
        fs::create_dir_all(folder.path().join(".aqt-rig-tmp-folder")).unwrap();
    };
    fill();
    assert!(sweep(folder.path(), Whose::Ours, SystemTime::now()).is_empty());
    assert_eq!(names(folder.path()).len(), 5, "a run that goes on may still write there");
    let later = SystemTime::now() + Duration::from_mins(11);
    assert!(sweep(folder.path(), Whose::Owners, later).is_empty());
    assert_eq!(names(folder.path()), [&[".aqt-rig-tmp-folder"], &all[1..]].concat());
    fill();
    assert!(sweep(folder.path(), Whose::Ours, later).is_empty());
    assert_eq!(names(folder.path()), &all[2..]);
}

#[test]
fn a_file_with_the_longest_name_is_made_changed_and_removed() {
    let folder = tempfile::tempdir().unwrap();
    for length in [190, 200, 220, 255] {
        let path = folder.path().join("n".repeat(length));
        replace_checked(&path, None, b"one").unwrap();
        let changed = replace_checked(&path, Some(b"one"), b"two");
        if length <= 195 {
            changed.unwrap();
            assert_eq!(fs::read(&path).unwrap(), b"two");
            remove_checked(&path, b"two").unwrap();
        } else {
            assert!(changed.is_err(), "{length}");
            assert_eq!(fs::read(&path).unwrap(), b"one");
            fs::remove_file(&path).unwrap();
        }
        assert!(names(folder.path()).is_empty(), "{length}");
    }
}

/// An app that runs as another user may save a file that this one can only move.
#[cfg(unix)]
#[test]
fn a_file_that_cannot_be_read_goes_back_all_the_same() {
    use std::os::unix::fs::PermissionsExt;
    let folder = tempfile::tempdir().unwrap();
    let marks = "0123456789abcdef-0123456789abcdef";
    let aside = folder.path().join(format!(".aqt-rig-tmp-abcdef.{marks}.old.settings.json"));
    fs::write(&aside, "mine").unwrap();
    fs::set_permissions(&aside, fs::Permissions::from_mode(0o000)).unwrap();
    let told = sweep(folder.path(), Whose::Owners, SystemTime::now());
    assert!(told.is_empty(), "{told:?}");
    assert_eq!(names(folder.path()), ["settings.json"]);
}

/// A rollback changes no policy of the Argus worker, also not one that a killed run left half changed.
#[test]
fn what_was_moved_away_from_a_path_that_is_left_alone_stays() {
    let folder = tempfile::tempdir().unwrap();
    let aside = ".aqt-rig-tmp-abcdef.old.worker.json";
    fs::write(folder.path().join(aside), "mine").unwrap();
    let later = SystemTime::now() + Duration::from_mins(11);
    let leaves = |path: &Path| path.ends_with("worker.json");
    let told = sweep_except(folder.path(), Whose::Owners, later, leaves);
    assert!(told.is_empty(), "{told:?}");
    assert_eq!(names(folder.path()), [aside]);
}

/// Windows needs two renames. Until what was moved away is back, the new version beside it says that the
/// change was half done.
#[test]
fn a_half_done_change_that_had_to_wait_is_undone_later() {
    let folder = tempfile::tempdir().unwrap();
    let at = |name: &str| folder.path().join(name);
    let aside = ".aqt-rig-tmp-abcdef~.11507a0e2f5e69d5-cba06b5736faf67e.old.worker.json";
    fs::write(at(".aqt-rig-tmp-abcdef"), "new").unwrap();
    fs::write(at(aside), "old").unwrap();
    let later = SystemTime::now() + Duration::from_mins(11);
    let told = sweep_except(folder.path(), Whose::Owners, later, |_| true);
    assert!(told.is_empty(), "{told:?}");
    let told = sweep(folder.path(), Whose::Owners, later);
    assert!(told.is_empty(), "{told:?}");
    assert_eq!(names(folder.path()), ["worker.json"]);
    assert_eq!(fs::read(at("worker.json")).unwrap(), b"old");
}
