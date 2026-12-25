//! Upgrades with package managers that only record their calls, compared with Go: the commands, the
//! lines for people and the saved result.
#![cfg(unix)]
#![allow(clippy::panic, clippy::unwrap_used)]

mod support;

use std::collections::BTreeMap;
use std::fs;
use std::path::Path;
use std::process::Command;
use std::time::{Duration, Instant, UNIX_EPOCH};

use rig_config::{Manager, Period, Pin, Release};
use rig_native::records::StateFolder;
use rig_state::{Moment, Remembered, UpgradeOutcome, UpgradeResult};
use rig_system::{
    Call, Level, Programs, SelfUpgrade, SystemPrograms, Upgrade, UpgradeNote, Why, is_due,
};
use rig_tools::Interrupt;
use serde_json::{Value, json};
use support::{Dice, End, Script};

const UPGRADES: usize = 1500;
const SELF_UPGRADES: usize = 1500;

const RELEASES: [&str; 6] = ["0.9.0", "0.10.0", "0.10.1", "0.11.0", "1.0.0", "dev"];

fn end(code: i32, text: impl Into<String>) -> Value {
    json!({ "Code": code, "Text": text.into() })
}

fn failure(dice: &mut Dice) -> Value {
    if dice.hits(4) {
        return end(-1, "");
    }
    let progress = (0..dice.one(&[0, 3, 30])).map(|n| format!("mise tool{n} install\n"));
    let long = "ü".repeat(dice.one(&[0, 0, 0, 999, 1000, 1001, 1500]));
    let cause = dice.one(&["Error: no bottle", "  mise ERROR not trusted\r\n\nTrust it.", "", "x"]);
    let footer = "mise ERROR Version: 2026.9.18\nmise ERROR Run with --verbose or MISE_VERBOSE=1";
    let footer = if dice.hits(2) { footer } else { "" };
    end(1, format!("{}{long}{cause}\n{footer}", progress.collect::<String>()))
}

fn mise_tools(dice: &mut Dice) -> Value {
    let version = |dice: &mut Dice| {
        json!({
            "version": dice.one(&["1.0", "1.1", "2.0"]),
            "installed": !dice.hits(5), "active": !dice.hits(5), "requested_version": "1",
        })
    };
    let tools = ["go", "node", "Zig", "npm:<x>"].iter().filter(|_| !dice.hits(3)).copied();
    let tools: Vec<_> = tools.collect();
    let list = |dice: &mut Dice| (0..dice.below(3)).map(|_| version(dice)).collect::<Value>();
    tools
        .into_iter()
        .map(|tool| (tool.to_owned(), list(dice)))
        .collect::<serde_json::Map<_, _>>()
        .into()
}

fn output(dice: &mut Dice, manager: &str, lists_outdated: bool) -> Value {
    if dice.hits(6) {
        return failure(dice);
    }
    if dice.hits(30) {
        return end(0, dice.one(&["", "not json", "[1]"]));
    }
    let names = ["git", "wget", "jq"];
    let text = match (manager, lists_outdated) {
        ("mise", false) => mise_tools(dice),
        ("mise", true) => {
            let tools: Vec<_> = names.iter().filter(|_| dice.hits(2)).copied().collect();
            let versions = json!({ "current": dice.one(&["1", "2"]), "latest": "3", "bump": null });
            tools
                .into_iter()
                .map(|tool| (tool.to_owned(), versions.clone()))
                .collect::<serde_json::Map<_, _>>()
                .into()
        }
        (_, false) => {
            let formula = |name| {
                let kegs = (0..dice.below(3)).map(|n| json!({ "version": format!("1.{n}") }));
                let kegs = kegs.collect::<Vec<_>>();
                json!({
                    "name": name, "installed": kegs,
                    "linked_keg": dice.one(&[Value::Null, "1.0".into(), "2.0".into()]),
                })
            };
            json!({ "formulae": names.map(formula), "casks": [{ "token": "x" }] })
        }
        (_, true) => {
            let formulae: Vec<_> = names.iter().filter(|_| dice.hits(2)).copied().collect();
            let formula = |name| {
                json!({
                    "name": name, "installed_versions": dice.one(&[json!(["1"]), json!(["1", "2"])]),
                    "current_version": "3", "pinned": dice.hits(3), "pinned_version": null,
                })
            };
            json!({ "formulae": formulae.into_iter().map(formula).collect::<Vec<_>>() })
        }
    };
    end(0, text.to_string())
}

