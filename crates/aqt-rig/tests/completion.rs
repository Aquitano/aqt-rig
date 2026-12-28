//! Lets a real bash complete a command line.
#![cfg(unix)]
#![allow(clippy::unwrap_used)]

use std::process::Command;

fn completed(words: &[&str]) -> String {
    let script = r#"
eval "$("$PROGRAM" completion bash)"
COMP_WORDS=("$@"); COMP_CWORD=$(($# - 1))
"$(complete -p aqt-rig | sed -E 's/.*-F ([^ ]+).*/\1/')" aqt-rig "${@: -1}" "${@: -2:1}"
echo "${COMPREPLY[*]}""#;
    let bash = Command::new("bash")
        .args(["--norc", "-c", script, "bash"])
        .args(words)
        .env("PROGRAM", env!("CARGO_BIN_EXE_aqt-rig"))
        .output()
        .unwrap();
    assert!(bash.status.success(), "{bash:?}");
    String::from_utf8(bash.stdout).unwrap().trim().into()
}

#[test]
fn bash_completes_commands_flags_and_words() {
    assert_eq!(completed(&["aqt-rig", "st"]), "status");
    assert_eq!(completed(&["aqt-rig", "sync", "--dry"]), "--dry-run");
    assert_eq!(completed(&["aqt-rig", "module", "a"]), "add");
    assert_eq!(completed(&["aqt-rig", "self-upgrade", "--dry"]), "--dry-run");
    assert_eq!(completed(&["aqt-rig", "timer", "of"]), "off");
    assert_eq!(completed(&["aqt-rig", "new", "--skill", ""]), "local global none");
    assert_eq!(completed(&["aqt-rig", "sync", "--sch"]), "", "a hidden flag");
    assert_eq!(completed(&["aqt-rig", "ho"]), "", "a hidden command");
}
