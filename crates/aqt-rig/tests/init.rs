//! Runs `init` as a program of its own, with a git that a test wrote and no other program.

#![cfg(unix)]
#![allow(clippy::unwrap_used)]

use std::fs;
use std::os::unix::fs::PermissionsExt;
use std::path::{Path, PathBuf};
use std::process::{Command, Output};

const RIG: &str = r#"import { profile, rig } from "aqt-rig";
const main = (os) => profile(os, (m) => m.text("~/.greeting", "hello\n"));
export default rig({
  profiles: { linux: main("linux"), mac: main("mac") },
  default: { linux: "linux", mac: "mac" },
});
"#;

const URL: &str = "https://example.test/rig.git";

fn init(home: &Path, programs: &Path, url: &str, git: &str) -> Output {
    let script = programs.join("git");
    fs::write(&script, format!("#!/bin/sh\n{git}\n")).unwrap();
    fs::set_permissions(&script, fs::Permissions::from_mode(0o755)).unwrap();
    Command::new(env!("CARGO_BIN_EXE_aqt-rig"))
        .args(["init", url, "--no-timer", "--install-tools", "never"])
        .current_dir(home)
        .env_clear()
        .envs([("HOME", home), ("PATH", programs)])
        .output()
        .unwrap()
}

fn folders(root: &Path) -> [PathBuf; 3] {
    let folders = ["home", "programs", "remote"].map(|name| root.join(name));
    folders.iter().for_each(|folder| fs::create_dir(folder).unwrap());
    fs::write(folders[2].join("rig.yaml"), "").unwrap();
    fs::write(folders[2].join("rig.ts"), RIG).unwrap();
    folders
}

#[test]
fn a_clone_that_was_cut_off_blocks_no_later_init() {
    let folder = tempfile::tempdir().unwrap();
    let [home, programs, remote] = folders(folder.path());
    let checkout = home.join(".dotfiles");

    let cut_off = r#"/bin/mkdir -p "$5" && : > "$5/rig.yaml" && kill -9 $PPID"#;
    assert_eq!(init(&home, &programs, URL, cut_off).status.code(), None);
    assert!(!checkout.exists());

    let clone = format!(
        r#"[ "$1" = clone ] && /bin/mkdir -p "${{5%/*}}" && /bin/cp -R '{}' "$5""#,
        remote.display()
    );
    let ended = init(&home, &programs, URL, &clone);
    assert!(ended.status.success(), "{ended:?}");
    assert!(checkout.join("rig.ts").exists());
    assert_eq!(
        fs::read_dir(&home)
            .unwrap()
            .filter(|entry| entry.as_ref().unwrap().file_name().to_string_lossy().contains("clone"))
            .count(),
        0
    );
    assert_eq!(fs::read_to_string(home.join(".greeting")).unwrap(), "hello\n");
}

#[test]
fn a_folder_of_the_owner_is_not_taken_for_a_cut_off_clone() {
    let folder = tempfile::tempdir().unwrap();
    let [home, programs, _] = folders(folder.path());
    let mine = home.join("..dotfiles.aqt-rig-clone").join("rig.yaml");
    fs::create_dir(mine.parent().unwrap()).unwrap();
    fs::write(&mine, "").unwrap();
    let ended = init(&home, &programs, URL, "exit 1");
    let said = String::from_utf8_lossy(&ended.stderr);
    assert!(said.contains("move that folder away") && mine.exists(), "{ended:?}");
}

#[test]
fn a_whole_clone_stays_when_only_its_hook_fails() {
    let folder = tempfile::tempdir().unwrap();
    let [home, programs, remote] = folders(folder.path());
    let hook_fails = format!(
        r#"case " $* " in
" clone "*) /bin/mkdir -p "${{5%/*}}" && exec /bin/cp -R '{}' "$5";;
*" rev-parse "*) echo 1234;;
*" read-tree -m -u HEAD "*) exit 0;;
*" hook -h "*) exit 129;;
" -C $HOME/.dotfiles hook run "*" 0000 1234 1 ") echo post-checkout failed >&2; exit 1;;
*) exit 1;;
esac"#,
        remote.display()
    );
    let ended = init(&home, &programs, URL, &hook_fails);
    assert!(!ended.status.success());
    assert!(String::from_utf8_lossy(&ended.stderr).contains("post-checkout failed"), "{ended:?}");
    assert!(home.join(".dotfiles").join("rig.ts").exists());
}

#[test]
fn no_login_of_the_url_is_shown() {
    let folder = tempfile::tempdir().unwrap();
    let [home, programs, _] = folders(folder.path());
    for url in ["https://me:s3cret@example.test/rig.git", "ssh://git:s3cret@example.test/rig.git"] {
        let git = r#"echo "fatal: could not read from '$4'" >&2; exit 128"#;
        let ended = init(&home, &programs, url, git);
        let said = [ended.stdout, ended.stderr].concat();
        let said = String::from_utf8_lossy(&said);
        assert!(said.contains("could not read from") && !said.contains("s3cret"), "{said}");
    }
}
