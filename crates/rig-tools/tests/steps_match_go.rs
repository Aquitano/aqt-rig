//! Runs the same steps with the Go code, each in its own copy of the same folders.
#![cfg(unix)]
#![allow(clippy::panic, clippy::unwrap_used, clippy::wildcard_enum_match_arm)]

mod support;

use std::collections::BTreeMap;
use std::ffi::OsStr;
use std::fs;
use std::os::unix::ffi::OsStrExt;
use std::os::unix::fs::{DirBuilderExt, PermissionsExt, symlink};
use std::path::Path;
use std::sync::{Arc, Mutex};

use rig_config::{Action, Command, Download, NamedBy, Shell};
use rig_tools::{Env, Http, Outcome, Runner, Step, StepLimits, Writers, hash};
use serde_json::{Value as Json, json};
use support::{Random, Scratch, environment, listing};

/// What `tool` holds, with its SHA-256.
const TOOL: (&str, &str) =
    ("tool\n", "67948dd9afd6afe5043b0029d5aa7cf0f8b2824baf16f4f097d40d830edb686d");

fn action(random: &mut Random, is_check: bool) -> Json {
    let checks = [
        "true",
        "false",
        "exit 3",
        "kill -9 $$",
        "test \"$VALUE\" = 'it'\"'\"'s \"q\" $(echo x)'",
        "test -e made",
        "command -v tool",
        "echo seen; cat",
        "test \"$DOTFILES\" = \"$PWD\"",
    ];
    let commands = [
        "echo out; echo err >&2",
        "printf %s \"$VALUE\" > made",
        "echo half; exit 4",
        "env | grep -E '^(DOTFILES|HOME|PATH|VALUE|OP_TOKEN|op_service_account_token|KEPT)=' | sort",
        "mkdir -p \"$HOME/.x\" && ln -s nowhere \"$HOME/.link\"",
        "tool --now",
        "kill -9 $$",
        "cat; echo done",
        "echo \"unclosed",
    ];
    let paths =
        ["~/.x", "~/.link", "~/.config/file", "~", "/", "~/.config/file/below", "~/.x/../.link"];
    let files = ["steps", "steps/run.sh", "steps/gone.sh", "linked", "crlf.txt", "."];
    let of = |kind: &str, arg: &str| json!({"Kind": kind, "Arg": arg});
    match random.below(if is_check { 12 } else { 8 }) {
        0..=3 => of("shell", random.pick(if is_check { &checks } else { &commands })),
        4 => of("script", random.pick(&["steps/run.sh", "steps/gone.sh", "steps/exits.sh"])),
        5 => of("pwsh", "Get-Item x"),
        6 | 7 => {
            let target = [
                "~/.local/bin/tool",
                "~/.config/file",
                "~/.config",
                "~/inside/tool",
                "~/to-repo/x",
                "~/new/tool",
            ];
            json!({"Kind": "download", "File": {
                "url": "https://127.0.0.1:1/tool", "sha256": TOOL.1, "target": random.pick(&target), "executable": random.chance(2),
            }})
        }
        8 => of("isLink", random.pick(&paths)),
        9 => of("exists", random.pick(&paths)),
        10 => of("onPath", random.pick(&["tool", "no-such-tool", "it's", "cd", "", "-v"])),
        _ => of("unchanged", random.pick(&files)),
    }
}

