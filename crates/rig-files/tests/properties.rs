//! Histories of runs on real files and records: what the profile declares changes, apps and the owner edit
//! in between, and runs are cut off. Two homes go through the same history, and only one has its runs cut
//! off, so nothing here repeats the rule. Each case has its own fixed seed.
#![cfg(unix)]
#![allow(clippy::unwrap_used)]

mod common;

use std::collections::BTreeMap;
use std::fs;
use std::panic::{AssertUnwindSafe, catch_unwind, resume_unwind};
use std::path::PathBuf;

use common::{Declared, Run, snapshot};
use fastrand::Rng;
use rig_files::{Consent, Point};
use rig_native::doc::{Change, Format, Path, Value, edit, lookup, parse};
use serde_json::{Value as Json, json};

const CASES: u64 = 24;
const RUNS: usize = 6;

const TARGETS: [(&str, &str); 3] =
    [("json", "~/.app/settings.json"), ("toml", "~/.app/config.toml"), ("text", "~/.note")];

fn format_of(format: &str) -> Option<Format> {
    match format {
        "json" => Some(Format::Json),
        "toml" => Some(Format::Toml),
        _ => None,
    }
}

/// What the profile declares. `a` and `t` are a value in one run and an object in another.
fn declared(rng: &mut Rng, format: &str) -> Json {
    if format == "text" {
        return json!(rng.choice(["ours 1\n", "ours 2\n", "ours\r\n3\r\n"]).unwrap());
    }
    let leaf = |rng: &mut Rng| {
        let value = match rng.u8(..5) {
            0 => json!([1, "two"]),
            1 => json!(rng.bool()),
            _ => json!(format!("ours {}", rng.u8(..3))),
        };
        match rng.u8(..3) {
            0 => value,
            n => {
                json!({"$rig": {"mode": if n == 1 { "enforce" } else { "local" }, "value": value}})
            }
        }
    };
    let mut doc = json!({});
    for key in ["a", "b", "t"] {
        match rng.u8(..5) {
            0 | 1 => doc[key] = leaf(rng),
            2 => doc[key] = json!({"x": leaf(rng)}),
            3 => doc[key] = json!({"x": leaf(rng), "y": {"z": leaf(rng)}}),
            _ => {}
        }
    }
    doc
}

/// The same keys with other values.
fn changed(doc: &Json) -> Json {
    match doc {
        Json::String(text) if text.starts_with("ours") => json!(format!("{text}, changed\n")),
        Json::Object(members) => {
            members.iter().map(|(key, value)| (key.clone(), changed(value))).collect()
        }
        Json::Array(_) | Json::Bool(_) | Json::Null | Json::Number(_) | Json::String(_) => {
            doc.clone()
        }
    }
}

/// What someone other than aqt-rig does to a file.
#[derive(Clone, Debug)]
enum Edit {
    Remove,
    Write(String),
    Key(Path, Option<Value>),
    /// The file does not parse until the next edit.
    Break,
}

fn edited(rng: &mut Rng, format: &str, next: &mut usize) -> Edit {
    *next += 1;
    let own = format!("own {next}");
    match (format_of(format), rng.u8(..12)) {
        (_, 0) => Edit::Remove,
        (None, _) => Edit::Write(own),
        (Some(_), 1) => Edit::Break,
        (Some(_), _) => {
            let paths: [&[&str]; 7] =
                [&["a"], &["a", "x"], &["b"], &["t"], &["t", "x"], &["t", "mine"], &["mine"]];
            let path = rng.choice(paths).unwrap().iter().map(ToString::to_string).collect();
            let value = (rng.u8(..5) > 0).then_some(Value::String(own));
            Edit::Key(Path(path), value)
        }
    }
}

fn file(run: &Run, target: &str) -> PathBuf {
    run.home.join(target.strip_prefix("~/").unwrap())
}

fn make(run: &Run, format: &str, target: &str, change: &Edit) {
    let file = file(run, target);
    fs::create_dir_all(file.parent().unwrap()).unwrap();
    let text = match change {
        Edit::Remove => return drop(fs::remove_file(file)),
        Edit::Write(text) => text.clone().into_bytes(),
        Edit::Break => b"{ not [ parsed\n".to_vec(),
        Edit::Key(path, value) => {
            let format = format_of(format).unwrap();
            let held = fs::read(&file).ok().filter(|text| parse(format, text).is_ok());
            let empty: &[u8] = if format == Format::Json { b"{}" } else { b"# mine\n" };
            let held = held.unwrap_or(empty.into());
            let change = Change { path: path.clone(), value: value.clone() };
            // An app that cannot put its key there leaves the file.
            edit(format, &held, &[change]).unwrap_or(held)
        }
    };
    fs::write(file, text).unwrap();
}

/// Applies what the run declares, each file up to that point, and says whether one was cut off there.
fn apply(run: &Run, agree: bool, cut: Option<Point>) -> bool {
    run.on_files(|mut files, declared| {
        let released = files.released(declared).unwrap().files;
        if agree {
            files.consent = Consent::to(files.questions(declared));
        }
        let was_cut = |file| {
            let mut passed = |point| {
                if Some(point) == cut {
                    resume_unwind(Box::new(point));
                }
            };
            let decided = files.decide(file);
            match catch_unwind(AssertUnwindSafe(|| decided.apply(&mut passed))) {
                Ok(_) => false,
                Err(at) if at.is::<Point>() => true,
                Err(broken) => resume_unwind(broken),
            }
        };
        released.iter().chain(declared).filter(|file| was_cut(*file)).count() > 0
    })
}

