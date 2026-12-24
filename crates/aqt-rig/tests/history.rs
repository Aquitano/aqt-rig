//! The runs the program writes down, and what `rollback --dry-run` says of going back to one.
#![allow(clippy::unwrap_used)]

use std::fs;
use std::io::{BufRead, BufReader, Read, Write};
use std::net::TcpListener;
use std::path::{Path, PathBuf};
use std::process::{Command, Output};

use serde_json::Value;

const SECRET: &str = "a-value-that-stays-out-of-the-journal";

struct Machine {
    folder: tempfile::TempDir,
}

impl Machine {
    fn new() -> Self {
        let machine = Self { folder: tempfile::tempdir().unwrap() };
        fs::create_dir(machine.repo()).unwrap();
        machine.git(&["init", "-q", "-b", "main"]);
        machine.git(&["config", "core.autocrlf", "false"]);
        fs::write(machine.repo().join("rig.yaml"), "").unwrap();
        // As the repo that `aqt-rig new` makes has it.
        fs::write(machine.repo().join(".gitignore"), ".rig/\n").unwrap();
        machine
    }

    fn home(&self) -> &Path {
        self.folder.path()
    }

    fn repo(&self) -> PathBuf {
        self.home().join("repo")
    }

    fn git(&self, args: &[&str]) -> String {
        let identity = ["-c", "user.name=sample", "-c", "user.email=sample@example.org"];
        let output = self
            .clean(Command::new("git"))
            .args(identity)
            .args(["-c", "commit.gpgSign=false", "-c", "core.autocrlf=false"])
            .args(args)
            .current_dir(self.repo())
            .output()
            .unwrap();
        assert!(output.status.success(), "{args:?}: {}", String::from_utf8_lossy(&output.stderr));
        String::from_utf8(output.stdout).unwrap().trim().into()
    }

    /// Without the repository that a git hook running these tests names.
    fn clean(&self, mut command: Command) -> Command {
        for (name, _) in std::env::vars_os() {
            if rig_sync::points_elsewhere(&name.to_string_lossy()) {
                command.env_remove(name);
            }
        }
        command.env("HOME", self.home()).env("USERPROFILE", self.home());
        command
    }

    fn declare(&self, calls: &str) {
        let rig = format!(
            r#"import {{ exists, profile, rig, shell }} from "aqt-rig";
const main = (os) => profile(os, (m) => {{ {calls} }});
export default rig({{
  profiles: {{ linux: main("linux"), mac: main("mac"), windows: main("windows") }},
  default: {{ linux: "linux", mac: "mac", windows: "windows" }},
}});
"#
        );
        fs::write(self.repo().join("rig.ts"), rig).unwrap();
    }

    fn commit(&self, calls: &str) -> String {
        self.declare(calls);
        self.git(&["add", "-A"]);
        self.git(&["commit", "-qm", "change"]);
        self.git(&["rev-parse", "HEAD"])
    }

    fn rig(&self, args: &[&str]) -> Output {
        self.clean(Command::new(env!("CARGO_BIN_EXE_aqt-rig")))
            .args(args)
            .args(["--repo".as_ref(), self.repo().as_os_str()])
            .current_dir(self.home())
            .output()
            .unwrap()
    }

    fn apply(&self) {
        let output = self.rig(&["apply"]);
        assert!(output.status.success(), "{output:?}");
    }

    fn json(&self, args: &[&str]) -> (Option<i32>, Value) {
        let output = self.rig(&[args, &["--json"]].concat());
        (output.status.code(), serde_json::from_slice(&output.stdout).unwrap())
    }

    /// What a sync that the timer started reports to `machine.yaml`'s address, as its event and source.
    fn sync_reported(&self) -> (Option<i32>, String) {
        let hub = TcpListener::bind("127.0.0.1:0").unwrap();
        let folder = self.home().join(".config/aqt-rig");
        fs::create_dir_all(&folder).unwrap();
        let address = hub.local_addr().unwrap();
        let settings = format!("repo: ~/repo\nreport:\n  url: http://{address}/api/report\n");
        fs::write(folder.join("machine.yaml"), settings).unwrap();
        fs::write(folder.join("report.token"), "t0ken\n").unwrap();
        let answered = std::thread::spawn(move || {
            let (mut caller, _) = hub.accept().unwrap();
            let mut reader = BufReader::new(caller.try_clone().unwrap());
            let mut headers = Vec::new();
            for line in reader.by_ref().lines().map(Result::unwrap) {
                if line.is_empty() {
                    break;
                }
                headers.push(line.to_lowercase());
            }
            let value = |name: &str| {
                let found = headers.iter().find_map(|line| line.strip_prefix(name));
                found.unwrap_or_default().trim().to_owned()
            };
            let length = value("content-length:").parse().unwrap();
            reader.take(length).read_to_end(&mut Vec::new()).unwrap();
            caller.write_all(b"HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n").unwrap();
            format!("{} {}", value("x-aqt-rig-event:"), value("x-aqt-rig-source:"))
        });
        let output = self.rig(&["sync", "--no-push", "--scheduled"]);
        (output.status.code(), answered.join().unwrap())
    }

    fn runs(&self) -> Vec<Value> {
        self.json(&["history"]).1["result"]["runs"].as_array().unwrap().clone()
    }

    /// Everything of the machine that a dry run must leave as it is.
    fn shot(&self) -> [String; 4] {
        [
            self.git(&["rev-parse", "HEAD"]),
            self.git(&["branch", "-a"]),
            self.git(&["status", "--porcelain"]),
            fs::read_to_string(self.home().join(".greeting")).unwrap(),
        ]
    }
}

