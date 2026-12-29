//! What a run promises: limits, interrupts, installers, and secrets that stay out of messages.
#![cfg(unix)]
#![allow(clippy::unwrap_used)]

mod support;

use std::collections::BTreeMap;
use std::fs::{self, File};
use std::os::unix::fs::symlink;
use std::process;
use std::sync::{Arc, Mutex};
use std::thread;
use std::time::{Duration, Instant};

use rig_config::{Action, Command, Download, Plan, Shell};
use rig_tools::{
    Asset, Audience, Cause, Env, Http, LOCAL, Mapper, Outcome, Packing, Place, Runner, SCHEMA,
    Step, StepError, StepLimits, Tool, Tools, Values, Writers,
};
use support::{Scratch, Server, environment, ok, sum};

fn bash(text: &str) -> Action {
    Action::Command(Command { shell: Shell::Bash, text: text.into() })
}

fn run(place: &Place, http: &Http, limits: StepLimits, check: &Action, run: &Action) -> Outcome {
    let nowhere = Arc::new(Mutex::new(std::io::sink()));
    let writers = Writers::To { out: nowhere.clone(), err: nowhere };
    let step = Step { check, run, env: Env::new(), last_hash: None };
    Runner { place, http, limits, writers }.run(&step, false)
}

fn no_http() -> Http {
    Http::new(&environment(&[]))
}

const NONE: StepLimits = StepLimits { check: None, command: None };

#[test]
fn a_run_nobody_watches_has_limits() {
    let limits = StepLimits::from(&Audience::Unattended);
    assert_eq!(limits.check, Some(Duration::from_mins(2)));
    assert_eq!(limits.command, Some(Duration::from_mins(30)));
}

#[test]
fn a_step_stopped_at_its_limit_takes_its_children_with_it() {
    let scratch = Scratch::new();
    let place = scratch.with_path();
    let limit = Some(Duration::from_millis(400));
    let limits = StepLimits { check: limit, command: limit };
    let late = bash("(sleep 2; echo late > late) </dev/null >/dev/null 2>&1 & wait");
    let stopped = run(&place, &no_http(), limits, &bash("false"), &late);
    let is_right = matches!(&stopped, Outcome::Failed { failed, .. }
        if failed.took.is_some() && failed.to_string() == "stopped after 400ms");
    assert!(is_right, "{stopped:?}");
    let hangs = run(&place, &no_http(), limits, &bash("sleep 9"), &bash("touch ran"));
    assert!(matches!(hangs, Outcome::CheckFailed(StepError::Stopped(_))), "{hangs:?}");
    thread::sleep(Duration::from_secs(2));
    assert_eq!(fs::read_dir(scratch.repo()).unwrap().count(), 0);
}

/// Runs in a process of its own, whose output is the one its steps get.
#[test]
fn a_step_that_leaves_a_program_behind_is_over_when_it_exits() {
    const FOLDER: &str = "RIG_TOOLS_TEST_FOLDER";
    let limit = Some(Duration::from_mins(1));
    if std::env::var_os(FOLDER).is_some() {
        let scratch = Scratch::new();
        let place = scratch.with_path();
        for limits in [NONE, StepLimits { check: limit, command: limit }] {
            let (check, leaves) = (bash("false"), bash("sleep 20 & echo $! >&2; echo started"));
            let step = Step { check: &check, run: &leaves, env: Env::new(), last_hash: None };
            let writers = Writers::Own;
            let runner = Runner { place: &place, http: &no_http(), limits, writers };
            let start = Instant::now();
            let done = runner.run(&step, false);
            assert!(matches!(done, Outcome::Installed { .. }), "{done:?}");
            assert!(start.elapsed() < Duration::from_secs(4), "{:?}", start.elapsed());
        }
        return;
    }
    let folder = tempfile::tempdir().unwrap();
    let [out, err] = ["out", "err"].map(|name| folder.path().join(name));
    let status = process::Command::new(std::env::current_exe().unwrap())
        .args(["--exact", "a_step_that_leaves_a_program_behind_is_over_when_it_exits"])
        .arg("--nocapture")
        .env(FOLDER, folder.path())
        .stdout(File::create(&out).unwrap())
        .stderr(File::create(&err).unwrap())
        .status()
        .unwrap();
    let [out, err] = [out, err].map(|path| fs::read_to_string(path).unwrap());
    for left in err.lines().filter(|line| line.parse::<u32>().is_ok()) {
        let ended = process::Command::new("kill").arg(left).status().unwrap();
        assert!(ended.success(), "the program left behind did not go on");
    }
    assert!(status.success(), "{out}{err}");
    assert_eq!(out.matches("started\n").count(), 2, "{out}");
    assert_eq!(err.lines().count(), 2, "{err}");
}

