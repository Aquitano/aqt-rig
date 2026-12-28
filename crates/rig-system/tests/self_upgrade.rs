//! Exercise the installer against a temporary mise layout without changing the user's selection.
#![allow(clippy::unwrap_used)]

mod support;

use std::fs;

use rig_config::{Pin, Release};
use rig_native::{links::resolve, records::StateFolder};
use rig_system::{SelfUpgrade, SelfUpgradeError};
use serde_json::json;
use support::{End, Script};

#[test]
fn an_unexpected_executable_never_becomes_the_global_release() {
    let dir = tempfile::tempdir().unwrap();
    let root = resolve(dir.path()).unwrap();
    let current = root.join("0.12.0");
    let next = root.join("0.13.0");
    for path in [&current, &next] {
        fs::create_dir(path).unwrap();
        fs::write(path.join("aqt-rig"), "").unwrap();
    }
    let old = json!({"version":"0.12.0", "installed":true, "install_path":current, "active":true});
    let new = json!({"version":"0.13.0", "installed":true, "install_path":next});
    let programs = Script::new(vec![
        End::Prints(json!([old]).to_string()),
        End::Prints(String::new()),
        End::Prints(json!([old, new]).to_string()),
        End::Prints("aqt-rig version 0.11.0".into()),
    ]);
    let upgrade = SelfUpgrade {
        programs: &programs,
        executable: &current.join("aqt-rig"),
        running: Release::new("0.12.0"),
        folder: &StateFolder::of(&root),
        limit: None,
    };
    let result = upgrade.install(&Release::new("0.13.0").unwrap());
    assert!(matches!(result, Err(SelfUpgradeError::OtherRelease { .. })), "{result:?}");
    assert!(!programs.ran.borrow().iter().any(|line| line.starts_with("mise use ")));
}

#[test]
fn a_scheduled_install_keeps_a_newer_release_selected_during_the_download() {
    let dir = tempfile::tempdir().unwrap();
    let root = resolve(dir.path()).unwrap();
    let current = root.join("0.12.0");
    let selected = root.join("0.14.0");
    for path in [&current, &selected] {
        fs::create_dir(path).unwrap();
        fs::write(path.join("aqt-rig"), "").unwrap();
    }
    let old = json!({"version":"0.12.0", "installed":true, "install_path":current});
    let newer =
        json!({"version":"0.14.0", "installed":true, "install_path":selected, "active":true});
    let programs = Script::new(vec![
        End::Prints(json!([old]).to_string()),
        End::Prints(String::new()),
        End::Prints(json!([old, newer]).to_string()),
        End::Prints("aqt-rig version 0.14.0".into()),
    ]);
    let upgrade = SelfUpgrade {
        programs: &programs,
        executable: &current.join("aqt-rig"),
        running: Release::new("0.12.0"),
        folder: &StateFolder::of(&root),
        limit: None,
    };
    let installed =
        upgrade.follow(&Release::new("0.13.0").unwrap(), &Pin::parse(">=0.13.0").unwrap()).unwrap();
    assert_eq!(installed.release.to_string(), "0.14.0");
    assert_eq!(installed.binary, selected.join("aqt-rig"));
    assert!(!programs.ran.borrow().iter().any(|line| line.starts_with("mise use ")));
}
