//! The command that `m.tool` makes, run with package managers that a test wrote. It never runs as a
//! step here, since the tool path of a step also has the real managers of the machine.

#![allow(clippy::unwrap_used)]

use std::fs;
#[cfg(unix)]
use std::os::unix::fs::PermissionsExt;
#[cfg(unix)]
use std::path::Path;
#[cfg(unix)]
use std::process::Command;

use rig_script::{Limits, evaluate};
use serde_json::Value;
#[cfg(unix)]
use serde_json::json;

#[cfg(unix)]
fn step(tool: &str) -> Value {
    step_for("linux", tool)
}

fn step_for(os: &str, tool: &str) -> Value {
    let repo = tempfile::tempdir().unwrap();
    let rig = format!(
        "import {{ profile, rig }} from \"aqt-rig\";\nexport default rig({{ profiles: {{ host: profile(\"{os}\", (m) => m.tool({tool})) }} }});\n"
    );
    fs::write(repo.path().join("rig.ts"), rig).unwrap();
    let built = evaluate(repo.path(), None, &Limits::default(), &mut |_| {}).unwrap();
    let plan: Value = serde_json::from_str(built.plan.get()).unwrap();
    plan["profiles"]["host"]["calls"][0].clone()
}

/// Runs the command with nothing on its path but `programs`.
#[cfg(unix)]
fn install(step: &Value, programs: &Path) -> (Option<i32>, String, String) {
    let ended = Command::new("/bin/sh")
        .args(["-c", step["run"]["shell"].as_str().unwrap()])
        .env_clear()
        .envs([("PATH", programs), ("HOME", programs)])
        .output()
        .unwrap();
    let text = |bytes| String::from_utf8(bytes).unwrap();
    (ended.status.code(), text(ended.stdout), text(ended.stderr))
}

#[cfg(unix)]
fn program(programs: &Path, name: &str, text: &str) {
    let path = programs.join(name);
    fs::create_dir_all(path.parent().unwrap()).unwrap();
    fs::write(&path, format!("#!/bin/sh\n{text}\n")).unwrap();
    fs::set_permissions(&path, fs::Permissions::from_mode(0o755)).unwrap();
}

#[cfg(unix)]
const TELL: &str = "for each; do echo \"<$each>\"; done";

#[cfg(unix)]
#[test]
fn the_first_manager_that_is_there_installs_the_tool() {
    let step = step(
        r#""sample", { install: { winget: "Example.Sample", mise: "sample@1.2", brew: "it's/a $HOME tap" } }"#,
    );
    assert_eq!(step["check"], json!({ "onPath": "sample" }));
    let programs = tempfile::tempdir().unwrap();
    let programs = programs.path();
    let none = "this machine has none of the package managers it names: mise, brew\n";
    assert_eq!(install(&step, programs), (Some(1), String::new(), none.into()));

    // The next manager is no fallback for one that fails, or a tool could come from both.
    let tap = "<install>\n<it's/a $HOME tap>\n";
    program(programs, "brew", &format!("{TELL}; exit 7"));
    assert_eq!(install(&step, programs), (Some(7), tap.into(), String::new()));
    program(programs, "mise", &format!("{TELL}; exit 3"));
    let sample = "<use>\n<--global>\n<--yes>\n<sample@1.2>\n";
    assert_eq!(install(&step, programs), (Some(3), sample.into(), String::new()));

    // The first tool of mise comes with the folder that its commands are in.
    program(programs, "mise", TELL);
    program(programs, ".local/share/mise/shims/sample", "");
    assert_eq!(install(&step, programs), (Some(0), sample.into(), String::new()));
}

/// Otherwise the step would run again on every apply and never say why.
#[cfg(unix)]
#[test]
fn an_install_without_the_command_fails() {
    let programs = tempfile::tempdir().unwrap();
    let programs = programs.path();
    program(programs, "brew", "");
    program(programs, "rg", "");
    let wrong = step(r#""ripgrep", { install: { brew: "ripgrep" } }"#);
    let (code, _, said) = install(&wrong, programs);
    assert_eq!(code, Some(1));
    assert!(said.contains("the command ripgrep is not on the path"), "{said}");
    let right = step(r#""ripgrep", { command: "rg", install: { brew: "ripgrep" } }"#);
    assert_eq!((&right["name"], &right["check"]), (&json!("ripgrep"), &json!({ "onPath": "rg" })));
    assert_eq!(install(&right, programs).0, Some(0));
}

#[test]
fn powershell_treats_curly_single_quotes_as_delimiters_too() {
    let step =
        step_for("windows", r#""a", { command: "it’s", install: { winget: "a'b‘c’d‚e‛f" } }"#);
    let command = step["run"]["pwsh"].as_str().unwrap();
    assert!(command.contains("--id 'a''b‘‘c’’d‚‚e‛‛f'"), "{command}");
    assert!(command.contains("Get-Command 'it’’s'"), "{command}");
}