fn upgrade_case(dice: &mut Dice) -> Value {
    let manager = dice.one(&["mise", "brew-formulae"]);
    let is_preview = dice.hits(3);
    let ends: Vec<_> = (0..3).map(|_| output(dice, manager, is_preview)).collect();
    json!({ "Do": if is_preview { "preview" } else { "upgrade" }, "Managers": [manager], "Ends": ends })
}

fn self_case(dice: &mut Dice, installs: &Path) -> Value {
    let listed = |dice: &mut Dice| {
        if dice.hits(8) {
            return failure(dice);
        }
        let versions: Vec<_> = RELEASES.iter().filter(|_| !dice.hits(8)).collect();
        let list = versions.into_iter().map(|version| {
            json!({
                "version": version, "install_path": installs.join(version),
                "installed": dice.below(5) > 1, "active": dice.hits(3),
            })
        });
        end(0, list.collect::<Value>().to_string())
    };
    let release = dice.one(&["0.10.0", "0.10.0", "0.10.0", "0.10.1", "0.12.0"]);
    let version = |dice: &mut Dice| {
        let release = dice.one(&[release, release, release, "0.11.0", "dev (abc)"]);
        end(0, format!("aqt-rig version {release} (2026)\n"))
    };
    let mut ends = vec![listed(dice)];
    // What follows depends on what is installed, so both orders are played.
    if dice.hits(2) {
        ends.extend([if dice.hits(6) { failure(dice) } else { end(0, "") }, listed(dice)]);
    }
    ends.push(version(dice));
    ends.push(if dice.hits(3) { failure(dice) } else { end(0, "") });
    ends.push(listed(dice));
    let running = dice.one(&["0.9.0", "0.10.0", "0.10.0", "elsewhere"]);
    json!({
        "Do": dice.one(&["install", "follow", "follow", "binary"]),
        "Executable": installs.join(running).join("bin").join("aqt-rig"),
        "Release": release,
        "Pin": dice.one(&[">=0.10.0", "0.10.0", ">=0.9.0", "0.11.0"]),
        "Ends": ends,
    })
}

