//! Every place where the owner can put something at the path of a link that changes, with every place
//! where the run can be killed, and the same again for the run after it.

#![allow(clippy::unwrap_used)]

use std::cell::RefCell;
use std::collections::BTreeSet;
use std::fs;
use std::path::{Path, PathBuf};
use std::sync::{Arc, Mutex};
use std::thread;

use tempfile::TempDir;

use super::{Action, Found, Input, LinkRecord, Want, leftovers, make, plan, records};
use crate::atomic::steps::{Dead, Fate, NEVER, fates, pass, play};

#[derive(Clone, Copy, Debug, PartialEq)]
enum Doing {
    /// The link leads to another source from now on.
    Relink,
    /// Someone agreed to a link in place of the owner's.
    ReplaceLink,
    /// The same for a file, which is moved beside it.
    ReplaceFile,
    /// The link is no longer declared.
    Release,
    /// The same for one that replaced a file, which goes back.
    ReleaseAndRestore,
    /// A dead link into the repo is cleaned up.
    Clean,
}

/// What the owner puts at the path.
#[derive(Clone, Copy, Debug, PartialEq)]
enum Puts {
    File,
    /// Only for a skill: aqt-rig points any other link it recorded at the repo again.
    Link,
}

const ORIGINAL: &str = "original";

/// What aqt-rig knows and what the owner did, as one run leaves it to the next.
#[derive(Default)]
struct Known {
    recorded: Vec<LinkRecord>,
    /// How many versions the owner put at the path.
    put: usize,
    /// The versions that nobody but aqt-rig could have lost.
    alive: BTreeSet<String>,
}

struct Machine {
    root: TempDir,
    doing: Doing,
    puts: Puts,
    known: Arc<Mutex<Known>>,
    /// Dropped after the folder.
    dead: RefCell<Vec<Dead>>,
}

fn path_in(root: &Path) -> PathBuf {
    root.join("home/agent/link")
}

/// Where a yes moves what is in the way. An agent would load a skill from its own folder.
fn backup_in(root: &Path, puts: Puts) -> PathBuf {
    root.join(match puts {
        Puts::File => "home/agent/link.pre-aqt-rig",
        Puts::Link => "home/agent.pre-aqt-rig/link",
    })
}

fn put(root: &Path, puts: Puts, text: &str) {
    let new = root.join("home/new/link");
    fs::create_dir_all(new.parent().unwrap()).unwrap();
    match puts {
        Puts::File => fs::write(&new, text).unwrap(),
        Puts::Link => {
            // The hardest to tell from one of aqt-rig's is a link into the repo.
            let own = root.join(if text == ORIGINAL { "own" } else { "repo" }).join(text);
            fs::create_dir_all(own.parent().unwrap()).unwrap();
            fs::write(&own, text).unwrap();
            // As deep as the path, since it may be a relative one.
            make(&new, &own).unwrap();
        }
    }
    fs::rename(new, path_in(root)).unwrap();
}

impl Machine {
    fn new(doing: Doing, puts: Puts) -> Self {
        let root = TempDir::new().unwrap();
        let at = root.path();
        let path = path_in(at);
        fs::create_dir_all(at.join("home/agent")).unwrap();
        fs::create_dir(at.join("repo")).unwrap();
        for name in ["a", "b"] {
            fs::write(at.join("repo").join(name), name).unwrap();
        }
        let mut known = Known::default();
        let record =
            |moved_to| LinkRecord { path: path_in(at), source: at.join("repo/a"), moved_to };
        match doing {
            Doing::Relink | Doing::Release | Doing::ReleaseAndRestore => {
                make(&path, &at.join("repo/a")).unwrap();
                let copy = (doing == Doing::ReleaseAndRestore).then(|| backup_in(at, puts));
                if let Some(copy) = &copy {
                    fs::create_dir_all(copy.parent().unwrap()).unwrap();
                    fs::write(copy, ORIGINAL).unwrap();
                    known.alive.insert(ORIGINAL.into());
                }
                known.recorded.push(record(copy));
            }
            Doing::ReplaceLink => put(at, Puts::Link, ORIGINAL),
            Doing::ReplaceFile => {
                put(at, Puts::File, ORIGINAL);
                known.alive.insert(ORIGINAL.into());
            }
            Doing::Clean => {
                let gone = at.join("repo/gone");
                fs::write(&gone, "").unwrap();
                make(&path, &gone).unwrap();
                fs::remove_file(gone).unwrap();
            }
        }
        Self { root, doing, puts, known: Arc::new(Mutex::new(known)), dead: RefCell::default() }
    }

