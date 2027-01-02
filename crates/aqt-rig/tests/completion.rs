//! Lets a real shell complete a command line: bash, and PowerShell on Windows.
#![allow(clippy::unwrap_used)]

use std::process::Command;

#[cfg(windows)]
fn completed(line: &str) -> String {
    let script = "
& $env:PROGRAM completion powershell | Out-String | Invoke-Expression
$found = TabExpansion2 -inputScript $env:LINE -cursorColumn $env:LINE.Length
$found.CompletionMatches.CompletionText -join ' '";
    let shell = Command::new("pwsh")
        .args(["-NoProfile", "-NonInteractive", "-Command", script])
        .env("PROGRAM", env!("CARGO_BIN_EXE_aqt-rig"))
        .env("LINE", line)
        .output()
        .unwrap();
    assert!(shell.status.success(), "{shell:?}");
    String::from_utf8(shell.stdout).unwrap().trim().into()
}

#[cfg(windows)]
#[test]
fn powershell_completes_commands_after_flags_every_command_takes() {
    assert_eq!(completed("aqt-rig st"), "status");
    assert_eq!(completed("aqt-rig --repo C:/config sync --dry"), "--dry-run");
    assert_eq!(completed("aqt-rig --repo 'C:/my config' module a"), "add");
    assert_eq!(completed("aqt-rig --json --home=C:/home module a"), "add");
    assert_eq!(completed("aqt-rig --json=false module a"), "add");
}

#[cfg(unix)]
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

#[cfg(unix)]
#[test]
fn bash_completes_commands_flags_and_words() {
    assert_eq!(completed(&["aqt-rig", "st"]), "status");
    assert_eq!(completed(&["aqt-rig", "sync", "--dry"]), "--dry-run");
    assert_eq!(completed(&["aqt-rig", "module", "a"]), "add");
    assert_eq!(completed(&["aqt-rig", "self-upgrade", "--dry"]), "--dry-run");
    assert_eq!(completed(&["aqt-rig", "timer", "of"]), "off");
    assert_eq!(completed(&["aqt-rig", "new", "--skill", ""]), "local global none");
    assert_eq!(completed(&["aqt-rig", "init", "--report-token-file", "Cargo.to"]), "", "bash does");
    assert_eq!(completed(&["aqt-rig", "sync", "--sch"]), "", "a hidden flag");
    assert_eq!(completed(&["aqt-rig", "hoo"]), "", "a hidden command");
}
