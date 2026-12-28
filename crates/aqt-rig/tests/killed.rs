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
                     ?link,linkat,?mkdir,mkdirat,?openat,?openat2,ftruncate";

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
        // The rest of a call that another thread interrupted starts with `<...`.
        let Some((call, _)) = rest.trim_start().split_once('(') else { continue };
        if call.starts_with('<') {
            continue;
        }
        let number = by_thread.entry((thread, call)).or_default();
        *number += 1;
        // `openat` also reads files. Only its O_CREAT calls add a folder entry, which is the
        // interruption window this test covers.
        if !matches!(call, "openat" | "openat2") || rest.contains("O_CREAT") {
            points.insert((call.to_owned(), *number));
        }
    }
    points.into_iter().collect()
}

/// Everything in the home folder but the repo.
fn everything(machine: &Machine) -> BTreeMap<String, String> {
    fn walk(home: &Path, folder: &Path, found: &mut BTreeMap<String, String>) {
        for entry in fs::read_dir(folder).unwrap() {
            let path = entry.unwrap().path();
            let name = path.strip_prefix(home).unwrap().to_str().unwrap().to_owned();
            let info = path.symlink_metadata().unwrap();
            if info.is_symlink() {
                let to = fs::read_link(&path).unwrap();
                found.insert(name, format!("-> {}", to.display()));
            } else if info.is_dir() {
                if name != "repo" {
                    walk(home, &path, found);
                }
            } else {
                found.insert(name, String::from_utf8_lossy(&fs::read(path).unwrap()).into());
            }
        }
    }
    let mut found = BTreeMap::new();
    walk(machine.home(), machine.home(), &mut found);
    found
}

fn is_temporary(name: &str) -> bool {
    name.contains(".aqt-rig-tmp-")
}

/// The same without what aqt-rig keeps for itself, except a temporary file, which nobody needs.
fn files(machine: &Machine) -> BTreeMap<String, String> {
    let mut all = everything(machine);
    all.retain(|name, _| is_temporary(name) || !name.starts_with(".local/state/aqt-rig/"));
    all
}

/// Only what is older than ten minutes is surely of a run that was killed.
fn age_temporary_files(machine: &Machine) {
    let old = SystemTime::now() - Duration::from_mins(20);
    for name in everything(machine).into_keys().filter(|name| is_temporary(name)) {
        let file = fs::File::options().write(true).open(machine.home().join(name)).unwrap();
        file.set_modified(old).unwrap();
    }
}

/// What the home folder holds once every target was given back.
fn given_back(machine: &Machine) -> BTreeMap<String, String> {
    machine.declare("");
    apply(machine);
    files(machine)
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
    let expected = files(&undisturbed);
    let expected_back = given_back(&undisturbed);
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
            let mut found = files(&machine);
            found.retain(|name, _| !is_temporary(name));
            assert_eq!(found, expected, "killed at {at:?}, after the next apply");
            age_temporary_files(&machine);
            apply(&machine);
            assert_eq!(files(&machine), expected, "killed at {at:?}, after a later apply");
            assert_eq!(given_back(&machine), expected_back, "killed at {at:?}, given back");
        }
    };
    thread::scope(|scope| {
        for _ in 0..thread::available_parallelism().map_or(4, usize::from) {
            scope.spawn(killed_at_each);
        }
    });
}
