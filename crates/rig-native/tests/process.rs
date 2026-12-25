#![allow(clippy::unwrap_used)]

use std::collections::BTreeMap;
use std::ffi::{OsStr, OsString};
use std::fs;
use std::io::{Read, Write};
use std::path::Path;
use std::process::{Command, Stdio, exit};
use std::sync::atomic::{AtomicUsize, Ordering};
use std::sync::{Arc, mpsc};
use std::thread::sleep;
use std::time::{Duration, Instant};

use rig_native::process::{
    Captured, Containment, Failure, Input, Limits, OUTPUT_WAIT, Output, Sink, Stream, Streams,
    Terminal, environment, find, run, start, tool_path,
};
use serde_json::{Value, json};

const ROLE: &str = "RIG_NATIVE_TEST_ROLE";
const LATE: Duration = Duration::from_secs(3);
/// What a pipe holds on every system, and more than a watch gets at once.
const PIECES: usize = 60_000;

/// This test program in another role, so the tests need no shell.
fn role(name: &str, folder: &Path) -> Command {
    let mut command = Command::new(std::env::current_exe().unwrap());
    command.args(["--exact", "plays_a_role", "--nocapture"]).env(ROLE, name).current_dir(folder);
    command
}

#[test]
fn plays_a_role() {
    let Ok(name) = std::env::var(ROLE) else { return };
    let here = std::env::current_dir().unwrap();
    let quiet = |name| {
        let mut child = role(name, &here);
        child.stdin(Stdio::null()).stdout(Stdio::null()).stderr(Stdio::null()).spawn().unwrap()
    };
    match name.as_str() {
        "writes late" => {
            fs::write("started", "").unwrap();
            sleep(LATE);
            fs::write("late", "").unwrap();
        }
        "holds the output" => sleep(OUTPUT_WAIT * 2),
        "holds the streams and uses them late" => {
            sleep(OUTPUT_WAIT + LATE);
            let mut input = Vec::new();
            std::io::stdin().read_to_end(&mut input).unwrap();
            let heard = writeln!(std::io::stdout(), "late").is_ok();
            fs::write("late", format!("{heard} {}", input.len())).unwrap();
        }
        "leaves its streams to its child" => {
            drop(role("holds the streams and uses them late", &here).spawn().unwrap());
        }
        "takes turns" => {
            println!();
            for turn in 0..200 {
                println!("out {turn}");
                eprintln!("err {turn}");
            }
        }
        "hands its own streams on" => {
            let own = || Streams { input: Input::Own, output: Sink::Own, watch: None };
            let begin = |name| start(role(name, &here), limits(Some(60), MAY_OUTLIVE), own());
            begin("repeats its input").unwrap().wait().unwrap();
            let output = begin("takes turns").unwrap().wait().unwrap();
            assert_eq!(output, Output::default());
            let began = Instant::now();
            begin("leaves its output to its child").unwrap().wait().unwrap();
            assert!(began.elapsed() < OUTPUT_WAIT, "it waited for output that is not its own");
        }
        "hands both outputs to its standard error" => {
            let streams = Streams { output: Sink::OwnStderr, ..Streams::default() };
            let running = start(role("takes turns", &here), limits(Some(60), MAY_OUTLIVE), streams);
            assert_eq!(running.unwrap().wait().unwrap(), Output::default());
        }
        #[cfg(unix)]
        "runs a program" => {
            run(role("takes turns", &here), limits(Some(60), MAY_OUTLIVE)).unwrap();
        }
        "waits for its child" => drop(quiet("writes late").wait()),
        "leaves its child" => {
            drop(quiet("writes late"));
            while !Path::new("started").exists() {
                sleep(Duration::from_millis(10));
            }
        }
        "leaves its output to its child" | "fails and leaves its output to its child" => {
            drop(role("holds the output", &here).spawn().unwrap());
            println!("done");
            exit(if name.starts_with("fails") { 3 } else { 0 });
        }
        "says so and waits for its child" => {
            println!("it runs");
            drop(quiet("writes late").wait());
        }
        "repeats its input" => {
            let mut input = Vec::new();
            std::io::stdin().read_to_end(&mut input).unwrap();
            fs::write("input", input).unwrap();
        }
        #[cfg(unix)]
        "says where it stands" => {
            use rustix::process::{getpgid, getpid, getsid};
            let stands = [getpid(), getpgid(None).unwrap(), getsid(None).unwrap()];
            fs::write("stands", stands.map(|id| id.to_string()).join(" ")).unwrap();
        }
        "writes more than a piece" => std::io::stdout().write_all(&[b'x'; PIECES]).unwrap(),
        #[cfg(unix)]
        "leaves its output to a daemon" => {
            use std::os::unix::process::CommandExt;
            drop(role("becomes a daemon", &here).process_group(0).spawn().unwrap());
            while !Path::new("daemon").exists() {
                sleep(Duration::from_millis(10));
            }
        }
        #[cfg(unix)]
        "becomes a daemon" => {
            fs::write("daemon", "").unwrap();
            sleep(OUTPUT_WAIT * 2);
        }
        "floods" => {
            std::io::stdout().write_all(&vec![b'x'; 1_000_000]).unwrap();
            eprintln!("why it failed");
            exit(7);
        }
        other => panic!("no role {other}"),
    }
    exit(0);
}