#[test]
fn an_earlier_run_can_be_looked_at_and_applied_without_moving_the_branch() {
    let machine = Machine::new();
    let first = machine.commit(&format!(r#"m.text("~/.greeting", "{SECRET}\n");"#));
    machine.apply();
    let second = machine.commit(r#"m.text("~/.greeting", "second\n");"#);
    machine.apply();
    machine.apply();
    machine.apply();

    let runs = machine.runs();
    let of = |name: &str| runs.iter().map(|run| run[name].clone()).collect::<Vec<_>>();
    assert_eq!(of("revision"), [&*second, &*second, &*first]);
    assert!(runs.iter().all(|run| run["is_exact"] == true && run["command"] == "apply"));
    let ends: Vec<_> = runs.iter().map(|run| &run["ended"]["changed"]).collect();
    assert_eq!(ends, [0, 1, 1]);
    let id = runs[2]["id"].as_str().unwrap();

    let before = machine.shot();
    let (code, answer) = machine.json(&["rollback", id, "--dry-run"]);
    let result = &answer["result"];
    assert_eq!((code, &result["obstacles"]), (Some(0), &serde_json::json!([])), "{answer:#}");
    assert_eq!(result["steps"], serde_json::json!([]));
    let changes = result["comparison"]["changes"].to_string();
    assert!(changes.contains(".greeting") && changes.contains("second"), "{changes}");
    let rolled_back = machine.rig(&["rollback", id]);
    assert!(rolled_back.status.success(), "{rolled_back:?}");
    assert_eq!(machine.git(&["rev-parse", "HEAD"]), second);
    assert_eq!(machine.git(&["branch", "--show-current"]), "main");
    assert_eq!(
        fs::read_to_string(machine.home().join(".greeting")).unwrap(),
        format!("{SECRET}\n")
    );
    assert_eq!(machine.git(&["status", "--porcelain"]), "");
    assert_ne!(machine.shot(), before);
    assert_eq!(machine.runs().len(), runs.len() + 1, "rollback is recorded as a run");

    assert_eq!(machine.sync_reported(), (Some(3), "sync scheduled".into()));
    let (code, resumed) = machine.json(&["resume"]);
    assert_eq!(code, Some(0));
    assert_eq!(resumed["result"]["hold_cleared"], true);
    assert_eq!(fs::read_to_string(machine.home().join(".greeting")).unwrap(), "second\n");
    assert!(
        !rig_native::records::StateFolder::of(machine.home()).path().join("rollback.json").exists()
    );

    let state = rig_native::records::StateFolder::of(machine.home());
    for entry in fs::read_dir(state.path().join("runs")).unwrap() {
        let text = fs::read_to_string(entry.unwrap().path()).unwrap();
        assert!(!text.contains(SECRET) && !text.contains("greeting"), "{text}");
    }
    let help = machine.rig(&["--help"]);
    let help = String::from_utf8(help.stdout).unwrap();
    assert!(help.contains("rollback") && help.contains("resume"));
}

#[test]
fn what_stands_in_the_way_of_going_back_is_named() {
    let machine = Machine::new();
    machine.commit(r#"m.text("~/.greeting", "first\n");"#);
    machine.declare(r#"m.text("~/.greeting", "a draft\n");"#);
    machine.apply();
    let run = machine.runs().remove(0);
    assert_eq!(run["is_exact"], false);
    let id = run["id"].as_str().unwrap();
    let state = rig_native::records::StateFolder::of(machine.home());
    let entry = state.path().join("runs").join(format!("{id}.json"));
    let gone = "0123456789012345678901234567890123456789";
    let text = fs::read_to_string(&entry).unwrap();
    fs::write(&entry, text.replace(run["revision"].as_str().unwrap(), gone)).unwrap();

    let (code, answer) = machine.json(&["rollback", id, "--dry-run"]);
    let obstacles = answer["result"]["obstacles"].to_string();
    assert_eq!(code, Some(3));
    for part in [
        "had local changes during that run",
        "the checkout has 1 local change(s)",
        &format!("commit {gone} is not in the repo"),
    ] {
        assert!(obstacles.contains(part), "no {part:?} in {obstacles}");
    }
    assert_eq!(machine.rig(&["rollback", "../state", "--dry-run"]).status.code(), Some(2));
    let unknown = machine.rig(&["rollback", "20200101T000000Z", "--dry-run"]);
    assert_eq!(unknown.status.code(), Some(1));
}

#[test]
fn rollback_refuses_to_replay_an_install_step_that_was_not_in_the_target_run() {
    let machine = Machine::new();
    let first = machine.commit(r#"m.text("~/.greeting", "first\n");"#);
    machine.apply();
    machine.commit(
        r#"m.text("~/.greeting", "second\n"); m.step("tool", { check: exists("~/missing"), run: shell`exit 1` });"#,
    );
    let failed = machine.rig(&["apply"]);
    assert!(!failed.status.success());

    let id = machine
        .runs()
        .into_iter()
        .find(|run| run["revision"] == first)
        .and_then(|run| run["id"].as_str().map(str::to_owned))
        .unwrap();
    let (code, answer) = machine.json(&["rollback", &id, "--dry-run"]);
    assert_eq!(code, Some(3));
    assert!(
        answer["result"]["obstacles"]
            .as_array()
            .unwrap()
            .iter()
            .any(|obstacle| obstacle.as_str().unwrap().contains("install steps"))
    );
    let refused = machine.rig(&["rollback", &id]);
    assert_eq!(refused.status.code(), Some(3));
}
