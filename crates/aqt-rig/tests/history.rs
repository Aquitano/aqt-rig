//! The runs the program writes down, and what `rollback --dry-run` says of going back to one.
#![allow(clippy::unwrap_used)]

use std::fs;
use std::io::{BufRead, BufReader, Read, Write};
use std::net::TcpListener;
use std::path::{Path, PathBuf};
use std::process::{Command, Output};
use std::sync::{Arc, Mutex};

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

    /// The test CLI is a development build, which every pin accepts.
    fn release(&self, version: &str, args: &[&str], scheduler: &Scheduler) -> (u8, String) {
        let out = Arc::new(Mutex::new(Vec::new()));
        let mut release = aqt_rig::Machine::of_this_process();
        let binary = self.home().join(version);
        fs::write(&binary, "").unwrap();
        (release.version, release.home) = (version.into(), self.home().into());
        (release.executable, release.terminal) = (Some(binary), None);
        release.make_http =
            Box::new(|_| rig_tools::Http::answered_by(([127, 0, 0, 1], 0).into(), &[]));
        let scheduler = scheduler.clone();
        release.programs = Some(Box::new(move |_, _, _| Box::new(scheduler.clone())));
        release.streams = aqt_rig::Streams { out: out.clone(), err: out.clone(), are_own: false };
        let repo = self.repo().into_os_string();
        let args = args.iter().map(Into::into).chain(["--repo".into(), repo]).collect();
        let code = aqt_rig::run(args, &mut release);
        let said = String::from_utf8(out.lock().unwrap().clone()).unwrap();
        (code, said)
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
            "#!/bin/sh\ngit='{}'\ncase \" $* \" in *\" checkout --quiet --no-overwrite-ignore {checkout}\"*) cd \"$2\" || exit 1; for last; do case \"$last\" in --*) ;; *) to=$last;; esac; done; {how}; kill -9 $PPID; exit 1;; esac\nexec \"$git\" \"$@\"\n",
            git.display()
        );
        fs::write(programs.join("git"), script).unwrap();
        fs::set_permissions(programs.join("git"), fs::Permissions::from_mode(0o755)).unwrap();
        let paths = [programs].into_iter().chain(std::env::split_paths(&path));
        let ended = self.start(args).env("PATH", std::env::join_paths(paths).unwrap()).output();
        assert_eq!(ended.unwrap().status.code(), None, "{checkout}: {how}");
    }

    /// Does each step that `resume` prints, twice.
    #[cfg(unix)]
    fn follow_resume(&self) {
        let refused = self.rig(&["resume"]);
        let why = String::from_utf8(refused.stderr).unwrap();
        assert_eq!(refused.status.code(), Some(3), "{why}");
        let (_, steps) = why.split_once("do each of these steps:\n").unwrap();
        for step in [steps, steps].iter().flat_map(|steps| steps.lines().map(str::trim)) {
            if let Some(path) = step.strip_prefix("move out of the checkout: ") {
                let path = path.trim_matches('\'');
                let kept = tempfile::tempdir_in(self.home()).unwrap().keep();
                let _ = fs::rename(self.repo().join(path), kept.join("it"));
            } else if step.starts_with("git ") {
                let ended = self.clean(Command::new("sh")).args(["-c", step]).output().unwrap();
                assert!(ended.status.success(), "{step}: {ended:?}");
            } else {
                assert!(step == "aqt-rig resume", "{step}");
            }
        }
    }

    fn apply(&self) {
        let output = self.rig(&["apply"]);
        assert!(output.status.success(), "{output:?}");
    }

    fn json(&self, args: &[&str]) -> (Option<i32>, Value) {
        let output = self.rig(&[args, &["--json"]].concat());
        (output.status.code(), serde_json::from_slice(&output.stdout).unwrap())
    }

    /// What a command reports to `machine.yaml`'s address, including the body seen by the Hub.
    fn reported(&self, command: &mut Command) -> (Output, String, String) {
        let hub = TcpListener::bind("127.0.0.1:0").unwrap();
        let folder = self.home().join(".config/aqt-rig");
        fs::create_dir_all(&folder).unwrap();
        let address = hub.local_addr().unwrap();
        let settings = format!("repo: ~/repo\nreport:\n  url: http://{address}/api/report\n");
        fs::write(folder.join("machine.yaml"), settings).unwrap();
        fs::write(folder.join("report.token"), "t0ken\n").unwrap();
        let (send, received) = std::sync::mpsc::channel();
        std::thread::spawn(move || {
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
            let mut body = String::new();
            reader.take(length).read_to_string(&mut body).unwrap();
            caller.write_all(b"HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n").unwrap();
            let event = format!("{} {}", value("x-aqt-rig-event:"), value("x-aqt-rig-source:"));
            send.send((event, body)).unwrap();
        });
        let output = command.output().unwrap();
        let (event, body) = received.recv_timeout(std::time::Duration::from_secs(5)).unwrap();
        (output, event, body)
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

    let state_file = rig_native::records::StateFolder::of(machine.home()).path().join("state.json");
    let before = fs::read(&state_file).unwrap();
    let (sync, event, _) =
        machine.reported(&mut machine.start(&["sync", "--no-push", "--scheduled"]));
    assert_eq!((sync.status.code(), event), (Some(3), "sync scheduled".into()));
    assert_eq!(
        fs::read(state_file).unwrap(),
        before,
        "a held sync still reports but saves nothing"
    );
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

#[cfg(unix)]
#[test]
fn rollback_uses_current_secrets_and_keeps_both_values_out_of_history_output_and_reports() {
    use std::os::unix::fs::PermissionsExt;

    let machine = Machine::new();
    let programs = machine.home().join("programs");
    fs::create_dir(&programs).unwrap();
    let fake = |name: &str, body: &str| {
        let path = programs.join(name);
        fs::write(&path, format!("#!/bin/sh\n{body}\n")).unwrap();
        fs::set_permissions(path, fs::Permissions::from_mode(0o755)).unwrap();
    };
    for name in ["systemctl", "launchctl", "mise", "brew"] {
        fake(name, "exit 3");
    }
    fake(
        "varlock",
        r#"[ "$1" = --version ] && echo 1.25.0 && exit
cat "$HOME/answers""#,
    );
    let path = std::env::var_os("PATH").unwrap();
    let path =
        std::env::join_paths([programs].into_iter().chain(std::env::split_paths(&path))).unwrap();
    fs::write(machine.repo().join("rig.yaml"), "upgrade:\n  managers: []\n").unwrap();
    fs::write(machine.repo().join(".env.schema"), "# @sensitive\nACCESS=\n").unwrap();

    let old = "only-in-the-first-secret-4b798";
    let current = "only-in-the-new-secret-153ac";
    let private = |text: &str| assert!(!text.contains(old) && !text.contains(current));
    let state = rig_native::records::StateFolder::of(machine.home());
    let run = |args: &[&str]| {
        let mut command = machine.start(args);
        command.arg("--json").env("PATH", &path);
        let output = if matches!(args, ["apply"] | ["resume"]) {
            let (output, event, body) = machine.reported(&mut command);
            assert_eq!(event, "apply manual");
            let _: Value = serde_json::from_str(&body).unwrap();
            private(&body);
            output
        } else {
            command.output().unwrap()
        };
        private(&said(&output));
        assert!(output.status.success(), "{args:?}: {output:?}");
        for dir in ["runs", "revisions"] {
            for entry in fs::read_dir(state.path().join(dir)).unwrap() {
                private(&fs::read_to_string(entry.unwrap().path()).unwrap());
            }
        }
    };
    let check = |value: &str, greeting: &str| {
        assert_eq!(fs::read_to_string(machine.home().join(".greeting")).unwrap(), greeting);
        for name in ["plain", "app.ini", "gitconfig", "app.json", "app.toml"] {
            let path = machine.home().join(name);
            assert!(fs::read_to_string(&path).unwrap().contains(value), "{name}");
            assert_eq!(fs::metadata(path).unwrap().permissions().mode() & 0o077, 0, "{name}");
        }
    };
    for (value, label) in [(old, "first"), (current, "second")] {
        let answers =
            serde_json::json!({"config": {"ACCESS": {"value": value, "isSensitive": true}}});
        fs::write(machine.home().join("answers"), answers.to_string()).unwrap();
        let calls = r#"
            m.text("~/plain", env.ACCESS);
            m.ini("~/app.ini", { account: { token: env.ACCESS } });
            m.gitconfig("~/gitconfig", { user: { name: env.ACCESS } });
            m.json("~/app.json", { auth: { key: env.ACCESS } });
            m.toml("~/app.toml", { auth: { key: env.ACCESS } });"#;
        machine.commit(&format!(r#"{calls} m.text("~/.greeting", "{label}");"#));
        run(&["apply"]);
        check(value, label);
    }
    let id = machine.runs()[1]["id"].as_str().unwrap().to_owned();
    run(&["revision", &rig_config::Os::current().to_string()]);
    run(&["rollback", &id, "--dry-run"]);
    run(&["rollback", &id]);
    private(&fs::read_to_string(marker(&machine)).unwrap());
    check(current, "first");
    run(&["history"]);
    run(&["status"]);
    run(&["resume"]);
    check(current, "second");
}

/// A rollback leaves the checkout on its branch, and a link shows what is there.
#[test]
fn rollback_names_the_links_whose_content_it_does_not_take_back() {
    let machine = Machine::new();
    let calls = r#"m.link("~/.examplerc", "examplerc"); m.link("~/.same", "same");
        m.link("~/.old", "old"); m.skills("~/.claude/skills", "skills");
        m.when(m.home.is("/elsewhere"), () => { m.link("~/.not-here", "unused"); });"#;
    let skill = machine.repo().join("skills/one");
    fs::create_dir_all(&skill).unwrap();
    fs::write(skill.join("SKILL.md"), "---\nname: one\ndescription: one\n---\n").unwrap();
    for name in ["examplerc", "same", "old", "skills/one/note", "unused"] {
        fs::write(machine.repo().join(name), "content one\n").unwrap();
    }
    machine.commit(calls);
    machine.apply();
    fs::write(machine.repo().join("examplerc"), "content two\n").unwrap();
    fs::write(machine.repo().join("unused"), "content two\n").unwrap();
    fs::write(skill.join("note"), "content two\n").unwrap();
    machine.commit(calls);
    machine.apply();
    let runs = machine.runs();
    let id = runs[1]["id"].as_str().unwrap();

    let linked = [
        serde_json::json!({ "source": "examplerc", "links": ["~/.examplerc"], "is_on_branch": true }),
        serde_json::json!({ "source": "skills/one", "links": ["~/.claude/skills/one"], "is_on_branch": true }),
    ];
    let (code, preview) = machine.json(&["rollback", id, "--dry-run"]);
    let named = preview["result"]["linked"].as_array().unwrap();
    assert_eq!((code, &named[..2]), (Some(0), &linked[..]), "{preview:#}");
    assert!(
        named[2]["links"][0].as_str().unwrap().starts_with("~/.not-here (when "),
        "{preview:#}"
    );
    let said = |output: Output| {
        assert!(output.status.success(), "{output:?}");
        String::from_utf8([output.stdout, output.stderr].concat()).unwrap()
    };
    let names_both = |text: &str| {
        for (link, source) in
            [("~/.examplerc", "examplerc"), ("~/.claude/skills/one", "skills/one")]
        {
            let line = format!(
                "{link}: a rollback does not reach this, since links lead into the checkout, where {source} keeps the content of the current branch"
            );
            assert!(text.contains(&line), "{text}");
        }
        assert!(!text.contains("~/.same"), "{text}");
    };
    let text = said(machine.rig(&["rollback", id, "--dry-run"]));
    names_both(&text);
    assert!(!text.contains("declares now\n"), "{text}");

    let text = said(machine.rig(&["rollback", id]));
    names_both(&text);
    let but = "this machine matches the earlier revision, except what links show: ~/.examplerc, ~/.claude/skills/one\n";
    assert!(text.contains(but) && !text.contains(".not-here (when"), "{text}");
    let shown = |name: &str| fs::read_to_string(machine.home().join(name)).unwrap();
    assert_eq!(shown(".examplerc"), "content two\n");
    assert_eq!(shown(".claude/skills/one/note"), "content two\n");
    said(machine.rig(&["resume"]));

    machine.git(&["rm", "-q", "old"]);
    machine.commit(r#"m.link("~/.same", "same");"#);
    machine.apply();
    let (code, answer) = machine.json(&["rollback", id]);
    let gone = serde_json::json!({ "source": "old", "links": ["~/.old"], "is_on_branch": false });
    assert_eq!((code, &answer["result"]["linked"][1]), (Some(0), &gone), "{answer:#}");
}

#[cfg(unix)]
#[test]
fn rollback_names_a_link_whose_source_leads_through_a_changed_link() {
    use std::os::unix::fs::symlink;
    let machine = Machine::new();
    let at = |name: &str| machine.repo().join(name);
    symlink("middle", at("outer")).unwrap();
    for name in ["one", "two"] {
        fs::write(at("one"), "one").unwrap();
        fs::write(at("two"), "two").unwrap();
        let _ = fs::remove_file(at("middle"));
        symlink(name, at("middle")).unwrap();
        machine.commit(r#"m.link("~/.examplerc", "outer");"#);
        machine.apply();
    }
    let id = machine.runs()[1]["id"].as_str().unwrap().to_owned();
    let (code, answer) = machine.json(&["rollback", &id]);
    let linked = &answer["result"]["linked"][0]["links"];
    assert_eq!((code, linked), (Some(0), &serde_json::json!(["~/.examplerc"])), "{answer:#}");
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

/// Three commits, `main` on the last one, and the runs of the first and the last, with a hook that runs `then` once a checkout puts HEAD
/// on the commit `on`. `$git` there is a git without hooks.
#[cfg(unix)]
struct Moved {
    machine: Machine,
    commits: [String; 3],
    id: String,
}

#[cfg(unix)]
impl Moved {
    fn new() -> Self {
        let machine = Machine::new();
        let commit = |text: &str| machine.commit(&format!(r#"m.text("~/.greeting", "{text}\n");"#));
        let first = commit("first");
        machine.apply();
        let (third, second) = (commit("third"), commit("second"));
        machine.apply();
        let id = machine.runs()[1]["id"].as_str().unwrap().to_owned();
        Self { machine, commits: [first, third, second], id }
    }

    /// Once, unless `always`.
    fn hook(&self, on: &str, then: &str, always: bool) {
        use std::os::unix::fs::PermissionsExt;
        let hook = self.machine.repo().join(".git/hooks/post-checkout");
        fs::create_dir_all(hook.parent().unwrap()).unwrap();
        let once = if always { "" } else { "rm \"$0\"" };
        let script = format!(
            "#!/bin/sh\ngit='git -c core.hooksPath=/dev/null'\nif [ \"$2\" = {on} ]; then {once}\n{then}\nfi\n"
        );
        fs::write(&hook, script).unwrap();
        fs::set_permissions(&hook, fs::Permissions::from_mode(0o755)).unwrap();
    }

    fn greeting(&self) -> String {
        fs::read_to_string(self.machine.home().join(".greeting")).unwrap()
    }

    /// The checkout stays where the hook put it, the hold stays, and `steps` then bring this machine back to
    /// `main`.
    fn is_kept(&self, ran: &Output, on: &str, greeting: &str) {
        let (machine, why) = (&self.machine, said(ran));
        assert_eq!(ran.status.code(), Some(3), "{why}");
        assert_eq!(machine.git(&["rev-parse", "HEAD"]), on, "{why}");
        assert_eq!(self.greeting(), greeting, "{why}");
        assert!(marker(machine).exists(), "{why}");
        // It says where the checkout is, and the command that it names works.
        assert!(why.contains(&on[..12]) || why.contains("on other"), "{why}");
        let switch = why.split('`').find(|text| text.starts_with("git -C ")).unwrap();
        let applied = machine.rig(&["apply"]);
        assert_eq!(applied.status.code(), Some(3), "{}", said(&applied));
        let refused = machine.rig(&["resume"]);
        assert!(!refused.status.success(), "{}", said(&refused));
        assert_eq!((self.greeting().as_str(), marker(machine).exists()), (greeting, true));

        let switched = machine.clean(Command::new("sh")).args(["-c", switch]).output().unwrap();
        assert!(switched.status.success(), "{switch}: {}", said(&switched));
        let resumed = machine.rig(&["resume"]);
        assert!(resumed.status.success(), "{}", said(&resumed));
        assert_eq!(machine.git(&["rev-parse", "HEAD"]), self.commits[2]);
        assert_eq!(machine.git(&["branch", "--show-current"]), "main");
        assert_eq!((self.greeting().as_str(), marker(machine).exists()), ("second\n", false));
    }
}

#[cfg(unix)]
#[test]
fn a_rollback_whose_checkout_is_moved_applies_no_other_revision() {
    for to in ["checkout -q --detach $THIRD", "checkout -q -b other $THIRD"] {
        for after in ["", "\nexit 1"] {
            let moved = Moved::new();
            let [first, third, _] = &moved.commits;
            let state = saved_state(&moved.machine);
            let then = format!("$git {}{after}", to.replace("$THIRD", third));
            moved.hook(first, &then, false);
            let ran = moved.machine.rig(&["rollback", &moved.id]);
            assert!(said(&ran).contains("nothing was applied"), "{}", said(&ran));
            assert!(saved_state(&moved.machine) == state, "{then}");
            assert_eq!(moved.machine.runs().len(), 2, "{then}");
            moved.is_kept(&ran, third, "second\n");
        }
    }
}

/// A hook that puts it back on the branch leaves nothing to resume.
#[cfg(unix)]
#[test]
fn a_rollback_that_is_put_back_on_its_branch_ends_without_a_hold() {
    let moved = Moved::new();
    moved.hook(&moved.commits[0], "$git checkout -q main", false);
    let ran = moved.machine.rig(&["rollback", &moved.id]);
    assert_eq!(ran.status.code(), Some(3), "{}", said(&ran));
    assert!(said(&ran).contains("nothing was applied"), "{}", said(&ran));
    assert_eq!(moved.machine.shot(), [&*moved.commits[2], "* main", "", "second\n"]);
    assert!(!marker(&moved.machine).exists());
    assert_eq!(moved.machine.rig(&["apply"]).status.code(), Some(0));
}

#[cfg(unix)]
#[test]
fn a_rollback_whose_return_is_moved_says_that_it_is_not_back() {
    for after in ["", "\nexit 1"] {
        let moved = Moved::new();
        let [_, third, second] = &moved.commits;
        moved.hook(second, &format!("$git checkout -q --detach {third}{after}"), false);
        let ran = moved.machine.rig(&["rollback", &moved.id]);
        assert!(said(&ran).contains("the earlier revision was applied"), "{}", said(&ran));
        moved.is_kept(&ran, third, "first\n");
    }
}

#[cfg(unix)]
#[test]
fn a_resume_whose_return_is_moved_applies_no_other_revision() {
    let moved = Moved::new();
    let [_, third, second] = &moved.commits;
    // It is cut off on the target, so resume does the checkout back to the branch.
    moved.machine.cut_off(&["rollback", &moved.id], "main", ":");
    moved.hook(second, &format!("$git checkout -q --detach {third}"), false);
    let ran = moved.machine.rig(&["resume"]);
    assert!(said(&ran).contains("nothing was applied"), "{}", said(&ran));
    moved.is_kept(&ran, third, "first\n");
}

/// A move that comes after the checkout was looked at, by a git that runs while the config is read.
#[cfg(unix)]
#[test]
fn a_checkout_that_is_moved_before_the_apply_is_left_there() {
    let moved = Moved::new();
    let third = &moved.commits[1];
    let checkout = format!("\"$git\" checkout -q --detach {third}");
    let path = path_that_changes(&moved.machine, &checkout);
    let ran = moved.machine.start(&["rollback", &moved.id]).env("PATH", path).output().unwrap();
    assert!(said(&ran).contains("nothing was applied"), "{}", said(&ran));
    moved.is_kept(&ran, third, "second\n");
}

#[cfg(unix)]
#[test]
fn resume_finishes_a_rollback_that_was_cut_off_at_any_point() {
    let whole = "\"$git\" \"$@\"";
    for checkout in ["--detach", "main"] {
        for how in [":", whole] {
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

/// Two applied revisions of a skill. A program changes its mode, a link its target, and each revision has
/// a file that the other does not have.
#[cfg(unix)]
fn two_revisions_of_a_skill() -> (Machine, String, String) {
    use std::os::unix::fs::{PermissionsExt, symlink};
    let machine = Machine::new();
    let skill = machine.repo().join("skills/one");
    fs::create_dir_all(&skill).unwrap();
    for (text, own, other, mode) in
        [("first", "early, too", "late", 0o644), ("second", "late", "early, too", 0o755)]
    {
        fs::write(machine.repo().join(SKILL), format!("the {text} version\n")).unwrap();
        fs::write(skill.join("run"), "").unwrap();
        fs::set_permissions(skill.join("run"), fs::Permissions::from_mode(mode)).unwrap();
        fs::write(skill.join(own), text).unwrap();
        let _ = fs::remove_file(skill.join(other));
        let _ = fs::remove_file(skill.join("link"));
        symlink(own, skill.join("link")).unwrap();
        machine.commit(&format!(r#"m.text("~/.greeting", "{text}\n");"#));
        machine.apply();
    }
    let runs = machine.runs();
    let of = |name: &str| runs[1][name].as_str().unwrap().to_owned();
    let (id, first) = (of("id"), of("revision"));
    (machine, id, first)
}

/// Kills a rollback inside the checkout of git, follows what `resume` says, and resumes.
#[cfg(unix)]
fn resume_after_leftovers(how: &str, names: impl Fn(&str) -> String) {
    for checkout in ["--detach", "main"] {
        let (machine, id, _) = two_revisions_of_a_skill();
        machine.cut_off(&["rollback", &id], checkout, how);
        let left = machine.git(&["status", "--porcelain", "-uall"]);
        assert_ne!(left, "", "{checkout}: {how}");
        for _ in 0..2 {
            let refused = machine.rig(&["resume"]);
            let why = String::from_utf8(refused.stderr).unwrap();
            assert_eq!(refused.status.code(), Some(3), "{checkout}: {how}: {why}");
            assert!(why.contains(&names(checkout)) && why.contains("edit you made"), "{why}");
            let lock = machine.repo().canonicalize().unwrap().join(".git/index.lock");
            assert_eq!(why.contains(&format!("remove {}", lock.display())), lock.exists(), "{why}");
        }
        assert_eq!(machine.git(&["status", "--porcelain", "-uall"]), left, "{checkout}: {how}");
        assert_eq!(machine.rig(&["apply"]).status.code(), Some(3), "{checkout}: the hold is gone");

        let _ = fs::remove_file(machine.repo().join(".git/index.lock"));
        machine.follow_resume();
        let resumed = machine.rig(&["resume"]);
        assert!(resumed.status.success(), "{checkout}: {how}: {resumed:?}");
        assert_eq!(machine.shot()[1..], ["* main", "", "second\n"], "{checkout}: {how}");
        let skill = machine.repo().join(SKILL);
        assert_eq!(fs::read_to_string(skill).unwrap(), "the second version\n");
    }
}

/// The file of a skill that only the revision has that this checkout goes to.
#[cfg(unix)]
fn only_there(checkout: &str) -> &'static str {
    if checkout == "main" { "skills/one/late" } else { "skills/one/early, too" }
}

#[cfg(unix)]
#[test]
fn resume_leaves_a_skill_that_git_had_only_removed_to_the_owner() {
    resume_after_leftovers(&format!("rm {SKILL}"), |_| SKILL.into());
    resume_after_leftovers(&format!(": > .git/index.lock; rm {SKILL}"), |_| SKILL.into());
}

#[cfg(unix)]
#[test]
fn resume_leaves_a_skill_that_git_had_half_written_to_the_owner() {
    resume_after_leftovers(&format!("printf 'the fir' > {SKILL}"), |_| SKILL.into());
    resume_after_leftovers(&format!("\"$git\" show \"$to:{SKILL}\" > {SKILL}"), |_| SKILL.into());
}

#[cfg(unix)]
#[test]
fn resume_leaves_a_file_of_the_other_commit_to_the_owner() {
    let how = r#"for new in "early, too" late; do "$git" show "$to:skills/one/$new" > new 2> /dev/null && cp new "skills/one/$new"; done; rm -f new"#;
    resume_after_leftovers(how, |checkout| only_there(checkout).into());
}

#[cfg(unix)]
#[test]
fn resume_leaves_an_index_that_git_wrote_before_it_moved_head_to_the_owner() {
    resume_after_leftovers("\"$git\" read-tree -m -u HEAD \"$to\"", |_| SKILL.into());
}

#[cfg(unix)]
#[test]
fn resume_leaves_a_changed_link_or_mode_to_the_owner() {
    let link = r#"at=$("$git" show "$to:skills/one/link"); rm skills/one/link; ln -s "$at" skills/one/link"#;
    resume_after_leftovers(link, |_| "skills/one/link".into());
    let mode =
        "if [ -x skills/one/run ]; then chmod -x skills/one/run; else chmod +x skills/one/run; fi";
    resume_after_leftovers(mode, |_| "skills/one/run".into());
}

#[cfg(unix)]
#[test]
fn the_steps_of_resume_touch_no_file_that_they_do_not_name() {
    for checkout in ["--detach", "main"] {
        let machine = Machine::new();
        let at = |name: &str| machine.repo().join(name);
        fs::write(at("draft"), "").unwrap();
        for (text, ignored) in [("first", ".rig/\n"), ("second", ".rig/\nsecret.env\n")] {
            fs::write(at(".gitignore"), ignored).unwrap();
            machine.commit(&format!(r#"m.text("~/.greeting", "{text}\n");"#));
            machine.apply();
        }
        fs::write(at("secret.env"), SECRET).unwrap();
        let id = machine.runs()[1]["id"].as_str().unwrap().to_owned();
        let how = r#""$git" show "$to:.gitignore" > new; cat new > .gitignore; rm new"#;
        machine.cut_off(&["rollback", &id], checkout, how);
        fs::write(at("draft"), "staged\n").unwrap();
        machine.git(&["add", "draft"]);
        fs::write(at("draft"), "not staged\n").unwrap();

        machine.follow_resume();
        let resumed = machine.rig(&["resume"]);
        assert!(resumed.status.success(), "{checkout}: {resumed:?}");
        assert_eq!(fs::read_to_string(at("secret.env")).unwrap(), SECRET, "{checkout}");
        assert_eq!(fs::read_to_string(at("draft")).unwrap(), "not staged\n", "{checkout}");
        assert_eq!(machine.git(&["show", ":draft"]), "staged", "{checkout}");
        assert_eq!(machine.git(&["status", "--porcelain"]), "MM draft", "{checkout}");
        assert_eq!(machine.git(&["log", "--all", "--format=%s"]), "change\nchange", "{checkout}");
    }
}

/// A path of one commit can lead through a link of the other to a file that git never touched.
#[cfg(unix)]
#[test]
fn resume_keeps_what_a_linked_skill_folder_leads_to() {
    use std::os::unix::fs::symlink;
    for checkout in ["--detach", "main"] {
        for is_link_first in [true, false] {
            for is_outside in [true, false] {
                for how in [":", "\"$git\" \"$@\"", "\"$git\" read-tree -m -u HEAD \"$to\""] {
                    let machine = Machine::new();
                    let (one, two) =
                        (machine.repo().join("skills/one"), machine.repo().join("skills/two"));
                    let outside = machine.home().join("outside");
                    for folder in [&two, &outside] {
                        fs::create_dir_all(folder).unwrap();
                        fs::write(folder.join("SKILL.md"), "the same\n").unwrap();
                    }
                    for (text, is_link) in [("first", is_link_first), ("second", !is_link_first)] {
                        let _ = fs::remove_file(&one);
                        let _ = fs::remove_dir_all(&one);
                        if is_link {
                            symlink(if is_outside { &*outside } else { Path::new("two") }, &one)
                                .unwrap();
                        } else {
                            fs::create_dir(&one).unwrap();
                            fs::write(one.join("SKILL.md"), "the same\n").unwrap();
                        }
                        machine.commit(&format!(r#"m.text("~/.greeting", "{text}\n");"#));
                        machine.apply();
                    }
                    let id = machine.runs()[1]["id"].as_str().unwrap().to_owned();
                    machine.cut_off(&["rollback", &id], checkout, how);
                    if how.contains("read-tree") {
                        machine.follow_resume();
                    }
                    let resumed = machine.rig(&["resume"]);
                    let case = format!("{checkout} {is_link_first} {is_outside} {how}");
                    assert!(resumed.status.success(), "{case}: {resumed:?}");
                    assert_eq!(machine.shot()[1..], ["* main", "", "second\n"], "{case}");
                    for folder in [&two, &outside] {
                        let kept = fs::read_to_string(folder.join("SKILL.md"));
                        assert_eq!(kept.unwrap(), "the same\n", "{case}");
                    }
                }
            }
        }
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

/// A shell would read a placeholder such as `<path>` as a file to read and one to empty.
#[cfg(unix)]
#[test]
fn resume_puts_no_name_into_a_command_that_it_cannot_write() {
    let machine = Machine::new();
    let odd = machine.repo().join("odd\tname");
    let plain = machine.repo().join("plain");
    for text in ["first", "second"] {
        fs::write(&odd, text).unwrap();
        fs::write(&plain, text).unwrap();
        machine.commit(&format!(r#"m.text("~/.greeting", "{text}\n");"#));
        machine.apply();
    }
    let id = machine.runs()[1]["id"].as_str().unwrap().to_owned();
    machine.cut_off(
        &["rollback", &id],
        "--detach",
        "for name in plain odd*; do echo first > \"$name\"; done",
    );
    let why = String::from_utf8(machine.rig(&["resume"]).stderr).unwrap();
    let commands: Vec<_> = why.lines().filter(|line| line.trim().starts_with("git ")).collect();
    assert!(commands.len() == 1 && commands[0].ends_with(" -- plain"), "{why}");
    let by_hand = r#"put back by hand, since no command can show the name: "odd\tname""#;
    assert!(why.contains(by_hand) && !why.contains('<'), "{why}");
}

#[cfg(unix)]
#[test]
fn the_steps_of_resume_keep_an_edit_in_a_submodule() {
    let machine = Machine::new();
    let part = machine.repo().join("part");
    fs::write(&part, "a file\n").unwrap();
    machine.commit(r#"m.text("~/.greeting", "first\n");"#);
    machine.apply();
    fs::remove_file(&part).unwrap();
    fs::create_dir(&part).unwrap();
    machine.git(&["-C", "part", "init", "-q"]);
    fs::write(part.join("note"), "as committed\n").unwrap();
    machine.git(&["-C", "part", "add", "note"]);
    machine.git(&["-C", "part", "commit", "-qm", "one"]);
    machine.git(&["config", "-f", ".gitmodules", "submodule.part.path", "part"]);
    machine.git(&["config", "-f", ".gitmodules", "submodule.part.url", "./part"]);
    machine.commit(r#"m.text("~/.greeting", "second\n");"#);
    machine.git(&["submodule", "--quiet", "absorbgitdirs"]);
    machine.git(&["config", "submodule.part.active", "true"]);
    machine.apply();
    let id = machine.runs()[1]["id"].as_str().unwrap().to_owned();
    machine.cut_off(&["rollback", &id], "--detach", ":");
    machine.git(&["config", "submodule.recurse", "true"]);
    fs::write(part.join("note"), "an edit\n").unwrap();
    machine.follow_resume();
    assert_eq!(fs::read_to_string(part.join("note")).unwrap(), "an edit\n");
}

#[cfg(unix)]
#[test]
fn resume_names_a_file_that_became_a_submodule() {
    let machine = Machine::new();
    let part = machine.repo().join("part");
    fs::create_dir(&part).unwrap();
    machine.git(&["-C", "part", "init", "-q"]);
    machine.git(&["-C", "part", "commit", "-q", "--allow-empty", "-m", "one"]);
    machine.commit(r#"m.text("~/.greeting", "first\n");"#);
    machine.apply();
    fs::remove_dir_all(&part).unwrap();
    fs::write(&part, "a file\n").unwrap();
    machine.commit(r#"m.text("~/.greeting", "second\n");"#);
    machine.apply();
    let id = machine.runs()[1]["id"].as_str().unwrap().to_owned();
    machine.cut_off(&["rollback", &id], "--detach", "\"$git\" read-tree -m -u HEAD \"$to\"");
    let refused = machine.rig(&["resume"]);
    let why = String::from_utf8(refused.stderr).unwrap();
    assert!(refused.status.code() == Some(3) && why.contains("part"), "{why}");
    machine.follow_resume();
    let resumed = machine.rig(&["resume"]);
    assert!(resumed.status.success(), "{resumed:?}");
    assert_eq!(machine.shot()[1..], ["* main", "", "second\n"]);
    assert_eq!(fs::read_to_string(part).unwrap(), "a file\n");
}

#[cfg(unix)]
#[test]
fn resume_reverts_nothing_once_the_checkout_is_back_on_its_branch() {
    let (machine, id, first) = two_revisions_of_a_skill();
    machine.cut_off(&["rollback", &id], "--detach", ":");
    machine.commit("this is no TypeScript");
    let (code, answer) = machine.json(&["resume"]);
    assert_eq!(code, Some(3), "{answer}");
    assert_eq!(answer["result"]["hold_cleared"], false, "{answer}");
    assert_eq!(answer["error_code"], "config-invalid", "{answer}");
    assert!(answer["error"].as_str().unwrap().contains("rig.ts"), "{answer}");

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

    let id = runs[1]["id"].as_str().unwrap();
    let (code, preview) = machine.json(&["rollback", id, "--dry-run"]);
    let obstacles = preview["result"]["obstacles"].to_string();
    assert!(code == Some(3) && obstacles.contains("settings.local"), "{obstacles}");
    let (code, refused) = machine.json(&["rollback", id]);
    let obstacles = refused["result"]["obstacles"].to_string();
    assert!(code == Some(3) && obstacles.contains("settings.local"), "{obstacles}");
    assert_eq!(fs::read_to_string(settings).unwrap(), "mine\n");
    machine.apply();
}

/// Something of the owner's is where a link would go, so no link shows other content there.
#[cfg(unix)]
#[test]
fn a_finished_rollback_names_no_link_whose_place_holds_something_else() {
    let machine = Machine::new();
    let calls = r#"m.link("~/.linked", "linked");
        m.when(m.home.is("/elsewhere"), () => { m.link("~/.file", "a"); m.link("~/.other", "b"); });"#;
    for content in ["one", "two"] {
        for name in ["linked", "a", "b"] {
            fs::write(machine.repo().join(name), content).unwrap();
        }
        machine.commit(calls);
        machine.apply();
    }
    fs::write(machine.home().join(".file"), "mine").unwrap();
    std::os::unix::fs::symlink("/dev/null", machine.home().join(".other")).unwrap();
    let id = machine.runs()[1]["id"].as_str().unwrap().to_owned();
    let (code, answer) = machine.json(&["rollback", &id]);
    let linked =
        serde_json::json!([{ "source": "linked", "links": ["~/.linked"], "is_on_branch": true }]);
    assert_eq!((code, &answer["result"]["linked"]), (Some(0), &linked), "{answer:#}");
}

/// A link has to lead into the checkout that stays, during the hold and after it, and only `resume`
/// lets sync and apply go on.
#[test]
fn a_rollback_leaves_links_that_lead_into_the_checkout_and_a_hold_that_only_resume_ends() {
    let machine = Machine::new();
    fs::write(machine.repo().join("rc"), "linked\n").unwrap();
    machine.commit(r#"m.link("~/.rc", "rc"); m.text("~/.greeting", "first\n");"#);
    machine.apply();
    machine.commit(r#"m.text("~/.greeting", "second\n");"#);
    machine.apply();
    let greeting = || fs::read_to_string(machine.home().join(".greeting")).unwrap();
    let id = machine.runs()[1]["id"].as_str().unwrap().to_owned();
    assert!(machine.rig(&["rollback", &id]).status.success());

    let link = machine.home().join(".rc");
    assert_eq!(fs::read_to_string(&link).unwrap(), "linked\n");
    let checkout = fs::canonicalize(machine.repo()).unwrap();
    assert_eq!(fs::canonicalize(&link).unwrap(), checkout.join("rc"));
    assert_eq!(machine.git(&["worktree", "list"]).lines().count(), 1);
    for refused in [&["apply"][..], &["sync", "--no-push"], &["rollback", &id]] {
        let output = machine.rig(refused);
        assert_eq!(output.status.code(), Some(3), "{refused:?}: {output:?}");
        assert_eq!(greeting(), "first\n", "{refused:?}");
    }
    assert!(machine.rig(&["resume"]).status.success());
    assert_eq!(greeting(), "second\n");
    machine.apply();
}

#[test]
fn each_run_keeps_what_it_applied_and_a_rollback_compares_with_it() {
    let machine = Machine::new();
    let first = machine.commit(r#"m.text("~/.greeting", "first\n");"#);
    let profile = if cfg!(windows) {
        "windows"
    } else if cfg!(target_os = "macos") {
        "mac"
    } else {
        "linux"
    };
    let (code, told) = machine.json(&["revision", profile]);
    let told = &told["result"];
    assert_eq!(
        (code, &told["revision"], &told["is_exact"]),
        (Some(0), &first.into(), &true.into())
    );
    let state = rig_native::records::StateFolder::of(machine.home());
    assert!(!state.path().join("revisions").exists(), "looking writes nothing");
    machine.apply();
    machine.commit(r#"m.text("~/.greeting", "second\n");"#);
    machine.apply();
    let runs = machine.runs();
    assert_eq!(runs[1]["compiled"], told["id"]);
    assert_ne!(runs[0]["compiled"], runs[1]["compiled"]);

    let id = runs[1]["id"].as_str().unwrap();
    let drift = || machine.json(&["rollback", id, "--dry-run"]).1["result"]["drift"].clone();
    assert_eq!(drift(), Value::Null);
    let entry = state.path().join("runs").join(format!("{id}.json"));
    let saved = fs::read(&entry).unwrap();
    let mut before_revisions: Value = serde_json::from_slice(&saved).unwrap();
    before_revisions.as_object_mut().unwrap().remove("compiled");
    fs::write(&entry, before_revisions.to_string()).unwrap();
    assert!(drift().as_str().is_some_and(|warning| warning.contains("no saved plan")));
    fs::write(&entry, saved).unwrap();
    let kept =
        state.path().join("revisions").join(format!("{}.json", told["id"].as_str().unwrap()));
    let text = fs::read_to_string(&kept).unwrap();
    fs::write(&kept, text.replace("first", "other")).unwrap();
    let damaged = drift();
    assert!(damaged.as_str().unwrap().contains("does not hold what its name says"));
    let (code, done) = machine.json(&["rollback", id]);
    assert_eq!(code, Some(0), "{done}");
    assert_eq!(done["result"]["drift"], damaged);
    assert!(machine.rig(&["resume"]).status.success());
    fs::remove_file(&kept).unwrap();
    let missing = drift();
    assert!(missing.as_str().unwrap().contains("no longer written down"));
    let done = machine.rig(&["rollback", id]);
    let lines = said(&done);
    assert!(done.status.success(), "{lines}");
    let warning = lines.find(missing.as_str().unwrap()).unwrap();
    assert!(warning < lines.find(".greeting").unwrap(), "{lines}");
}

/// aqt-rig starts no program a repo names while only the current folder chose it, and git is one.
#[cfg(unix)]
#[test]
fn a_repo_that_nobody_chose_is_named_without_git() {
    let machine = Machine::new();
    machine.commit(r#"m.text("~/.greeting", "first\n");"#);
    let output = machine
        .clean(Command::new(env!("CARGO_BIN_EXE_aqt-rig")))
        .args(["revision", "linux", "--json"])
        .current_dir(machine.repo())
        .output()
        .unwrap();
    let answer: Value = serde_json::from_slice(&output.stdout).unwrap();
    assert_eq!(answer["result"]["revision"], Value::Null, "{answer:#}");
    assert_eq!(answer["result"]["is_exact"], false);
}

#[test]
fn rollback_requires_the_full_commit_id_even_without_signers() {
    let (machine, id) = two_runs();
    let folder = rig_native::records::StateFolder::of(machine.home());
    let entry = folder.path().join("runs").join(format!("{id}.json"));
    let mut run: Value = serde_json::from_slice(&fs::read(&entry).unwrap()).unwrap();
    let first = machine.git(&["rev-parse", "HEAD^"]);
    for name in ["HEAD", "main", "HEAD^", &first[..12]] {
        run["revision"] = Value::from(name);
        fs::write(&entry, run.to_string()).unwrap();
        refuses(&machine, &id, "full commit ID");
    }
}

#[test]
fn rollback_stops_when_the_journal_and_saved_plan_identify_different_runs() {
    let (machine, id) = two_runs();
    let folder = rig_native::records::StateFolder::of(machine.home());
    let entry = folder.path().join("runs").join(format!("{id}.json"));
    let runs = machine.runs();
    for field in ["revision", "compiled"] {
        let mut run = runs[1].clone();
        run[field] = runs[0][field].clone();
        fs::write(&entry, run.to_string()).unwrap();
        refuses(&machine, &id, "the saved plan disagrees");
    }
}

#[test]
fn rollback_stops_before_checkout_for_a_missing_commit_or_an_incompatible_target_pin() {
    let machine = Machine::new();
    let rig = machine.repo().join("rig.yaml");
    fs::write(&rig, "rig: \"99.0.0\"\n").unwrap();
    let first = machine.commit(r#"m.text("~/.greeting", "first");"#);
    machine.apply();
    fs::write(&rig, "").unwrap();
    machine.commit(r#"m.text("~/.greeting", "second");"#);
    machine.apply();
    let id = machine.runs()[1]["id"].as_str().unwrap().to_owned();
    let before = machine.shot();
    let scheduler = Scheduler::default();
    for args in [&["rollback", &id, "--dry-run"][..], &["rollback", &id]] {
        let (code, said) = machine.release("0.12.0", args, &scheduler);
        assert!(code == 3 && said.contains("99.0.0"), "{code}: {said}");
        assert_eq!(machine.shot(), before);
        assert!(!marker(&machine).exists());
    }
    assert!(scheduler.0.lock().unwrap().is_empty());

    let state = rig_native::records::StateFolder::of(machine.home());
    let entry = state.path().join("runs").join(format!("{id}.json"));
    let gone = "0123456789012345678901234567890123456789";
    let text = fs::read_to_string(&entry).unwrap();
    fs::write(&entry, text.replace(&first, gone)).unwrap();
    refuses(&machine, &id, &format!("commit {gone} is not in the repo"));
}

#[test]
fn self_upgrade_checks_the_repo_pin_before_contacting_mise_or_github() {
    let machine = Machine::new();
    let scheduler = Scheduler::default();
    let rig = machine.repo().join("rig.yaml");
    for (pin, args, wanted) in [
        ("0.12.0", &["pin", "0.12.0", "--json"][..], "0.12.1"),
        (">=0.12.0", &["pin", "--min", "0.12.0", "--json"], "0.11.1"),
    ] {
        let config = format!("rig: \"{pin}\"\n");
        fs::write(&rig, &config).unwrap();
        let (code, said) = machine.release("0.12.0", args, &scheduler);
        assert_eq!(code, 0, "{said}");
        let result = &serde_json::from_str::<Value>(&said).unwrap()["result"];
        assert_eq!(result["pin"], pin);
        assert_eq!(result["changed"], false);
        let upgrade = ["self-upgrade", wanted, "--json", "--dry-run"];
        for args in [&upgrade[..3], &upgrade] {
            let (code, said) = machine.release("0.11.0", args, &scheduler);
            assert_eq!(code, 3, "{said}");
            assert_eq!(serde_json::from_str::<Value>(&said).unwrap()["error_code"], "rig-version");
        }
        assert_eq!(fs::read_to_string(&rig).unwrap(), config);
        assert!(scheduler.0.lock().unwrap().is_empty());
    }
}

/// Going back to the branch is an apply, so the release that `rig.yaml` pins has to do it.
#[test]
fn resume_keeps_the_hold_on_a_release_that_the_branch_does_not_allow() {
    let machine = Machine::new();
    machine.commit(r#"m.text("~/.greeting", "first\n");"#);
    machine.apply();
    machine.commit(r#"m.text("~/.greeting", "second\n");"#);
    machine.apply();
    let id = machine.runs()[1]["id"].as_str().unwrap().to_owned();
    assert!(machine.rig(&["rollback", &id]).status.success());
    fs::write(machine.repo().join("rig.yaml"), "rig: \"99.0.0\"\n").unwrap();
    machine.git(&["commit", "-qam", "pin"]);

    for _ in 0..2 {
        let (code, said) = machine.release("0.12.0", &["resume"], &Scheduler::default());
        assert!(code == 3 && said.contains("99.0.0"), "{code}: {said}");
        assert_eq!(fs::read_to_string(machine.home().join(".greeting")).unwrap(), "first\n");
    }
    assert_eq!(machine.rig(&["apply"]).status.code(), Some(3), "the hold is still there");
    assert!(machine.rig(&["resume"]).status.success());
    assert_eq!(fs::read_to_string(machine.home().join(".greeting")).unwrap(), "second\n");
}

#[test]
fn resume_clears_the_hold_when_a_link_is_in_the_way() {
    let machine = Machine::new();
    fs::write(machine.repo().join("rc"), "first\n").unwrap();
    machine.commit(r#"m.link("~/.rc", "rc"); m.text("~/.greeting", "first\n");"#);
    machine.apply();
    fs::write(machine.repo().join("rc"), "second\n").unwrap();
    machine.commit(r#"m.link("~/.rc", "rc"); m.text("~/.greeting", "second\n");"#);
    machine.apply();

    let first = machine.runs()[1]["id"].as_str().unwrap().to_owned();
    let rolled_back = machine.rig(&["rollback", &first]);
    assert!(rolled_back.status.success(), "{rolled_back:?}");
    let link = machine.home().join(".rc");
    fs::remove_file(&link).unwrap();
    fs::write(&link, "owner\n").unwrap();

    let (code, answer) = machine.json(&["resume"]);
    assert_eq!((code, &answer["result"]["hold_cleared"]), (Some(0), &true.into()));
    assert!(
        !rig_native::records::StateFolder::of(machine.home()).path().join("rollback.json").exists()
    );
    assert_eq!(fs::read_to_string(link).unwrap(), "owner\n");
}

/// Sync and apply would wait for as long as one step fails, though everything else is back.
#[test]
fn a_step_that_fails_in_resume_does_not_keep_the_hold() {
    let machine = Machine::new();
    let calls = |text: &str| {
        let step = r#"m.step("tool", { check: exists("~/tool"), run: shell`test -e "$HOME/online" && : > "$HOME/tool"` });"#;
        format!(r#"m.text("~/.greeting", "{text}\n"); {step}"#)
    };
    fs::write(machine.home().join("online"), "").unwrap();
    machine.commit(&calls("first"));
    machine.apply();
    machine.commit(&calls("second"));
    machine.apply();
    let id = machine.runs()[1]["id"].as_str().unwrap().to_owned();
    assert!(machine.rig(&["rollback", &id]).status.success());
    fs::remove_file(machine.home().join("tool")).unwrap();
    fs::remove_file(machine.home().join("online")).unwrap();

    let (code, answer) = machine.json(&["resume"]);
    assert_eq!((code, &answer["result"]["hold_cleared"]), (Some(1), &true.into()), "{answer:#}");
    assert_eq!(fs::read_to_string(machine.home().join(".greeting")).unwrap(), "second\n");
    fs::write(machine.home().join("online"), "").unwrap();
    machine.apply();
    assert!(machine.home().join("tool").exists());
}

#[cfg(unix)]
#[test]
fn a_file_that_resume_cannot_write_keeps_the_hold() {
    use std::os::unix::fs::PermissionsExt;
    let machine = Machine::new();
    for text in ["first", "second"] {
        machine.commit(&format!(r#"m.text("~/folder/greeting", "{text}\n");"#));
        machine.apply();
    }
    let id = machine.runs()[1]["id"].as_str().unwrap().to_owned();
    assert!(machine.rig(&["rollback", &id]).status.success());
    let folder = machine.home().join("folder");
    let mode = |mode| fs::set_permissions(&folder, fs::Permissions::from_mode(mode)).unwrap();
    mode(0o500);
    if fs::write(folder.join("probe"), "").is_ok() {
        // root writes anywhere.
        return;
    }
    let (code, answer) = machine.json(&["resume"]);
    mode(0o700);
    assert_eq!((code, &answer["result"]["hold_cleared"]), (Some(3), &false.into()), "{answer:#}");
    assert_eq!(machine.rig(&["apply"]).status.code(), Some(3));
    assert!(machine.rig(&["resume"]).status.success());
    assert_eq!(fs::read_to_string(folder.join("greeting")).unwrap(), "second\n");
}

#[test]
fn a_sync_that_applied_no_plan_can_never_be_a_rollback_target() {
    let machine = Machine::new();
    fs::write(machine.repo().join("rig.yaml"), "upgrade:\n  managers: []\n").unwrap();
    machine.commit(r#"m.text("~/.greeting", "first");"#);
    machine.git(&["update-index", "--skip-worktree", "rig.ts"]);
    machine.declare(r#"m.text("~/.greeting", "a draft");"#);
    let sync = machine.rig(&["sync", "--scheduled", "--no-push"]);
    assert!(sync.status.success() && said(&sync).contains("held"), "{sync:?}");
    assert!(!machine.home().join(".greeting").exists());
    machine.git(&["update-index", "--no-skip-worktree", "rig.ts"]);
    machine.git(&["restore", "rig.ts"]);
    let run = machine.runs().remove(0);
    assert_eq!(run["is_exact"], false, "{run}");
    assert_eq!(run["ended"]["end"], "partial");
    assert!(run.get("compiled").is_none());
    let id = run["id"].as_str().unwrap();
    let folder = rig_native::records::StateFolder::of(machine.home());
    let path = folder.path().join("runs").join(format!("{id}.json"));
    for older in [false, true] {
        // The first journal implementation could mark a held-back sync as exact.
        if older {
            let mut entry = run.clone();
            entry["is_exact"] = Value::Bool(true);
            fs::write(&path, entry.to_string()).unwrap();
        }
        for args in [vec!["rollback", id, "--dry-run"], vec!["rollback", id]] {
            let refused = machine.rig(&args);
            assert_eq!(refused.status.code(), Some(3), "{refused:?}");
            assert!(said(&refused).contains("no saved plan"), "{refused:?}");
            assert!(!marker(&machine).exists());
            assert!(!machine.home().join(".greeting").exists());
        }
    }
}

/// Git calls the checkout clean in both cases.
#[test]
fn a_run_that_read_an_edit_git_does_not_show_is_not_exact() {
    let machine = Machine::new();
    fs::write(machine.repo().join(".gitignore"), ".rig/\nown.ts\n").unwrap();
    fs::write(machine.repo().join("own.ts"), "export const own = \"own\\n\";\n").unwrap();
    machine.commit(r#"m.text("~/.greeting", "first\n");"#);
    machine.apply();
    let rig = machine.repo().join("rig.ts");
    let committed = fs::read_to_string(&rig).unwrap();
    machine.git(&["update-index", "--skip-worktree", "rig.ts"]);
    fs::write(&rig, committed.replace("first", "a draft")).unwrap();
    machine.apply();
    fs::write(&rig, committed).unwrap();
    machine.git(&["update-index", "--no-skip-worktree", "rig.ts"]);

    let importing = fs::read_to_string(&rig).unwrap().replace("\"first\\n\"", "own");
    fs::write(&rig, format!("import {{ own }} from \"./own.ts\";\n{importing}")).unwrap();
    machine.git(&["commit", "-qam", "import"]);
    assert_eq!(machine.git(&["status", "--porcelain"]), "");
    machine.apply();
    assert_eq!(fs::read_to_string(machine.home().join(".greeting")).unwrap(), "own\n");
    let exact: Vec<_> = machine.runs().iter().map(|run| run["is_exact"].clone()).collect();
    assert_eq!(exact, [false, false, true]);
}

#[test]
fn rollback_applies_no_edit_that_git_keeps_across_the_checkout() {
    let machine = Machine::new();
    let shared = machine.repo().join("shared.ts");
    fs::write(&shared, "export const shared = 1;\n").unwrap();
    for text in ["first", "second"] {
        machine.declare(&format!(r#"m.text("~/.greeting", "{text}\n" + shared);"#));
        let rig = machine.repo().join("rig.ts");
        let text = fs::read_to_string(&rig).unwrap();
        fs::write(&rig, format!("import {{ shared }} from \"./shared.ts\";\n{text}")).unwrap();
        machine.git(&["add", "-A"]);
        machine.git(&["commit", "-qm", "change"]);
        machine.apply();
    }
    let id = machine.runs()[1]["id"].as_str().unwrap().to_owned();
    machine.git(&["update-index", "--skip-worktree", "shared.ts"]);
    fs::write(&shared, "export const shared = 2;\n").unwrap();
    let refused = machine.rig(&["rollback", &id]);
    let why = String::from_utf8(refused.stderr).unwrap();
    assert!(refused.status.code() == Some(3) && why.contains("shared.ts"), "{why}");
    assert_eq!(fs::read_to_string(machine.home().join(".greeting")).unwrap(), "second\n1");
    assert_eq!(machine.git(&["branch", "--show-current"]), "main");
    fs::write(&shared, "export const shared = 1;\n").unwrap();
    machine.git(&["update-index", "--no-skip-worktree", "shared.ts"]);
    machine.apply();
}

/// A machine that was rolled back from `second` to `first`.
fn rolled_back() -> Machine {
    let (machine, id) = two_runs();
    let done = machine.rig(&["rollback", &id]);
    assert!(done.status.success(), "{done:?}");
    machine
}

/// A machine with two applied revisions, and the run of the first.
fn two_runs() -> (Machine, String) {
    let machine = Machine::new();
    for text in ["first", "second"] {
        machine.commit(&format!(r#"m.text("~/.greeting", "{text}\n");"#));
        machine.apply();
    }
    let id = machine.runs()[1]["id"].as_str().unwrap().to_owned();
    (machine, id)
}

/// What status and the next sync go by. A rollback that refused leaves it, since a failed apply there makes
/// sync apply again.
#[cfg(unix)]
fn saved_state(machine: &Machine) -> Vec<u8> {
    let folder = rig_native::records::StateFolder::of(machine.home());
    fs::read(folder.path().join("state.json")).unwrap()
}

fn marker(machine: &Machine) -> PathBuf {
    rig_native::records::StateFolder::of(machine.home()).path().join("rollback.json")
}

fn said(output: &Output) -> String {
    String::from_utf8_lossy(&[&*output.stdout, &*output.stderr].concat()).into_owned()
}

/// A second Rust process stops at the marker of a real rollback and works again after `resume`.
#[test]
fn two_rust_processes_stop_at_a_real_hold_until_resume() {
    let (machine, id) = two_runs();
    fs::write(machine.repo().join("rig.yaml"), "upgrade:\n  managers: [mise]\n").unwrap();
    machine.git(&["commit", "-qam", "upgrade"]);
    let ran = machine.home().join("ran");
    #[cfg(unix)]
    {
        use std::os::unix::fs::PermissionsExt;
        let programs = machine.home().join(".local/bin");
        fs::create_dir_all(&programs).unwrap();
        for name in ["systemctl", "launchctl", "mise", "brew"] {
            let script = "#!/bin/sh\necho \"$0 $*\" >> \"$HOME/ran\"\n";
            fs::write(programs.join(name), script).unwrap();
            fs::set_permissions(programs.join(name), fs::Permissions::from_mode(0o755)).unwrap();
        }
        // The hook runs once on the target and once back on the branch, while rollback still holds its locks.
        std::os::unix::fs::symlink(env!("CARGO_BIN_EXE_aqt-rig"), machine.home().join("rust"))
            .unwrap();
        let hook = machine.repo().join(".git/hooks/post-checkout");
        fs::create_dir_all(hook.parent().unwrap()).unwrap();
        let script = r#"#!/bin/sh
set -eu
[ "$3" = 1 ] || exit 0
"$HOME/rust" --repo "$HOME/repo" sync --scheduled --no-push >> "$HOME/timed"
"$HOME/rust" --repo "$HOME/repo" sync --no-push >> "$HOME/timed"
"#;
        fs::write(&hook, script).unwrap();
        fs::set_permissions(&hook, fs::Permissions::from_mode(0o755)).unwrap();
    }
    let done = machine.rig(&["rollback", &id]);
    assert!(done.status.success(), "{done:?}");
    assert_eq!(machine.shot()[3], "first\n");
    #[cfg(unix)]
    {
        let timed = fs::read_to_string(machine.home().join("timed")).unwrap();
        assert_eq!(timed.matches("another aqt-rig run is in progress").count(), 4, "{timed}");
    }
    let before = (machine.shot(), fs::read(marker(&machine)).unwrap());
    let commands: [&[&str]; 12] = [
        &["skill", "install", "--local"],
        &["skill", "install", "--global"],
        &["new", "another", "--yes", "--skill", "global"],
        &["pin", "0.12.0"],
        &["sync"],
        &["sync", "--scheduled"],
        &["sync", "--dry-run"],
        &["apply"],
        &["init"],
        &["timer", "on"],
        &["upgrade"],
        &["env", "add", "NAME"],
    ];
    for args in commands {
        let output = machine.rig(args);
        let said = said(&output);
        assert_eq!(output.status.code(), Some(3), "Rust {args:?}: {said}");
        assert!(said.contains("aqt-rig resume"), "Rust {args:?}: {said}");
    }
    let status = said(&machine.rig(&["status"]));
    assert!(status.contains("aqt-rig resume follows main again"), "{status}");
    assert_eq!((machine.shot(), fs::read(marker(&machine)).unwrap()), before);
    let ran = fs::read_to_string(&ran).unwrap_or_default();
    let changes = ran.lines().filter(|line| !line.contains("is-active") && !line.contains("print"));
    assert_eq!(changes.collect::<Vec<_>>(), [""; 0], "status only asks");

    fs::write(machine.repo().join("rig.yaml"), "upgrade:\n  managers: []\n").unwrap();
    let done = machine.rig(&["upgrade"]);
    assert_eq!(done.status.code(), Some(3), "{done:?}");
    assert!(said(&done).contains("aqt-rig resume"), "{done:?}");
    machine.git(&["restore", "rig.yaml"]);
    let resumed = machine.rig(&["resume"]);
    assert!(resumed.status.success(), "{resumed:?}");
    assert_eq!(machine.shot()[3], "second\n");
}

#[test]
fn rollback_stops_while_another_writer_is_at_work() {
    let (machine, id) = two_runs();
    let state = rig_native::records::StateFolder::of(machine.home());
    for lock in ["upgrade.lock", "extensions.lock", "skills.lock", "timer.lock", "report.lock"] {
        let _held = rig_native::lock::Lock::take(&state.path().join(lock)).unwrap();
        let refused = machine.rig(&["rollback", &id]);
        assert_eq!(refused.status.code(), Some(1), "{lock}: {refused:?}");
        assert!(said(&refused).contains("still at work"), "{lock}: {refused:?}");
        assert!(!marker(&machine).exists(), "{lock}");
        assert_eq!(machine.shot()[3], "second\n", "{lock}");
    }
    assert!(machine.rig(&["rollback", &id]).status.success());
}

#[test]
fn global_writers_leave_an_install_in_progress_alone() {
    let machine = Machine::new();
    machine.commit(r#"m.text("~/.greeting", "hello");"#);
    let state = rig_native::records::StateFolder::of(machine.home());
    let _held = rig_native::lock::Lock::take(&state.path().join("skills.lock")).unwrap();
    for args in [
        &["skill", "install", "--global"][..],
        &["new", "another", "--yes", "--skill", "global"],
        &["apply"],
    ] {
        let (exit, result) = machine.json(args);
        assert_eq!(exit, Some(1), "{args:?}: {result}");
        assert_eq!(result["error_code"], "lock-held", "{args:?}: {result}");
    }
    for path in ["another", ".greeting", ".agents/skills/aqt-rig", ".claude/skills/aqt-rig"] {
        assert!(!machine.home().join(path).exists(), "{path}");
    }
    let runs = machine.runs();
    let ended = &runs[0]["ended"];
    assert_eq!(ended["end"], "failed");
    let apply = &machine.json(&["status"]).1["apply"];
    assert_eq!(apply["state"], "error", "{apply}");
    assert_eq!(ended["at"], apply["at"]);
    assert!(!serde_json::from_value::<rig_state::Moment>(ended["at"].clone()).unwrap().is_never());
    assert!(apply["error"].as_str().unwrap().contains("another aqt-rig run is in progress"));
}

/// Such a marker says that there was a rollback and no more, so nothing runs and `resume` says what a
/// person has to do.
#[test]
fn a_marker_nobody_can_read_holds_until_a_person_looks() {
    let machine = rolled_back();
    let path = marker(&machine);
    let holds = |what: &str, advice: &str| {
        for args in [&["sync"][..], &["apply"], &["timer", "on"], &["resume"]] {
            let output = machine.rig(args);
            assert_eq!(output.status.code(), Some(3), "{what}: {args:?}: {output:?}");
        }
        let resume = said(&machine.rig(&["resume"]));
        assert!(resume.contains(advice), "{what}: {resume}");
        let status = machine.rig(&["status"]);
        assert!(status.status.success(), "{what}: {status:?}");
        assert!(said(&status).contains("so sync and apply wait"), "{what}: {status:?}");
        assert!(path.symlink_metadata().is_ok(), "{what}: the marker is gone");
    };
    let by_hand = "remove that file and run aqt-rig apply";
    for (what, content) in [("empty", ""), ("cut off", "{\"version\":1,\"re"), ("bare", "{}")] {
        fs::write(&path, content).unwrap();
        holds(what, by_hand);
    }
    fs::write(&path, r#"{"version":2,"held":true}"#).unwrap();
    holds("later", "run aqt-rig resume with that release");
    #[cfg(unix)]
    {
        fs::remove_file(&path).unwrap();
        std::os::unix::fs::symlink("gone", &path).unwrap();
        holds("dangling", by_hand);
    }
    fs::remove_file(&path).unwrap();
    machine.apply();
    assert_eq!(machine.shot()[3], "second\n");
}

/// The scheduler of a test, which says yes to all and is asked for the version of an older job.
#[derive(Clone, Default)]
struct Scheduler(Arc<Mutex<Vec<String>>>);

impl rig_system::Programs for Scheduler {
    fn find(&self, _: &str) -> Option<PathBuf> {
        None
    }

    fn run(&self, call: &rig_system::Call<'_>) -> Result<Vec<u8>, rig_system::CallError> {
        self.0.lock().unwrap().push(call.to_string());
        let asks_version = call.args.iter().any(|arg| arg == "--version");
        Ok(if asks_version { "aqt-rig version 0.12.0 (commit abc)\n".into() } else { Vec::new() })
    }
}

/// A `self-upgrade` during the hold leaves the job, so the `resume` that ends it moves the job.
#[cfg(target_os = "linux")]
#[test]
fn resume_moves_a_job_of_an_older_release_once_the_hold_is_gone() {
    let (machine, id) = two_runs();
    let scheduler = Scheduler::default();
    let ran = &scheduler.0;
    let run = |version: &str, args: &[&str]| machine.release(version, args, &scheduler);
    let job = || {
        let units = machine.home().join(".config/systemd/user");
        fs::read_to_string(units.join("aqt-rig-sync.service")).unwrap()
    };
    assert_eq!(run("0.11.0", &["timer", "on"]).0, 0);
    let old = job();
    assert!(old.contains("/0.11.0"), "{old}");
    let before = machine.shot();
    ran.lock().unwrap().clear();
    for args in [&["rollback", &id, "--dry-run"][..], &["rollback", &id]] {
        let (code, said) = run("0.12.0", args);
        assert_eq!(code, 3, "{said}");
        assert!(said.contains("old-writer") && said.contains("timer off"), "{said}");
        assert_eq!(machine.shot(), before);
        assert!(!marker(&machine).exists());
        assert_eq!(job(), old);
    }
    assert!(ran.lock().unwrap().is_empty(), "started an unknown binary");
    assert_eq!(run("0.12.0", &["timer", "on"]).0, 0);
    let old = job();
    assert_eq!(run("0.12.0", &["rollback", &id]).0, 0);
    ran.lock().unwrap().clear();
    for args in [&["timer", "on"][..], &["sync"], &["apply"]] {
        assert_eq!(run("0.12.0", args).0, 3, "{args:?}");
    }
    assert_eq!((job(), ran.lock().unwrap().len()), (old, 0));
    let (code, said) = run("0.13.0", &["resume"]);
    assert_eq!(code, 0, "{said}");
    assert!(said.contains("moved aqt-rig-sync from release 0.12.0 to 0.13.0"), "{said}");
    assert!(job().contains("/0.13.0"), "{}", job());
}

/// What a dry run and a real rollback to a run answer when both refuse, with nothing changed.
fn refuses(machine: &Machine, id: &str, why: &str) {
    let before = machine.shot();
    for args in [&["rollback", id, "--dry-run"][..], &["rollback", id]] {
        let output = machine.rig(args);
        let said = said(&output);
        assert_eq!(output.status.code(), Some(3), "{args:?}: {said}");
        assert!(said.contains(why), "{args:?}: {said}");
        assert_eq!(said.contains("dry run"), args.contains(&"--dry-run"), "{args:?}: {said}");
        assert!(!marker(machine).exists(), "{args:?}");
        assert_eq!(machine.shot(), before, "{args:?}");
    }
}

/// An Argus worker takes its policy as soon as the file changes, so an earlier revision could let a job
/// run again that was revoked since.
#[test]
fn a_rollback_brings_no_other_worker_policy_back() {
    const GREETING: &str = r#"m.text("~/.greeting", "hello\n");"#;
    for name in ["worker.json", "rig-worker.json"] {
        let with = |jobs: &str| {
            format!(r#"{GREETING} m.json("~/.config/argus/{name}", {{ jobs: {jobs} }});"#)
        };
        let machine = Machine::new();
        let policies =
            [&with("{ test: 1, deploy: 1 }"), GREETING, &with("{ test: 1 }"), &with("{ test: 1 }")];
        for (n, calls) in policies.into_iter().enumerate() {
            machine.commit(&format!(r#"{calls} m.text("~/.n", "{n}");"#));
            machine.apply();
        }
        let ids: Vec<_> =
            machine.runs().iter().rev().map(|run| run["id"].as_str().unwrap().to_owned()).collect();
        let policy =
            || fs::read_to_string(machine.home().join(".config/argus").join(name)).unwrap();
        let current = policy();
        let why = "another Argus worker policy";
        // One with more jobs, and one without a policy.
        refuses(&machine, &ids[0], why);
        refuses(&machine, &ids[1], why);
        assert_eq!(policy(), current);

        // The same policy goes back with the rest, unless the current config cannot say what it is.
        assert!(machine.rig(&["rollback", &ids[2]]).status.success());
        assert_eq!(policy(), current);
        assert!(machine.rig(&["resume"]).status.success());
        machine.commit("this is no TypeScript");
        let unread = "the current config cannot be read to compare it";
        refuses(&machine, &ids[2], unread);
        // The policy on disk is enough, whatever that revision has.
        refuses(&machine, &ids[1], unread);
        fs::remove_file(machine.home().join(".config/argus").join(name)).unwrap();
        refuses(&machine, &ids[2], unread);
        let (code, went) = machine.json(&["rollback", &ids[1]]);
        assert_eq!(code, Some(0), "{went}");
        assert!(went["result"]["unread"].is_string(), "{went}");
        assert!(went["lines"].as_array().unwrap().iter().any(|line| {
            line["text"].as_str().is_some_and(|text| text.contains("current config cannot be read"))
        }));
    }
}

#[cfg(unix)]
#[test]
fn a_rollback_cannot_assume_a_worker_policy_is_absent_when_its_folder_is_unreadable() {
    let machine = Machine::new();
    machine.commit(r#"m.text("~/.greeting", "hello\n");"#);
    machine.apply();
    let id = machine.runs()[0]["id"].as_str().unwrap().to_owned();
    machine.commit("this is no TypeScript");
    let config = machine.home().join(".config");
    fs::create_dir_all(&config).unwrap();
    std::os::unix::fs::symlink("argus", config.join("argus")).unwrap();
    refuses(&machine, &id, "the current config cannot be read to compare it");
}

/// A link shows the earlier revision while the rollback applies it, which is long enough for a worker.
#[test]
fn a_rollback_shows_no_worker_an_earlier_policy_through_a_link() {
    let machine = Machine::new();
    fs::create_dir(machine.repo().join("argus")).unwrap();
    for jobs in ["1", "2"] {
        fs::write(machine.repo().join("argus/worker.json"), jobs).unwrap();
        machine.commit(r#"m.text("~/.greeting", "hello\n"); m.link("~/.config/argus", "argus");"#);
        machine.apply();
    }
    let id = machine.runs()[1]["id"].as_str().unwrap().to_owned();
    refuses(&machine, &id, "another Argus worker policy");
}

/// With `signers`, a rollback goes only to a commit of this history that a trusted key signed itself.
#[test]
fn a_rollback_on_a_machine_with_signers_needs_a_trusted_signature_of_the_target() {
    let machine = Machine::new();
    let at = |name: &str| machine.home().join(name);
    for key in ["key", "other"] {
        let args = ["-q", "-t", "ed25519", "-C", "test", "-N", "", "-f"];
        let made = Command::new("ssh-keygen").args(args).arg(at(key)).status().unwrap();
        assert!(made.success());
    }
    let allow = |key: &str| {
        let public = fs::read_to_string(at(&format!("{key}.pub"))).unwrap();
        fs::write(at("signers"), format!("sample@example.org {public}")).unwrap();
    };
    allow("key");
    fs::create_dir_all(at(".config/aqt-rig")).unwrap();
    fs::write(at(".config/aqt-rig/machine.yaml"), "signers: ~/signers\n").unwrap();
    // Settings of the repo win over those of whoever runs this.
    machine.git(&["config", "gpg.format", "ssh"]);
    machine.git(&["config", "gpg.ssh.program", "ssh-keygen"]);
    let commit = |key: Option<&str>| {
        machine.git(&["add", "-A"]);
        let key = key.map(|key| format!("-S{}", at(key).display()));
        let args = ["commit", "-qm", "change"].into_iter().chain(key.as_deref());
        machine.git(&args.collect::<Vec<_>>());
        machine.apply();
        machine.runs()[0]["id"].as_str().unwrap().to_owned()
    };
    let greet = |text: &str| machine.declare(&format!(r#"m.text("~/.greeting", "{text}\n");"#));
    greet("signed");
    let signed = commit(Some("key"));
    greet("unsigned");
    let unsigned = commit(None);
    // Sync takes a skill in without a signature. A rollback has no such exception.
    fs::create_dir_all(machine.repo().join("skills/one")).unwrap();
    fs::write(machine.repo().join("skills/one/SKILL.md"), "one\n").unwrap();
    let skill = commit(None);
    greet("other");
    let other = commit(Some("other"));
    greet("last");
    let last = commit(Some("key"));

    let no_signature = "itself has no valid SSH signature";
    for id in [&unsigned, &skill, &other] {
        refuses(&machine, id, no_signature);
    }
    assert!(machine.rig(&["rollback", &last, "--dry-run"]).status.success(), "HEAD itself");
    for args in [&["rollback", &signed, "--dry-run"][..], &["rollback", &signed]] {
        let done = machine.rig(args);
        assert!(done.status.success(), "{args:?}: {done:?}");
    }
    assert_eq!(machine.shot()[3], "signed\n");
    assert!(machine.rig(&["resume"]).status.success());

    // The file of today decides, not the one of that run.
    allow("other");
    refuses(&machine, &signed, no_signature);
    assert!(machine.rig(&["rollback", &other, "--dry-run"]).status.success());
    fs::remove_file(at("signers")).unwrap();
    refuses(&machine, &signed, "signers file machine.yaml names cannot be read");
    allow("key");

    // Git shows the signed commit under the id of the unsigned one, and the other way round.
    let revision = |id: &str| {
        let runs = machine.runs();
        let run = runs.iter().find(|run| run["id"] == id).unwrap();
        run["revision"].as_str().unwrap().to_owned()
    };
    let replaced = "makes git show other commits";
    machine.git(&["replace", &revision(&unsigned), &revision(&signed)]);
    refuses(&machine, &unsigned, replaced);
    // A variable that hides the replacement from git reaches no git that aqt-rig starts.
    let with = |id: &str, name: &str, value: &Path| {
        let output = machine.start(&["rollback", id, "--dry-run"]).env(name, value).output();
        let output = output.unwrap();
        assert_eq!(output.status.code(), Some(3), "{output:?}");
        said(&output)
    };
    let hidden = with(&unsigned, "GIT_REPLACE_REF_BASE", Path::new("refs/none"));
    assert!(hidden.contains(replaced), "{hidden}");
    machine.git(&["replace", "-d", &revision(&unsigned)]);
    machine.git(&["replace", &revision(&signed), &revision(&unsigned)]);
    refuses(&machine, &signed, replaced);
    machine.git(&["replace", "-d", &revision(&signed)]);

    // The same key signs another history, which the checkout is on now.
    machine.git(&["checkout", "-q", "--orphan", "unrelated"]);
    greet("unrelated");
    machine.git(&["add", "-A"]);
    machine.git(&["commit", &format!("-S{}", at("key").display()), "-qm", "unrelated"]);
    machine.git(&["branch", "-M", "main"]);
    machine.apply();
    let elsewhere = "is not in the history of the current commit";
    refuses(&machine, &signed, elsewhere);
    let head = machine.git(&["rev-parse", "HEAD"]);
    fs::write(at("grafts"), format!("{head} {}\n", revision(&signed))).unwrap();
    let grafted = with(&signed, "GIT_GRAFT_FILE", &at("grafts"));
    assert!(grafted.contains(elsewhere), "{grafted}");
    let grafts = machine.repo().join(".git/info/grafts");
    fs::create_dir_all(grafts.parent().unwrap()).unwrap();
    fs::copy(at("grafts"), &grafts).unwrap();
    refuses(&machine, &signed, replaced);
}

const MANAGED_POLICY: &str = "~/.config/argus/rig-worker.json";
const DEPLOYS: &str = r#"{"deploy":true}"#;
const NO_JOBS: &str = r#"{"deploy":false}"#;

/// A call that writes a policy whole, as the Argus module does, or by its keys, as older copies of it do.
fn policy_call(target: &str, policy: &str) -> String {
    if target == MANAGED_POLICY {
        format!("m.text(\"{target}\", {policy:?});")
    } else {
        format!("m.json(\"{target}\", {policy});")
    }
}

/// Applies each of these policies in a commit of its own, and gives the runs in that order.
fn applied_policies(machine: &Machine, target: &str, policies: &[Option<&str>]) -> Vec<String> {
    for (n, policy) in policies.iter().enumerate() {
        let call = policy.map(|policy| policy_call(target, policy)).unwrap_or_default();
        machine.commit(&format!(r#"m.text("~/.greeting", "{n}\n"); {call}"#));
        machine.apply();
    }
    let runs = machine.runs();
    runs.iter().rev().map(|run| run["id"].as_str().unwrap().to_owned()).collect()
}

/// The policy on disk is the one that counts. A checkout that allows a withdrawn job again, without an
/// apply since, says the same as the earlier revision.
#[test]
fn a_rollback_brings_no_job_back_that_the_last_apply_withdrew() {
    for target in ["~/.config/argus/worker.json", MANAGED_POLICY] {
        let machine = Machine::new();
        let path = machine.home().join(target.trim_start_matches("~/"));
        let ids = applied_policies(&machine, target, &[Some(DEPLOYS), Some(NO_JOBS)]);
        // The mark of a managed worker. No rollback touches it, and it allows no other policy.
        let activation = path.with_extension("json.activation");
        fs::write(&activation, "active").unwrap();
        let policy = fs::read(&path).unwrap();
        let again = policy_call(target, DEPLOYS);
        machine.commit(&format!(r#"m.text("~/.greeting", "again\n"); {again}"#));
        refuses(&machine, &ids[0], &format!("change the Argus worker policy in {target}"));
        assert_eq!(fs::read(&path).unwrap(), policy);
        assert_eq!(fs::read_to_string(&activation).unwrap(), "active");
    }
}

/// Someone removed the file to stop the worker.
#[test]
fn a_rollback_writes_no_worker_policy_that_is_gone() {
    // Some file systems see one file in the last two.
    for (target, policy) in [
        ("~/.config/argus/worker.json", "~/.config/argus/worker.json"),
        (MANAGED_POLICY, MANAGED_POLICY),
        ("~/.config/argus/RIG-WORKER.JSON", MANAGED_POLICY),
        ("~/.Config/Argus/rig-worker.json", MANAGED_POLICY),
    ] {
        let machine = Machine::new();
        let path = machine.home().join(target.trim_start_matches("~/"));
        let ids = applied_policies(&machine, target, &[Some(DEPLOYS), Some(DEPLOYS)]);
        fs::remove_file(&path).unwrap();
        refuses(&machine, &ids[0], &format!("change the Argus worker policy in {policy}"));
        assert!(!path.exists());
        fs::remove_dir(path.parent().unwrap()).unwrap();
        refuses(&machine, &ids[0], &format!("change the Argus worker policy in {policy}"));
    }
}

/// Neither revision declares the policy, but aqt-rig still owns the file and would give back what the
/// owner had there before.
#[test]
fn a_rollback_gives_no_earlier_worker_policy_back() {
    for target in ["~/.config/argus/worker.json", MANAGED_POLICY] {
        let machine = Machine::new();
        let path = machine.home().join(target.trim_start_matches("~/"));
        fs::create_dir_all(path.parent().unwrap()).unwrap();
        fs::write(&path, DEPLOYS).unwrap();
        machine.commit(r#"m.text("~/.greeting", "first\n");"#);
        machine.apply();
        let call = policy_call(target, NO_JOBS);
        machine.commit(&format!(r#"m.text("~/.greeting", "second\n"); {call}"#));
        assert!(machine.rig(&["apply", "--overwrite", target]).status.success());
        let policy = fs::read(&path).unwrap();
        assert!(String::from_utf8_lossy(&policy).contains("false"));
        machine.commit(r#"m.text("~/.greeting", "third\n");"#);
        let id = machine.runs()[1]["id"].as_str().unwrap().to_owned();
        if target == MANAGED_POLICY {
            refuses(&machine, &id, &format!("change the Argus worker policy in {target}"));
        } else {
            // A key keeps its value when its line goes, so there is nothing to give back.
            assert!(machine.rig(&["rollback", &id]).status.success());
        }
        assert_eq!(fs::read(&path).unwrap(), policy);
    }
}

/// What no rollback would write is no reason to refuse one.
#[test]
fn a_rollback_beside_a_worker_policy_that_stays_works() {
    let machine = Machine::new();
    let path = machine.home().join(MANAGED_POLICY.trim_start_matches("~/"));
    let ids = applied_policies(&machine, MANAGED_POLICY, &[Some(DEPLOYS), Some(DEPLOYS)]);
    // An apply keeps an edit of a whole file while the config stays as it was, and so does a rollback.
    for policy in [DEPLOYS, NO_JOBS] {
        fs::write(&path, policy).unwrap();
        let done = machine.rig(&["rollback", &ids[0]]);
        assert!(done.status.success(), "{done:?}");
        assert_eq!(machine.shot()[3], "0\n");
        assert_eq!(fs::read_to_string(&path).unwrap(), policy);
        assert!(machine.rig(&["resume"]).status.success());
    }
    // A policy of the owner, for a worker that aqt-rig knows nothing of.
    let machine = Machine::new();
    let ids = applied_policies(&machine, MANAGED_POLICY, &[None, None]);
    let path = machine.home().join(".config/argus/worker.json");
    fs::create_dir_all(path.parent().unwrap()).unwrap();
    fs::write(&path, DEPLOYS).unwrap();
    assert!(machine.rig(&["rollback", &ids[0]]).status.success());
    assert_eq!(fs::read_to_string(&path).unwrap(), DEPLOYS);
}

/// The worker reads a policy through the links of the owner and of the profile.
#[cfg(unix)]
#[test]
fn a_rollback_changes_no_worker_policy_behind_a_link() {
    let machine = Machine::new();
    let elsewhere = machine.home().join("elsewhere");
    fs::create_dir_all(machine.home().join(".config")).unwrap();
    std::os::unix::fs::symlink(&elsewhere, machine.home().join(".config/argus")).unwrap();
    let ids =
        applied_policies(&machine, "~/elsewhere/rig-worker.json", &[Some(DEPLOYS), Some(NO_JOBS)]);
    refuses(&machine, &ids[0], &format!("change the Argus worker policy in {MANAGED_POLICY}"));

    for folder in [".config/argus", ".config/ARGUS"] {
        let machine = Machine::new();
        fs::create_dir(machine.repo().join("argus")).unwrap();
        fs::write(machine.repo().join("argus/worker.json"), DEPLOYS).unwrap();
        for n in 0..2 {
            let calls = format!(r#"m.link("~/{folder}", "argus");"#);
            machine.commit(&format!(r#"m.text("~/.greeting", "{n}\n"); {calls}"#));
            machine.apply();
        }
        let id = machine.runs()[1]["id"].as_str().unwrap().to_owned();
        let link = machine.home().join(folder);
        fs::remove_file(&link).unwrap();
        refuses(&machine, &id, "change the Argus worker policy in ~/.config/argus/worker.json");
        assert!(link.symlink_metadata().is_err());
        machine.apply();
        assert!(machine.rig(&["rollback", &id]).status.success());
        assert_eq!(fs::read_to_string(link.join("worker.json")).unwrap(), DEPLOYS);
    }
}

#[cfg(unix)]
const SKILLS: &str = r#"m.skills("~/.agents/skills", "skills");"#;

/// A machine whose worker reads its policy in the skill argus, with the skill other beside it in the repo.
#[cfg(unix)]
fn with_policy_in_a_skill() -> Machine {
    let machine = Machine::new();
    for skill in ["argus", "other"] {
        let folder = machine.repo().join("skills").join(skill);
        fs::create_dir_all(&folder).unwrap();
        fs::write(folder.join("SKILL.md"), format!("{skill}\n")).unwrap();
    }
    fs::write(machine.repo().join("skills/argus/worker.json"), DEPLOYS).unwrap();
    let config = machine.home().join(".config");
    fs::create_dir_all(&config).unwrap();
    fs::create_dir_all(machine.home().join(".agents/skills")).unwrap();
    std::os::unix::fs::symlink("../.agents/skills/argus", config.join("argus")).unwrap();
    machine
}

/// Applies each of these calls in a commit of its own, and gives the first run.
#[cfg(unix)]
fn first_of(machine: &Machine, calls: &[&str]) -> String {
    for (n, call) in calls.iter().enumerate() {
        machine.commit(&format!(r#"m.text("~/.greeting", "{n}\n"); {call}"#));
        machine.apply();
    }
    machine.runs().last().unwrap()["id"].as_str().unwrap().to_owned()
}

/// The checkout can declare what the earlier revision does, while the last apply did otherwise.
#[cfg(unix)]
#[test]
fn a_rollback_links_and_unlinks_no_skill_that_holds_a_worker_policy() {
    let why = "change the Argus worker policy in ~/.config/argus/worker.json";
    for (earlier, applied) in [(SKILLS, ""), ("", SKILLS)] {
        let machine = with_policy_in_a_skill();
        let policy = machine.home().join(".config/argus/worker.json");
        let id = first_of(&machine, &[earlier, applied]);
        assert_eq!(policy.exists(), !applied.is_empty());
        machine.commit(&format!(r#"m.text("~/.greeting", "unapplied\n"); {earlier}"#));
        refuses(&machine, &id, why);
        assert_eq!(policy.exists(), !applied.is_empty());
    }

    // The owner removed the link of the skill to stop the worker.
    let machine = with_policy_in_a_skill();
    let id = first_of(&machine, &[SKILLS, SKILLS]);
    let link = machine.home().join(".agents/skills/argus");
    fs::remove_file(&link).unwrap();
    refuses(&machine, &id, why);
    assert!(link.symlink_metadata().is_err());
}

/// The owner removes the link while git moves the checkout, after everything was looked at once.
#[cfg(unix)]
#[test]
fn a_rollback_looks_at_the_skill_of_a_worker_policy_again_before_its_first_change() {
    use std::os::unix::fs::PermissionsExt;
    let machine = with_policy_in_a_skill();
    let id = first_of(&machine, &[SKILLS, SKILLS]);
    let link = machine.home().join(".agents/skills/argus");
    let hook = machine.repo().join(".git/hooks/post-checkout");
    fs::create_dir_all(hook.parent().unwrap()).unwrap();
    fs::write(&hook, "#!/bin/sh\nrm -f \"$HOME/.agents/skills/argus\"\n").unwrap();
    fs::set_permissions(&hook, fs::Permissions::from_mode(0o755)).unwrap();
    let (before, state) = (machine.shot(), saved_state(&machine));
    let refused = machine.rig(&["rollback", &id]);
    let why = said(&refused);
    assert_eq!(refused.status.code(), Some(3), "{why}");
    assert!(why.contains("change the Argus worker policy in"), "{why}");
    assert!(link.symlink_metadata().is_err());
    assert_eq!((machine.shot(), marker(&machine).exists()), (before, false));
    assert!(saved_state(&machine) == state, "the refused run was saved as the last apply");
    assert_eq!(machine.runs()[0]["ended"]["end"], "failed");
}

/// A skill beside the one with the policy goes and comes, and the one with the policy stays.
#[cfg(unix)]
#[test]
fn a_rollback_links_and_unlinks_the_skills_beside_a_worker_policy() {
    let only = |skill: &str| {
        format!(r#"m.skills("~/.agents/skills", "skills", {{ only: ["{skill}"] }});"#)
    };
    let cases = [
        (SKILLS.into(), only("argus"), true),
        (only("argus"), SKILLS.into(), true),
        // The owner has the policy in a folder of their own.
        (only("other"), String::new(), false),
        (String::new(), only("other"), false),
    ];
    for (earlier, applied, is_linked) in &cases {
        let machine = with_policy_in_a_skill();
        let skills = machine.home().join(".agents/skills");
        if !is_linked {
            fs::create_dir(skills.join("argus")).unwrap();
            fs::write(skills.join("argus/worker.json"), NO_JOBS).unwrap();
        }
        let id = first_of(&machine, &[earlier, applied]);
        let policy = || fs::read_to_string(machine.home().join(".config/argus/worker.json"));
        let (before, has_other) = (policy().unwrap(), skills.join("other").exists());
        for args in [&["rollback", &id, "--dry-run"][..], &["rollback", &id]] {
            assert_eq!(skills.join("other").exists(), has_other);
            let done = machine.rig(args);
            assert!(done.status.success(), "{earlier} after {applied}: {}", said(&done));
        }
        assert_eq!(skills.join("other").exists(), !has_other, "{earlier} after {applied}");
        assert_eq!(policy().unwrap(), before);
        assert!(machine.rig(&["resume"]).status.success());
        assert_eq!(skills.join("other").exists(), has_other);
    }
}

/// Git alone changes what such a link shows, before anything is applied.
#[cfg(unix)]
#[test]
fn a_rollback_checks_out_no_worker_policy_that_the_owner_linked() {
    // The policy of each revision, where the second is the one that counts.
    for policies in [[Some(DEPLOYS), Some(NO_JOBS)], [Some(DEPLOYS), None], [None, Some(NO_JOBS)]] {
        for link in ["argus", "argus/worker.json"] {
            let machine = Machine::new();
            let source = machine.repo().join("argus/worker.json");
            fs::create_dir(machine.repo().join("argus")).unwrap();
            fs::write(machine.repo().join("argus/note"), "").unwrap();
            let place = machine.home().join(".config").join(link);
            fs::create_dir_all(place.parent().unwrap()).unwrap();
            std::os::unix::fs::symlink(machine.repo().join(link), &place).unwrap();
            for (n, policy) in policies.iter().enumerate() {
                let _ = fs::remove_file(&source);
                if let Some(policy) = policy {
                    fs::write(&source, policy).unwrap();
                }
                machine.commit(&format!(r#"m.text("~/.greeting", "{n}\n");"#));
                machine.apply();
            }
            machine.commit(r#"m.text("~/.greeting", "last\n");"#);
            machine.apply();
            let ids: Vec<_> = machine.runs().iter().map(|run| run["id"].clone()).collect();
            // Git adds a line here for every checkout.
            let head = machine.repo().join(".git/logs/HEAD");
            let moves = fs::read(&head).unwrap();
            refuses(&machine, ids[2].as_str().unwrap(), "reads its policy from this checkout");
            assert_eq!(fs::read(&head).unwrap(), moves, "the checkout moved");
            let done = machine.rig(&["rollback", ids[1].as_str().unwrap()]);
            assert!(done.status.success(), "the same policy: {done:?}");
        }
    }
}

/// The dry run knows the values of this checkout. The run knows those of the revision it goes to, and stops
/// before its first change.
#[cfg(unix)]
#[test]
fn a_rollback_whose_values_give_another_worker_policy_changes_nothing() {
    use std::os::unix::fs::PermissionsExt;
    let machine = Machine::new();
    let varlock = machine.home().join("programs/varlock");
    fs::create_dir_all(varlock.parent().unwrap()).unwrap();
    for name in ["systemctl", "launchctl", "mise", "brew"] {
        let fake = varlock.with_file_name(name);
        fs::write(&fake, "#!/bin/sh\nexit 3\n").unwrap();
        fs::set_permissions(&fake, fs::Permissions::from_mode(0o755)).unwrap();
    }
    fs::write(machine.repo().join("rig.yaml"), "upgrade:\n  managers: []\n").unwrap();
    let path = std::env::var_os("PATH").unwrap();
    let path = [varlock.parent().unwrap().into()].into_iter().chain(std::env::split_paths(&path));
    let path = std::env::join_paths(path).unwrap();
    let rig = |args: &[&str]| machine.start(args).env("PATH", &path).output().unwrap();
    let script = r#"#!/bin/sh
[ "$1" = --version ] && echo 1.25.0 && exit
echo "$1" >> "$HOME/asked"
jobs=$(cat "$HOME/repo/jobs")
echo "{\"config\":{\"JOBS\":{\"value\":\"$jobs\",\"isSensitive\":false}}}"
"#;
    fs::write(&varlock, script).unwrap();
    fs::set_permissions(&varlock, fs::Permissions::from_mode(0o755)).unwrap();
    fs::write(machine.repo().join(".env.schema"), "# @defaultSensitive=false\n# ---\nJOBS=\n")
        .unwrap();
    let calls = |greeting: &str, policy: &str| {
        format!(r#"m.text("~/.greeting", "{greeting}\n"); m.text("{MANAGED_POLICY}", {policy});"#)
    };
    let policy = machine.home().join(MANAGED_POLICY.trim_start_matches("~/"));
    let step =
        r#"m.step("tool", { check: exists("~/tool"), run: shell`echo ran > "$HOME/tool"` });"#;
    for jobs in ["deploy", "none"] {
        fs::write(machine.repo().join("jobs"), jobs).unwrap();
        machine.commit(&format!("{} {step}", calls(jobs, "env.JOBS")));
        let applied = rig(&["apply"]);
        assert!(applied.status.success(), "{}", said(&applied));
    }
    let tool = machine.home().join("tool");
    fs::remove_file(&tool).unwrap();
    assert_eq!(fs::read_to_string(&policy).unwrap(), "none");
    let id = machine.runs()[1]["id"].as_str().unwrap().to_owned();
    assert!(rig(&["rollback", &id, "--dry-run"]).status.success());
    let (before, state) = (machine.shot(), saved_state(&machine));
    let refused = rig(&["rollback", &id]);
    let why = said(&refused);
    assert_eq!(refused.status.code(), Some(3), "{why}");
    assert!(why.contains(&format!("change the Argus worker policy in {MANAGED_POLICY}")), "{why}");
    assert_eq!((machine.shot(), marker(&machine).exists()), (before, false));
    assert_eq!(fs::read_to_string(&policy).unwrap(), "none");
    assert!(saved_state(&machine) == state, "the refused run was saved as the last apply");
    assert_eq!(machine.runs()[0]["ended"]["end"], "failed");
    let synced = rig(&["sync", "--scheduled", "--no-push"]);
    assert!(synced.status.success(), "{}", said(&synced));
    assert!(!tool.exists(), "the next sync ran the install step on an unchanged checkout");

    // Nothing is looked up for a rollback that is blocked anyway, or for a file that is no policy.
    let asked = machine.home().join("asked");
    fs::remove_file(&asked).unwrap();
    let draft = machine.repo().join("draft");
    fs::write(&draft, "").unwrap();
    assert_eq!(rig(&["rollback", &id, "--dry-run"]).status.code(), Some(3));
    fs::remove_file(&draft).unwrap();
    let other = r#"m.text("~/.other", env.JOBS);"#;
    for greeting in ["earlier", "later"] {
        machine.commit(&format!("{} {other}", calls(greeting, "\"none\"")));
        assert!(rig(&["apply"]).status.success());
    }
    fs::remove_file(&asked).unwrap();
    let id = machine.runs()[1]["id"].as_str().unwrap().to_owned();
    let done = rig(&["rollback", &id, "--dry-run"]);
    assert!(done.status.success(), "{done:?}");
    assert!(!asked.exists(), "{:?}", fs::read_to_string(&asked));
}

/// The git commands of an apply, by a git that writes them down.
#[cfg(unix)]
fn asked_by_apply(machine: &Machine) -> (String, String) {
    use std::os::unix::fs::PermissionsExt;
    let path = std::env::var_os("PATH").unwrap();
    let git = std::env::split_paths(&path).map(|folder| folder.join("git"));
    let git = git.into_iter().find(|git| git.is_file()).unwrap();
    let (programs, asked) = (machine.home().join("programs"), machine.home().join("asked"));
    fs::create_dir_all(&programs).unwrap();
    let script = format!(
        "#!/bin/sh\necho \"$*\" >> '{}'\nexec '{}' \"$@\"\n",
        asked.display(),
        git.display()
    );
    fs::write(programs.join("git"), script).unwrap();
    fs::set_permissions(programs.join("git"), fs::Permissions::from_mode(0o755)).unwrap();
    let paths = [programs].into_iter().chain(std::env::split_paths(&path));
    let paths = std::env::join_paths(paths).unwrap();
    let applied = machine.start(&["apply"]).env("PATH", paths).output().unwrap();
    assert!(applied.status.success(), "{applied:?}");
    let commands = fs::read_to_string(&asked).unwrap();
    fs::remove_file(asked).unwrap();
    (commands, said(&applied))
}

#[cfg(unix)]
#[test]
fn an_apply_asks_git_for_drafts_only_when_the_answer_counts() {
    let drafts = "ls-tree -z -r --end-of-options";
    let machine = Machine::new();
    machine.declare(r#"m.text("~/.greeting", "first\n");"#);
    let (asked, _) = asked_by_apply(&machine);
    assert!(!asked.contains(drafts), "before the first commit: {asked}");
    assert_eq!(machine.runs()[0]["is_exact"], false);

    machine.commit(r#"m.text("~/.greeting", "second\n");"#);
    let (asked, _) = asked_by_apply(&machine);
    assert!(asked.contains(drafts), "{asked}");
    assert_eq!(machine.runs()[0]["is_exact"], true);

    // Git status hides this edit, so only the question tells.
    machine.git(&["update-index", "--skip-worktree", "rig.ts"]);
    machine.declare(r#"m.text("~/.greeting", "third\n");"#);
    let (asked, _) = asked_by_apply(&machine);
    assert!(asked.contains(drafts), "{asked}");
    assert_eq!(machine.runs()[0]["is_exact"], false);

    fs::write(machine.repo().join("draft"), "").unwrap();
    let (asked, _) = asked_by_apply(&machine);
    assert!(!asked.contains(drafts), "with a draft that git shows: {asked}");
    assert_eq!(machine.runs()[0]["is_exact"], false);
}

#[cfg(unix)]
#[test]
fn an_apply_asks_git_about_the_values_file_only_when_one_is_there() {
    use std::os::unix::fs::PermissionsExt;
    let question = ":(literal,icase).env.local";
    let machine = Machine::new();
    machine.commit(r#"m.text("~/.greeting", "hi\n");"#);
    let (asked, _) = asked_by_apply(&machine);
    assert!(!asked.contains(question), "{asked}");

    for name in [".env.local", ".Env.LOCAL"] {
        let file = machine.repo().join(name);
        fs::write(&file, "MINE=1\n").unwrap();
        let (_, said) = asked_by_apply(&machine);
        assert!(said.contains(&format!("{name} holds this machine's values")), "{said}");
        machine.git(&["add", "-f", name]);
        let (_, said) = asked_by_apply(&machine);
        assert!(said.contains("and git tracks it"), "{said}");
        machine.git(&["rm", "-q", "--cached", name]);
        fs::remove_file(&file).unwrap();
        // A link that leads nowhere is there too.
        std::os::unix::fs::symlink("nowhere", &file).unwrap();
        let (asked, _) = asked_by_apply(&machine);
        assert!(asked.contains(question), "{asked}");
        fs::remove_file(&file).unwrap();
    }

    // A folder that cannot be listed may hold one.
    let mode = |mode| fs::set_permissions(machine.repo(), fs::Permissions::from_mode(mode));
    mode(0o311).unwrap();
    let can_list = fs::read_dir(machine.repo()).is_ok();
    let (asked, _) = asked_by_apply(&machine);
    mode(0o755).unwrap();
    assert!(can_list || asked.contains(question), "{asked}");
}

/// A PATH whose git runs `then` in the checkout once, just before it looks up what a commit holds.
#[cfg(unix)]
fn path_that_changes(machine: &Machine, then: &str) -> std::ffi::OsString {
    path_that_runs(machine, "ls-tree -z -r --end-of-options", then)
}

/// A PATH whose git runs `then` in the checkout once, just before the command `before`.
#[cfg(unix)]
fn path_that_runs(machine: &Machine, before: &str, then: &str) -> std::ffi::OsString {
    use std::os::unix::fs::PermissionsExt;
    let path = std::env::var_os("PATH").unwrap();
    let git = std::env::split_paths(&path).map(|folder| folder.join("git"));
    let git = git.into_iter().find(|git| git.is_file()).unwrap();
    let programs = tempfile::tempdir_in(machine.home()).unwrap().keep();
    let script = format!(
        r#"#!/bin/sh
git='{}'
case " $* " in *" {before} "*)
  if mkdir '{}/changed' 2>/dev/null; then (cd '{}' && {{ {then}; }}) >&2 || exit 1; fi;;
esac
exec "$git" "$@"
"#,
        git.display(),
        programs.display(),
        machine.repo().display(),
    );
    fs::write(programs.join("git"), script).unwrap();
    fs::set_permissions(programs.join("git"), fs::Permissions::from_mode(0o755)).unwrap();
    std::env::join_paths([programs].into_iter().chain(std::env::split_paths(&path))).unwrap()
}

/// A draft that `git status` hides counts by what ran, also when it is gone before git compares.
#[cfg(unix)]
#[test]
fn a_draft_discarded_while_git_compares_is_neither_applied_unattended_nor_exact() {
    const CALLS: &str = r#"m.text("~/.greeting", [word, data.word, extra, m.name].join(" "));"#;
    let start = |file: &str, draft: Option<&str>| {
        let machine = Machine::new();
        let write = |file: &str, text: &str| fs::write(machine.repo().join(file), text).unwrap();
        machine.declare(CALLS);
        let imports = r#"import word from "./word.ts";
import data from "./data.toml";
const extra = await import("./extra.ts").then((found) => found.default, () => "none");
"#;
        let rig = fs::read_to_string(machine.repo().join("rig.ts")).unwrap();
        write("rig.ts", &format!("{imports}{}", rig.replace("m.name", "\"stable\"")));
        write("word.ts", "export default \"stable\";\n");
        write("extra.ts", "export default \"stable\";\n");
        write("data.toml", "word = \"stable\"\n");
        write("machines.yaml", "other: linux\n");
        machine.git(&["add", "-A"]);
        machine.git(&["commit", "-qm", "stable"]);
        let committed = machine.repo().join(file);
        let kept = machine.home().join("committed");
        fs::copy(&committed, &kept).unwrap();
        machine.git(&["update-index", "--skip-worktree", file]);
        match draft {
            Some(draft) => {
                let text = fs::read_to_string(&committed).unwrap();
                fs::write(&committed, text.replace("stable", draft) + "\n").unwrap();
            }
            None => fs::remove_file(&committed).unwrap(),
        }
        let path = path_that_changes(&machine, &format!("cp '{}' '{file}'", kept.display()));
        (machine, path)
    };
    let drafts = [
        ("rig.ts", Some("editing")),
        ("word.ts", Some("editing")),
        ("data.toml", Some("editing")),
        ("rig.yaml", Some("")),
        ("machines.yaml", Some("")),
        ("extra.ts", None),
    ];
    for (file, draft) in drafts {
        let run = |args: &[&str]| {
            let (machine, path) = start(file, draft);
            let ran = machine.start(args).env("PATH", path).output().unwrap();
            assert_eq!(machine.git(&["diff", "HEAD"]), "", "{file} was not restored");
            (machine, ran)
        };
        let (machine, synced) = run(&["sync", "--scheduled", "--no-push"]);
        let why = said(&synced);
        assert!(!machine.home().join(".greeting").exists(), "{file}: {why}");
        assert!(why.contains(&format!("{file} differs from HEAD")), "{file}: {why}");
        assert_eq!(machine.runs()[0]["is_exact"], false, "{file}");
        // Now that the draft is gone, the next one applies.
        let synced = machine.rig(&["sync", "--scheduled", "--no-push"]);
        assert!(synced.status.success(), "{file}: {}", said(&synced));
        let greeting = fs::read_to_string(machine.home().join(".greeting")).unwrap();
        assert_eq!(greeting, "stable stable stable stable", "{file}");
        assert_eq!(machine.runs()[0]["is_exact"], true, "{file}");

        let (machine, applied) = run(&["apply"]);
        assert!(applied.status.success(), "{file}: {}", said(&applied));
        assert_eq!(machine.runs()[0]["is_exact"], false, "{file}");

        let profile = rig_config::Os::current().name();
        let (_, named) = run(&["revision", profile, "--json"]);
        let named: Value = serde_json::from_slice(&named.stdout).unwrap();
        assert_eq!(named["result"]["is_exact"], false, "{file}: {named}");
    }
}

#[cfg(unix)]
#[test]
fn a_draft_committed_while_git_compares_is_not_exactly_the_commit_before_it() {
    let machine = Machine::new();
    let before = machine.commit(r#"m.text("~/.greeting", "stable");"#);
    machine.git(&["update-index", "--skip-worktree", "rig.ts"]);
    machine.declare(r#"m.text("~/.greeting", "editing");"#);
    let commit = r#""$git" update-index --no-skip-worktree rig.ts && "$git" -c user.name=s -c user.email=s@example.org -c commit.gpgSign=false commit -qam draft"#;
    let path = path_that_changes(&machine, commit);
    let applied = machine.start(&["apply"]).env("PATH", path).output().unwrap();
    assert!(applied.status.success(), "{}", said(&applied));
    let run = &machine.runs()[0];
    assert_ne!(machine.git(&["rev-parse", "HEAD"]), before);
    assert_eq!((&run["revision"], &run["is_exact"]), (&before.into(), &false.into()));
}

/// Git compares what ran as it would store it, so line endings and a filter make no draft.
#[cfg(unix)]
#[test]
fn a_checkout_that_git_filters_is_exact() {
    let machine = Machine::new();
    let attributes = "*.ts text eol=crlf\n*.toml filter=shout\n";
    fs::write(machine.repo().join(".gitattributes"), attributes).unwrap();
    machine.git(&["config", "filter.shout.clean", "tr a-z A-Z"]);
    machine.git(&["config", "filter.shout.smudge", "tr A-Z a-z"]);
    machine.declare(r#"m.text("~/.greeting", data.word);"#);
    let rig = fs::read_to_string(machine.repo().join("rig.ts")).unwrap();
    let rig = format!("import data from \"./data.toml\";\n{rig}").replace('\n', "\r\n");
    fs::write(machine.repo().join("rig.ts"), rig).unwrap();
    fs::write(machine.repo().join("data.toml"), "word = \"stable\"\n").unwrap();
    machine.git(&["add", "-A"]);
    machine.git(&["commit", "-qm", "stable"]);
    assert!(machine.git(&["cat-file", "-p", "HEAD:data.toml"]).contains("STABLE"));
    assert!(!machine.git(&["cat-file", "-p", "HEAD:rig.ts"]).contains('\r'));
    let synced = machine.rig(&["sync", "--scheduled", "--no-push"]);
    assert!(synced.status.success(), "{}", said(&synced));
    assert_eq!(fs::read_to_string(machine.home().join(".greeting")).unwrap(), "stable");
    assert_eq!(machine.runs()[0]["is_exact"], true);
}

/// `git replace` shows another commit, tree or file under an id, so the commit of a run no longer says
/// what the run applied.
#[cfg(unix)]
#[test]
fn a_rollback_goes_to_no_commit_that_git_shows_as_another() {
    for (what, is_packed) in [("", false), ("", true), ("^{tree}", false), (":rig.ts", false)] {
        let Moved { machine, commits: [first, third, second], id } = Moved::new();
        machine.git(&["replace", &format!("{first}{what}"), &format!("{third}{what}")]);
        if is_packed {
            machine.git(&["pack-refs", "--all"]);
            assert!(!machine.repo().join(".git/refs/replace").join(&first).exists());
        }
        let before = machine.shot();
        for args in [&["rollback", &id, "--dry-run"][..], &["rollback", &id]] {
            let refused = machine.rig(args);
            let why = said(&refused);
            assert_eq!(refused.status.code(), Some(3), "{what}: {why}");
            assert!(why.contains("makes git show other commits"), "{what}: {why}");
            assert_eq!((machine.shot(), marker(&machine).exists()), (before.clone(), false));
        }
        assert_eq!(machine.git(&["rev-parse", "HEAD"]), second);
        machine.git(&["replace", "-d", &machine.git(&["replace", "-l"])]);
        assert!(machine.rig(&["rollback", &id]).status.success());
        assert_eq!(machine.shot()[3], "first\n");
    }
}

#[cfg(unix)]
#[test]
fn a_rollback_applies_nothing_when_a_commit_is_replaced_on_the_way() {
    for is_gone_again in [false, true] {
        let Moved { machine, commits: [first, third, second], id } = Moved::new();
        let mut then = format!("\"$git\" replace {first} {third}");
        if is_gone_again {
            // Another program checks it out, without the variables that aqt-rig gives its own git.
            then += &format!(
                " && env -u GIT_NO_REPLACE_OBJECTS \"$git\" checkout --quiet --detach {first} && \"$git\" replace -d {first}"
            );
        }
        let path = path_that_runs(&machine, "checkout --quiet --no-overwrite-ignore", &then);
        let refused = machine.start(&["rollback", &id]).env("PATH", path).output().unwrap();
        let why = said(&refused);
        assert!(!refused.status.success() && why.contains("nothing was applied"), "{why}");
        assert_eq!(fs::read_to_string(machine.home().join(".greeting")).unwrap(), "second\n");
        assert_eq!(machine.runs().len(), 2, "{why}");
        if marker(&machine).exists() {
            assert!(why.contains("aqt-rig resume"), "{why}");
            machine.follow_resume();
            let resumed = machine.rig(&["resume"]);
            assert!(resumed.status.success(), "{}", said(&resumed));
        }
        assert_eq!(machine.shot(), [&*second, "* main", "", "second\n"], "{why}");
        assert!(!marker(&machine).exists(), "{why}");
    }
}

/// The checkout holds what git showed, and the commit that the run names holds something else.
#[cfg(unix)]
#[test]
fn a_run_of_a_commit_that_git_showed_as_another_is_not_exact() {
    // In the last case the index holds the stored file, so git status compares nothing with the disk.
    for (what, is_hidden) in [("", false), ("^{tree}", false), (":rig.ts", false), ("", true)] {
        let machine = Machine::new();
        let commit = |text: &str| machine.commit(&format!(r#"m.text("~/.greeting", "{text}\n");"#));
        let (real, shown) = (commit("real"), commit("shown"));
        let replace =
            || machine.git(&["replace", &format!("{real}{what}"), &format!("{shown}{what}")]);
        if is_hidden {
            machine.git(&["reset", "-q", "--hard", &real]);
            replace();
            machine.git(&["update-index", "--skip-worktree", "rig.ts"]);
            machine.declare(r#"m.text("~/.greeting", "shown\n");"#);
            let stored = ["--no-replace-objects", "status", "--porcelain"];
            assert_eq!(machine.git(&stored), "");
        } else {
            replace();
            machine.git(&["reset", "-q", "--hard", &real]);
        }
        let synced = machine.rig(&["sync", "--scheduled", "--no-push"]);
        assert!(said(&synced).contains("rig.ts differs from HEAD"), "{what}: {}", said(&synced));
        assert!(!machine.home().join(".greeting").exists(), "{what}");
        let named: Value = serde_json::from_slice(
            &machine.rig(&["revision", rig_config::Os::current().name(), "--json"]).stdout,
        )
        .unwrap();
        assert_eq!(named["result"]["is_exact"], false, "{what}: {named}");
        machine.apply();
        assert_eq!(fs::read_to_string(machine.home().join(".greeting")).unwrap(), "shown\n");
        let run = &machine.runs()[0];
        assert_eq!((&run["revision"], &run["is_exact"]), (&real.into(), &false.into()), "{what}");

        machine.git(&["replace", "-d", &machine.git(&["replace", "-l"])]);
        machine.git(&["update-index", "--no-skip-worktree", "rig.ts"]);
        machine.git(&["reset", "-q", "--hard"]);
        machine.commit(r#"m.text("~/.greeting", "later\n");"#);
        machine.apply();
        let id = run["id"].as_str().unwrap();
        // The entry alone has to stop it, without the saved plan to compare with.
        let state = rig_native::records::StateFolder::of(machine.home());
        fs::remove_dir_all(state.path().join("revisions")).unwrap();
        for args in [&["rollback", id, "--dry-run"][..], &["rollback", id]] {
            assert_eq!(machine.rig(args).status.code(), Some(3), "{what}");
        }
        assert_eq!(machine.shot()[3], "later\n");
    }
}

/// History from before the check above can call such a run exact. The same release reads the same commit
/// in the same way, so another plan comes from another commit.
#[cfg(unix)]
#[test]
fn a_revision_that_the_same_release_reads_otherwise_is_not_what_the_run_applied() {
    let Moved { machine, commits: [first, third, _], id } = Moved::new();
    let state = rig_native::records::StateFolder::of(machine.home());
    let store = rig_state::CompiledStore::of(&state);
    let old = &machine.runs()[1]["compiled"];
    let mut compiled = store.read(&serde_json::from_value(old.clone()).unwrap()).unwrap().unwrap();
    compiled.revision = Some(rig_sync::Revision::new(third.clone()));
    let new = store.save(&compiled).unwrap().to_string();
    let file = state.path().join("runs").join(format!("{id}.json"));
    let run = fs::read_to_string(&file).unwrap();
    fs::write(&file, run.replace(&first, &third).replace(old.as_str().unwrap(), &new)).unwrap();
    let refused = machine.rig(&["rollback", &id]);
    let why = said(&refused);
    assert_eq!(refused.status.code(), Some(3), "{why}");
    assert!(why.contains("does not declare what that run applied"), "{why}");
    assert_eq!(machine.shot()[3], "second\n");
}

/// Joining two histories gives a commit other parents and the same files, so what runs is exact.
#[cfg(unix)]
#[test]
fn a_run_of_a_commit_with_other_parents_is_exact() {
    let machine = Machine::new();
    machine.commit(r#"m.text("~/.greeting", "first\n");"#);
    let head = machine.commit(r#"m.text("~/.greeting", "second\n");"#);
    machine.git(&["replace", "--graft", &head]);
    machine.apply();
    assert_eq!(machine.runs()[0]["is_exact"], true);
}

/// Rewrites one field of the hold, as damage or a hand does.
#[cfg(unix)]
fn rewrite_hold(machine: &Machine, field: &str, value: &str) {
    let mut hold: Value = serde_json::from_slice(&fs::read(marker(machine)).unwrap()).unwrap();
    hold[field] = value.into();
    fs::write(marker(machine), hold.to_string()).unwrap();
}

/// A hold that names no commit or branch for sure, and a commit that git shows as another, would make the
/// files of a checkout that was cut off look like edits of the owner.
#[cfg(unix)]
#[test]
fn a_hold_that_cannot_be_trusted_keeps_what_a_cut_off_checkout_left() {
    let half = r#"echo half > skills/one/SKILL.md"#;
    for checkout in ["--detach", "main"] {
        let (machine, id, first) = two_revisions_of_a_skill();
        machine.cut_off(&["rollback", &id], checkout, half);
        let second = machine.git(&["rev-parse", "main"]);
        let saved = fs::read(marker(&machine)).unwrap();
        let left = machine.git(&["status", "--porcelain", "-uall"]);
        assert_ne!(left, "", "{checkout}");
        let refuses = |what: &str| {
            for args in [&["resume"][..], &["apply"], &["sync"]] {
                let refused = machine.rig(args);
                let why = said(&refused);
                assert_eq!(refused.status.code(), Some(3), "{checkout}, {what}: {args:?}: {why}");
            }
            assert!(marker(&machine).exists(), "{checkout}, {what}");
            let status = ["--no-replace-objects", "status", "--porcelain", "-uall"];
            assert_eq!(machine.git(&status), left, "{checkout}, {what}");
            assert_eq!(machine.shot()[3], if checkout == "main" { "first\n" } else { "second\n" });
        };
        let (tree, unknown) = (machine.git(&["rev-parse", "main^{tree}"]), "0".repeat(40));
        for (field, value) in [
            ("target", "HEAD"),
            ("target", "main"),
            ("target", &first[..9]),
            ("target", &tree),
            ("target", &unknown),
            ("branch", "HEAD"),
            ("branch", "gone"),
            ("branch", "main~0"),
            ("branch", "mai*"),
        ] {
            rewrite_hold(&machine, field, value);
            refuses(&format!("{field} {value}"));
            fs::write(marker(&machine), &saved).unwrap();
        }
        for (what, shown) in [(&first, &second), (&second, &first)] {
            for part in ["", "^{tree}", ":skills/one/SKILL.md"] {
                machine.git(&["replace", &format!("{what}{part}"), &format!("{shown}{part}")]);
                refuses(&format!("{what}{part} replaced"));
                machine.git(&["replace", "-d", &machine.git(&["replace", "-l"])]);
            }
        }
        machine.follow_resume();
        let resumed = machine.rig(&["resume"]);
        assert!(resumed.status.success(), "{checkout}: {}", said(&resumed));
        assert_eq!(machine.shot(), [&*second, "* main", "", "second\n"], "{checkout}");
        assert!(!marker(&machine).exists());
    }
}

/// The checkouts of a rollback write what git stored, so what one leaves is of the two commits that the
/// hold names.
#[cfg(unix)]
#[test]
fn a_replacement_during_a_checkout_puts_no_other_file_into_it() {
    for checkout in ["--detach", "main"] {
        let Moved { machine, commits: [first, third, second], id } = Moved::new();
        let replaced = if checkout == "main" { &second } else { &first };
        let how = format!("\"$git\" replace {replaced} {third} && \"$git\" \"$@\"");
        machine.cut_off(&["rollback", &id], checkout, &how);
        assert_eq!(machine.rig(&["resume"]).status.code(), Some(3), "{checkout}");
        machine.git(&["replace", "-d", replaced]);
        assert_eq!(machine.git(&["status", "--porcelain"]), "", "{checkout}");
        let resumed = machine.rig(&["resume"]);
        assert!(resumed.status.success(), "{checkout}: {}", said(&resumed));
        assert_eq!(machine.shot(), [&*second, "* main", "", "second\n"], "{checkout}");
    }
}

/// Git shortens such a branch to `heads/main`, which it checks out as a commit and not as the branch.
#[cfg(unix)]
#[test]
fn a_rollback_returns_to_a_branch_that_has_the_name_of_a_tag_or_a_file() {
    for is_during_hold in [false, true] {
        let Moved { machine, commits: [first, _, second], id } = Moved::new();
        let tag = || machine.git(&["update-ref", "refs/tags/main", &first]);
        fs::write(machine.repo().join(".git/info/exclude"), "main\n").unwrap();
        fs::write(machine.repo().join("main"), "a file\n").unwrap();
        if !is_during_hold {
            tag();
        }
        let rolled_back = machine.rig(&["rollback", &id]);
        assert!(rolled_back.status.success(), "{}", said(&rolled_back));
        assert_eq!(machine.git(&["symbolic-ref", "HEAD"]), "refs/heads/main");
        if is_during_hold {
            tag();
        }
        let resumed = machine.rig(&["resume"]);
        assert!(resumed.status.success(), "{}", said(&resumed));
        assert_eq!(machine.git(&["symbolic-ref", "HEAD"]), "refs/heads/main");
        assert_eq!(machine.git(&["rev-parse", "HEAD"]), second);
        assert_eq!(machine.shot()[3], "second\n");
        assert_eq!(fs::read_to_string(machine.repo().join("main")).unwrap(), "a file\n");
    }
}

/// Git would take a tag of that name instead, or make a branch from the one of a remote.
#[cfg(unix)]
#[test]
fn a_rollback_whose_branch_is_gone_returns_to_nothing_else() {
    for other in ["tags/main", "remotes/origin/main"] {
        let moved = Moved::new();
        let [first, third, second] = &moved.commits;
        let (machine, id) = (&moved.machine, &moved.id);
        machine.git(&["config", "remote.origin.url", "../remote.git"]);
        machine.git(&["config", "remote.origin.fetch", "+refs/heads/*:refs/remotes/origin/*"]);
        let gone = format!("$git update-ref refs/{other} {third}; $git branch -q -D main");
        moved.hook(first, &gone, false);
        for args in [&["rollback", id][..], &["resume"]] {
            let stopped = machine.rig(args);
            let why = said(&stopped);
            assert!(!stopped.status.success() && why.contains("main"), "{other}: {why}");
            assert!(marker(machine).exists(), "{other}: {why}");
            assert_eq!(machine.git(&["rev-parse", "HEAD"]), *first, "{other}: {why}");
            assert_eq!(machine.git(&["for-each-ref", "refs/heads/"]), "", "{other}: {why}");
        }
        machine.git(&["update-ref", "refs/heads/main", second]);
        let resumed = machine.rig(&["resume"]);
        assert!(resumed.status.success(), "{other}: {}", said(&resumed));
        assert_eq!(machine.shot()[3], "second\n", "{other}");
    }
}

/// `git status` shows no change of a file whose entry has one of these flags.
#[cfg(unix)]
const HIDING: [&str; 2] = ["--skip-worktree", "--assume-unchanged"];

#[cfg(unix)]
#[test]
fn resume_finds_what_a_cut_off_checkout_left_in_a_file_that_git_status_hides() {
    let whole = format!("\"$git\" show \"$to:{SKILL}\" > {SKILL}");
    let link = r#"at=$("$git" show "$to:skills/one/link"); rm skills/one/link; ln -s "$at" skills/one/link"#;
    let mode =
        "if [ -x skills/one/run ]; then chmod -x skills/one/run; else chmod +x skills/one/run; fi";
    let half = format!("printf 'the fir' > {SKILL}");
    let gone = format!("rm {SKILL}");
    let [skip, assume] = HIDING;
    for (flag, path, how) in [
        (skip, SKILL, &*whole),
        (assume, SKILL, &whole),
        (skip, SKILL, &gone),
        (assume, SKILL, &half),
        (skip, "skills/one/link", link),
        (assume, "skills/one/run", mode),
    ] {
        for checkout in ["--detach", "main"] {
            let what = format!("{path} {flag} {checkout}");
            let (machine, id, _) = two_revisions_of_a_skill();
            let how = format!("{how}; \"$git\" update-index {flag} {path}");
            machine.cut_off(&["rollback", &id], checkout, &how);
            assert_eq!(machine.git(&["status", "--porcelain", "-uall"]), "", "{what}");
            let looks = || {
                let at = machine.repo().join(path);
                (fs::read(&at).ok(), fs::read_link(&at).ok(), machine.git(&["ls-files", "-v"]))
            };
            let left = looks();
            for _ in 0..2 {
                let refused = machine.rig(&["resume"]);
                let why = said(&refused);
                assert_eq!(refused.status.code(), Some(3), "{what}: {why}");
                let unhide = format!("update-index {} -- ", flag.replacen("--", "--no-", 1));
                assert!(why.contains(path) && why.contains(&unhide), "{what}: {why}");
                assert!(why.contains("edit you made"), "{what}: {why}");
            }
            assert_eq!(looks(), left, "{what}");
            assert_eq!(machine.rig(&["apply"]).status.code(), Some(3), "{what}");

            machine.follow_resume();
            let resumed = machine.rig(&["resume"]);
            assert!(resumed.status.success(), "{what}: {}", said(&resumed));
            assert_eq!(machine.shot()[1..], ["* main", "", "second\n"], "{what}");
            assert_eq!(
                fs::read_to_string(machine.repo().join(SKILL)).unwrap(),
                "the second version\n"
            );
        }
    }
}

/// These say nothing about a checkout that was cut off.
#[cfg(unix)]
#[test]
fn resume_leaves_out_what_git_status_hides_for_the_owner() {
    for flag in HIDING {
        let Moved { machine, id, .. } = Moved::new();
        let own = machine.repo().join("own.txt");
        fs::write(&own, "theirs\n").unwrap();
        machine.git(&["add", "own.txt"]);
        machine.git(&["commit", "-qm", "own"]);
        machine.apply();
        // Both revisions of the rollback have to hold it, so the edit is in neither checkout's way.
        let later = machine.commit(r#"m.text("~/.greeting", "later\n");"#);
        machine.apply();
        let earlier = machine.runs()[1]["id"].as_str().unwrap().to_owned();
        assert_ne!(earlier, id);
        machine.git(&["update-index", flag, "own.txt", "rig.ts"]);
        fs::write(&own, "mine\n").unwrap();
        machine.cut_off(&["rollback", &earlier], "--detach", ":");
        let resumed = machine.rig(&["resume"]);
        assert!(resumed.status.success(), "{flag}: {}", said(&resumed));
        assert_eq!(fs::read_to_string(&own).unwrap(), "mine\n");
        assert_eq!(machine.git(&["rev-parse", "HEAD"]), later);
        assert_ne!(machine.git(&["ls-files", "-v", "own.txt"]), "H own.txt", "{flag}");
    }

    // A sparse checkout leaves out files, and marks them this way.
    let (machine, id, _) = two_revisions_of_a_skill();
    machine.git(&["sparse-checkout", "set", "--no-cone", "/*", "!/skills/one/late"]);
    assert_eq!(machine.git(&["ls-files", "-v", "skills/one/late"]), "S skills/one/late");
    machine.cut_off(&["rollback", &id], "--detach", ":");
    let resumed = machine.rig(&["resume"]);
    assert!(resumed.status.success(), "{}", said(&resumed));
    assert!(!machine.repo().join("skills/one/late").exists());

    // Nothing is unfinished once the rollback is done, so a hidden draft is the owner's.
    let Moved { machine, id, .. } = Moved::new();
    assert!(machine.rig(&["rollback", &id]).status.success());
    machine.git(&["update-index", "--skip-worktree", "rig.ts"]);
    machine.declare(r#"m.text("~/.greeting", "draft\n");"#);
    let resumed = machine.rig(&["resume"]);
    assert!(resumed.status.success(), "{}", said(&resumed));
    assert_eq!(machine.shot()[3], "draft\n");
}