fn limits(deadline: Option<u64>, terminal: Terminal) -> Limits {
    Limits { deadline: deadline.map(Duration::from_secs), terminal, output: 100_000 }
}

const MAY_OUTLIVE: Terminal = Terminal::OwnGroup(Containment::MayOutlive);
const ENDS: Terminal = Terminal::OwnGroup(Containment::EndsWithProgram);

/// Whether the child's child lived on after its program ended.
fn wrote_late(folder: &Path) -> bool {
    sleep(LATE + Duration::from_secs(1));
    folder.join("late").exists()
}

#[test]
fn a_deadline_ends_what_the_program_started() {
    for (terminal, late) in [
        (MAY_OUTLIVE, false),
        (Terminal::Detached(Containment::MayOutlive), false),
        (Terminal::Shared, true),
    ] {
        let folder = tempfile::tempdir().unwrap();
        let error =
            run(role("waits for its child", folder.path()), limits(Some(2), terminal)).unwrap_err();
        assert!(matches!(error.failure, Failure::Deadline(_)), "{error}");
        assert_eq!(error.code(), None);
        assert!(folder.path().join("started").exists(), "the child was never started");
        assert_eq!(wrote_late(folder.path()), late, "{terminal:?}");
    }
}

#[test]
fn another_thread_cancels_a_program_once_its_output_says_it_runs() {
    let folder = tempfile::tempdir().unwrap();
    let (said, heard) = mpsc::channel();
    let watch = move |stream: Stream, piece: &[u8]| {
        let _ = said.send((stream, String::from_utf8_lossy(piece).into_owned()));
    };
    let streams = Streams { watch: Some(Arc::new(watch)), ..Streams::default() };
    let command = role("says so and waits for its child", folder.path());
    let running = start(command, limits(None, MAY_OUTLIVE), streams).unwrap();
    let cancel = running.canceller();
    let other = std::thread::spawn(move || {
        let mut text = String::new();
        while !text.contains("it runs") {
            let (stream, piece) = heard.recv().unwrap();
            assert_eq!(stream, Stream::Stdout);
            text += &piece;
        }
        cancel.cancel();
        cancel
    });
    let error = running.wait().unwrap_err();
    assert!(matches!(error.failure, Failure::Cancelled), "{error}");
    assert!(String::from_utf8_lossy(&error.output.stdout.kept).contains("it runs"));
    other.join().unwrap().cancel();
    assert!(!wrote_late(folder.path()), "a child outlived the cancel");
}

#[test]
fn input_reaches_the_program_and_one_that_ignores_it_ends_as_usual() {
    let folder = tempfile::tempdir().unwrap();
    let input = b"0123456789".repeat(100_000);
    let streams = || Streams { input: Input::Bytes(input.clone()), ..Streams::default() };
    let begin =
        |name| start(role(name, folder.path()), limits(Some(60), MAY_OUTLIVE), streams()).unwrap();
    begin("repeats its input").wait().unwrap();
    assert!(fs::read(folder.path().join("input")).unwrap() == input);
    assert_eq!(begin("floods").wait().unwrap_err().code(), Some(7));
}

#[cfg(unix)]
#[test]
fn a_program_stands_to_the_terminal_as_asked() {
    use rustix::process::{getpgid, getsid};

    let ours = [getpgid(None).unwrap(), getsid(None).unwrap()].map(|id| id.to_string());
    for (terminal, own_group, own_session) in [
        (Terminal::Shared, false, false),
        (MAY_OUTLIVE, true, false),
        (Terminal::Detached(Containment::MayOutlive), true, true),
    ] {
        let folder = tempfile::tempdir().unwrap();
        run(role("says where it stands", folder.path()), limits(Some(60), terminal)).unwrap();
        let stands = fs::read_to_string(folder.path().join("stands")).unwrap();
        let [id, group, session] = stands.split(' ').collect::<Vec<_>>()[..] else { panic!() };
        assert_eq!(group, if own_group { id } else { &ours[0] }, "{terminal:?}");
        assert_eq!(session, if own_session { id } else { &ours[1] }, "{terminal:?}");
    }
}

