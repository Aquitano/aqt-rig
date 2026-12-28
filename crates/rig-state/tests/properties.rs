//! The files that say what a machine is in the middle of: the rollback hold and `state.json`. A hold that
//! reads as none lets sync undo a rollback, and a part of the state that is lost takes what the machine
//! knows of its own links and steps with it. Each case has its own fixed seed.
#![allow(clippy::unwrap_used)]

use std::fs;
use std::path::PathBuf;
use std::time::Duration;

use fastrand::Rng;
use rig_config::{Action, Command, Manager, Shell};
use rig_files::{FileAction, FileChange};
use rig_native::records::{LinkRecord, StateFolder};
use rig_state::{
    ApplyResult, Changes, Event, ExtensionFailure, Extensions, Hold, HoldError, InstalledStep,
    LinkAction, LinkChange, ManagerUpgrade, Moment, Remembered, ReportResult, SelfUpgradeFailure,
    SkillAction, SkillChange, SkillLayout, State, StepChange, StepOutcome, SyncRecord, SyncResult,
    ToolChange, UpgradeOutcome, UpgradeResult, WantedRelease, WriterError, load, lock_to_write,
    update,
};
use rig_sync::{
    Code, Committed, Held, RepoPath, Report, Revision, Setting, SettingState, State as Ended,
    Stopped, Update, Waiting, Why,
};
use serde_json::{Map, Value, json};

const HOLDS: u64 = 40;
const STATES: u64 = 40;
const STEPS: usize = 12;

fn text(rng: &mut Rng) -> String {
    const PIECES: [&str; 9] = [
        "main",
        "a b",
        "\"\\",
        "\n\t\0",
        "<&>",
        "\u{2028}\u{7f}",
        "é\u{1f600}",
        "\u{feff}",
        "null",
    ];
    (0..rng.usize(1..4)).map(|_| rng.choice(PIECES).unwrap()).collect()
}

fn list<T>(rng: &mut Rng, make: impl Fn(&mut Rng) -> T) -> Vec<T> {
    (0..rng.usize(..3)).map(|_| make(rng)).collect()
}

fn maybe<T>(rng: &mut Rng, make: impl Fn(&mut Rng) -> T) -> Option<T> {
    rng.bool().then(|| make(rng))
}

fn path(rng: &mut Rng) -> PathBuf {
    PathBuf::from("/home/me").join(text(rng))
}

fn commit(rng: &mut Rng) -> String {
    let digits = rng.choice([40, 64]).unwrap();
    (0..digits).map(|_| rng.digit(16)).collect()
}

fn hold(rng: &mut Rng) -> Hold {
    Hold::new(path(rng), text(rng), commit(rng), text(rng))
}

/// What is in the place of the hold, as someone who follows each change knows it.
#[derive(Clone, Debug)]
enum Marker {
    Nothing,
    Holds(Hold),
    Damaged,
    Later,
}