    /// Plays one run as apply does it, and gives how many steps it had.
    fn run(&self, agreed: bool, fate: &Fate) -> usize {
        let (root, doing, puts) = (self.root.path().to_path_buf(), self.doing, self.puts);
        let (known, saves) = (Arc::clone(&self.known), fate.saves.clone());
        let owner = {
            let (root, known) = (root.clone(), Arc::clone(&known));
            move |step| {
                for _ in saves.iter().filter(|at| **at == step) {
                    let mut known = known.lock().unwrap();
                    // The owner replaces what is there, also when it is their own.
                    if let Ok(there) = fs::read_to_string(path_in(&root)) {
                        known.alive.remove(&there);
                    }
                    let text = format!("put {}", known.put);
                    known.put += 1;
                    put(&root, puts, &text);
                    known.alive.insert(text);
                }
            }
        };
        let (steps, dead) = play(fate.killed, owner, move || {
            apply(&root, doing, puts == Puts::Link, agreed, &known)
        });
        self.dead.borrow_mut().push(dead);
        steps
    }

    fn check(&self, was_killed: bool, case: &str) {
        let undisturbed = Fate { saves: Vec::new(), killed: NEVER };
        let names = || {
            // A skill that has to give way moves beside the folder of its agent.
            let folders = ["home/agent", "home/agent.pre-aqt-rig"];
            let entries = folders.map(|folder| fs::read_dir(self.root.path().join(folder)));
            let entries = entries.into_iter().flatten().flatten();
            let text = |path: &Path| fs::read_to_string(path).unwrap_or_default();
            let one = |path: PathBuf| {
                (path.file_name().unwrap().to_string_lossy().into_owned(), text(&path))
            };
            entries.map(|entry| one(entry.unwrap().path())).collect::<BTreeSet<_>>()
        };
        let before = names();
        self.run(false, &undisturbed);
        let after = names();
        let case = format!("{case}: {before:?}, then {after:?}");
        self.run(false, &undisturbed);
        assert_eq!(names(), after, "a run changed what the one before it had settled: {case}");

        for (name, _) in &after {
            assert!(name.starts_with("link"), "something hidden stayed: {case}");
        }
        if self.puts == Puts::Link {
            let own = fs::read_dir(self.root.path().join("home/agent")).unwrap();
            assert!(own.count() <= 1, "a second skill in the folder of the agent: {case}");
        }
        let known = self.known.lock().unwrap();
        for text in &known.alive {
            assert!(after.iter().any(|(_, there)| there == text), "lost {text}: {case}");
        }
        if known.put > 0 {
            return;
        }
        let there = after.iter().find(|(name, _)| name == "link").map(|(_, text)| text.as_str());
        let wanted = match self.doing {
            Doing::Relink | Doing::ReplaceLink | Doing::ReplaceFile => Some("b"),
            Doing::ReleaseAndRestore => Some(ORIGINAL),
            Doing::Release | Doing::Clean => None,
        };
        // A yes holds for one run, so what was agreed to may wait for the next.
        let waits = matches!(self.doing, Doing::ReplaceLink | Doing::ReplaceFile)
            && was_killed
            && there == Some(ORIGINAL);
        assert!(there == wanted || waits, "{case}");
    }
}