fn files(random: &mut Random) -> Json {
    let text = |text: &str, mode: u32| json!({"Text": text, "Mode": mode});
    let mut files = json!({
        "repo/steps/run.sh": text("echo ran in \"$PWD\"; touch \"$HOME/.x\"\n", 0o644),
        "repo/steps/exits.sh": text("exit 7\n", 0o755),
        "repo/steps/deep/a b": text("a\r\nb\r\r\nc\r", 0o600),
        "repo/steps/deep.txt": text("", 0o600),
        "repo/crlf.txt": text("\r\n\r\n", 0o644),
        "repo/linked": {"Link": "steps"},
        "home/to-repo": {"Link": "../repo"},
    });
    // `%` stands for a byte that is not UTF-8, which macOS allows in no name.
    if !cfg!(target_os = "macos") {
        files["repo/steps/caf%"] = text("x", 0o600);
    }
    let optional = [
        ("home/.x", text("x", 0o600)),
        ("home/.link", json!({"Link": "gone"})),
        ("home/.config/file", text(TOOL.0, 0o600)),
        ("home/.local/bin/tool", text("#!/bin/sh\necho tool \"$@\"\n", 0o755)),
        ("home/.local/bin/pwsh", text("#!/bin/sh\necho pwsh \"$@\"\n", 0o755)),
        ("home/inside", json!({"Link": ".config"})),
        ("home/new/tool", text("other", 0o700)),
        ("repo/made", text("", 0o600)),
        ("repo/steps/empty", json!({"Folder": true})),
        ("repo/steps/link", json!({"Link": "../crlf.txt"})),
    ];
    for (path, file) in optional {
        if random.chance(2) {
            files[path] = file;
        }
    }
    files
}

fn question(random: &mut Random) -> Json {
    // A check cannot be a command.
    let is_check = random.chance(8);
    json!({
        "Files": files(random),
        "Environ": ["PATH=/usr/bin:/bin", "KEPT=1", "VALUE=outer", "OP_TOKEN=ops_token", "op_service_account_token=ops_token"],
        "Check": action(random, true),
        "Run": action(random, is_check),
        "Env": if random.chance(3) { json!({}) } else { json!({"VALUE": "it's \"q\" $(echo x)", "HOME": "/elsewhere"}) },
        "Hashed": random.chance(2), "DryRun": random.chance(5), "NotChosen": random.chance(6),
    })
}

fn read(action: &Json) -> Action {
    let arg = action["Arg"].as_str().unwrap_or_default().to_owned();
    match action["Kind"].as_str().unwrap() {
        "isLink" => Action::IsLink(arg),
        "exists" => Action::Exists(arg),
        "onPath" => Action::OnPath(arg),
        "unchanged" => Action::Unchanged(arg),
        "shell" => Action::Command(Command { shell: Shell::Bash, text: arg }),
        "pwsh" => Action::Command(Command { shell: Shell::PowerShell, text: arg }),
        "script" => Action::Script(arg),
        "download" => {
            Action::Download(serde_json::from_value::<Download>(action["File"].clone()).unwrap())
        }
        other => panic!("{other}"),
    }
}

/// Makes a folder with the mode Go gives it, whatever the umask here.
fn folder(path: &Path) {
    fs::DirBuilder::new().recursive(true).mode(0o755).create(path).unwrap();
}

fn write(root: &Path, files: &Json) {
    for (path, file) in files.as_object().unwrap() {
        let path: Vec<_> = path.bytes().map(|b| if b == b'%' { 0xe9 } else { b }).collect();
        let path = root.join(OsStr::from_bytes(&path));
        folder(path.parent().unwrap());
        if let Some(target) = file["Link"].as_str() {
            symlink(target, &path).unwrap();
        } else if file["Folder"] == true {
            folder(&path);
        } else {
            fs::write(&path, file["Text"].as_str().unwrap()).unwrap();
            let mode = u32::try_from(file["Mode"].as_u64().unwrap()).unwrap();
            fs::set_permissions(&path, fs::Permissions::from_mode(mode)).unwrap();
        }
    }
}