/// Goes through the changes that rollback, resume, a crash of the disk, a later release and the owner make.
#[test]
fn only_a_marker_that_is_gone_lets_a_run_start() {
    let mut met = [0; 4];
    for case in 0..HOLDS {
        let mut rng = Rng::with_seed(case);
        let home = tempfile::tempdir().unwrap();
        let state = StateFolder::of(home.path());
        let file = Hold::path(&state);
        let lock = state.path().join("sync.lock");
        let mut marker = Marker::Nothing;
        let mut steps = vec![format!("case {case}")];
        for _ in 0..STEPS {
            marker = match (rng.u8(..10), marker) {
                (0..3, _) => {
                    let new = hold(&mut rng);
                    new.save(&state).unwrap();
                    assert!(new.is_switching, "a rollback starts by leaving the branch");
                    Marker::Holds(new)
                }
                (3 | 4, Marker::Holds(mut before)) => {
                    before.is_switching = !before.is_switching;
                    before.save(&state).unwrap();
                    Marker::Holds(before)
                }
                (5, _) => {
                    Hold::clear(&state).unwrap();
                    Marker::Nothing
                }
                // Refused before it is written, so what was there still counts.
                (6, before) => {
                    let mut bad = hold(&mut rng);
                    match rng.u8(..4) {
                        0 => bad.repo = PathBuf::new(),
                        1 => bad.branch.clear(),
                        2 => drop(bad.target.pop()),
                        _ => bad.target = rng.choice(["HEAD", "main", ""]).unwrap().into(),
                    }
                    assert!(matches!(bad.save(&state), Err(HoldError::Damaged { .. })));
                    before
                }
                (7, Marker::Holds(before)) => {
                    let whole = fs::read(&file).unwrap();
                    fs::write(&file, &whole[..rng.usize(..whole.len())]).unwrap();
                    steps.push(format!("cut off {before:?}"));
                    Marker::Damaged
                }
                (8, Marker::Holds(_)) => {
                    let mut later: Value =
                        serde_json::from_slice(&fs::read(&file).unwrap()).unwrap();
                    later["version"] = rng.u32(2..).into();
                    let field = rng.choice(["repo", "branch", "target", "profile"]).unwrap();
                    later[field] = json!({"of": "a later release"});
                    fs::write(&file, later.to_string()).unwrap();
                    Marker::Later
                }
                (_, before) => before,
            };
            steps.push(format!("{marker:?}"));
            let why = || steps.join("\n");

            // Another process knows only the folder.
            let state = StateFolder::of(home.path());
            let read = Hold::read(&state);
            let run = lock_to_write(&lock, &state);
            match &marker {
                Marker::Nothing => {
                    assert_eq!(read.unwrap(), None, "{}", why());
                    assert!(run.is_ok(), "{}", why());
                }
                Marker::Holds(hold) => {
                    assert_eq!(read.unwrap().as_ref(), Some(hold), "{}", why());
                    let is_held =
                        matches!(&run, Err(WriterError::Held { target }) if *target == hold.target);
                    assert!(is_held, "{}", why());
                }
                Marker::Damaged | Marker::Later => {
                    let is_later = matches!(read, Err(HoldError::Later { .. }));
                    assert_eq!(is_later, matches!(marker, Marker::Later), "{read:?}: {}", why());
                    assert!(matches!(run, Err(WriterError::Unreadable(_))), "{read:?}: {}", why());
                }
            }
            met[match marker {
                Marker::Nothing => 0,
                Marker::Holds(_) => 1,
                Marker::Damaged => 2,
                Marker::Later => 3,
            }] += 1;
        }
    }
    assert!(met.iter().all(|count| *count > 20), "too rare: {met:?}");
}

fn moment(rng: &mut Rng) -> Moment {
    let zone = rng.choice(["Z", "+01:00", "-09:30", "+05:45"]).unwrap();
    let part = rng.choice(["", ".5", ".000000001", ".123456"]).unwrap();
    let text = format!("20{:02}-12-26T{:02}:59:07{part}{zone}", rng.u8(20..40), rng.u8(..24));
    serde_json::from_value(text.into()).unwrap()
}

fn applied(rng: &mut Rng) -> ApplyResult {
    let step = |rng: &mut Rng| StepChange {
        name: text(rng),
        outcome: rng
            .choice([StepOutcome::Installed, StepOutcome::Failed, StepOutcome::Undone])
            .unwrap(),
        took: Duration::from_millis(rng.u64(..1 << 40)),
    };
    let link = |rng: &mut Rng| LinkChange {
        action: rng.choice([LinkAction::Made, LinkAction::Removed]).unwrap(),
        path: path(rng),
        source: maybe(rng, path),
        moved_to: maybe(rng, path),
    };
    let skill = |rng: &mut Rng| SkillChange {
        action: rng.choice([SkillAction::Linked, SkillAction::Unlinked]).unwrap(),
        agent: maybe(rng, text),
        skill: text(rng),
        path: path(rng),
        moved_to: maybe(rng, path),
    };
    let file = |rng: &mut Rng| FileChange {
        action: rng
            .choice([FileAction::GaveBack, FileAction::LinkReplaced, FileAction::SetAside])
            .unwrap(),
        target: text(rng),
        path: path(rng),
        moved_to: maybe(rng, path),
    };
    ApplyResult {
        started_at: maybe(rng, moment),
        at: moment(rng),
        unattended: rng.bool(),
        head: maybe(rng, commit).map(Revision::new),
        repo: maybe(rng, path),
        changes: Changes {
            steps: list(rng, step),
            links: list(rng, link),
            skills: list(rng, skill),
            files: list(rng, file),
        },
        failed: list(rng, text),
        held_back: list(rng, text),
        held_back_since: maybe(rng, moment),
        waiting: list(rng, text),
        in_the_way: list(rng, path),
        undo_waiting: list(rng, text),
        error: maybe(rng, text),
    }
}

