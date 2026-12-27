//! Kills the program at every call of an apply that changes what a folder holds, and checks that the next
//! apply puts right whatever that left.
#![cfg(target_os = "linux")]
#![allow(clippy::unwrap_used, clippy::expect_used)]

use std::collections::{BTreeMap, BTreeSet};
use std::fs;
use std::os::unix::process::ExitStatusExt;
use std::path::Path;
use std::process::{Command, Output};
use std::sync::Mutex;
use std::thread;
use std::time::{Duration, SystemTime};

#[allow(dead_code, reason = "other tests use the rest")]
mod common;

use common::Machine;

/// A `?` stands for a call that some processors do not have.
const CALLS: &str = "trace=?rename,?renameat,renameat2,?unlink,unlinkat,?rmdir,?symlink,symlinkat,\
                     ?link,linkat,?mkdir,mkdirat,ftruncate";

const FIRST: &str = r#"
m.json("~/tool.json", { model: "one", gone: true });
m.toml("~/tool.toml", { x: { y: 1 } });
m.text("~/old.txt", "old\n");
m.link("~/.linkrc", "files/a");
m.text("~/becomes-link", "text\n");
m.link("~/becomes-text", "files/a");
m.skills("~/.agent/skills", "skills");"#;

/// Changes every kind of target, makes one of each, gives one back, and has two change their kind.
const SECOND: &str = r#"
m.json("~/tool.json", { model: "two", added: [1, 2] });
m.toml("~/tool.toml", { x: { y: 2 }, z: "s" });
m.text("~/new/new.txt", "new\n");
m.link("~/.linkrc", "files/b");
m.link("~/second", "files/a");
m.link("~/becomes-link", "files/a");
m.text("~/becomes-text", "text\n");
m.skills("~/.agent/skills", "skills");"#;

fn text_of(output: &Output) -> String {
    String::from_utf8_lossy(&[&output.stdout[..], &output.stderr[..]].concat()).into_owned()
}

/// A machine on which an apply of the second config is due.
fn machine() -> Machine {
    let machine = Machine::new();
    let put = |path: &str, text: &str| {
        let path = machine.home().join(path);
        fs::create_dir_all(path.parent().unwrap()).unwrap();
        fs::write(path, text).unwrap();
    };
    put("tool.json", "{\n  \"app\": \"first\"\n}\n");
    put("tool.toml", "# mine\n[x]\nkeep = true\n");
    put("repo/files/a", "a");
    put("repo/files/b", "b");
    put("repo/skills/one/SKILL.md", "---\nname: one\ndescription: d\n---\n");
    machine.declare(FIRST);
    apply(&machine);
    put("repo/skills/two/SKILL.md", "---\nname: two\ndescription: d\n---\n");
    machine.declare(SECOND);
    machine
}

fn apply(machine: &Machine) {
    let output = machine.rig(&["apply"]);
    assert!(output.status.success(), "{}", text_of(&output));
}

/// Runs an apply under strace, which kills it once it comes to `at`, a call and its number.
fn traced(machine: &Machine, at: Option<&(String, usize)>) -> (Output, String) {
    let log = machine.home().join("trace");
    let apply = machine.start(&["apply"]);
    let mut strace = machine.clean(Command::new("strace"));
    // Not into the programs that aqt-rig starts.
    strace.args(["-f", "-b", "execve", "-e", CALLS, "-o"]).arg(&log);
    if let Some((call, number)) = at {
        strace.arg("-e").arg(format!("inject={call}:signal=KILL:when={number}"));
    }
    strace.arg(apply.get_program()).args(apply.get_args()).current_dir(machine.home());
    let output = strace.output().expect("this test needs strace");
    let calls = fs::read_to_string(&log).unwrap();
    fs::remove_file(log).unwrap();
    (output, calls)
}

/// Every point to kill at. strace counts each thread and each call for itself.
fn points(log: &str) -> Vec<(String, usize)> {
    let mut by_thread = BTreeMap::<(&str, &str), usize>::new();
    let mut points = BTreeSet::new();
    for line in log.lines() {
        let Some((thread, rest)) = line.split_once(' ') else { continue };
        let Some((call, _)) = rest.trim_start().split_once('(') else { continue };
        let number = by_thread.entry((thread, call)).or_default();
        *number += 1;
        points.insert((call.to_owned(), *number));
    }
    points.into_iter().collect()
}

/// What the owner sees in the home folder, without the repo and what aqt-rig keeps for itself.
fn files(machine: &Machine) -> BTreeMap<String, String> {
    fn walk(home: &Path, folder: &Path, found: &mut BTreeMap<String, String>) {
        for entry in fs::read_dir(folder).unwrap() {
            let path = entry.unwrap().path();
            let name = path.strip_prefix(home).unwrap().to_str().unwrap().to_owned();
            if ["repo", ".local/state/aqt-rig"].contains(&name.as_str()) {
                continue;
            }
            let info = path.symlink_metadata().unwrap();
            if info.is_symlink() {
                let to = fs::read_link(&path).unwrap();
                found.insert(name, format!("-> {}", to.display()));
            } else if info.is_dir() {
                walk(home, &path, found);
            } else {
                found.insert(name, fs::read_to_string(path).unwrap());
            }
        }
    }
    let mut found = BTreeMap::new();
    walk(machine.home(), machine.home(), &mut found);
    found
}

/// Only what is older than ten minutes is surely of a run that was killed.
fn age_temporary_files(machine: &Machine) {
    let old = SystemTime::now() - Duration::from_mins(20);
    for name in files(machine).into_keys().filter(|name| name.contains(".aqt-rig-tmp-")) {
        let file = fs::File::options().write(true).open(machine.home().join(name)).unwrap();
        file.set_modified(old).unwrap();
    }
}

/// What the home folder holds after the config was applied, and once every target was given back.
fn ends(machine: &Machine) -> [BTreeMap<String, String>; 2] {
    let applied = files(machine);
    machine.declare("");
    apply(machine);
    [applied, files(machine)]
}

#[test]
fn an_apply_that_is_killed_anywhere_is_put_right_by_the_next() {
    if std::env::var("AQT_RIG_TEST_STRACE").as_deref() != Ok("1") {
        eprintln!("skipped: set AQT_RIG_TEST_STRACE=1 to kill aqt-rig at every step of an apply");
        return;
    }
    let undisturbed = machine();
    let (output, calls) = traced(&undisturbed, None);
    assert!(output.status.success(), "{}", text_of(&output));
    let expected = ends(&undisturbed);
    let left = Mutex::new(points(&calls));
    let count = left.lock().unwrap().len();
    assert!(count > 30, "only {count} calls: {calls}");

    let next = || left.lock().unwrap().pop();
    let killed_at_each = || {
        while let Some(at) = next() {
            let machine = machine();
            let (output, _) = traced(&machine, Some(&at));
            assert_eq!(output.status.signal(), Some(9), "{at:?}: {}", text_of(&output));
            apply(&machine);
            age_temporary_files(&machine);
            apply(&machine);
            assert_eq!(ends(&machine), expected, "killed at {at:?}");
        }
    };
    thread::scope(|scope| {
        for _ in 0..thread::available_parallelism().map_or(4, usize::from) {
            scope.spawn(killed_at_each);
        }
    });
}