#[test]
fn a_contained_program_takes_its_children_with_it_and_another_leaves_them() {
    for (terminal, deadline, late) in
        [(ENDS, Some(60), false), (ENDS, None, false), (MAY_OUTLIVE, Some(60), true)]
    {
        let folder = tempfile::tempdir().unwrap();
        run(role("leaves its child", folder.path()), limits(deadline, terminal)).unwrap();
        assert_eq!(wrote_late(folder.path()), late, "{terminal:?} {deadline:?}");
    }
}

#[test]
fn a_started_program_that_nobody_waits_for_ends_with_its_children() {
    let folder = tempfile::tempdir().unwrap();
    let running =
        start(role("waits for its child", folder.path()), limits(None, ENDS), Streams::default())
            .unwrap();
    while !folder.path().join("started").exists() {
        sleep(Duration::from_millis(10));
    }
    drop(running);
    assert!(!wrote_late(folder.path()), "a child outlived the handle");
}

#[test]
fn output_a_child_holds_is_waited_for_only_so_long() {
    let folder = tempfile::tempdir().unwrap();
    let leaves = || role("leaves its output to its child", folder.path());
    let fails = role("fails and leaves its output to its child", folder.path());

    let began = Instant::now();
    let error = run(fails, limits(Some(60), ENDS)).unwrap_err();
    assert_eq!(error.code(), Some(3), "{error}");
    assert!(String::from_utf8_lossy(&error.output.stdout.kept).contains("done\n"));
    assert!(began.elapsed() < OUTPUT_WAIT, "ending the child did not let go of the output");

    let error = run(leaves(), limits(Some(2), MAY_OUTLIVE)).unwrap_err();
    assert!(matches!(error.failure, Failure::Deadline(_)), "{error}");

    let error = run(leaves(), limits(Some(60), MAY_OUTLIVE)).unwrap_err();
    assert!(matches!(error.failure, Failure::OutputHeld), "{error}");

    run(leaves(), limits(None, Terminal::Shared)).unwrap();
}

#[test]
fn limits_hold_while_nobody_waits_and_a_late_wait_finds_what_happened() {
    let folders = [(); 3].map(|()| tempfile::tempdir().unwrap());
    let begin = |name, at: usize, deadline, terminal| {
        let command = role(name, folders[at].path());
        start(command, limits(deadline, terminal), Streams::default()).unwrap()
    };
    let slow = begin("waits for its child", 0, Some(1), MAY_OUTLIVE);
    let contained = begin("leaves its child", 1, None, ENDS);
    let quick = begin("takes turns", 2, Some(2), MAY_OUTLIVE);
    assert!(!wrote_late(folders[0].path()), "the deadline waited for a caller");
    assert!(folders[1].path().join("started").exists(), "the child was never started");
    assert!(!folders[1].path().join("late").exists(), "a child outlived its program");
    let error = slow.wait().unwrap_err();
    assert!(matches!(error.failure, Failure::Deadline(_)), "{error}");
    contained.wait().unwrap();
    quick.wait().unwrap();
}

#[test]
fn the_pipes_close_when_the_wait_for_output_ends() {
    let folder = tempfile::tempdir().unwrap();
    let pieces = Arc::new(AtomicUsize::new(0));
    let count = Arc::clone(&pieces);
    let watch = move |_: Stream, _: &[u8]| {
        count.fetch_add(1, Ordering::SeqCst);
    };
    let given = 10_000_000;
    let streams = Streams {
        input: Input::Bytes(vec![b'x'; given]),
        watch: Some(Arc::new(watch)),
        ..Streams::default()
    };
    let command = role("leaves its streams to its child", folder.path());
    let error = start(command, limits(Some(60), MAY_OUTLIVE), streams).unwrap().wait().unwrap_err();
    assert!(matches!(error.failure, Failure::OutputHeld), "{error}");
    assert_eq!(Arc::strong_count(&pieces), 1, "a reader is left");
    let before = pieces.load(Ordering::SeqCst);
    let late = folder.path().join("late");
    let began = Instant::now();
    while fs::read(&late).map_or(0, |text| text.len()) == 0 {
        assert!(began.elapsed() < LATE * 5, "the child still waits for its input");
        sleep(Duration::from_millis(50));
    }
    let late = fs::read_to_string(late).unwrap();
    let (heard, read) = late.split_once(' ').unwrap();
    assert_eq!(heard, "false", "someone still took output");
    assert!(read.parse::<usize>().unwrap() < given, "someone still gave input");
    assert_eq!(pieces.load(Ordering::SeqCst), before);
}