fn synced(rng: &mut Rng) -> SyncResult {
    let state = rng
        .choice([Ended::Ok, Ended::Offline, Ended::Conflict, Ended::Blocked, Ended::PushFailed])
        .unwrap();
    let repo_path = |rng: &mut Rng| RepoPath::new(text(rng));
    let reason = |rng: &mut Rng| Stopped {
        files: list(rng, repo_path),
        ..Stopped::new(state, rng.choice([Code::FetchFailed, Code::Conflict]).unwrap(), text(rng))
    };
    let setting = |rng: &mut Rng| Setting {
        file: text(rng),
        key: text(rng),
        state: rng
            .choice([
                SettingState::Shared,
                SettingState::Conflict,
                SettingState::Held(Held::NoPush),
            ])
            .unwrap(),
    };
    SyncResult {
        at: moment(rng),
        report: Report {
            state,
            reason: maybe(rng, reason),
            committed: list(rng, |rng| Committed {
                skill: maybe(rng, text),
                file: maybe(rng, repo_path),
                hash: maybe(rng, commit).map(Revision::new),
            }),
            waiting: list(rng, |rng| Waiting {
                path: repo_path(rng),
                why: rng.choice([Why::Quiet, Why::NestedRepo]).unwrap(),
            }),
            update: rng.choice([None, Some(Update::FastForward), Some(Update::Merge)]).unwrap(),
            incoming: rng.usize(..3),
            pushed: rng.usize(..3),
            held: rng.usize(..3),
            held_by: list(rng, repo_path),
            local_only: rng.bool(),
            settings: list(rng, setting),
        },
        wanted: maybe(rng, |rng| WantedRelease { release: text(rng), repo: maybe(rng, path) }),
        apply: maybe(rng, applied),
    }
}

fn links(rng: &mut Rng) -> Vec<LinkRecord> {
    list(rng, |rng| LinkRecord { path: path(rng), source: path(rng), moved_to: maybe(rng, path) })
}

const PARTS: [&str; 12] = [
    "links",
    "skill_links",
    "apply",
    "sync",
    "upgrade",
    "self_upgrade",
    "skills",
    "report",
    "extensions",
    "unchanged",
    "installed",
    "linked",
];

/// Changes one part, as the run that owns it does.
fn change(rng: &mut Rng, part: &str, state: &mut State) {
    match part {
        "links" => state.links = links(rng),
        "skill_links" => state.skill_links = links(rng),
        "apply" => state.save_apply(applied(rng)),
        "sync" => {
            let before = state.sync.take();
            state.sync = Some(if rng.bool() {
                SyncRecord::started(before, moment(rng))
            } else {
                SyncRecord::ended(before, synced(rng))
            });
        }
        "upgrade" => {
            let manager = |rng: &mut Rng| ManagerUpgrade {
                manager: rng.choice([Manager::Mise, Manager::BrewFormulae]).unwrap(),
                outcome: rng.choice([UpgradeOutcome::Ran, UpgradeOutcome::Skipped]).unwrap(),
                message: maybe(rng, text),
                changed: list(rng, |rng| ToolChange {
                    tool: text(rng),
                    from: text(rng),
                    to: String::new(),
                }),
            };
            let result = UpgradeResult { at: moment(rng), managers: list(rng, manager) };
            state.upgrade = Some(Remembered::Read(result));
        }
        "self_upgrade" => {
            state.self_upgrade = maybe(rng, |rng| SelfUpgradeFailure {
                release: text(rng),
                at: moment(rng),
                error: text(rng),
            });
        }
        "skills" => {
            state.skills =
                maybe(rng, |rng| SkillLayout { source: path(rng), dirs: list(rng, path) });
        }
        "report" => state.report = Some(ReportResult { at: moment(rng), error: maybe(rng, text) }),
        "extensions" => {
            let mut extensions = Extensions::new(commit(rng), text(rng));
            extensions.failed = list(rng, |rng| {
                let (name, event) = (text(rng), rng.choice([Event::Sync, Event::Init]).unwrap());
                Remembered::Read(ExtensionFailure {
                    name,
                    event,
                    error: text(rng),
                    at: moment(rng),
                })
            });
            state.extensions = Some(extensions);
        }
        "unchanged" => {
            state.unchanged = list(rng, |rng| (text(rng), text(rng))).into_iter().collect()
        }
        "linked" => state.linked = list(rng, |rng| (text(rng), text(rng))).into_iter().collect(),
        "installed" => {
            let command = |rng: &mut Rng| Command { shell: Shell::Bash, text: text(rng) };
            state.installed = list(rng, |rng| {
                let run = Action::Command(command(rng));
                let mut step = InstalledStep::new(text(rng), text(rng), &run, &command(rng));
                step.released = rng.bool();
                step.with_check(&Action::Exists(text(rng)))
            });
        }
        _ => unreachable!("{part}"),
    }
}

