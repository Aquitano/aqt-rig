//! Checks the same repos with the Go code and compares every problem and every note.
#![cfg(unix)]
#![allow(clippy::unwrap_used)]

mod support;

use std::collections::BTreeMap;
use std::fs;

use rig_config::NamedBy;
use rig_status::validate::{EditorTypes, Problem, Report, run};
use rig_tools::{CodegenError, Tools, Unread};
use serde_json::{Value, json};
use support::{Build, Random, Scratch, rig_ts};

struct Case {
    name: String,
    scratch: Scratch,
    build: Build,
    named_by: NamedBy,
    untyped: Option<CodegenError>,
}

#[derive(serde::Deserialize)]
#[serde(rename_all = "PascalCase")]
struct Answer {
    error: String,
    unchecked: String,
    types_unchecked: String,
    problems: Option<Vec<GoProblem>>,
}

#[derive(serde::Deserialize)]
struct GoProblem {
    file: String,
    line: u32,
    message: String,
}

impl Case {
    fn question(&self) -> Value {
        let mut question = self.build.question(["File", "Reason"]);
        let absent = matches!(&self.untyped, Some(CodegenError::Unread(Unread::NotFound { .. })));
        let more = json!({
            "Home": self.scratch.home(), "Repo": self.scratch.repo(), "Path": self.scratch.path(),
            "NotChosen": self.named_by == NamedBy::Folder, "UntypedAbsent": absent,
            "Untyped": self.untyped.as_ref().map(ToString::to_string).unwrap_or_default(),
        });
        let more = more.as_object().unwrap().clone();
        question.as_object_mut().unwrap().extend(more);
        question
    }

    fn answer(&self) -> Result<Report, String> {
        let place = self.scratch.place(self.named_by);
        let config = self.build.config(&self.scratch.repo());
        let editor = EditorTypes { untyped: self.untyped.as_ref(), mapper: None };
        run(&config, &Tools::new(&place), &self.scratch.checkout(), &editor)
            .map_err(|error| error.to_string())
    }
}

/// Go quotes what its JSON reader says of a broken lib/modules.json, and Rust its own.
fn wording(problem: &Problem) -> Problem {
    let mut problem = problem.clone();
    if let Some((before, _)) = problem.message.split_once("does not parse: ") {
        problem.message = before.into();
    }
    problem
}

const FILES: [(&str, &str); 29] = [
    (
        "extensions/a/index.ts",
        "import type { S } from \"aqt-rig\";\nimport { readEvent } from \"aqt-rig\";\n",
    ),
    ("extensions/a/lib/b.mts", "\n\nexport * from 'aqt-rig';\n"),
    ("extensions/a/c.js", "const x = await import(\"aqt-rig\");\n"),
    ("extensions/a/d.d.ts", "import \"aqt-rig\";\n"),
    (
        "extensions/a/e.ts",
        "import { x } from \"../../.rig/aqt-rig.ts\"; const t = 'import \"aqt-rig\"';\n",
    ),
    ("extensions/a/node_modules/x/index.js", "import \"aqt-rig\";\n"),
    ("extensions/a/f.js", "\nconst r = require(\"aqt-rig\");\n"),
    ("extensions/a/g.ts", "import r = require(\"aqt-rig\");\n"),
    ("extensions/a/h.ts", "import type r = require(\"aqt-rig\");\n"),
    ("extensions/a/i.ts", "await import(`aqt-rig`);\nimport \"aqt-rig\";\n"),
    (
        "extensions/a/j.mjs",
        "import { createRequire } from \"node:module\";\nconst require = createRequire(import.meta.url);\nrequire(\"aqt-rig\");\n",
    ),
    ("extensions/broken.ts", "import { from \"aqt-rig\";\n"),
    (
        "lib/modules.json",
        "{\"modules\":[\n{\"name\": \"git\", \"path\": \"lib/git\", \"requires\": \"0.9.0\"},\n{\"name\": \"agents\", \"path\": \"lib/moved\", \"requires\": \"0.12.0\"},\n{\"name\": \"argus\", \"path\": \"../out\", \"requires\": \"0.9.0\"},\n{\"name\": \"t3code\", \"path\": \"lib/linked/x\", \"requires\": \"new\"},\n{\"name\": \"cliproxy\", \"path\": \"lib/none\", \"requires\": \"new\"}]}",
    ),
    ("lib/agents/index.ts", "export {};\n"),
    (".env.dev", "A=1\n"),
    (".env.OTHER.local", "A=1\n"),
    (".env.example", "A=1\n"),
    (".env.local", "PORT=bad\nTOKEN=\nexport NAMED = x\n"),
    (".gitignore", ".rig/\n.env.*\n"),
    ("tools/.gitignore", "/out\n!/kept\n"),
    ("tools/out", "built\n"),
    ("tools/kept", "kept\n"),
    ("tools/main.go", "package main\n"),
    ("machines.yaml", "m-1: dev\nm-2: lost\n"),
    ("tsconfig.json", "{}"),
    ("tsconfig.json", "{}"),
    ("tsconfig.json", "{}"),
    ("rig.yaml", "rig: \">=0.10.0\"\n"),
    ("rig.yaml", "sync: { evry: 1h }\n"),
];