#[test]
fn output_behind_a_slow_watch_is_kept_and_held_by_nobody() {
    let folder = tempfile::tempdir().unwrap();
    for terminal in [ENDS, MAY_OUTLIVE] {
        let slow = |_: Stream, _: &[u8]| sleep(Duration::from_millis(2500));
        let streams = Streams { watch: Some(Arc::new(slow)), ..Streams::default() };
        let command = role("writes more than a piece", folder.path());
        let output = start(command, limits(Some(60), terminal), streams).unwrap().wait().unwrap();
        let kept = output.stdout.kept.iter().filter(|byte| **byte == b'x').count();
        assert!(kept >= PIECES, "{terminal:?} kept {kept}");
    }
}

#[test]
fn a_watch_that_blocks_holds_neither_a_wait_nor_a_drop() {
    let folder = tempfile::tempdir().unwrap();
    for drops in [false, true] {
        let (release, blocked) = mpsc::channel::<()>();
        let (blocked, calls) = (std::sync::Mutex::new(blocked), Arc::new(AtomicUsize::new(0)));
        let count = Arc::clone(&calls);
        let watch = move |_: Stream, _: &[u8]| {
            count.fetch_add(1, Ordering::SeqCst);
            let _ = blocked.lock().unwrap().recv();
        };
        let streams = Streams { watch: Some(Arc::new(watch)), ..Streams::default() };
        let command = role("writes more than a piece", folder.path());
        let running = start(command, limits(Some(60), MAY_OUTLIVE), streams).unwrap();
        while calls.load(Ordering::SeqCst) == 0 {
            sleep(Duration::from_millis(10));
        }
        let began = Instant::now();
        if drops {
            drop(running);
        } else {
            let kept = running.wait().unwrap().stdout.kept;
            assert!(kept.len() >= PIECES, "kept {}", kept.len());
        }
        assert!(began.elapsed() < OUTPUT_WAIT + LATE, "it waited for the watch");
        let before = calls.load(Ordering::SeqCst);
        drop(release);
        while Arc::strong_count(&calls) > 1 {
            assert!(began.elapsed() < OUTPUT_WAIT * 4, "the thread of the watch never ended");
            sleep(Duration::from_millis(10));
        }
        assert_eq!(calls.load(Ordering::SeqCst), before, "the watch was called again");
    }
}

#[cfg(unix)]
#[test]
fn a_contained_program_that_ended_in_time_succeeds_while_a_daemon_has_its_output() {
    let folder = tempfile::tempdir().unwrap();
    run(role("leaves its output to a daemon", folder.path()), limits(Some(3), ENDS)).unwrap();
}

#[cfg(unix)]
#[allow(unsafe_code)]
#[test]
fn a_program_succeeds_below_a_parent_that_ignores_its_children() {
    use std::os::unix::process::CommandExt;

    let folder = tempfile::tempdir().unwrap();
    let mut command = role("runs a program", folder.path());
    // SAFETY: between fork and exec this makes one system call and takes no memory or lock.
    unsafe {
        command.pre_exec(|| {
            libc::signal(libc::SIGCHLD, libc::SIG_IGN);
            Ok(())
        });
    }
    let output = command.output().unwrap();
    assert!(output.status.success(), "{}", String::from_utf8_lossy(&output.stderr));
}

/// Whether `text` has the lines of "takes turns" in the order they were written.
fn in_turn(text: &[u8]) -> bool {
    let text = String::from_utf8_lossy(text);
    let turns = |line: &&str| line.starts_with("out ") || line.starts_with("err ");
    let wanted = (0..200).flat_map(|turn| [format!("out {turn}"), format!("err {turn}")]);
    text.lines().filter(turns).eq(wanted)
}

#[test]
fn both_outputs_through_one_pipe_keep_their_order() {
    let folder = tempfile::tempdir().unwrap();
    let begin = |name, input: &[u8]| {
        let input = Input::Bytes(input.to_vec());
        let streams = Streams { input, output: Sink::Merged, watch: None };
        start(role(name, folder.path()), limits(Some(60), MAY_OUTLIVE), streams).unwrap()
    };
    let output = begin("takes turns", b"").wait().unwrap();
    assert!(in_turn(&output.stdout.kept), "{}", String::from_utf8_lossy(&output.stdout.kept));
    assert_eq!(output.stderr, Captured::default());

    // The program in between hands its streams on. Its last child still holds the output.
    let error = begin("hands its own streams on", b"given").wait().unwrap_err();
    assert!(matches!(error.failure, Failure::OutputHeld), "{error}");
    assert!(in_turn(&error.output.stdout.kept), "{error:?}");
    assert_eq!(fs::read(folder.path().join("input")).unwrap(), b"given");
}

