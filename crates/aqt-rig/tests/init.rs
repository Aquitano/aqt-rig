//! Runs `init` as a program of its own, with a git that a test wrote and no other program.

#![cfg(unix)]
#![allow(clippy::unwrap_used)]

use std::fs;
use std::os::unix::fs::PermissionsExt;
use std::path::Path;
use std::process::{Command, Output};

const RIG: &str = r#"import { profile, rig } from "aqt-rig";
const main = (os) => profile(os, (m) => m.text("~/.greeting", "hello\n"));
export default rig({
  profiles: { linux: main("linux"), mac: main("mac") },
  default: { linux: "linux", mac: "mac" },
});
"#;

fn init(home: &Path, programs: &Path, git: &str) -> Output {
    let script = programs.join("git");
    fs::write(&script, format!("#!/bin/sh\n{git}\n")).unwrap();
    fs::set_permissions(&script, fs::Permissions::from_mode(0o755)).unwrap();
    Command::new(env!("CARGO_BIN_EXE_aqt-rig"))
        .args(["init", "https://example.test/rig.git", "--no-timer", "--install-tools", "never"])
        .current_dir(home)
        .env_clear()
        .envs([("HOME", home), ("PATH", programs)])
        .output()
        .unwrap()
}

#[test]
fn a_clone_that_was_cut_off_blocks_no_later_init() {
    let folder = tempfile::tempdir().unwrap();
    let [home, programs, remote] = ["home", "programs", "remote"].map(|name| {
        let path = folder.path().join(name);
        fs::create_dir(&path).unwrap();
        path
    });
    fs::write(remote.join("rig.yaml"), "").unwrap();
    fs::write(remote.join("rig.ts"), RIG).unwrap();
    let checkout = home.join(".dotfiles");

    let cut_off = r#"/bin/mkdir "$4" && : > "$4/rig.yaml" && kill -9 $PPID"#;
    assert_eq!(init(&home, &programs, cut_off).status.code(), None);
    assert!(!checkout.exists());

    let clone = format!(r#"[ "$1" = clone ] && /bin/cp -R '{}' "$4""#, remote.display());
    let ended = init(&home, &programs, &clone);
    assert!(ended.status.success(), "{ended:?}");
    assert!(checkout.join("rig.ts").exists());
    assert_eq!(fs::read_to_string(home.join(".greeting")).unwrap(), "hello\n");
}