#[test]
fn a_command_that_succeeded_is_installed_though_its_pipe_stays_open() {
    let scratch = Scratch::new();
    let limits = StepLimits { check: None, command: Some(Duration::from_mins(1)) };
    let leaves = bash("sleep 8 & echo started");
    let done = run(&scratch.with_path(), &no_http(), limits, &bash("false"), &leaves);
    assert!(matches!(done, Outcome::Installed { .. }), "{done:?}");
}

#[test]
fn both_outputs_keep_their_order_in_one_writer() {
    let scratch = Scratch::new();
    let place = scratch.with_path();
    let both = Arc::new(Mutex::new(Vec::new()));
    let writers = Writers::To { out: both.clone(), err: both.clone() };
    let check = bash("false");
    let talks = bash("for i in {1..200}; do echo out$i; echo err$i >&2; done");
    let step = Step { check: &check, run: &talks, env: Env::new(), last_hash: None };
    Runner { place: &place, http: &no_http(), limits: NONE, writers }.run(&step, false);
    let expected: String = (1..=200).map(|i| format!("out{i}\nerr{i}\n")).collect();
    assert_eq!(String::from_utf8_lossy(&both.lock().unwrap()), expected);
}

#[test]
fn an_interrupt_ends_the_check_and_lets_no_step_start() {
    let scratch = Scratch::new();
    let place = scratch.with_path();
    let interrupt = place.interrupt.clone();
    thread::spawn(move || {
        thread::sleep(Duration::from_millis(300));
        interrupt.raise();
    });
    let start = Instant::now();
    let first = run(&place, &no_http(), NONE, &bash("sleep 9"), &bash("touch ran"));
    assert!(matches!(first, Outcome::CheckFailed(_)), "{first:?}");
    assert!(start.elapsed() < Duration::from_secs(5));
    let next = run(&place, &no_http(), NONE, &Action::Exists("~/x".into()), &bash("touch ran"));
    assert!(matches!(next, Outcome::Failed { failed, .. } if failed.took.is_none()));
    assert!(!scratch.repo().join("ran").exists());
}

#[test]
fn an_installer_is_downloaded_and_run_with_bash() {
    let scratch = Scratch::new();
    let place = scratch.with_path();
    let server = Server::start(|path| match path {
        "/install.sh" => ok(b"echo \"$0\" > \"$DOTFILES/installed\"\n"),
        _ => b"HTTP/1.1 500 Oops\r\nContent-Length: 0\r\n\r\n".into(),
    });
    let from = |path: &str| Action::Installer(format!("{}{path}", server.url));
    let done = run(&place, &server.http(), NONE, &bash("false"), &from("/install.sh"));
    assert!(matches!(done, Outcome::Installed { .. }), "{done:?}");
    let script = fs::read_to_string(scratch.repo().join("installed")).unwrap();
    assert!(!fs::exists(script.trim()).unwrap(), "{script} is left behind");
    let failed = run(&place, &server.http(), NONE, &bash("false"), &from("/gone"));
    assert!(matches!(failed, Outcome::Failed { failed, .. } if failed.took.is_none()));
}