fn play(case: &Value) -> Value {
    let text = |name: &str| case[name].as_str().unwrap();
    let ends = case["Ends"].as_array().unwrap().iter().map(|end| {
        let text = end["Text"].as_str().unwrap().to_owned();
        match end["Code"].as_i64().unwrap() {
            0 => End::Prints(text),
            -1 => End::IsMissing,
            code => End::Exits(code.try_into().unwrap(), text),
        }
    });
    let programs = Script::new(ends.collect());
    let home = tempfile::tempdir().unwrap();
    let folder = StateFolder::of(home.path());
    let mut lines = Vec::new();
    let result: Result<Value, String> = match text("Do") {
        what @ ("upgrade" | "preview") => {
            let managers: Vec<Manager> = serde_json::from_value(case["Managers"].clone()).unwrap();
            let upgrade = Upgrade { programs: &programs, managers: &managers, limit: None };
            let mut tell = |note: UpgradeNote| {
                let level = match note.step.level() {
                    Level::Info => "0",
                    Level::Ok => "1",
                    Level::Warn => "2",
                    Level::Fail => "3",
                };
                lines.push(json!([level, note.manager.name(), note.step.to_string()]));
            };
            let ran = if what == "preview" {
                let ran = upgrade.preview(&mut tell);
                assert!(!folder.path().exists());
                ran
            } else {
                let at = Moment::new(UNIX_EPOCH + Duration::from_secs(1_790_000_000));
                let ran = upgrade.run(&folder, at, &mut tell).unwrap();
                let saved = rig_state::load(&folder).unwrap().upgrade;
                assert_eq!(saved, Some(Remembered::Read(ran.clone())));
                ran.managers
            };
            Ok(serde_json::to_value(ran).unwrap())
        }
        what => {
            let executable = Path::new(text("Executable"));
            let own = SelfUpgrade {
                programs: &programs,
                executable,
                running: None,
                folder: &folder,
                limit: None,
            };
            let release = Release::new(text("Release")).unwrap();
            let done = match what {
                "install" => own.install(&release).map(|path| path.to_str().unwrap().to_owned()),
                "follow" => own
                    .follow(&release, &Pin::parse(text("Pin")).unwrap())
                    .map(|done| format!("{} {}", done.binary.to_str().unwrap(), done.release)),
                _ => own.binary(&release).map(|path| path.to_str().unwrap().to_owned()),
            };
            done.map(Value::from).map_err(|error| error.to_string())
        }
    };
    let ran = programs.ran.take();
    json!({
        "Ran": ran,
        "Lines": if lines.is_empty() { Value::Null } else { lines.into() },
        "Result": result.as_ref().ok(),
        "Error": result.err().unwrap_or_default(),
    })
}

/// The parsers of the two programs say in other words what is wrong with JSON.
fn without_parser_words(answer: &Value) -> Value {
    let mut text = answer.to_string();
    for list in ["mise ls", "mise outdated", "brew info", "brew outdated"] {
        let marker = format!("read {list}: ");
        let mut out = String::new();
        let mut rest = text.as_str();
        while let Some((before, after)) = rest.split_once(&marker) {
            out += before;
            out += &marker;
            // Up to the end of the JSON text, which a parser's quotes are escaped in.
            let end = after
                .match_indices('"')
                .find(|(at, _)| !after[..*at].ends_with('\\'))
                .map_or(after.len(), |(at, _)| at);
            rest = &after[end..];
        }
        text = out + rest;
    }
    let text = text.replace(": executable file not found in $PATH", "");
    let mut answer: Value = serde_json::from_str(&text).unwrap();
    let error = answer["Error"].as_str().unwrap().to_lowercase();
    if error.contains("installs/1.0.0") && error.contains("no such file") {
        answer["Error"] = "the folder of 1.0.0 is gone".into();
    }
    answer
}

#[test]
fn upgrades_run_and_say_what_go_does() {
    let mut dice = Dice(11);
    let root = tempfile::tempdir().unwrap();
    // The folder for temporary files of macOS is behind a link, and a running program knows its real path.
    let installs = root.path().canonicalize().unwrap().join("installs");
    for release in RELEASES.iter().chain(&["elsewhere"]) {
        let bin = installs.join(release).join("bin");
        fs::create_dir_all(&bin).unwrap();
        fs::write(bin.join("aqt-rig"), "").unwrap();
    }
    fs::remove_dir_all(installs.join("1.0.0")).unwrap();
    let mut cases: Vec<_> = (0..UPGRADES).map(|_| upgrade_case(&mut dice)).collect();
    cases.extend((0..SELF_UPGRADES).map(|_| self_case(&mut dice, &installs)));
    let go = rig_oracle::ask(
        "./internal/upgrade",
        "TestOracleUpgrades",
        &serde_json::to_vec(&cases).unwrap(),
    );
    let go: Vec<Value> = serde_json::from_slice(&go).unwrap();
    assert_eq!(go.len(), cases.len());
    let mut seen: BTreeMap<String, usize> = BTreeMap::new();
    for (case, go) in cases.iter().zip(&go) {
        let (rust, go) = (without_parser_words(&play(case)), without_parser_words(go));
        assert_eq!(rust, go, "{case:#}");
        let ended = if go["Error"] == "" { "done" } else { "failed" };
        *seen.entry(format!("{} {ended}", case["Do"].as_str().unwrap())).or_default() += 1;
        for outcome in ["ran", "skipped", "failed"] {
            if go["Result"][0]["outcome"] == outcome {
                *seen.entry(outcome.into()).or_default() += 1;
            }
        }
    }
    println!("{seen:?}");
    let kinds = [
        "ran",
        "skipped",
        "failed",
        "install done",
        "install failed",
        "follow done",
        "follow failed",
        "binary done",
        "binary failed",
    ];
    for kind in kinds {
        assert!(seen.get(kind).is_some_and(|seen| *seen >= 25), "{kind}: {seen:?}");
    }
}

