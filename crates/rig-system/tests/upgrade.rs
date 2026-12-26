#![cfg(unix)]
#![allow(clippy::panic, clippy::unwrap_used)]

mod support;
use support::{End, Script};

use std::fs;
use std::process::Command;
use std::time::{Duration, Instant, UNIX_EPOCH};

use rig_config::{Manager, Period};
use rig_native::records::StateFolder;
use rig_state::{Moment, UpgradeOutcome, UpgradeResult};
use rig_system::{Call, Programs, SystemPrograms, Upgrade, Why, is_due};
use rig_tools::Interrupt;
#[test]
fn a_package_manager_that_hangs_fails_at_its_limit() {
    let home = tempfile::tempdir().unwrap();
    let programs = Script::new(vec![
        End::Prints("{}".into()),
        End::HangsUntilItsLimit,
        End::Prints("{}".into()),
    ]);
    let limit = Some(Duration::from_hours(1));
    let upgrade = Upgrade { programs: &programs, managers: &[Manager::Mise], limit };
    let folder = StateFolder::of(home.path());
    let ran = upgrade.run(&folder, Moment::default(), &mut |_| {}).unwrap();
    assert_eq!(ran.managers[0].outcome, UpgradeOutcome::Failed);
    let message = ran.managers[0].message.as_deref();
    assert_eq!(message, Some("mise upgrade --yes: stopped after 1h0m0s"));
}

#[test]
fn a_program_ends_at_its_limit_with_what_it_started() {
    let home = tempfile::tempdir().unwrap();
    let programs = SystemPrograms::new(
        home.path().into(),
        std::env::vars_os().collect(),
        Interrupt::default(),
    );
    let script = "sleep 60 & echo $! > child; sleep 60";
    let limit = Duration::from_secs(1);
    let start = Instant::now();
    let error = programs.run(&Call::new("sh", ["-c", script]).within(Some(limit))).unwrap_err();
    assert_eq!(error.why, Why::Deadline(limit));
    assert!(start.elapsed() < Duration::from_secs(20), "{:?}", start.elapsed());
    let child = fs::read_to_string(home.path().join("child")).unwrap();
    let runs = || {
        let state = Command::new("ps").args(["-o", "stat=", "-p", child.trim()]).output().unwrap();
        let state = String::from_utf8(state.stdout).unwrap();
        !state.trim().is_empty() && !state.starts_with('Z')
    };
    while runs() {
        assert!(start.elapsed() < Duration::from_secs(20), "{child} still runs");
        std::thread::sleep(Duration::from_millis(20));
    }
}

/// The timer fires on a fixed beat, and each upgrade saves its start a few seconds after its firing,
/// sometimes sooner than the last one did.
#[test]
fn a_daily_upgrade_runs_at_the_same_firing_every_day() {
    let day = Duration::from_hours(24);
    let first = UNIX_EPOCH + Duration::from_secs(1_790_000_000);
    for interval in [Duration::from_hours(1), Duration::from_mins(5)] {
        let mut last: Option<UpgradeResult> = None;
        let mut starts = Vec::new();
        let firings = u32::try_from(10 * day.as_secs() / interval.as_secs()).unwrap();
        for firing in 0..firings {
            let late = Duration::from_secs([9, 6, 11, 5, 7][firing as usize % 5]);
            let at = Moment::new(first + interval * firing + late);
            if is_due(last.as_ref(), Period::Daily, interval, at) {
                starts.push(firing);
                last = Some(UpgradeResult { at, managers: Vec::new() });
            }
        }
        let a_day = u32::try_from(day.as_secs() / interval.as_secs()).unwrap();
        assert_eq!(starts, (0..10).map(|n| n * a_day).collect::<Vec<_>>());
    }
}