const SCHEMAS: [&str; 4] = [
    "# @defaultSensitive=false\n# ---\nPORT=1\nTOKEN=exec(`false`)\nBEARER=\"Bearer ${TOKEN}\"\nNAMED=x\nEMAIL=me\n",
    "# @currentEnv=$RIG_PROFILE\n# ---\nPORT=1\nRIG_PROFILE=\n",
    "TOKEN=x\n",
    "PORT=fallback(x)\nPORT=2\n",
];

/// What a Varlock could print about the names above.
fn printed(random: &mut Random) -> String {
    const MESSAGES: [&str; 6] = [
        "Value is required but is currently empty",
        "Unable to coerce string to number",
        "exec(): command failed with exit code 1",
        "exec(): expects exactly 1 argument",
        "Dependency TOKEN is invalid",
        "error resolving value: locked",
    ];
    let (mut config, mut errors) = (serde_json::Map::new(), serde_json::Map::new());
    for name in ["PORT", "TOKEN", "BEARER", "NAMED", "EMAIL"] {
        if random.chance(5) {
            continue;
        }
        let mut item = json!({"isSensitive": random.chance(3)});
        if random.chance(2) {
            item["value"] = json!("text of it");
        }
        config.insert(name.into(), item);
        if random.chance(2) {
            errors.insert(name.into(), json!(random.pick(&MESSAGES)));
        }
    }
    let root = if random.chance(9) { json!([".env.local: bad"]) } else { json!([]) };
    json!({"config": config, "errors": {"root": root, "configItems": errors}}).to_string()
}

