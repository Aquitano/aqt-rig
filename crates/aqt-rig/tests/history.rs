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
            r#"import {{ env, exists, profile, rig, shell }} from "aqt-rig";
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
        self.start(args).output().unwrap()
    }

    fn start(&self, args: &[&str]) -> Command {
        let mut command = self.clean(Command::new(env!("CARGO_BIN_EXE_aqt-rig")));
        command
            .args(args)
            .args(["--repo".as_ref(), self.repo().as_os_str()])
            .current_dir(self.home());
        command
    }

    /// Runs with a git of its own that ends aqt-rig at one point of a checkout.
    #[cfg(unix)]
    fn cut_off(&self, args: &[&str], checkout: &str, how: &str) {
        use std::os::unix::fs::PermissionsExt;
        let path = std::env::var_os("PATH").unwrap();
        let git = std::env::split_paths(&path).map(|folder| folder.join("git"));
        let git = git.into_iter().find(|git| git.is_file()).unwrap();
        let programs = self.home().join("programs");
        fs::create_dir_all(&programs).unwrap();
        let script = format!(
            "#!/bin/sh\ngit='{}'\ncase \" $* \" in *\" checkout --quiet --no-overwrite-ignore {checkout}\"*) cd \"$2\" || exit 1; for to; do :; done; {how}; kill -9 $PPID; exit 1;; esac\nexec \"$git\" \"$@\"\n",
            git.display()
        );
        fs::write(programs.join("git"), script).unwrap();
        fs::set_permissions(programs.join("git"), fs::Permissions::from_mode(0o755)).unwrap();
        let paths = [programs].into_iter().chain(std::env::split_paths(&path));
        let ended = self.start(args).env("PATH", std::env::join_paths(paths).unwrap()).output();
        assert_eq!(ended.unwrap().status.code(), None, "{checkout}: {how}");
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
    let before = machine.runs().len();
    assert!(machine.rig(&["--version", "apply"]).status.success());
    assert_eq!(machine.runs().len(), before, "it only prints the version");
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

#[test]
fn rollback_runs_no_install_step_and_resume_does() {
    let machine = Machine::new();
    let calls = |text: &str| {
        let step =
            r#"m.step("tool", { check: exists("~/tool"), run: shell`echo ran >> "$HOME/tool"` });"#;
        format!(r#"m.text("~/.greeting", "{text}\n"); {step}"#)
    };
    machine.commit(&calls("first"));
    machine.apply();
    machine.commit(&calls("second"));
    machine.apply();
    let tool = machine.home().join("tool");
    fs::remove_file(&tool).unwrap();

    let id = machine.runs()[1]["id"].as_str().unwrap().to_owned();
    let rolled_back = machine.rig(&["rollback", &id]);
    assert!(rolled_back.status.success(), "{rolled_back:?}");
    assert_eq!(fs::read_to_string(machine.home().join(".greeting")).unwrap(), "first\n");
    assert!(!tool.exists());
    assert!(machine.rig(&["resume"]).status.success());
    assert!(tool.exists());
}

#[test]
fn a_current_config_that_does_not_build_is_no_obstacle_to_going_back() {
    let machine = Machine::new();
    machine.commit(r#"m.text("~/.greeting", "first\n");"#);
    machine.apply();
    machine.commit(r#"m.text("~/.greeting", "second\n");"#);
    machine.apply();
    let id = machine.runs()[1]["id"].as_str().unwrap().to_owned();
    machine.commit("this is no TypeScript");

    let preview = machine.rig(&["rollback", &id, "--dry-run"]);
    let said = String::from_utf8([preview.stdout, preview.stderr].concat()).unwrap();
    assert!(
        preview.status.success() && said.contains("the current config cannot be read"),
        "{said}"
    );
    let rolled_back = machine.rig(&["rollback", &id]);
    assert!(rolled_back.status.success(), "{rolled_back:?}");
    let greeting = || fs::read_to_string(machine.home().join(".greeting")).unwrap();
    assert_eq!(greeting(), "first\n");
    assert!(!machine.rig(&["resume"]).status.success());
    machine.commit(r#"m.text("~/.greeting", "third\n");"#);
    assert!(machine.rig(&["resume"]).status.success());
    assert_eq!(greeting(), "third\n");
}

#[test]
fn rollback_reads_no_value_that_only_an_install_step_uses() {
    let machine = Machine::new();
    fs::write(
        machine.repo().join(".env.schema"),
        "# @defaultSensitive=false\n# ---\nWHO=someone\n",
    )
    .unwrap();
    let calls = |text: &str| {
        let step = r#"m.step("tool", { env: { WHO: env.WHO }, check: exists("~/tool"), run: shell`true` });"#;
        format!(r#"m.text("~/.greeting", "{text}\n"); {step}"#)
    };
    machine.commit(&calls("first"));
    machine.rig(&["apply"]);
    machine.commit(&calls("second"));
    machine.rig(&["apply"]);
    let greeting = || fs::read_to_string(machine.home().join(".greeting")).unwrap();
    assert_eq!(greeting(), "second\n");

    // A folder there is what no program can read.
    fs::create_dir(machine.repo().join(".env.local")).unwrap();
    let id = machine.runs()[1]["id"].as_str().unwrap().to_owned();
    let rolled_back = machine.rig(&["rollback", &id]);
    assert!(rolled_back.status.success(), "{rolled_back:?}");
    assert_eq!(greeting(), "first\n");
}

#[cfg(unix)]
#[test]
fn a_checkout_hook_that_fails_leaves_a_rollback_that_resume_ends() {
    use std::os::unix::fs::PermissionsExt;
    let machine = Machine::new();
    machine.commit(r#"m.text("~/.greeting", "first\n");"#);
    machine.apply();
    let second = machine.commit(r#"m.text("~/.greeting", "second\n");"#);
    machine.apply();
    let hook = machine.repo().join(".git/hooks/post-checkout");
    fs::create_dir_all(hook.parent().unwrap()).unwrap();
    fs::write(&hook, "#!/bin/sh\nexit 1\n").unwrap();
    fs::set_permissions(&hook, fs::Permissions::from_mode(0o755)).unwrap();

    let failed = machine.rig(&["rollback", machine.runs()[1]["id"].as_str().unwrap()]);
    let why = String::from_utf8(failed.stderr).unwrap();
    assert!(!failed.status.success() && why.contains("aqt-rig resume"), "{why}");
    let resumed = machine.rig(&["resume"]);
    assert!(resumed.status.success(), "{resumed:?}");
    assert_eq!(machine.shot(), [&*second, "* main", "", "second\n"]);
}

#[cfg(unix)]
#[test]
fn resume_finishes_a_rollback_that_was_cut_off_at_any_point() {
    let half = "\"$git\" show \"$to:rig.ts\" > rig.ts";
    let whole = "\"$git\" \"$@\"";
    for checkout in ["--detach", "main"] {
        for how in [":", half, whole] {
            let machine = Machine::new();
            machine.commit(r#"m.text("~/.greeting", "first\n");"#);
            machine.apply();
            let second = machine.commit(r#"m.text("~/.greeting", "second\n");"#);
            machine.apply();
            let runs = machine.runs();
            let id = runs[1]["id"].as_str().unwrap();
            machine.cut_off(&["rollback", id], checkout, how);

            let status = machine.rig(&["status"]);
            let status = String::from_utf8(status.stdout).unwrap();
            assert!(status.contains("aqt-rig resume"), "{checkout}: {how}: {status}");
            let apply = machine.rig(&["apply"]);
            let why = String::from_utf8(apply.stderr).unwrap();
            assert_eq!(apply.status.code(), Some(3), "{checkout}: {how}: {why}");
            assert!(why.contains("aqt-rig resume"), "{why}");

            let resumed = machine.rig(&["resume"]);
            assert!(resumed.status.success(), "{checkout}: {how}: {resumed:?}");
            let shot = [&second, "* main", "", "second\n"];
            assert_eq!(machine.shot(), shot, "{checkout}: {how}");
            assert_eq!(machine.rig(&["apply"]).status.code(), Some(0));
        }
    }
}

#[cfg(unix)]
const SKILL: &str = "skills/one/SKILL.md";

/// Two applied revisions of a skill, each with a file that the other does not have.
#[cfg(unix)]
fn two_revisions_of_a_skill() -> (Machine, String, String) {
    let machine = Machine::new();
    fs::create_dir_all(machine.repo().join("skills/one")).unwrap();
    for (text, own, other) in [("first", "early", "late"), ("second", "late", "early")] {
        fs::write(machine.repo().join(SKILL), format!("the {text} version\n")).unwrap();
        fs::write(machine.repo().join("skills/one").join(own), text).unwrap();
        let _ = fs::remove_file(machine.repo().join("skills/one").join(other));
        machine.commit(&format!(r#"m.text("~/.greeting", "{text}\n");"#));
        machine.apply();
    }
    let runs = machine.runs();
    let of = |name: &str| runs[1][name].as_str().unwrap().to_owned();
    let (id, first) = (of("id"), of("revision"));
    (machine, id, first)
}

#[cfg(unix)]
fn resume_names_the_skill_and_keeps_the_hold(how: &str) {
    for checkout in ["--detach", "main"] {
        let (machine, id, _) = two_revisions_of_a_skill();
        machine.cut_off(&["rollback", &id], checkout, how);
        for _ in 0..2 {
            let refused = machine.rig(&["resume"]);
            let why = String::from_utf8(refused.stderr).unwrap();
            assert_eq!(refused.status.code(), Some(3), "{checkout}: {why}");
            assert!(why.contains(SKILL), "{checkout}: {why}");
        }
        assert_eq!(machine.rig(&["apply"]).status.code(), Some(3), "{checkout}: the hold is gone");

        machine.git(&["restore", "--staged", "--worktree", SKILL]);
        let resumed = machine.rig(&["resume"]);
        assert!(resumed.status.success(), "{checkout}: {resumed:?}");
        assert_eq!(machine.shot()[1..], ["* main", "", "second\n"], "{checkout}");
    }
}

#[cfg(unix)]
#[test]
fn resume_keeps_the_hold_for_a_skill_that_git_had_only_removed() {
    resume_names_the_skill_and_keeps_the_hold(&format!("rm {SKILL}"));
}

#[cfg(unix)]
#[test]
fn resume_keeps_the_hold_for_a_skill_that_git_had_half_written() {
    resume_names_the_skill_and_keeps_the_hold(&format!("printf 'the fir' > {SKILL}"));
}

#[cfg(unix)]
#[test]
fn resume_undoes_a_checkout_that_had_written_its_index_and_not_moved_head() {
    for checkout in ["--detach", "main"] {
        let (machine, id, _) = two_revisions_of_a_skill();
        machine.cut_off(&["rollback", &id], checkout, "\"$git\" read-tree -m -u HEAD \"$to\"");
        assert_ne!(machine.git(&["status", "--porcelain"]), "", "{checkout}");
        let resumed = machine.rig(&["resume"]);
        assert!(resumed.status.success(), "{checkout}: {resumed:?}");
        assert_eq!(machine.shot()[1..], ["* main", "", "second\n"], "{checkout}");
        let skill = machine.repo().join(SKILL);
        assert_eq!(fs::read_to_string(skill).unwrap(), "the second version\n", "{checkout}");
    }
}

/// Runs two revisions, cuts the rollback to the first off once git is done, and resumes.
#[cfg(unix)]
fn resume_after_a_finished_checkout(prepare: impl Fn(&Machine, &str), after: impl Fn(&Machine)) {
    for checkout in ["--detach", "main"] {
        let machine = Machine::new();
        for text in ["first", "second"] {
            prepare(&machine, text);
            machine.commit(&format!(r#"m.text("~/.greeting", "{text}\n");"#));
            machine.apply();
        }
        after(&machine);
        let id = machine.runs()[1]["id"].as_str().unwrap().to_owned();
        machine.cut_off(&["rollback", &id], checkout, "\"$git\" \"$@\"");
        let resumed = machine.rig(&["resume"]);
        assert!(resumed.status.success(), "{checkout}: {resumed:?}");
        assert_eq!(machine.shot()[1..], ["* main", "", "second\n"], "{checkout}");
    }
}

#[cfg(unix)]
#[test]
fn resume_leaves_out_files_that_only_the_branch_ignores() {
    let ignore = |machine: &Machine, text: &str| {
        let more = if text == "second" { ".env.local\nnode_modules/\n" } else { "" };
        fs::write(machine.repo().join(".gitignore"), format!(".rig/\n{more}")).unwrap();
    };
    resume_after_a_finished_checkout(ignore, |machine| {
        fs::write(machine.repo().join(".env.local"), "MINE=1\n").unwrap();
        fs::create_dir(machine.repo().join("node_modules")).unwrap();
        fs::write(machine.repo().join("node_modules/a.js"), "").unwrap();
    });
}

#[cfg(unix)]
#[test]
fn resume_leaves_out_a_submodule_that_differs() {
    let point = |machine: &Machine, _: &str| {
        let part = machine.repo().join("part");
        let git = |args: &[&str]| {
            let args =
                [&["-C", "part", "-c", "user.name=a", "-c", "user.email=a@example.org"], args];
            machine.git(&args.concat())
        };
        if !part.exists() {
            fs::create_dir(&part).unwrap();
            git(&["init", "-q"]);
        }
        git(&["commit", "-q", "--allow-empty", "-m", "one"]);
    };
    resume_after_a_finished_checkout(point, |_| {});
}

#[cfg(unix)]
#[test]
fn resume_reverts_nothing_once_the_checkout_is_back_on_its_branch() {
    let (machine, id, first) = two_revisions_of_a_skill();
    machine.cut_off(&["rollback", &id], "--detach", ":");
    machine.commit("this is no TypeScript");
    assert!(!machine.rig(&["resume"]).status.success());

    machine.git(&["checkout", "-q", &first, "--", "rig.ts"]);
    let resumed = machine.rig(&["resume"]);
    assert!(resumed.status.success(), "{resumed:?}");
    assert_eq!(machine.shot()[1..], ["* main", "M  rig.ts", "first\n"]);
}

#[test]
fn rollback_keeps_an_ignored_file_that_the_earlier_revision_holds() {
    let machine = Machine::new();
    let settings = machine.repo().join("settings.local");
    fs::write(&settings, "shared\n").unwrap();
    machine.commit(r#"m.text("~/.greeting", "first\n");"#);
    machine.apply();
    machine.git(&["rm", "-q", "settings.local"]);
    fs::write(machine.repo().join(".gitignore"), ".rig/\n*.local\n").unwrap();
    machine.commit(r#"m.text("~/.greeting", "second\n");"#);
    machine.apply();
    fs::write(&settings, "mine\n").unwrap();
    let runs = machine.runs();

    let refused = machine.rig(&["rollback", runs[1]["id"].as_str().unwrap()]);
    let why = String::from_utf8(refused.stderr).unwrap();
    assert!(!refused.status.success() && why.contains("settings.local"), "{why}");
    assert_eq!(fs::read_to_string(settings).unwrap(), "mine\n");
    machine.apply();
}
