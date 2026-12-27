//! Every place where an app can save during a change, with every place where the run can be killed, and
//! the same again for the sweep of the run after it.

#![allow(clippy::unwrap_used)]

use std::cell::RefCell;
use std::collections::{BTreeMap, BTreeSet};
use std::fs;
use std::path::{Path, PathBuf};
use std::sync::{Arc, Mutex};
use std::thread;
use std::time::{Duration, SystemTime};

use tempfile::TempDir;

use super::steps::{Dead, Fate, NEVER, fates, play};
use super::{ChangeError, KEPT, Whose, remove_checked, replace_checked, sweep};

#[derive(Clone, Copy, Debug, PartialEq)]
enum Doing {
    Replace,
    /// The path is a link to the file, as one into the repo was.
    #[cfg(unix)]
    ReplaceLink,
    Create,
    Remove,
}

impl Doing {
    /// What the path holds before and after it.
    fn versions(self) -> (Option<&'static str>, Option<&'static str>) {
        let (is_new, goes) = (matches!(self, Self::Create), matches!(self, Self::Remove));
        ((!is_new).then_some("old"), (!goes).then_some("new"))
    }
}

#[derive(Clone, Copy, Debug, PartialEq)]
enum Save {
    /// As most apps do, and editors.
    Rename,
    InPlace,
}

/// What the app did to the file.
#[derive(Default)]
struct Saved {
    count: usize,
    /// The saves that nobody but aqt-rig could have lost.
    alive: BTreeSet<String>,
}

struct Home {
    folder: TempDir,
    _elsewhere: TempDir,
    path: PathBuf,
    saved: Arc<Mutex<Saved>>,
    /// Dropped after the folder.
    dead: RefCell<Vec<Dead>>,
}

impl Home {
    fn new(doing: Doing) -> Self {
        let (folder, elsewhere) = (TempDir::new().unwrap(), TempDir::new().unwrap());
        let path = folder.path().join("settings.json");
        match doing {
            Doing::Create => {}
            Doing::Replace | Doing::Remove => fs::write(&path, "old").unwrap(),
            #[cfg(unix)]
            Doing::ReplaceLink => {
                let source = elsewhere.path().join("settings.json");
                fs::write(&source, "old").unwrap();
                std::os::unix::fs::symlink(source, &path).unwrap();
            }
        }
        Self {
            folder,
            _elsewhere: elsewhere,
            path,
            saved: Arc::default(),
            dead: RefCell::default(),
        }
    }

    /// Plays a run and gives how many steps it had.
    fn play(&self, fate: &Fate, how: Save, run: impl FnOnce(&Path) + Send + 'static) -> usize {
        let (app, path) = (self.path.clone(), self.path.clone());
        let (saves, saved) = (fate.saves.clone(), Arc::clone(&self.saved));
        let at = move |step| {
            for _ in saves.iter().filter(|at| **at == step) {
                let mut saved = saved.lock().unwrap();
                // The app replaces what is there, also when that is a save of its own.
                if let Ok(there) = fs::read_to_string(&app) {
                    saved.alive.remove(&there);
                }
                let text = format!("save {}", saved.count);
                saved.count += 1;
                saved.alive.insert(text.clone());
                match how {
                    Save::Rename => {
                        let new = app.with_file_name("app.new");
                        fs::write(&new, text).unwrap();
                        fs::rename(new, &app).unwrap();
                    }
                    Save::InPlace => fs::write(&app, text).unwrap(),
                }
            }
        };
        let (steps, dead) = play(fate.killed, at, move || run(&path));
        self.dead.borrow_mut().push(dead);
        steps
    }

    fn change(&self, doing: Doing, how: Save, fate: &Fate) -> usize {
        self.play(fate, how, move |path| {
            let (old, new) = doing.versions();
            let _ = match new {
                Some(new) => replace_checked(path, old.map(str::as_bytes), new.as_bytes()),
                None => remove_checked(path, b"old"),
            };
        })
    }

    /// The sweep of the next run. An error is told and leaves the rest to the one after.
    fn sweep(&self, how: Save, fate: &Fate) -> usize {
        self.play(fate, how, |path| {
            let _ = sweep(path.parent().unwrap(), Whose::Owners, SystemTime::now());
        })
    }