#[test]
fn a_package_manager_that_hangs_fails_at_its_limit() {
    let home = tempfile::tempdir().unwrap();
    let programs = Script::new(vec![
        End::Prints("{}".into()),
        End::HangsUntilItsLimit,
        End::Prints("{}".into()),
    ]);
    let limit = Some(Duration::from_hours(1));
    let upgrade = Upgrade { programs: &programs, managers: &[Manager::Mise], limit };
    let folder = StateFolder::of(home.path());
    let ran = upgrade.run(&folder, Moment::default(), &mut |_| {}).unwrap();
    assert_eq!(ran.managers[0].outcome, UpgradeOutcome::Failed);
    let message = ran.managers[0].message.as_deref();
    assert_eq!(message, Some("mise upgrade --yes: stopped after 1h0m0s"));
}

#[test]
fn a_program_ends_at_its_limit_with_what_it_started() {
    let home = tempfile::tempdir().unwrap();
    let programs = SystemPrograms::new(
        home.path().into(),
        std::env::vars_os().collect(),
        Interrupt::default(),
    );
    let script = "sleep 60 & echo $! > child; sleep 60";
    let limit = Duration::from_secs(1);
    let start = Instant::now();
    let error = programs.run(&Call::new("sh", ["-c", script]).within(Some(limit))).unwrap_err();
    assert_eq!(error.why, Why::Deadline(limit));
    assert!(start.elapsed() < Duration::from_secs(20), "{:?}", start.elapsed());
    let child = fs::read_to_string(home.path().join("child")).unwrap();
    let runs = || {
        let state = Command::new("ps").args(["-o", "stat=", "-p", child.trim()]).output().unwrap();
        let state = String::from_utf8(state.stdout).unwrap();
        !state.trim().is_empty() && !state.starts_with('Z')
    };
    while runs() {
        assert!(start.elapsed() < Duration::from_secs(20), "{child} still runs");
        std::thread::sleep(Duration::from_millis(20));
    }
}

/// The timer fires on a fixed beat, and each upgrade saves its start a few seconds after its firing,
/// sometimes sooner than the last one did.
#[test]
fn a_daily_upgrade_runs_at_the_same_firing_every_day() {
    let day = Duration::from_hours(24);
    let first = UNIX_EPOCH + Duration::from_secs(1_790_000_000);
    for interval in [Duration::from_hours(1), Duration::from_mins(5)] {
        let mut last: Option<UpgradeResult> = None;
        let mut starts = Vec::new();
        let firings = u32::try_from(10 * day.as_secs() / interval.as_secs()).unwrap();
        for firing in 0..firings {
            let late = Duration::from_secs([9, 6, 11, 5, 7][firing as usize % 5]);
            let at = Moment::new(first + interval * firing + late);
            if is_due(last.as_ref(), Period::Daily, interval, at) {
                starts.push(firing);
                last = Some(UpgradeResult { at, managers: Vec::new() });
            }
        }
        let a_day = u32::try_from(day.as_secs() / interval.as_secs()).unwrap();
        assert_eq!(starts, (0..10).map(|n| n * a_day).collect::<Vec<_>>());
    }
}
