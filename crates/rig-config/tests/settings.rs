#![allow(clippy::unwrap_used)]
use rig_config::{Config, Machine, Tree};
use rig_script::Built;
use serde_json::value::RawValue;
use std::fs;
/// A lone surrogate is text to `rig.ts` and to no reader of its plan.
#[test]
fn settings_that_cannot_be_read_are_a_problem_and_link_no_skill() {
    let folder = tempfile::tempdir().unwrap();
    fs::write(folder.path().join("rig.yaml"), "").unwrap();
    fs::create_dir_all(folder.path().join("skills/private")).unwrap();
    let read = |options: &str, default: &str| {
        let plan = format!(
            r#"{{"at": "rig.ts:1:1", "default": {default}, "profiles": {{"lin": {{"os": "linux", "at": "rig.ts:1:1", "calls": [], "skills": [
                {{"at": "rig.ts:2:1", "dir": "~/.claude/skills", "from": "skills", "options": {options}}}
            ]}}}}}}"#
        );
        Config::read(Tree::on_disk(folder.path()), || {
            Ok(Built { plan: RawValue::from_string(plan).unwrap(), files: Default::default() })
        })
    };
    let config = read(r#"{"exclude": ["a\ud800", "private"]}"#, "{}");
    let problem = config.skills(Some("lin")).unwrap_err().to_string();
    assert!(
        problem.starts_with("rig.ts:2: skills ~/.claude/skills: cannot read its options: "),
        "{problem}"
    );
    assert_eq!(config.problems().to_string(), problem);
    let problem = read("{}", r#"{"linux": "a\ud800"}"#).problems().to_string();
    assert!(problem.starts_with("rig.ts:1: default: cannot be read: "), "{problem}");
}
/// A second read could find other text, so an empty file would pass for one without `signers`. A pipe
/// gives its text once, and whoever opens it again waits.
#[cfg(unix)]
#[test]
fn machine_yaml_is_read_once() {
    let home = tempfile::tempdir().unwrap();
    let file = rig_config::machine_file(home.path());
    fs::create_dir_all(file.parent().unwrap()).unwrap();
    let made = std::process::Command::new("mkfifo").arg(&file).status().unwrap();
    assert!(made.success());
    let (send, loaded) = std::sync::mpsc::channel();
    let at = home.path().to_owned();
    std::thread::spawn(move || send.send(Machine::load(&at)).unwrap());
    fs::write(&file, "signers: /allowed\n").unwrap();
    let machine = loaded.recv_timeout(std::time::Duration::from_secs(10)).unwrap().unwrap();
    assert_eq!(machine.signers, Some("/allowed".into()));
}

/// Its settings are on a drive that is not there. Without them sync would take in unsigned config.
#[cfg(unix)]
#[test]
fn a_machine_yaml_that_leads_nowhere_is_a_problem() {
    let home = tempfile::tempdir().unwrap();
    assert_eq!(Machine::load(home.path()), Ok(Machine::default()));
    let file = rig_config::machine_file(home.path());
    let folder = file.parent().unwrap();
    fs::create_dir_all(folder).unwrap();
    let is_refused = || {
        let problem = Machine::load(home.path()).unwrap_err().to_string();
        assert!(problem.contains("is behind a link that leads nowhere"), "{problem}");
    };
    std::os::unix::fs::symlink(home.path().join("drive/machine.yaml"), &file).unwrap();
    is_refused();
    fs::remove_dir_all(folder).unwrap();
    std::os::unix::fs::symlink(home.path().join("drive"), folder).unwrap();
    is_refused();
}

#[test]
fn a_machine_yaml_with_rare_letters_is_read_back() {
    let home = tempfile::tempdir().unwrap();
    for word in ["\u{1f600}", "\u{2028}", "a\u{2029}b"] {
        let machine =
            Machine { repo: Some(word.into()), profile: Some(word.into()), ..Machine::default() };
        assert!(machine.save(home.path()).unwrap());
        assert_eq!(Machine::load(home.path()), Ok(machine));
    }
}

#[cfg(target_os = "linux")]
#[test]
fn a_repo_whose_path_is_not_utf_8_is_saved_and_read_back() {
    use std::os::unix::ffi::OsStringExt;
    let home = tempfile::tempdir().unwrap();
    for length in [1, 60] {
        let repo = std::ffi::OsString::from_vec([b"/r/".to_vec(), vec![0xff; length]].concat());
        let machine =
            Machine { repo: Some(repo.into()), profile: Some("p".into()), ..Machine::default() };
        assert!(machine.save(home.path()).unwrap());
        assert_eq!(Machine::load(home.path()), Ok(machine));
    }
}
#[cfg(unix)]
#[test]
fn a_folder_of_skills_that_cannot_be_listed_is_an_error() {
    use std::os::unix::fs::PermissionsExt;
    let folder = tempfile::tempdir().unwrap();
    let group = folder.path().join("skills/group");
    fs::create_dir_all(group.join("lint")).unwrap();
    fs::write(folder.path().join("rig.yaml"), "").unwrap();
    let allow = |mode| fs::set_permissions(&group, fs::Permissions::from_mode(mode)).unwrap();
    allow(0o000);
    if fs::read_dir(&group).is_ok() {
        return;
    }
    let plan = serde_json::json!({"at": "rig.ts:1:1", "profiles": {"lin": {"os": "linux", "at": "rig.ts:1:1", "calls": [], "skills": [
        {"at": "rig.ts:2:1", "dir": "~/.claude/skills", "from": "skills", "options": {"only": ["lint"]}},
    ]}}});
    let config = Config::read(Tree::on_disk(folder.path()), || {
        Ok(Built {
            plan: RawValue::from_string(plan.to_string()).unwrap(),
            files: Default::default(),
        })
    });
    let checked = config.check(rig_config::SkillNames::Check);
    let listed = Tree::on_disk(folder.path()).skills("skills");
    allow(0o755);
    assert!(listed.is_err());
    assert_eq!(
        checked.problems.to_string(),
        "rig.ts:2: skills: from: skills cannot be listed: permission denied"
    );
}