#[test]
fn a_download_reaches_its_target_only_when_it_is_right_and_never_over_another_file() {
    let scratch = Scratch::new();
    let place = scratch.with_path();
    let target = scratch.home().join("new/tool");
    let taken = target.clone();
    let away = scratch.root.path().join("away");
    let elsewhere = away.clone();
    let server = Server::start(move |path| {
        if path == "/raced" {
            fs::write(&taken, "mine").unwrap();
        } else if path == "/led-away" {
            fs::rename(taken.parent().unwrap(), &elsewhere).unwrap();
            symlink(&elsewhere, taken.parent().unwrap()).unwrap();
        }
        ok(b"worker")
    });
    let file = |path: &str, sha256: String| {
        Action::Download(Download {
            url: format!("{}{path}", server.url),
            sha256,
            target: "~/new/tool".into(),
            executable: true,
        })
    };
    let right = sum(b"worker");
    let run = |action: &Action| run(&place, &server.http(), NONE, action, action);
    let files = || fs::read_dir(scratch.home().join("new")).unwrap().count();

    assert!(matches!(run(&file("/", "0".repeat(64))), Outcome::Failed { .. }));
    assert_eq!(files(), 0);
    assert!(matches!(run(&file("/raced", right.clone())), Outcome::Failed { .. }));
    assert_eq!((files(), fs::read_to_string(&target).unwrap().as_str()), (1, "mine"));
    fs::remove_file(&target).unwrap();
    assert!(matches!(run(&file("/", right.clone())), Outcome::Installed { .. }));
    assert_eq!(support::listing(&scratch.home()), ["new/ 700", "new/tool 700 worker"]);
    assert!(matches!(run(&file("/", right)), Outcome::Present));
    assert_eq!(server.asked().len(), 3);
    fs::remove_file(&target).unwrap();
    assert!(matches!(run(&file("/led-away", sum(b"worker"))), Outcome::Failed { .. }));
    assert_eq!(support::listing(&away), [""; 0]);
}

fn values(scratch: &Scratch, json: &str) -> Values {
    scratch.write("repo/.env.schema", "A=\n");
    let varlock =
        format!("#!/bin/sh\n[ \"$1\" = --version ] && echo 1 && exit\ncat <<'E'\n{json}\nE\n");
    scratch.write("bin/varlock", &varlock);
    let path = format!("{}:/usr/bin:/bin", scratch.root.path().join("bin").display());
    let place = scratch.place(&[("PATH", &path)]);
    let reads = |name: &str| rig_config::Reference::Env { name: name.into(), or: None };
    let env =
        ["URL", "BAD"].map(|name| (name.into(), rig_config::Data::Reference(reads(name)).into()));
    let step = rig_config::Step {
        name: "x".into(),
        env: env.into(),
        check: bash("true"),
        run: bash("true"),
        undo: None,
    };
    let call = rig_config::Call {
        id: "step:x".into(),
        at: rig_config::Site::default(),
        via: Vec::new(),
        when: Vec::new(),
        kind: rig_config::CallKind::Step(step),
    };
    let plan = Plan {
        profile: "p".into(),
        os: rig_config::Os::Linux,
        calls: vec![call],
        inputs: Vec::new(),
        read: Default::default(),
    };
    Values::load(&Tools::new(&place), &plan, BTreeMap::new()).unwrap()
}

#[test]
fn a_message_about_a_public_value_never_quotes_a_secret() {
    let scratch = Scratch::new();
    let values = values(
        &scratch,
        r#"{"config":{
            "TOKEN":{"isSensitive":true,"value":"hunter2"},
            "BAD":{"isSensitive":true,"value":"swordfish"},
            "URL":{"isSensitive":false,"value":"x"}},
          "errors":{"configItems":{"URL":"\"https://hunter2@x\" is no URL","BAD":"\"swordfish\" is too short"}}}"#,
    );
    let shown = format!("{values:?} {:?}", values.problems);
    assert!(!shown.contains("hunter2") && !shown.contains("swordfish"), "{shown}");
    assert_eq!(values.problems.len(), 2, "{:?}", values.problems);
    assert_eq!(values.hidden().len(), 2);
}