/// The parts that this release reads, without the file they came from.
fn read(state: &State) -> Vec<String> {
    let State { links, apply, sync, upgrade, self_upgrade, skills, skill_links, .. } = state;
    let State { report, extensions, unchanged, installed, linked, .. } = state;
    vec![
        format!("{links:?}"),
        format!("{skill_links:?}"),
        format!("{apply:?}"),
        format!("{sync:?}"),
        format!("{upgrade:?}"),
        format!("{self_upgrade:?}"),
        format!("{skills:?}"),
        format!("{report:?}"),
        format!("{extensions:?}"),
        format!("{unchanged:?}"),
        format!("{installed:?}"),
        format!("{linked:?}"),
    ]
}

/// A file that a later release wrote, in words that this one keeps without reading them.
fn later(rng: &mut Rng) -> Map<String, Value> {
    let parts = json!({
        "apply": {"at": "2026-12-23T10:00:00Z", "speed": 1.50, "changes": {"steps": [{"outcome": "paused"}]}},
        "sync": {"last": {"state": "asleep"}, "first_attempt_at": "2026-12-20T10:00:00Z", "naps": 12_345_678_901_234_567_890_u64},
        "upgrade": {"at": "2026-12-23T10:00:00Z", "managers": [{"manager": "winget"}]},
        "extensions": {"commit": "abc", "folder": "1", "signed": 1.0, "failed": [{"event": "nap"}]},
        "installed": [{"name": "s", "profile": "p", "run": {"kind": "wasm", "arg": "x"}, "undo": {"kind": "wasm", "arg": "y"}, "retries": 2.0}],
        "dreams": {"b": 1e2, "a": [2.50, null, "<&>"]},
    });
    let Value::Object(parts) = parts else { unreachable!() };
    parts.into_iter().filter(|_| rng.bool()).collect()
}

#[test]
fn a_change_of_one_part_of_the_state_is_read_back_and_leaves_every_other() {
    for case in 0..STATES {
        let mut rng = Rng::with_seed(case);
        let home = tempfile::tempdir().unwrap();
        let folder = StateFolder::of(home.path());
        let file = folder.path().join("state.json");
        let written =
            || -> Map<String, Value> { serde_json::from_slice(&fs::read(&file).unwrap()).unwrap() };
        fs::create_dir_all(folder.path()).unwrap();
        fs::write(&file, Value::Object(later(&mut rng)).to_string()).unwrap();
        for step in 0..STEPS {
            let part = rng.choice(PARTS).unwrap();
            let (before, mut wanted) = (written(), Vec::new());
            update(&folder, |state| {
                change(&mut rng, part, state);
                wanted = read(state);
            })
            .unwrap();
            let why = format!("case {case}, step {step} changes {part}");
            assert_eq!(read(&load(&folder).unwrap()), wanted, "{why}");
            let after = written();
            for name in before.keys().chain(after.keys()).filter(|name| *name != part) {
                let text = |parts: &Map<String, Value>| parts.get(name).map(ToString::to_string);
                assert_eq!(text(&after), text(&before), "{why} and {name}");
            }
            let bytes = fs::read(&file).unwrap();
            update(&folder, |_| {}).unwrap();
            assert_eq!(fs::read(&file).unwrap(), bytes, "{why}: a second save writes otherwise");
        }
    }
}