fn case(at: usize, random: &mut Random) -> Case {
    let scratch = Scratch::new();
    let mut name = format!("repo {at}");
    scratch.write("repo/rig.yaml", "");
    let (dev, other) = (
        "m.text(\"~/.a\", env.EMIAL);\nm.text(\"~/.b\", env.TOKEN);\nm.step(\"login\", { check: shell`true`, run: shell`true`, env: { PORT: env.PORT, T: env.TOKEN } });\nm.step(\"tool\", { check: unchanged(\"tools\"), run: shell`true` });",
        "m.text(\"~/.b\", env.TOKEN);",
    );
    let shared = "const both = (m: any) => m.text(\"~/.shared\", env.LACKING);\n";
    let profiles = BTreeMap::from([
        ("dev", format!("both(m);\n{dev}")),
        ("other", format!("both(m);\n{other}")),
    ]);
    let source = rig_ts(&profiles)
        .replace("rig, shell }", "rig, shell, unchanged }")
        .replace("export default", &format!("{shared}export default"));
    let source = if random.chance(10) { "throw new Error(\"no\");\n".into() } else { source };
    scratch.write("repo/rig.ts", &source);
    let has_git = !random.chance(5);
    let mut commit = has_git && !random.chance(6);
    if has_git {
        scratch.git(&["init", "-q", "-b", "main"]);
    }
    for (file, text) in FILES {
        if commit && random.chance(FILES.len()) {
            commit = false;
            scratch.git(&["add", "-A", "-f"]);
            scratch.commit("config");
        }
        if random.chance(2) {
            name.push_str(&format!(", {file}"));
            scratch.write(&format!("repo/{file}"), text);
        }
    }
    if random.chance(3) {
        fs::create_dir_all(scratch.repo().join("lib")).unwrap();
        std::os::unix::fs::symlink("/", scratch.repo().join("lib/linked")).unwrap();
    }
    if !random.chance(6) {
        scratch.write("repo/.env.schema", random.pick(&SCHEMAS));
    }
    match random.below(8) {
        0 => name.push_str(", no varlock"),
        1 => {
            name.push_str(", no version for the shim");
            scratch.program(
                "varlock",
                "echo 'mise ERROR No version is set for shim: varlock' >&2; exit 1",
            );
        }
        2 => {
            scratch.program("varlock", "case $1 in --version) echo 1;; *) echo oops; exit 3;; esac")
        }
        _ => {
            let json = printed(random);
            name.push_str(&format!(", {json}"));
            let script = format!("case $1 in --version) echo 1;; *) cat <<'E'\n{json}\nE\n;; esac");
            scratch.program("varlock", &script);
        }
    }
    let repo = scratch.repo().display().to_string();
    let tsc = match random.below(5) {
        0 => None,
        1 => Some("exit 0".into()),
        2 => Some("echo; echo ' cannot start '; exit 2".into()),
        3 => Some("exit 4".into()),
        _ => Some(format!(
            "echo \"rig.ts(3,5): error TS2322: Type 'x' is wrong.\"; echo \"  The one of {repo}/lib/x.ts.\"; echo {repo}/rig.ts; echo 'error TS18068: No mapper.'; echo '{repo}/lib/a.ts(1,2): error RIG12: bad'; echo {repo}/.rig/lib/git.ts; exit 2"
        )),
    };
    if let Some(tsc) = tsc {
        let version = rig_tools::Tool::TypeScript.version();
        let script = format!("case $1 in --version) echo Version {version};; *) {tsc};; esac");
        scratch.program("tsc", &script);
        fs::create_dir_all(scratch.repo().join(".rig/lib")).unwrap();
    }
    let untyped = match random.below(6) {
        0 => Some(CodegenError::Failed { status: "exit status 1".into() }),
        1 => Some(CodegenError::Unread(Unread::NotFound { hint: None })),
        _ => None,
    };
    let named_by = if random.chance(8) { NamedBy::Folder } else { NamedBy::Flag };
    Case { name, build: scratch.build(), scratch, named_by, untyped }
}

#[test]
fn extensions_behind_a_link_are_read_only_inside_the_repo() {
    let targets = ["../out", "$REPO/inside", "/usr", "inside", "inside/a.ts", "gone"];
    let cases = targets.map(|target| {
        let scratch = Scratch::new();
        scratch.write("repo/rig.yaml", "");
        scratch.write("repo/rig.ts", &rig_ts(&BTreeMap::from([("dev", String::new())])));
        for folder in ["out", "repo/inside"] {
            scratch.write(&format!("{folder}/a.ts"), "import \"aqt-rig\";\n");
        }
        let to = target.replace("$REPO", scratch.repo().to_str().unwrap());
        std::os::unix::fs::symlink(to, scratch.repo().join("extensions")).unwrap();
        let (build, named_by) = (scratch.build(), NamedBy::Folder);
        Case { name: target.into(), scratch, build, named_by, untyped: None }
    });
    let question = serde_json::to_vec(&cases.each_ref().map(Case::question)).unwrap();
    let answers = rig_oracle::ask("./internal/validate", "TestOracleValidate", &question);
    let answers: Vec<Answer> = serde_json::from_slice(&answers).unwrap();
    assert_eq!(answers.len(), cases.len());
    for (case, go) in cases.iter().zip(answers) {
        let of_extensions = |file: &str| file.starts_with("extensions");
        let rust = case.answer().map(|report| {
            report.problems.iter().filter(|p| of_extensions(&p.file)).map(|p| p.line).collect()
        });
        let go = if go.error.is_empty() {
            Ok(go
                .problems
                .iter()
                .flatten()
                .filter(|p| of_extensions(&p.file))
                .map(|p| p.line)
                .collect())
        } else {
            Err(go.error)
        };
        let leaves = ["../out", "$REPO/inside", "/usr"].contains(&&*case.name);
        assert_eq!(
            (rust.is_err(), go.is_err()),
            (leaves, leaves),
            "{}: {rust:?} {go:?}",
            case.name
        );
        let found: Vec<u32> = if case.name == "inside" { vec![1] } else { Vec::new() };
        assert_eq!((rust.unwrap_or_default(), go.unwrap_or_default()), (found.clone(), found));
    }
}