#[test]
fn a_step_gets_no_secret() {
    let scratch = Scratch::new();
    let values = values(
        &scratch,
        r#"{"config":{"URL":{"isSensitive":true,"value":"hunter2"},"BAD":{"isSensitive":false}}}"#,
    );
    let reads = |name: &str| {
        rig_config::Data::Reference(rig_config::Reference::Env { name: name.into(), or: None })
    };
    let mut step = rig_config::Step {
        name: "x".into(),
        env: [("U".into(), reads("URL").into()), ("B".into(), reads("BAD").into())].into(),
        check: bash("true"),
        run: bash("true"),
        undo: None,
    };
    let refused = Step::fill(&step, &values.known, None).unwrap_err();
    assert!(
        matches!(&refused, rig_config::Withheld::Exposes(names) if names.0 == ["URL"]),
        "{refused:?}"
    );
    step.env.remove("U");
    let waits = Step::fill(&step, &values.known, None).unwrap_err();
    assert!(
        matches!(&waits, rig_config::Withheld::Waits(names) if names.0 == ["BAD"]),
        "{waits:?}"
    );
}

/// Varlock calls a value sensitive as long as one it is built from has none, whatever the schema says.
#[test]
fn a_value_built_from_an_unset_public_one_waits_for_it() {
    let step = rig_config::Step {
        name: "x".into(),
        env: [(
            "U".into(),
            rig_config::Data::Reference(rig_config::Reference::Env {
                name: "URL".into(),
                or: None,
            })
            .into(),
        )]
        .into(),
        check: bash("true"),
        run: bash("true"),
        undo: None,
    };
    for (is_sensitive, waits) in [("false", true), ("true", false)] {
        let printed = format!(
            r#"{{"config":{{"BAD":{{"isSensitive":{is_sensitive}}},"HOST":{{"isSensitive":true}},"URL":{{"isSensitive":true}}}},
              "errors":{{"configItems":{{"BAD":"Value is required but is currently empty","HOST":"Dependency BAD is invalid","URL":"Dependency HOST is invalid"}}}}}}"#
        );
        let withheld =
            Step::fill(&step, &values(&Scratch::new(), &printed).known, None).unwrap_err();
        assert_eq!(matches!(&withheld, rig_config::Withheld::Waits(_)), waits, "{withheld:?}");
    }
}

/// A folder outside a checkout has nothing to ignore. When git fails in one, nobody knows.
#[test]
fn a_git_that_fails_does_not_say_that_the_values_file_is_ignored() {
    let scratch = Scratch::new();
    let path = std::env::var("PATH").unwrap();
    let broken = scratch.write("broken", "[broken").display().to_string();
    let place = scratch.place(&[("PATH", &path), ("GIT_CONFIG_GLOBAL", &broken)]);
    assert!(rig_tools::is_local_ignored(&place).unwrap());
    let git = std::process::Command::new("git").args(["init", "-q"]).arg(scratch.repo()).status();
    assert!(git.unwrap().success());
    assert!(rig_tools::is_local_ignored(&place).is_err());
    assert!(rig_tools::find_unguarded(&place).unwrap().is_empty());
    scratch.write("repo/.env.local", "A=1\n");
    assert!(rig_tools::find_unguarded(&place).is_err());
    let place = scratch.with_path();
    assert!(!rig_tools::is_local_ignored(&place).unwrap());
    assert_eq!(rig_tools::find_unguarded(&place).unwrap().len(), 1);
}

/// An unpacked config folder can hold a file named HEAD without being a git repository.
#[test]
fn an_unrelated_head_file_does_not_make_the_values_file_look_unguarded() {
    let scratch = Scratch::new();
    scratch.write("repo/HEAD", "not a git repository\n");
    let place = scratch.place(&[
        ("PATH", &std::env::var("PATH").unwrap()),
        ("LANG", "de_DE.UTF-8"),
        ("LC_ALL", "de_DE.UTF-8"),
        ("LANGUAGE", "de"),
    ]);
    assert!(rig_tools::is_local_ignored(&place).unwrap());
}

