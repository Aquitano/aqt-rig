//! Plays machines of all three systems with programs that only record their calls, and compares each
//! step with Go: the answer, the commands and the files byte for byte.
#![cfg(unix)]
#![allow(clippy::panic, clippy::unwrap_used)]

mod support;

use std::collections::BTreeMap;
use std::fs;
use std::path::{Path, PathBuf};
use std::time::Duration;

use base64::Engine;
use base64::prelude::BASE64_STANDARD;
use rig_config::Os;
use rig_system::{Host, Job, Timer, TimerError, TimerState};
use serde_json::{Value, json};
use support::{Dice, End, Script};

const MACHINES: usize = 1500;

const PATHS: [&str; 14] = [
    "/usr/bin/aqt-rig",
    "/opt/aqt rig/aqt-rig",
    "/home/me",
    "/home/me/my 100% repo",
    "/h/$HOME/$$x/%h",
    "/h/a\"b'c\\d;e",
    "/h/ends in \\",
    "/h/<x>&amp;&#34;",
    r"C:\Users\Me & You\aqt-rig.exe",
    r"C:\Program Files\\x\",
    "/h/tab\there",
    "/h/ünï 日本 😀",
    "/h/\u{7f}\u{1}\u{fffd}",
    "/h/\\\"\\\\\"",
];