    fn files(&self) -> BTreeMap<String, String> {
        let entries = fs::read_dir(self.folder.path()).unwrap();
        let read = |path: PathBuf| {
            let name = path.file_name().unwrap().to_string_lossy().into_owned();
            (name, fs::read_to_string(path).unwrap())
        };
        entries.map(|entry| read(entry.unwrap().path())).collect()
    }

    /// Sweeps undisturbed. What had to stay beside the path is told.
    fn next_run(&self, later: Duration) {
        let kept = || self.files().keys().filter(|name| name.contains(KEPT)).count();
        let before = kept();
        match sweep(self.folder.path(), Whose::Owners, SystemTime::now() + later) {
            Ok(()) => assert_eq!(kept(), before, "kept beside without a word"),
            Err(ChangeError::Stranded { path, kept }) => {
                assert_eq!(path, self.path);
                assert!(kept.exists());
            }
            Err(error) => panic!("{error}"),
        }
    }

    /// What has to be true once the runs after a kill had their time.
    fn check(&self, doing: Doing, was_killed: bool, case: &str) {
        let before = self.files();
        // The next run puts right what the owner sees, and a later one the rest.
        self.next_run(Duration::ZERO);
        let settled = self.files().remove("settings.json");
        self.next_run(Duration::from_mins(11));
        let after = self.files();
        let case = format!("{case}: {before:?}, then {after:?}");

        assert!(was_killed || before == after, "a run left something to the next: {case}");
        assert_eq!(after.get("settings.json"), settled.as_ref(), "{case}");
        for (name, text) in &after {
            assert!(name.starts_with("settings.json"), "something temporary stayed: {case}");
            let is_copy = name != "settings.json";
            assert!(!is_copy || text != "new", "a copy of aqt-rig's own version: {case}");
        }
        let there = settled.as_deref();
        let saved = self.saved.lock().unwrap();
        // Two saves that both met the change may have to stand side by side.
        for save in &saved.alive {
            assert!(after.values().any(|text| text == save), "lost {save}: {case}");
        }
        match saved.count {
            0 => {
                let (old, new) = doing.versions();
                assert!(there == new || was_killed && there == old, "{case}");
                assert!(after.len() <= 1, "{case}");
            }
            1 => assert_eq!(there, Some("save 0"), "{case}"),
            _ => {}
        }
    }
}

fn plays_all(doing: Doing, how: Save) -> usize {
    let mut played = 0;
    // Files are slow on Windows, where only the renames differ.
    let most = if cfg!(windows) { 1 } else { 2 };
    let steps = |fate: &Fate| Home::new(doing).change(doing, how, fate);
    fates(most, &steps, &mut |fate| {
        let killed = || {
            let home = Home::new(doing);
            home.change(doing, how, &fate);
            home
        };
        if fate.killed == NEVER {
            played += 1;
            return killed().check(doing, false, &format!("{doing:?} {how:?} {fate:?}"));
        }
        let steps = |sweep: &Fate| killed().sweep(how, sweep);
        fates(most - fate.saves.len(), &steps, &mut |sweep| {
            played += 1;
            let home = killed();
            home.sweep(how, &sweep);
            home.check(doing, true, &format!("{doing:?} {how:?} {fate:?}, sweep {sweep:?}"));
        });
    });
    played
}

#[test]
fn a_change_killed_anywhere_loses_no_save_made_anywhere() {
    let all = [
        Doing::Replace,
        #[cfg(unix)]
        Doing::ReplaceLink,
        Doing::Create,
        Doing::Remove,
    ];
    let played: usize = thread::scope(|scope| {
        let both = all.iter().flat_map(|doing| [(*doing, Save::Rename), (*doing, Save::InPlace)]);
        let runs: Vec<_> =
            both.map(|(doing, how)| scope.spawn(move || plays_all(doing, how))).collect();
        runs.into_iter().map(|run| run.join().unwrap()).sum()
    });

    assert!(played > 100, "only {played} fates");
}
