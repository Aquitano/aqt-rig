//! Evaluates the same repos with the Go code and compares plans, files, and what is wrong at which line.
#![allow(clippy::unwrap_used)]

mod repos;

use std::collections::{BTreeMap, BTreeSet};
use std::path::{Path, PathBuf};

use repos::{Repo, copy, module_repo, small_repos};
use rig_script::{BuildError, Built, Limits, evaluate};
use serde::Deserialize;
use serde_json::value::RawValue;

#[derive(Debug, Deserialize)]
struct GoProblem {
    file: String,
    line: u32,
    message: String,
}

#[derive(Debug, Deserialize)]
struct Answer {
    plan: Option<Box<RawValue>>,
    files: Option<Vec<String>>,
    missing: Option<Vec<String>>,
    printed: String,
    error: String,
    problem: Option<GoProblem>,
}

/// The text with the column of each file:line:column as `?`, and those columns.
fn without_columns(text: &str) -> (String, Vec<String>) {
    let mut parts = text.split(':').map(str::to_owned).collect::<Vec<_>>();
    let mut columns = Vec::new();
    for at in 2..parts.len() {
        let digits = parts[at].bytes().take_while(u8::is_ascii_digit).count();
        let line =
            !parts[at - 1].is_empty() && parts[at - 1].bytes().all(|byte| byte.is_ascii_digit());
        if digits > 0
            && line
            && [".ts", ".js", ".mjs", ".mts"].iter().any(|end| parts[at - 2].ends_with(end))
            && !parts[at - 2].is_empty()
        {
            columns.push(parts[at][..digits].to_owned());
            parts[at].replace_range(..digits, "?");
        }
    }
    (parts.join(":"), columns)
}

/// Where the Rust code differs from Go, and why.
const INTENDED: [(&str, &str); 15] = [
    (
        "a namespace that exports a let",
        "oxc copies a variable of a namespace, so one that can change is refused",
    ),
    ("a namespace that exports a var", "the same"),
    (
        "a namespace that reads its earlier part",
        "oxc looks for no name in the other parts, so it is refused",
    ),
    ("a namespace that reads its earlier part inside another", "the same"),
    ("a namespace that reads a function of its earlier part", "the same"),
    ("data.yaml \"a: 'x\\n\"", "ours points at the quote that nothing closes"),
    ("data.yaml \"a: [1\\n\"", "ours points at the bracket that nothing closes"),
    ("data.yml \"a: {b: 1\\n\"", "the same"),
    ("data.yaml \"a: 1\\n---\\nb: [\\n\"", "the same"),
    ("attributes", "Go's engine does not know the second argument of import()"),
    (
        "throws in a profile \"throw \\\"text\\\";\"",
        "QuickJS gives no place to a value that is no error",
    ),
    ("throws in a profile \"throw { a: 1 };\"", "the same"),
    ("throws in a profile \"throw null;\"", "the same"),
    (
        "refuses \"  m.json(\\\"~/a\\\", (() => { const a: any = {}; a.a = a; return a; })());\"",
        "QuickJS counts the stack of the calls and not the calls",
    ),
    (
        "data.toml \"a = \\\"x\\n\\\"\\n\"",
        "toml_edit reads on after a string that a line break ends",
    ),
];

/// The JavaScript engine and the parsers have words of their own. aqt-rig's words are the same in both.
fn worded_by_aqt_rig(text: &str) -> bool {
    let parser = ["toml: ", "yaml: ", "go-yaml ", "jsontext: ", "parse json: ", "EvalSymlinks: "];
    let own = ["aqt-rig", "cannot find ", "RIG1: ", "waits for ", "this machine", "resolve "];
    own.iter().any(|own| text.contains(own)) && !parser.iter().any(|parser| text.contains(parser))
}

/// The fewest calls that QuickJS's 64 frames show of a longer list.
const SHOWN: usize = 20;

/// Cuts each `via` of Go to the length of the one here, when that is long enough to have been cut. Gives
/// how many it cut.
fn cut_like(go: &mut serde_json::Value, here: &serde_json::Value) -> usize {
    use serde_json::Value;
    match (go, here) {
        (Value::Array(go), Value::Array(here)) => {
            go.iter_mut().zip(here).map(|(go, here)| cut_like(go, here)).sum()
        }
        (Value::Object(go), Value::Object(here)) => {
            let mut cut = 0;
            for (name, go) in go {
                let Some(here) = here.get(name) else { continue };
                if let ("via", Value::Array(go), Value::Array(here)) =
                    (name.as_str(), &mut *go, here)
                    && here.len() >= SHOWN
                    && go.len() > here.len()
                {
                    go.truncate(here.len());
                    cut += 1;
                } else {
                    cut += cut_like(go, here);
                }
            }
            cut
        }
        _ => 0,
    }
}

#[derive(Default)]
struct Tally {
    cut: usize,
    columns: usize,
    same_columns: usize,
    worded: usize,
    differ: BTreeMap<String, String>,
}