#[test]
fn a_value_made_of_a_broken_one_is_told_apart() {
    let scratch = Scratch::new();
    scratch.write("repo/.env.schema", "A=\n");
    scratch.write(
        "bin/varlock",
        "#!/bin/sh\necho '{\"config\":{\"A\":{}},\"errors\":{\"configItems\":{\"A\":\"Dependency TOKEN is invalid\"}}}'\n",
    );
    let path = format!("{}:/usr/bin:/bin", scratch.root.path().join("bin").display());
    let place = scratch.place(&[("PATH", &path)]);
    let loaded = Tools::new(&place).load(&[]).unwrap().unwrap().unwrap();
    assert_eq!(loaded.items["A"].problem.as_ref().unwrap().cause, Cause::Dependency);
    assert!(!scratch.repo().join(LOCAL).exists() && scratch.repo().join(SCHEMA).exists());
}

#[test]
fn varlock_is_asked_for_its_version_once_and_looked_for_again_when_there_was_none() {
    let scratch = Scratch::new();
    fs::create_dir(scratch.root.path().join("bin")).unwrap();
    scratch.write("repo/.env.schema", "A=\n");
    let path = format!("{}:/usr/bin:/bin", scratch.root.path().join("bin").display());
    let place = scratch.place(&[("PATH", &path)]);
    let tools = Tools::new(&place);
    if tools.has_varlock() {
        // One in /usr/local/bin answers, so nothing here can be missing.
        return;
    }
    let count = scratch.root.path().join("count");
    let script = format!("#!/bin/sh\necho x >> '{}'\necho 1.25.0\n", count.display());
    scratch.write("bin/varlock", &script);
    assert!(tools.has_varlock() && tools.has_varlock());
    assert_eq!(fs::read_to_string(count).unwrap(), "x\n");
}

#[test]
fn the_types_are_checked_with_the_pinned_version_only() {
    let scratch = Scratch::new();
    let path = ["old", "new"].map(|dir| scratch.root.path().join(dir).display().to_string());
    let place = scratch.place(&[("PATH", &format!("{}:/usr/bin:/bin", path.join(":")))]);
    let tools = Tools::new(&place);
    scratch.write("old/tsc", "#!/bin/sh\necho Version 5.9.2\n");
    scratch.write(
        "new/tsc",
        "#!/bin/sh\n[ \"$1\" = --version ] && echo Version 7.1.2 && exit\necho \"$AQT_RIG_MAPPER_ONCE $*\"\nfor i in 1 2 3 4 5 6 7 8 9; do echo out; echo err >&2; done; exit 2\n",
    );
    assert!(tools.has_typescript());
    let checked = tools.type_check(Mapper::Refused).unwrap();
    assert_eq!(checked.code, 2);
    assert!(checked.output.starts_with("1 --project tsconfig.json --noEmit "));
    assert!(!checked.output.contains("--runExternalCode"));
    assert!(checked.output.ends_with(&"out\nerr\n".repeat(9)), "{}", checked.output);
    assert!(tools.type_check(Mapper::Own).unwrap().output.contains("--runExternalCode"));
    fs::remove_file(scratch.root.path().join("new/tsc")).unwrap();
    assert!(tools.type_check(Mapper::Refused).is_err());
}

fn archive(program: &str) -> Vec<u8> {
    let zipped = flate2::write::GzEncoder::new(Vec::new(), flate2::Compression::fast());
    let mut archive = tar::Builder::new(zipped);
    for (name, text) in [("varlock", program), ("native/helper", "helper")] {
        let mut header = tar::Header::new_gnu();
        header.set_size(text.len() as u64);
        header.set_mode(0o644);
        archive.append_data(&mut header, name, text.as_bytes()).unwrap();
    }
    archive.into_inner().unwrap().finish().unwrap()
}