fn answer(question: &Json) -> Json {
    let scratch = Scratch::new();
    write(scratch.root.path(), &question["Files"]);
    let root = scratch.root.path().to_str().unwrap().to_owned();
    let shown = |text: &str| text.replace(&root, "ROOT");
    let environ = question["Environ"].as_array().unwrap().iter();
    let environ: Vec<_> =
        environ.map(|entry| entry.as_str().unwrap().split_once('=').unwrap()).collect();
    let mut place = scratch.place(&environ);
    if question["NotChosen"] == true {
        place.repo.named_by = NamedBy::Folder;
    }
    let (out, err) = (Arc::new(Mutex::new(Vec::new())), Arc::new(Mutex::new(Vec::new())));
    let http = Http::new(&environment(&[]));
    let runner = Runner {
        place: &place,
        http: &http,
        limits: StepLimits { check: None, command: None },
        writers: Writers::To { out: out.clone(), err: err.clone() },
    };
    let env: Env =
        serde_json::from_value::<BTreeMap<String, String>>(question["Env"].clone()).unwrap();
    let (check, run) = (read(&question["Check"]), read(&question["Run"]));
    let last_hash = match &check {
        Action::Unchanged(path) if question["Hashed"] == true => {
            hash(&place.repo.path.join(path)).ok()
        }
        _ => None,
    };
    let step = Step { check: &check, run: &run, env, last_hash };
    let mut said =
        json!({"Outcome": "failed", "Why": "", "Error": "", "Hash": "", "Started": false});
    match runner.run(&step, question["DryRun"] == true) {
        Outcome::Present => said["Outcome"] = json!("present"),
        Outcome::Unchecked => said["Outcome"] = json!("unchecked"),
        Outcome::WouldRun(why) => {
            said["Outcome"] = json!("would run");
            said["Why"] = json!(why.to_string());
        }
        Outcome::Installed { why, hash, .. } => {
            said["Outcome"] = json!("installed");
            said["Why"] = json!(why.to_string());
            said["Hash"] = json!(hash.unwrap_or_default());
            said["Started"] = json!(true);
        }
        Outcome::CheckFailed(error) => said["Error"] = json!(shown(&format!("check: {error}"))),
        Outcome::Failed { why, failed } => {
            said["Why"] = json!(why.to_string());
            said["Error"] = json!(shown(&failed.to_string()));
            said["Started"] = json!(failed.took.is_some());
        }
    }
    said["Stdout"] = json!(shown(&String::from_utf8(out.lock().unwrap().clone()).unwrap()));
    said["Stderr"] = json!(shown(&String::from_utf8(err.lock().unwrap().clone()).unwrap()));
    said["Files"] =
        json!(listing(scratch.root.path()).iter().map(|file| shown(file)).collect::<Vec<_>>());
    said["Present"] = match runner.is_present(&check, &step.env) {
        Ok(present) => json!(present.to_string()),
        Err(_) => json!("error"),
    };
    said["Undone"] = json!(match &run {
        Action::Command(command) => runner.undo(command, &step.env).is_ok(),
        _ => false,
    });
    said
}

/// Leaves out what the system says and keeps on its own. Go and Rust word its errors differently, so only
/// their place counts.
fn without_system(answer: &mut Json) {
    let error = answer["Error"].as_str().unwrap().to_owned();
    let system =
        ["no such file", "No such file", "ot a directory", "onnection", "dial tcp", "signal"];
    if system.iter().any(|text| error.contains(text)) {
        answer["Error"] =
            json!(if error.starts_with("check: ") { "check: system" } else { "system" });
    }
    let files = answer["Files"].as_array_mut().unwrap();
    // A PowerShell of the system keeps how it started in the home folder.
    files.retain(|file| !file.as_str().unwrap().starts_with("home/.cache/"));
    files.sort_by(|a, b| a.as_str().cmp(&b.as_str()));
}

#[test]
fn a_step_does_what_go_does() {
    let mut random = Random(0x5eed_0fa5);
    let questions: Vec<_> = (0..600).map(|_| question(&mut random)).collect();
    let input = serde_json::to_vec(&questions).unwrap();
    let answers = rig_oracle::ask("./internal/steps", "TestOracleSteps", &input);
    let answers: Vec<Json> = serde_json::from_slice(&answers).unwrap();
    assert_eq!(answers.len(), questions.len());
    let mut outcomes = BTreeMap::<String, usize>::new();
    for (question, mut go) in questions.iter().zip(answers) {
        let mut rust = answer(question);
        without_system(&mut rust);
        without_system(&mut go);
        for key in go.as_object().unwrap().keys() {
            assert_eq!(rust[key], go[key], "{key} of {question}\nRust {rust}\nGo {go}");
        }
        *outcomes.entry(go["Outcome"].as_str().unwrap().into()).or_default() += 1;
    }
    println!("{outcomes:?}");
    assert_eq!(outcomes.len(), 5, "{outcomes:?}");
    assert!(outcomes.values().all(|count| *count >= 20), "{outcomes:?}");
}