#[test]
fn repos_have_the_same_problems() {
    let random = &mut Random(0xabad_cafe);
    let cases: Vec<_> = (0..320).map(|at| case(at, random)).collect();
    let questions: Vec<_> = cases.iter().map(Case::question).collect();
    let question = serde_json::to_vec(&questions).unwrap();
    let answers = rig_oracle::ask("./internal/validate", "TestOracleValidate", &question);
    let answers: Vec<Answer> = serde_json::from_slice(&answers).unwrap();
    assert_eq!(answers.len(), cases.len());
    let (mut wrong, mut seen) = (Vec::new(), String::new());
    for (case, go) in cases.iter().zip(answers) {
        let optional = |text: String| (!text.is_empty()).then_some(text);
        let problems = go
            .problems
            .into_iter()
            .flatten()
            .map(|p| wording(&Problem { file: p.file, line: p.line, message: p.message }));
        let go = match optional(go.error) {
            Some(error) => Err(error),
            None => Ok(Report {
                problems: problems.collect(),
                values_unchecked: optional(go.unchecked),
                types_unchecked: optional(go.types_unchecked),
            }),
        };
        let rust = case.answer().map(|report| Report {
            problems: report.problems.iter().map(wording).collect(),
            ..report
        });
        if go != rust {
            let lines = |report: &Result<Report, String>| {
                format!("{report:#?}").lines().map(String::from).collect::<Vec<_>>()
            };
            let (go, rust) = (lines(&go), lines(&rust));
            let only = |a: &[String], b: &[String]| {
                a.iter().filter(|line| !b.contains(line)).cloned().collect::<Vec<_>>().join("\n")
            };
            wrong.push(format!(
                "{}\n go\n{}\n rust\n{}",
                case.name,
                only(&go, &rust),
                only(&rust, &go)
            ));
        }
        seen.push_str(&format!("{rust:?}"));
    }
    let shown = wrong.iter().take(6).cloned().collect::<Vec<_>>().join("\n");
    assert!(wrong.is_empty(), "{} of {} differ\n{shown}", wrong.len(), cases.len());
    for part in [
        "is not in .env.schema",
        "profiles dev, other read it",
        "did you mean EMAIL?",
        "env add --public",
        "puts it there",
        "the value is invalid",
        "Unable to coerce",
        "ignored by .gitignore:2 (.env.*)",
        "ignored by tools/.gitignore:1 (/out)",
        "git tracks it",
        "git does not ignore it",
        "no longer gives Varlock",
        "pass each value in it as an argument",
        "../../../.rig/aqt-rig.ts",
        "is behind the link lib/linked",
        "set its path to lib/agents",
        "is missing; aqt-rig module add",
        "TS2322",
        "from an older aqt-rig",
        "tsc failed: cannot start",
        "went unchecked, since no tsc",
        "fell back to text",
    ] {
        assert!(seen.contains(part), "no repo has {part}");
    }
}