#[test]
fn both_outputs_can_go_to_the_own_standard_error() {
    let folder = tempfile::tempdir().unwrap();
    let command = role("hands both outputs to its standard error", folder.path());
    let output = run(command, limits(Some(60), MAY_OUTLIVE)).unwrap();
    assert!(in_turn(&output.stderr.kept), "{output:?}");
    assert!(!String::from_utf8_lossy(&output.stdout.kept).contains("out "), "{output:?}");
}

#[test]
fn a_failure_carries_its_code_and_the_output_up_to_the_limit() {
    let folder = tempfile::tempdir().unwrap();
    let error = run(role("floods", folder.path()), limits(None, Terminal::Shared)).unwrap_err();
    assert_eq!(error.code(), Some(7));
    assert_eq!(error.output.stdout.kept.len(), 100_000);
    assert!(error.output.stdout.dropped >= 900_000);
    assert!(error.to_string().ends_with(": why it failed"), "{error}");

    let missing = Command::new(folder.path().join("no such program"));
    let error = run(missing, limits(Some(1), ENDS)).unwrap_err();
    assert!(matches!(error.failure, Failure::Start(_)), "{error}");
}

#[test]
fn programs_are_found_and_get_their_variables_as_in_go() {
    let home = tempfile::tempdir().unwrap();
    let at = |name: &str| home.path().join(name);
    let add = |path: &str, runs: bool| {
        fs::create_dir_all(at(path).parent().unwrap()).unwrap();
        fs::write(at(path), "").unwrap();
        #[cfg(unix)]
        fs::set_permissions(
            at(path),
            std::os::unix::fs::PermissionsExt::from_mode(if runs { 0o755 } else { 0o644 }),
        )
        .unwrap();
        #[cfg(windows)]
        let _ = runs;
    };
    for (path, runs) in [
        (".local/bin/tool", false),
        (".local/bin/both.exe", true),
        (".local/share/mise/shims/tool", true),
        (".local/share/mise/shims/tool.exe", true),
        ("bin/both", true),
        ("bin/both.exe", true),
        ("bin/script.cmd", true),
        ("local/mise/shims/late.EXE", true),
    ] {
        add(path, runs);
    }
    let separator = if cfg!(windows) { ";" } else { ":" };
    let path = [".", "relative/bin", "", at("gone").to_str().unwrap(), at("bin").to_str().unwrap()]
        .join(separator);
    let set = [("PATH", "/set"), ("OP_TOKEN", "given"), ("ADDED", "")];
    let environ = [
        ("PATH", "/old"),
        ("Path", "/other case"),
        ("OP_SERVICE_ACCOUNT_TOKEN", "secret"),
        ("op_token", "secret"),
        ("OP_TOKEN_NOT", "kept"),
        ("KEPT", "a=b"),
    ];
    let programs = ["tool", "both", "both.exe", "script", "late", "none"];

    for pathext in [None, Some(".EXE;.CMD")] {
        let mut env = BTreeMap::from([
            ("PATH", path.clone()),
            ("LOCALAPPDATA", at("local").to_str().unwrap().to_owned()),
        ]);
        env.extend(pathext.map(|known| ("PATHEXT", known.to_owned())));
        let question = json!({
            "home": home.path(), "env": env, "programs": programs,
            "environ": environ.map(|(name, value)| format!("{name}={value}")),
            "set": BTreeMap::from(set),
        });
        let answer = rig_oracle::ask(
            "./internal/command",
            "TestOracleTools",
            question.to_string().as_bytes(),
        );

        let env = |name: &str| env.get(name).map(OsString::from);
        let path = tool_path(home.path(), env);
        let found =
            programs.map(|program| find(OsStr::new(program), &path, env).unwrap_or_default());
        let from = environ.map(|(name, value)| (name.into(), value.into()));
        let mut ours: Vec<_> =
            environment(from, &set.map(|(name, value)| (name, OsStr::new(value))))
                .into_iter()
                .map(|(name, value)| {
                    format!("{}={}", name.to_str().unwrap(), value.to_str().unwrap())
                })
                .collect();
        ours.sort();
        let ours = json!({"path": path.to_str().unwrap(), "found": found, "environ": ours});
        assert_eq!(serde_json::from_slice::<Value>(&answer).unwrap(), ours);
    }
}