#[test]
fn a_tool_is_installed_where_go_keeps_it_and_only_when_it_starts() {
    let works = archive("#!/bin/sh\necho 1.25.0\n");
    let broken = archive("#!/bin/sh\necho no libatomic >&2\nexit 127\n");
    let contents = [works.clone(), broken.clone()];
    let server = Server::start(move |path| ok(&contents[usize::from(path == "/broken")]));
    let scratch = Scratch::new();
    let place = scratch.place(&[("PATH", "/usr/bin:/bin")]);
    let tools = Tools::new(&place);
    let asset = |path: &str, content: &[u8]| Asset {
        url: format!("{}{path}", server.url),
        sha256: sum(content),
        size: content.len() as u64,
        packing: Packing::TarGz,
        program: "varlock".into(),
    };
    let kept = scratch.home().join(".local/state/aqt-rig/tools/varlock");
    let own = kept.join("1.25.0/varlock");
    let names = || fs::read_dir(&kept).unwrap().count();

    let mut other = asset("/works", &works);
    other.sha256 = sum(b"other");
    assert!(tools.install(&server.http(), Tool::Varlock, &other).is_err());
    assert_eq!((names(), tools.has_varlock()), (0, false));

    tools.install(&server.http(), Tool::Varlock, &asset("/works", &works)).unwrap();
    assert_eq!(tools.own(Tool::Varlock), own);
    assert!(tools.has_own(Tool::Varlock) && tools.has_varlock());
    assert_eq!(fs::read_to_string(kept.join("1.25.0/native/helper")).unwrap(), "helper");
    assert_eq!(names(), 1);

    let error = tools.install(&server.http(), Tool::Varlock, &asset("/broken", &broken));
    let error = error.unwrap_err().to_string();
    assert!(error.starts_with("install varlock 1.25.0: it does not start: "), "{error}");
    assert!(error.contains("no libatomic"), "{error}");
    assert_eq!(names(), 0);
}

#[test]
fn a_check_that_a_signal_ended_says_nothing_about_its_step() {
    let scratch = Scratch::new();
    let limits = StepLimits::from(&Audience::Unattended);
    let ran =
        run(&scratch.with_path(), &no_http(), limits, &bash("kill -9 $$"), &bash("touch ran"));
    assert!(matches!(ran, Outcome::CheckFailed(StepError::Cut(_))), "{ran:?}");
    assert!(!scratch.repo().join("ran").exists());
}

#[test]
fn on_path_passes_without_a_shell_and_only_where_the_shell_passes() {
    let scratch = Scratch::new();
    let started = scratch.root.path().join("started");
    let shell = format!("#!/bin/sh\n: > '{}'\nexec /bin/bash \"$@\"\n", started.display());
    scratch.write("bin/bash", &shell);
    for (name, mode) in [("runs", 0o755), ("others", 0o641), ("nobody", 0o644)] {
        let path = scratch.write(&format!("bin/{name}"), "#!/bin/sh\n");
        fs::set_permissions(path, std::os::unix::fs::PermissionsExt::from_mode(mode)).unwrap();
    }
    scratch.write("bin/folder/tool", "#!/bin/sh\n");
    scratch.write("repo/near/relative", "#!/bin/sh\n");
    let bin = scratch.root.path().join("bin");
    symlink("runs", bin.join("link")).unwrap();
    symlink("/no/such/file", bin.join("broken")).unwrap();
    let place = scratch.place(&[("PATH", &format!("{}:near", bin.display()))]);
    let passes = |check: &Action| {
        let step = Step { check, run: &bash("exit 9"), env: Env::new(), last_hash: None };
        let (http, writers) = (&no_http(), Writers::Own);
        let done = Runner { place: &place, http, limits: NONE, writers }.run(&step, true);
        matches!(done, Outcome::Present)
    };
    for (name, asks) in [
        ("runs", false),
        ("others", false),
        ("link", false),
        ("nobody", true),
        ("folder", true),
        ("broken", true),
        ("missing", true),
        ("", true),
        ("relative", true),
        ("near/relative", true),
        ("folder/tool", true),
        ("/bin/sh", true),
        ("/no/such/file", true),
        ("cd", true),
        ("if", true),
    ] {
        let shell = passes(&bash(&format!("command -v '{name}'")));
        fs::remove_file(&started).unwrap();
        assert_eq!(passes(&Action::OnPath(name.into())), shell, "{name}");
        assert_eq!(fs::remove_file(&started).is_ok(), asks, "{name}");
    }
}