/// What the files hold at keys that no profile here ever names.
fn owners(run: &Run) -> Vec<Option<Value>> {
    let mut held = Vec::new();
    for (format, target) in TARGETS {
        let Some(format) = format_of(format) else { continue };
        let tree = fs::read(file(run, target)).ok().and_then(|text| parse(format, &text).ok());
        for key in [["mine"].into(), ["t", "mine"].into()] {
            held.push(tree.as_ref().and_then(|tree| lookup(tree, &key).cloned()));
        }
    }
    held
}

/// Compares two homes by the files that differ.
fn assert_same(is: &BTreeMap<String, String>, wanted: &BTreeMap<String, String>, why: &str) {
    let names = is.keys().chain(wanted.keys()).filter(|name| is.get(*name) != wanted.get(*name));
    let differ: BTreeMap<_, _> =
        names.map(|name| (name, (is.get(name), wanted.get(name)))).collect();
    assert!(differ.is_empty(), "{why}\nnow and wanted: {differ:#?}");
}

#[test]
fn a_history_with_runs_cut_off_ends_as_one_without() {
    let (mut was_cut, mut went_on, mut wrote) = (0, 0, 0);
    for case in 0..CASES {
        let mut rng = Rng::with_seed(case);
        let folder = tempfile::tempdir().unwrap();
        let homes = ["whole", "cut"].map(|name| Run::at(&folder.path().join(name)));
        let root = |run: &Run| snapshot(run.home.parent().unwrap());
        let (mut steps, mut next) = (vec![format!("case {case}")], 0);
        // The last run of the second home was cut off after its writes, and nobody did anything since.
        let (mut is_open, mut calls) = (false, Vec::<Declared>::new());
        for _ in 0..RUNS {
            for (format, target) in TARGETS {
                if !is_open && rng.bool() {
                    let change = edited(&mut rng, format, &mut next);
                    homes.iter().for_each(|run| make(run, format, target, &change));
                    steps.push(format!("{target}: {change:?}"));
                }
            }
            // A key that the cut run released still has its record, so declaring it again would ask first.
            if is_open {
                calls.iter_mut().for_each(|call| call.doc = changed(&call.doc));
            } else {
                let declares = TARGETS.into_iter().filter(|_| rng.u8(..4) > 0).collect::<Vec<_>>();
                let call = |(format, target): (&str, &str)| Declared {
                    target: target.into(),
                    format: format.into(),
                    when: Vec::new(),
                    doc: declared(&mut rng, format),
                };
                calls = declares.into_iter().map(call).collect();
            }
            let agree = rng.bool();
            let cut = rng.choice([Point::Claimed, Point::Written, Point::Based]).unwrap();
            steps.push(format!("agree {agree}, cut {cut:?}: {calls:?}"));
            let [whole, broken] =
                homes.each_ref().map(|run| Run { calls: calls.clone(), ..run.clone() });
            let why = || steps.join("\n");

            let before = (root(&whole), owners(&whole));
            apply(&whole, agree, None);
            let after = root(&whole);
            assert_eq!(owners(&whole), before.1, "a key nobody declared changed: {}", why());
            wrote += usize::from(after != before.0);

            let is_cut = apply(&broken, agree, Some(cut));
            was_cut += usize::from(is_cut);
            // What was written counts as aqt-rig's own, also when the next run declares other values.
            is_open = is_cut && cut != Point::Claimed && rng.bool();
            if is_open {
                went_on += 1;
                continue;
            }
            apply(&broken, agree, None);
            assert_same(&root(&broken), &after, &format!("a run cut off and the next: {}", why()));
            // Nobody is asked again, and what is as it should be stays.
            apply(&broken, false, None);
            assert_same(&root(&broken), &after, &format!("a second run: {}", why()));
        }
        // Nothing is declared any more. Settings keep their values, and no record stays, unless its file
        // cannot be read.
        for run in &homes {
            let settings = TARGETS.map(|(name, target)| {
                let text = fs::read(file(run, target)).ok();
                let format = format_of(name)?;
                if text.as_ref().is_some_and(|text| parse(format, text).is_err()) {
                    make(run, name, target, &Edit::Remove);
                    return None;
                }
                text
            });
            apply(run, false, None);
            for ((_, target), text) in TARGETS.iter().zip(settings) {
                let is_kept = text.is_none() || fs::read(file(run, target)).ok() == text;
                assert!(is_kept, "{target} lost a setting: {}", steps.join("\n"));
            }
            let kept: Vec<_> = root(run).into_keys().filter(|p| p.contains("/records/")).collect();
            assert!(kept.is_empty(), "{kept:?}: {}", steps.join("\n"));
        }
        assert_same(&root(&homes[1]), &root(&homes[0]), &format!("released: {}", steps.join("\n")));
    }
    let runs = CASES as usize * RUNS;
    let met = [was_cut, wrote, 4 * went_on];
    assert!(met.iter().all(|count| *count > runs / 2), "too rare in {runs} runs: {met:?}");
}