fn machine(dice: &mut Dice) -> Value {
    let os = dice.one(&[Os::Linux, Os::Mac, Os::Windows]);
    let mut job = || {
        json!({
            "Binary": dice.one(&PATHS), "Home": dice.one(&PATHS), "Repo": dice.one(&PATHS),
            "Seconds": dice.one(&[60, 90, 600, 3600, 86_400, 100_000]),
        })
    };
    let mut jobs = vec![job(), job()];
    // The same job with another binary.
    let mut moved = jobs[0].clone();
    moved["Binary"] = dice.one(&PATHS).into();
    jobs.push(moved);
    let codes =
        if dice.hits(3) { &[0, 0, 0, 1, 3, 4, 113, -1][..] } else { &[0, 0, 0, 0, 0, 1, 3] };
    let quiet = dice.hits(2);
    let steps = [
        "on",
        "on",
        "on",
        "off",
        "state",
        "any",
        "binary",
        "binary",
        "overridden",
        "linger",
        "edit",
    ];
    let step = |dice: &mut Dice| json!({ "Do": dice.one(&steps), "Job": dice.below(3) });
    let own = format!(
        "{{ path=x ; argv[]={} --home {} --repo {} sync --scheduled ; }}",
        jobs[0]["Binary"].as_str().unwrap().replace('$', "$$"),
        jobs[0]["Home"].as_str().unwrap().replace('$', "$$"),
        jobs[0]["Repo"].as_str().unwrap().replace('$', "$$"),
    );
    json!({
        "OS": os.name(),
        "Name": if dice.hits(20) { dice.one(&["", "-x", "a b", "ä", "a/b"]) } else { dice.one(&["aqt-rig", "test.Rig_1"]) },
        "UID": dice.one(&[0, 501]),
        "SystemRoot": dice.one(&[r"C:\Windows", r"D:\Win & dows\", "C:/Windows//"]),
        "User": dice.one(&["", "me"]),
        "OtherHome": dice.hits(4),
        "JobID": dice.one(&["0123456789abcdef", " fedcba9876543210\r\n", "0123456789abcdef", "0123456789ABCDEF", "short"]),
        "Codes": if quiet { vec![0] } else { (0..9).map(|_| dice.one(codes)).collect::<Vec<_>>() },
        "Shown": dice.one(&["", "ExecStart=\n", "argv[]=/other sync ;", &own]),
        "Steps": (0..8).map(|_| step(dice)).collect::<Vec<_>>(),
        "Jobs": jobs,
    })
}

fn job(of: &Value) -> Job {
    let path = |name: &str| PathBuf::from(of[name].as_str().unwrap());
    let every = Duration::from_secs(of["Seconds"].as_u64().unwrap());
    Job::new(&path("Binary"), &path("Home"), &path("Repo"), every).unwrap()
}

fn definitions(home: &Path) -> Vec<PathBuf> {
    let folders = [".config/systemd/user", "Library/LaunchAgents", "state/timer"];
    let files = folders.iter().filter_map(|folder| fs::read_dir(home.join(folder)).ok()).flatten();
    let files = files.map(|file| file.unwrap().path());
    files.filter(|file| !file.ends_with("job-id")).collect()
}

fn state(state: TimerState) -> String {
    match state {
        TimerState::Off => "off",
        TimerState::Outdated => "outdated",
        TimerState::On => "on",
    }
    .into()
}

fn play(machine: &Value) -> Value {
    let root = tempfile::tempdir().unwrap();
    let home = root.path();
    let text = |name: &str| machine[name].as_str().unwrap().to_owned();
    let hide = |text: &str| text.replace(home.to_str().unwrap(), "$HOME");
    fs::create_dir_all(home.join("state/timer")).unwrap();
    fs::write(home.join("state/timer/job-id"), text("JobID")).unwrap();
    let ends =
        machine["Codes"].as_array().unwrap().iter().map(|code| match code.as_i64().unwrap() {
            0 => End::Prints(text("Shown")),
            -1 => End::IsMissing,
            code => End::Exits(code.try_into().unwrap(), "no".into()),
        });
    let programs = Script::new(ends.collect());
    let host = Host {
        os: Os::named(&text("OS")).unwrap(),
        home: home.into(),
        uid: machine["UID"].as_u64().unwrap().try_into().unwrap(),
        system_root: text("SystemRoot"),
        state: home.join("state"),
        linger: Some(home.join("linger")),
        user: Some(text("User")),
        other_home: machine["OtherHome"].as_bool().unwrap(),
    };
    let mut timer = match Timer::new(&text("Name"), &host, &programs) {
        Ok(timer) => timer,
        Err(error) => {
            return json!([{ "Answer": hide(&format!("error: {error}")), "Ran": null, "Files": null }]);
        }
    };
    let steps = machine["Steps"].as_array().unwrap().iter().map(|step| {
        programs.ran.take();
        let job = job(&machine["Jobs"][step["Job"].as_u64().unwrap() as usize]);
        let answer = match step["Do"].as_str().unwrap() {
            "on" => timer.turn_on(&job).map(|()| String::new()),
            "off" => timer.turn_off().map(|changed| changed.to_string()),
            "state" => timer.state(Some(&job)).map(state),
            "any" => timer.state(None).map(state),
            "binary" => timer
                .other_binary(&job)
                .map(|binary| binary.unwrap_or_default().to_str().unwrap().to_owned()),
            "overridden" => timer.is_overridden(&job).map(|is| is.to_string()),
            "linger" => Ok(timer.lingers().unwrap_or_default().to_string()),
            "edit" => {
                definitions(home).iter().for_each(|file| fs::write(file, "edited").unwrap());
                Ok(String::new())
            }
            other => panic!("{other}"),
        };
        let answer = answer.unwrap_or_else(|error| hide(&format!("error: {error}")));
        let files: BTreeMap<_, _> = definitions(home)
            .iter()
            .map(|file| {
                let data = BASE64_STANDARD.encode(fs::read(file).unwrap());
                (hide(file.to_str().unwrap()), data)
            })
            .collect();
        let ran = programs.ran.borrow();
        let ran: Vec<Vec<_>> =
            ran.iter().map(|call| call.iter().map(|word| hide(word)).collect()).collect();
        json!({
            "Answer": format!("{answer} {}", timer.name().unwrap_or_default()),
            "Ran": if ran.is_empty() { Value::Null } else { json!(ran) },
            "Files": files,
        })
    });
    steps.collect()
}

#[test]
fn every_scheduler_gets_the_files_and_commands_of_go() {
    let mut dice = Dice(7);
    let machines: Vec<_> = (0..MACHINES).map(|_| machine(&mut dice)).collect();
    let asked = serde_json::to_vec(&machines).unwrap();
    let go = rig_oracle::ask("./internal/timer", "TestOracleTimers", &asked);
    let go: Vec<Value> = serde_json::from_slice(&go).unwrap();
    assert_eq!(go.len(), MACHINES);
    let mut seen: BTreeMap<String, usize> = BTreeMap::new();
    for (machine, go) in machines.iter().zip(&go) {
        let rust = play(machine);
        for (at, (rust, go)) in
            rust.as_array().unwrap().iter().zip(go.as_array().unwrap()).enumerate()
        {
            assert_eq!(rust, go, "step {at} of {machine:#}");
            let step = &machine["Steps"][at]["Do"];
            let ended =
                if go["Answer"].as_str().unwrap().starts_with("error") { "error" } else { "done" };
            *seen.entry(format!("{} {} {ended}", machine["OS"], step)).or_default() += 1;
            if *step == "binary"
                && ended == "done"
                && !go["Answer"].as_str().unwrap().starts_with(' ')
            {
                *seen.entry(format!("{} found", machine["OS"])).or_default() += 1;
            }
        }
        assert_eq!(rust.as_array().unwrap().len(), go.as_array().unwrap().len());
    }
    println!("{seen:?}");
    for os in ["linux", "mac", "windows"] {
        for step in ["on", "off", "state", "binary"] {
            for ended in ["done", "error"] {
                let seen = seen.get(&format!("\"{os}\" \"{step}\" {ended}")).copied();
                assert!(seen.unwrap_or_default() >= 5, "{os} {step} {ended}: {seen:?}");
            }
        }
        let found = seen.get(&format!("\"{os}\" found")).copied().unwrap_or_default();
        assert!(found >= 5, "{os} found {found} binaries");
    }
}

fn mac(home: &Path) -> Host {
    Host {
        os: Os::Mac,
        home: home.into(),
        uid: 501,
        system_root: String::new(),
        state: home.join("state"),
        linger: None,
        user: None,
        other_home: true,
    }
}

#[test]
fn rollback_checks_the_saved_job_even_when_the_scheduler_is_off() {
    for os in [Os::Linux, Os::Mac, Os::Windows] {
        let home = tempfile::tempdir().unwrap();
        let host = Host { os, other_home: false, ..mac(home.path()) };
        let job = |binary: &str| {
            Job::new(binary.as_ref(), home.path(), "/repo".as_ref(), Duration::from_hours(1))
                .unwrap()
        };
        let current = job("/new/aqt-rig");
        let programs = Script::new(vec![End::Prints(String::new())]);
        let mut timer = Timer::new("aqt-rig", &host, &programs).unwrap();
        assert!(timer.absent_or_matches(&current).unwrap());
        assert!(programs.ran.borrow().is_empty());
        timer.turn_on(&job("/old/aqt-rig")).unwrap();
        programs.ran.take();
        assert!(!timer.absent_or_matches(&current).unwrap());
        assert!(programs.ran.borrow().is_empty());
        timer.turn_on(&current).unwrap();
        assert!(timer.absent_or_matches(&current).unwrap());
        if os == Os::Linux {
            let override_job = Script::new(vec![End::Prints("argv[]=/other sync ;".into())]);
            let other = Timer::new("aqt-rig", &host, &override_job).unwrap();
            assert!(!other.absent_or_matches(&current).unwrap());
        }
        let path = definitions(home.path()).pop().unwrap();
        fs::write(&path, "edited").unwrap();
        assert!(!timer.absent_or_matches(&current).unwrap());
        fs::remove_file(&path).unwrap();
        if os == Os::Linux {
            assert!(!timer.absent_or_matches(&current).unwrap(), "partial registration");
        }
        std::os::unix::fs::symlink("missing", path).unwrap();
        assert!(!timer.absent_or_matches(&current).unwrap());
    }
}

#[test]
fn another_home_names_its_job_once_and_never_as_the_users_own() {
    let (one, two) = (tempfile::tempdir().unwrap(), tempfile::tempdir().unwrap());
    let programs = Script::new(vec![End::Prints(String::new())]);
    let job = Job::new("/b".as_ref(), "/h".as_ref(), "/r".as_ref(), Duration::from_hours(1));
    let job = job.unwrap();
    let name = |home: &Path| {
        let mut first = Timer::new("aqt-rig", &mac(home), &programs).unwrap();
        // Made before the other one stored an id.
        let mut second = Timer::new("aqt-rig", &mac(home), &programs).unwrap();
        assert_eq!((first.name(), first.state(None).unwrap()), (None, TimerState::Off));
        first.turn_on(&job).unwrap();
        second.turn_on(&job).unwrap();
        assert_eq!(first.name(), second.name());
        let again = Timer::new("aqt-rig", &mac(home), &programs).unwrap();
        assert_eq!(again.name(), first.name());
        first.name().unwrap().to_owned()
    };
    let names = [name(one.path()), name(two.path())];
    assert_ne!(names[0], names[1]);
    assert!(names.iter().all(|name| name.starts_with("aqt-rig-sync-")));
    let linux = Host { os: Os::Linux, ..mac(one.path()) };
    let mut never = Timer::new("aqt-rig", &linux, &programs).unwrap();
    assert!(matches!(never.turn_on(&job), Err(TimerError::OtherHome)));
}

/// The fake panics when it is asked without a limit.
#[test]
fn a_scheduler_that_does_not_answer_holds_up_nothing() {
    let job = Job::new("/b".as_ref(), "/h".as_ref(), "/r".as_ref(), Duration::from_hours(1));
    let job = job.unwrap();
    let is_late = |error: TimerError| error.to_string().contains("stopped after 1m0s");
    let answers = || End::Prints(String::new());
    let hangs = || End::HangsUntilItsLimit;
    for os in [Os::Linux, Os::Mac, Os::Windows] {
        let home = tempfile::tempdir().unwrap();
        let host = Host { os, other_home: false, ..mac(home.path()) };
        let silent = Script::new(vec![hangs()]);
        let mut timer = Timer::new("aqt-rig", &host, &silent).unwrap();
        assert!(is_late(timer.state(None).unwrap_err()));
        assert!(is_late(timer.other_binary(&job).unwrap_err()));
        assert!(is_late(timer.turn_on(&job).unwrap_err()));
        assert!(is_late(timer.turn_off().unwrap_err()));

        let programs = Script::new(vec![answers(), hangs()]);
        let mut timer = Timer::new("aqt-rig", &host, &programs).unwrap();
        assert!(is_late(timer.turn_on(&job).unwrap_err()));
        assert!(is_late(timer.turn_off().unwrap_err()));

        let works = Script::new(vec![answers()]);
        Timer::new("aqt-rig", &host, &works).unwrap().turn_on(&job).unwrap();
        let timer = Timer::new("aqt-rig", &host, &silent).unwrap();
        match os {
            Os::Linux => assert!(is_late(timer.is_overridden(&job).unwrap_err())),
            Os::Mac | Os::Windows => assert!(!timer.is_overridden(&job).unwrap()),
        }
    }
}

#[test]
fn a_path_that_would_break_a_definition_is_refused() {
    let new = |repo: &Path| Job::new("/b".as_ref(), "/h".as_ref(), repo, Duration::from_hours(1));
    assert!(new("/r\nExecStart=/evil".as_ref()).is_err());
    let not_text: &std::ffi::OsStr = std::os::unix::ffi::OsStrExt::from_bytes(b"/r\xff");
    assert!(new(not_text.as_ref()).is_err());
}
