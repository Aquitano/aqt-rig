//! Exercise the actual upgrade and downgrade on one home, including state shared by the two CLIs.
#![allow(clippy::unwrap_used)]

use std::fs;
use std::path::Path;
use std::process::Command;

use serde_json::Value;

#[test]
fn go_then_rust_then_go_keep_the_original_and_the_owners_edits() {
    let area = tempfile::tempdir().unwrap();
    let go = area.path().join(if cfg!(windows) { "bridge.exe" } else { "bridge" });
    let built =
        rig_oracle::go().args(["build", "-o"]).arg(&go).arg("./cmd/aqt-rig").output().unwrap();
    assert!(built.status.success(), "{built:?}");
    let rust = Path::new(env!("CARGO_BIN_EXE_aqt-rig"));
    let home = area.path().join("home");
    let repo = area.path().join("config");
    fs::create_dir(&home).unwrap();
    fs::create_dir(&repo).unwrap();

    let run = |program: &Path, args: &[&str], code: i32| {
        let mut command = Command::new(program);
        for (name, _) in std::env::vars_os() {
            if name.to_string_lossy().starts_with("GIT_")
                || name.to_string_lossy().starts_with("AQT_RIG_")
            {
                command.env_remove(name);
            }
        }
        let output = command
            .current_dir(&repo)
            .env("HOME", &home)
            .env("USERPROFILE", &home)
            .env("GIT_CONFIG_NOSYSTEM", "1")
            .args(args)
            .output()
            .unwrap();
        assert_eq!(output.status.code(), Some(code), "{program:?} {args:?}: {output:?}");
        output.stdout
    };
    let git = |args: &[&str]| run(Path::new("git"), args, 0);
    git(&["init", "-q", "-b", "main"]);
    git(&["config", "core.autocrlf", "false"]);
    fs::write(repo.join(".gitignore"), ".rig/\n").unwrap();
    fs::write(repo.join("rig.yaml"), "").unwrap();
    let declare = |calls: &str| {
        let source = format!(
            r#"import {{ profile, rig }} from "aqt-rig";
const host = (os) => profile(os, (m) => {{ {calls} }});
export default rig({{
  profiles: {{ linux: host("linux"), mac: host("mac"), windows: host("windows") }},
  default: {{ linux: "linux", mac: "mac", windows: "windows" }},
}});
"#
        );
        fs::write(repo.join("rig.ts"), source).unwrap();
        git(&["add", "-A"]);
        git(&[
            "-c",
            "user.name=Tester",
            "-c",
            "user.email=t@example.org",
            "commit",
            "-qm",
            "declare",
        ]);
    };
    let rig = |program: &Path, args: &[&str], code| {
        let paths = ["--repo", repo.to_str().unwrap(), "--home", home.to_str().unwrap()];
        run(program, &[&paths, args].concat(), code)
    };
    let original = home.join("original.txt");
    let edited = home.join("edited.txt");
    fs::write(&original, b"before Rig").unwrap();
    declare(r#"m.text("~/original.txt", "one"); m.text("~/edited.txt", "alpha");"#);
    rig(&go, &["init", "--no-timer", "--install-tools", "never", "--replace-in-the-way"], 0);
    assert_eq!(fs::read(&original).unwrap(), b"one");
    assert_eq!(fs::read(&edited).unwrap(), b"alpha");

    rig(rust, &["apply"], 0);
    let history: Value = serde_json::from_slice(&rig(rust, &["history", "--json"], 0)).unwrap();
    let id = history["result"]["runs"][0]["id"].as_str().unwrap();
    declare(r#"m.text("~/original.txt", "two"); m.text("~/edited.txt", "beta");"#);
    rig(rust, &["apply"], 0);
    assert_eq!(fs::read(&original).unwrap(), b"two");
    rig(rust, &["rollback", id], 0);
    let hold = home.join(".local/state/aqt-rig/rollback.json");
    let marker = fs::read(&hold).unwrap();
    assert_eq!(fs::read(&edited).unwrap(), b"alpha");
    fs::write(&edited, b"owner edit during hold").unwrap();
    for args in [&["apply"][..], &["sync", "--no-push"]] {
        rig(&go, args, 3);
        assert_eq!(fs::read(&original).unwrap(), b"one");
        assert_eq!(fs::read(&edited).unwrap(), b"owner edit during hold");
        assert_eq!(fs::read(&hold).unwrap(), marker);
    }
    rig(rust, &["resume"], 0);
    assert!(!hold.exists());
    assert_eq!(fs::read(&original).unwrap(), b"two");
    assert_eq!(fs::read(&edited).unwrap(), b"owner edit during hold");

    fs::write(&edited, b"owner edit").unwrap();
    rig(&go, &["apply"], 0);
    assert_eq!(fs::read(&edited).unwrap(), b"owner edit");
    declare("");
    rig(&go, &["apply"], 0);
    assert_eq!(fs::read(&original).unwrap(), b"before Rig");
    assert_eq!(fs::read(&edited).unwrap(), b"owner edit");
}