fn compare(
    tally: &mut Tally,
    name: &str,
    go: &Answer,
    built: &Result<Built, BuildError>,
    printed: &str,
) {
    let mut differs = |what: &str, go: &dyn std::fmt::Debug, rust: &dyn std::fmt::Debug| {
        let text = format!("{name}: {what}\n  go   {go:?}\n  rust {rust:?}\n");
        tally.differ.entry(name.to_owned()).or_default().push_str(&text);
    };
    if go.printed != printed {
        differs("printed", &go.printed, &printed);
    }
    match (&go.plan, built) {
        (Some(plan), Ok(built)) => {
            // Go escapes < and U+2028, which reads the same.
            let read = |plan: &RawValue| serde_json::from_str(plan.get()).unwrap();
            let (mut go_plan, plan) = (read(plan), read(&built.plan));
            tally.cut += cut_like(&mut go_plan, &plan);
            let ((go_plan, go_columns), (plan, columns)) =
                (without_columns(&go_plan.to_string()), without_columns(&plan.to_string()));
            if go_plan != plan {
                differs("plan", &go_plan, &plan);
            }
            let files: BTreeSet<_> = go.files.iter().chain(&go.missing).flatten().collect();
            if !files.iter().copied().eq(built.files.keys()) {
                differs("files", &files, &built.files.keys());
            }
            tally.columns += go_columns.len();
            tally.same_columns +=
                go_columns.iter().zip(&columns).filter(|(go, rust)| go == rust).count();
        }
        (None, Err(error)) => {
            let go_place = go.problem.as_ref().map(|problem| (problem.file.as_str(), problem.line));
            let place = error.problem.as_ref().map(|problem| (problem.file.as_str(), problem.line));
            if go_place != place {
                differs("place", &(go_place, &go.error), &(place, error.to_string()));
            }
            let text = error.to_string();
            let text =
                without_columns(text.strip_prefix("could not run rig.ts:\n").unwrap_or(&text)).0;
            let go_text = without_columns(&go.error).0;
            let messages = go.problem.as_ref().map(|problem| &problem.message)
                == error.problem.as_ref().map(|problem| &problem.message);
            if go_text != text || !messages {
                if worded_by_aqt_rig(&go_text) && go_place == place {
                    differs("words", &go_text, &text);
                }
                tally.worded += 1;
            }
        }
        (go_plan, _) => differs(
            "outcome",
            &(go_plan.is_some(), &go.error),
            &built.as_ref().map(|built| built.plan.get()),
        ),
    }
}

fn ask(home: &Path, repos: &[PathBuf]) -> Vec<Answer> {
    let question = serde_json::json!({ "home": home, "repos": repos });
    let answers =
        rig_oracle::ask("./internal/rigts", "TestOracleEvaluate", question.to_string().as_bytes());
    serde_json::from_slice(&answers).unwrap()
}

#[test]
fn every_repo_gives_what_go_gives() {
    let folder = tempfile::tempdir().unwrap();
    let real = folder.path().canonicalize().unwrap();
    // Windows gives a real path a prefix that Go does not know.
    let home = Path::new(real.to_str().unwrap().trim_start_matches(r"\\?\")).join("home folder");
    let example = home.join("example");
    copy(&rig_oracle::repo_root().join("examples/config-repo"), &example);
    let mut repos = vec![("the example".to_owned(), example)];
    let modules = home.join("modules");
    module_repo(&modules);
    repos.push(("every module".into(), modules));
    std::fs::write(home.join("outside.ts"), "export const outside = 1;\n").unwrap();
    for Repo { name, files, links } in small_repos() {
        let root = home.join(format!("repo {}", repos.len()));
        for (file, text) in files {
            let file = root.join(file);
            std::fs::create_dir_all(file.parent().unwrap()).unwrap();
            std::fs::write(file, text).unwrap();
        }
        #[cfg(unix)]
        for (link, target) in links {
            std::os::unix::fs::symlink(target, root.join(link)).unwrap();
        }
        #[cfg(not(unix))]
        if !links.is_empty() {
            continue;
        }
        repos.push((name, root));
    }

    let paths: Vec<_> = repos.iter().map(|(_, path)| path.clone()).collect();
    let answers = ask(&home, &paths);
    let mut tally = Tally::default();
    let mut plans = 0;
    for ((name, repo), go) in repos.iter().zip(&answers) {
        let mut printed = String::new();
        let built = evaluate(repo, Some(&home), &Limits::default(), &mut |line| {
            printed.push_str(line);
            printed.push('\n');
        });
        plans += usize::from(built.is_ok());
        compare(&mut tally, name, go, &built, &printed);
    }
    println!(
        "{} repos, {plans} with a plan, {} lists of calls cut, {} of {} columns and all but {} errors read the same",
        repos.len(),
        tally.cut,
        tally.same_columns,
        tally.columns,
        tally.worded,
    );
    let least = if cfg!(unix) { (610, 160) } else { (600, 155) };
    assert!(repos.len() >= least.0 && plans >= least.1, "too few repos were compared");
    assert!((1..=10).contains(&tally.cut), "{} lists of calls were cut", tally.cut);
    for (name, reason) in INTENDED {
        assert!(tally.differ.remove(name).is_some(), "{name} no longer differs, though {reason}");
    }
    let differ: Vec<_> = tally.differ.into_values().collect();
    assert!(differ.is_empty(), "{} differ:\n{}", differ.len(), differ.concat());
}
