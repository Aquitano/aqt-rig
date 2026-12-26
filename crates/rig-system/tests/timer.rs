#![cfg(unix)]
#![allow(clippy::panic, clippy::unwrap_used)]

mod support;

use std::fs;
use std::path::{Path, PathBuf};
use std::time::Duration;

use rig_config::Os;
use rig_system::{Host, Job, Timer, TimerError, TimerState};
use support::{End, Script};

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
fn definitions(home: &Path) -> Vec<PathBuf> {
    let folders = [".config/systemd/user", "Library/LaunchAgents", "state/timer"];
    let files = folders.iter().filter_map(|folder| fs::read_dir(home.join(folder)).ok()).flatten();
    let files = files.map(|file| file.unwrap().path());
    files.filter(|file| !file.ends_with("job-id")).collect()
}