/// The steps of rig-apply around one link.
fn apply(root: &Path, doing: Doing, skills: bool, agreed: bool, known: &Mutex<Known>) {
    let (home, repo) = (root.join("home"), root.join("repo"));
    let backup = Some(backup_in(root, if skills { Puts::Link } else { Puts::File }));
    let want = Want { path: path_in(root), source: "b".into(), backup, ..Want::default() };
    let (want, clean) = match doing {
        Doing::Relink | Doing::ReplaceLink | Doing::ReplaceFile => (vec![want], vec![]),
        Doing::Release | Doing::ReleaseAndRestore => (vec![], vec![]),
        Doing::Clean => (vec![], vec![home.join("agent")]),
    };
    let recorded = known.lock().unwrap().recorded.clone();
    let input =
        Input { home: &home, repo: &repo, want: &want, clean: &clean, recorded: &recorded, skills };
    for one in leftovers(&input) {
        let _ = one.settle(&input);
    }
    let mut plan = plan(&input).unwrap();
    for entry in &mut plan.entries {
        let moves =
            agreed && matches!(entry.action, Action::InTheWay(Found::RealFile | Found::RealFolder));
        if moves {
            entry.choose_backup().unwrap();
        }
        if moves || skills && matches!(entry.action, Action::Create) {
            let before = recorded.iter().find(|record| record.path == entry.path);
            let moved_to = before
                .and_then(|record| record.moved_to.clone())
                .or_else(|| moves.then(|| entry.backup.clone()));
            let source = entry.source.clone().unwrap();
            known.lock().unwrap().recorded =
                vec![LinkRecord { path: entry.path.clone(), source, moved_to }];
        }
    }
    let claimed = known.lock().unwrap().recorded.clone();
    pass();
    let outcomes = plan.execute(agreed);
    pass();
    let mut after = records(skills, &outcomes, &claimed);
    let is_undecided =
        |record: &&LinkRecord| outcomes.iter().all(|outcome| outcome.entry.path != record.path);
    after.extend(claimed.iter().filter(is_undecided).cloned());
    known.lock().unwrap().recorded = after;
}

fn plays_all(doing: Doing, puts: Puts) -> usize {
    let mut played = 0;
    // The others take the same steps. Files are slow on Windows, where only the renames differ.
    let is_worth_two = matches!(doing, Doing::Relink | Doing::ReplaceFile | Doing::Release);
    let most = if is_worth_two && puts == Puts::File && !cfg!(windows) { 2 } else { 1 };
    let steps = |fate: &Fate| Machine::new(doing, puts).run(true, fate);
    fates(most, &steps, &mut |fate| {
        let ran = || {
            let machine = Machine::new(doing, puts);
            machine.run(true, &fate);
            machine
        };
        if fate.killed == NEVER {
            played += 1;
            return ran().check(false, &format!("{doing:?} {puts:?} {fate:?}"));
        }
        fates(most - fate.saves.len(), &|next: &Fate| ran().run(false, next), &mut |next| {
            played += 1;
            let machine = ran();
            machine.run(false, &next);
            machine.check(true, &format!("{doing:?} {puts:?} {fate:?}, next {next:?}"));
        });
    });
    played
}

#[test]
fn a_link_change_killed_anywhere_loses_nothing_put_there_anywhere() {
    let all = [
        Doing::Relink,
        Doing::ReplaceLink,
        Doing::ReplaceFile,
        Doing::Release,
        Doing::ReleaseAndRestore,
        Doing::Clean,
    ];
    let played: usize = thread::scope(|scope| {
        let both = all.iter().flat_map(|doing| [(*doing, Puts::File), (*doing, Puts::Link)]);
        let runs: Vec<_> =
            both.map(|(doing, puts)| scope.spawn(move || plays_all(doing, puts))).collect();
        runs.into_iter().map(|run| run.join().unwrap()).sum()
    });

    assert!(played > 100, "only {played} fates");
}
