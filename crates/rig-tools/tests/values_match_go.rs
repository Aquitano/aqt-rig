//! Reads the values of the same repos with the Go code, through a Varlock that prints what a test
//! made up and through the real one.
#![cfg(unix)]
#![allow(clippy::panic, clippy::unwrap_used)]

mod support;

use std::collections::BTreeMap;
use std::fmt::Write as _;
use std::fs::{self, Permissions};
use std::io;
use std::os::unix::fs::PermissionsExt;
use std::process::Command;

use rig_config::{
    Call, CallKind, Condition, Data, Fact, File, FileFormat, Filled, Known, Literal, NamedBy, Os,
    Plan, Reference, Secret, Site, Step, Value, Waits,
};
use rig_tools::{Prompter, Tools, Values, find_unguarded, is_local_ignored, names};
use serde_json::{Value as Json, json};
use support::{Random, Scratch};

const NAMES: [&str; 8] =
    ["A", "B", "TOKEN", "PORT", "LIST", "OP_TOKEN", "UNDECLARED", "not-a-name"];
/// The one secret every made up Varlock holds.
const SECRET: &str = "hunter2-s3cret";

fn printed(random: &mut Random) -> String {
    const MESSAGES: [&str; 9] = [
        "",
        "Value is required but is currently empty",
        "Value must be a valid port number (0-65535)",
        "exec(): command failed with exit code 1",
        "exec(): expects exactly 1 argument",
        "ref(): unknown name",
        "error resolving value: locked",
        "Dependency TOKEN is invalid",
        "Value \"x\" is not one of its options",
    ];
    const VALUES: [&str; 10] = [
        "\"text\"",
        "\"\"",
        "8080",
        "8.50",
        "true",
        "null",
        "[\"a\", 1.0]",
        "{\"b\":1,\"a\":[]}",
        "\"it's\\n\\u00e9\"",
        "\"77777\"",
    ];
    let mut config = String::new();
    let mut errors = BTreeMap::new();
    for name in NAMES.iter().take(6).chain(&["EXTRA"]) {
        if random.chance(5) {
            continue;
        }
        if random.chance(30) {
            write!(config, "\"{name}\":null,").unwrap();
            continue;
        }
        let mut item = vec![format!("\"isSensitive\":{}", random.chance(2)), "\"more\":1".into()];
        if random.chance(8) {
            item.push("\"isInternal\":true".into());
        }
        if !random.chance(4) {
            item.push(format!("\"value\":{}", random.pick(&VALUES)));
        }
        write!(config, "\"{name}\":{{{}}},", item.join(",")).unwrap();
        if random.chance(3) {
            errors.insert(*name, random.pick(&MESSAGES));
        }
    }
    write!(config, "\"SECRET\":{{\"isSensitive\":true,\"value\":\"{SECRET}\"}}").unwrap();
    let roots: &[&str] = match random.below(24) {
        0 => &["loader printed hunter2-s3cret"],
        1 => &["noise", ".env.local: Unterminated hunter2-s3cret"],
        2 => &[".env.schema: bad", ".env.local: bad"],
        3 => &[".env.schemas: bad"],
        _ => &[],
    };
    let errors = match random.below(6) {
        0 if errors.is_empty() && roots.is_empty() => String::new(),
        1 if errors.is_empty() && roots.is_empty() => ",\"errors\":null".into(),
        _ => format!(",\"errors\":{}", json!({"root": roots, "configItems": errors})),
    };
    format!("{{\"config\":{{{config}}}{errors}}}")
}

fn varlock(random: &mut Random) -> String {
    let load = match random.below(20) {
        0 => "echo 'mise ERROR No version is set for shim: varlock' >&2; exit 1".into(),
        1 => format!("echo 'broken at {SECRET}' >&2; exit 3"),
        2 => format!("echo 'not json {SECRET}'"),
        3 => "echo '{\"config\":null}'".into(),
        4 => "echo '{}'; exit 1".into(),
        _ => format!("cat <<'JSON'\n{}\nJSON\nexit {}", printed(random), random.below(2)),
    };
    let version = match random.below(12) {
        0 => "exit 1",
        1 => "echo",
        _ => "echo 1.25.0",
    };
    let record = "env | grep -v '^\\(PWD\\|OLDPWD\\|SHLVL\\|_\\|RECORD\\)=' | sort >> \"$RECORD\"";
    format!(
        "#!/bin/sh\necho \"== $*\" >> \"$RECORD\"\n{record}\nif [ \"$1\" = --version ]; then {version}; exit; fi\nif [ \"$1\" = explain ]; then echo '{SECRET}'; echo \" Description:  what $2 is \"; exit 1; fi\n{load}\n"
    )
}

fn reference(random: &mut Random) -> Json {
    let name = random.pick(&NAMES);
    if random.chance(5) {
        json!({"$rig": {"env": name, "or": "fallback"}})
    } else {
        json!({"$rig": {"env": name}})
    }
}

fn calls(random: &mut Random) -> Json {
    let calls = (0..random.below(4)).map(|_| {
        let when = if random.chance(4) { json!([[reference(random), "text"]]) } else { json!([]) };
        if random.chance(2) {
            json!({"When": when, "Doc": {"k": reference(random), "l": reference(random)}})
        } else {
            json!({"When": when, "Env": {"X": reference(random)}})
        }
    });
    calls.collect()
}

fn question(random: &mut Random) -> Json {
    let schemas = [
        "A=\n",
        "# @currentEnv=$RIG_PROFILE\n# ---\nA=\n",
        "# @a=b @currentEnv = $RIG_PROFILE @c\n",
        "# @currentEnv=$RIG_PROFILES\n# ---\n",
        "#----\n# @currentEnv=$RIG_PROFILE\n",
        "# see @currentEnv=$RIG_PROFILE\n",
        "\n#\n#@b\t@currentEnv=$RIG_PROFILE",
        "# --\r\n# @currentEnv=$RIG_PROFILE\r\n",
    ];
    let locals = [
        "",
        "A=x\n",
        "export B='y'",
        "  TOKEN = 1\n#PORT=2\nexport\tPORT=3\nnot-a-name=4\n",
        "export=1\nexported A=2\n9A=1\nLIST\n",
    ];
    let mut files = json!({});
    if !random.chance(12) {
        files[".env.schema"] =
            json!(if random.chance(4) { random.pick(&schemas) } else { schemas[0] });
    }
    if random.chance(2) {
        files[".env.local"] = json!(random.pick(&locals));
    }
    let is_one_file = cfg!(target_os = "macos") && files[".env.local"].is_string();
    if random.chance(8) && !is_one_file {
        files[".ENV.local"] = json!("A=1");
    }
    let git = match random.below(5) {
        0 => json!(".env.local\n"),
        1 => json!("*.local\n!.env.local\n"),
        2 => json!(""),
        _ => Json::Null,
    };
    let answers: &[&str] = match random.below(5) {
        0 => &["plain", "it's \"$HOME\" #x", "C:\\new", "é", "last", "more", "more"],
        1 => &["one"],
        2 => &["one\\", "two"],
        3 => &["on\\'e", "two"],
        _ => &[],
    };
    let tracked = files.as_object().unwrap().keys().filter(|_| random.chance(4)).cloned();
    let tracked: Vec<_> = tracked.collect();
    json!({
        "Files": files, "Varlock": varlock(random), "Calls": calls(random), "Git": git, "Tracked": tracked, "Answers": answers,
        "NotChosen": random.chance(15),
        "Environ": ["KEPT=1", "a=from the shell", "B=from the shell", "_VARLOCK_ENV=x", "__varlock_run=x", "RIG_PROFILE=lin",
            "OP_SERVICE_ACCOUNT_TOKEN=ops_token", "op_token=ops_token", "FORCE_COLOR=1"],
    })
}

fn plan(calls: &Json) -> Plan {
    let value = |json: &Json| Value::from_plan(&json.to_string()).unwrap();
    let call = |call: &Json| {
        let when = call["When"].as_array().into_iter().flatten().map(|when| {
            let (Data::Reference(on), Data::Literal(is)) =
                (value(&when[0]).data, value(&when[1]).data)
            else {
                panic!("{when}")
            };
            Condition { on, is }
        });
        let nothing = rig_config::Action::OnPath("x".into());
        let kind = if call["Doc"].is_null() {
            let env = call["Env"].as_object().unwrap().iter();
            CallKind::Step(Step {
                name: "x".into(),
                env: env.map(|(name, json)| (name.clone(), value(json))).collect(),
                check: nothing.clone(),
                run: nothing,
                undo: None,
            })
        } else {
            let content = value(&call["Doc"]);
            CallKind::File(File { target: "~/x".into(), format: FileFormat::Text, content })
        };
        Call { id: "x".into(), at: Site::default(), via: Vec::new(), when: when.collect(), kind }
    };
    let calls = calls.as_array().unwrap().iter().map(call).collect();
    Plan { profile: "p".into(), os: Os::Linux, calls, inputs: Vec::new(), read: Default::default() }
}

struct Answers {
    answers: Vec<String>,
    asked: Vec<String>,
}

impl Prompter for Answers {
    fn line(&mut self, prompt: &str) -> io::Result<String> {
        self.asked.push(prompt.into());
        if self.answers.is_empty() {
            Err(io::Error::other("EOF"))
        } else {
            Ok(self.answers.remove(0))
        }
    }

    fn secret(&mut self, prompt: &str) -> io::Result<Secret<String>> {
        self.line(&format!("secret {prompt}"))
            .map(|answer| Secret::new(vec!["typed".into()], answer))
    }
}

/// What a reference to `name` gives, as Go says it.
fn value(known: &Known, name: &str, sensitive: &[String]) -> Json {
    let reference = Reference::Env { name: name.into(), or: None };
    let sensitive =
        if sensitive.iter().any(|other| other == name) { json!([name]) } else { Json::Null };
    match known.text(&Data::Reference(reference).into()) {
        Ok(Filled::Public(text)) => json!({"Text": text, "Missing": null, "Sensitive": null}),
        Ok(Filled::Secret(secret)) => {
            json!({"Text": secret.expose(), "Missing": null, "Sensitive": secret.names()})
        }
        Err(Waits(missing)) => json!({"Text": "", "Missing": missing, "Sensitive": sensitive}),
    }
}

/// Go writes an empty list as null or as [].
fn list<T: serde::Serialize>(items: &[T]) -> Json {
    if items.is_empty() { Json::Null } else { json!(items) }
}

fn answer(question: &Json) -> (Json, String) {
    let scratch = Scratch::new();
    let root = scratch.root.path().to_str().unwrap().to_owned();
    for (name, text) in question["Files"].as_object().unwrap() {
        let path = scratch.repo().join(name);
        fs::write(&path, text.as_str().unwrap()).unwrap();
        // Readable by everyone, until a secret goes in.
        fs::set_permissions(&path, Permissions::from_mode(0o644)).unwrap();
    }
    fs::create_dir(scratch.root.path().join("bin")).unwrap();
    let path = match question["Varlock"].as_str().unwrap() {
        "" => format!("{root}/bin:{}", std::env::var("PATH").unwrap()),
        text => {
            scratch.write("bin/varlock", text);
            format!("{root}/bin:/usr/bin:/bin")
        }
    };
    if let Some(ignore) = question["Git"].as_str() {
        let git = |args: &[&str]| {
            let mut git = Command::new("git");
            for (name, _) in std::env::vars_os() {
                if name.to_string_lossy().starts_with("GIT_") {
                    git.env_remove(name);
                }
            }
            assert!(git.arg("-C").arg(scratch.repo()).args(args).status().unwrap().success());
        };
        fs::write(scratch.repo().join(".gitignore"), ignore).unwrap();
        git(&["init", "-q"]);
        for file in question["Tracked"].as_array().unwrap() {
            git(&["add", "-f", file.as_str().unwrap()]);
        }
    }
    let record = format!("{root}/record");
    let mut environ = vec![("PATH", path.as_str()), ("RECORD", record.as_str())];
    environ.extend(
        question["Environ"]
            .as_array()
            .unwrap()
            .iter()
            .map(|e| e.as_str().unwrap().split_once('=').unwrap()),
    );
    let mut place = scratch.place(&environ);
    if question["NotChosen"] == true {
        place.repo.named_by = NamedBy::Folder;
    }
    let tools = Tools::new(&place);
    let plan = plan(&question["Calls"]);
    let facts = BTreeMap::from([(Fact::User, Literal::Text("me".into()))]);
    let Ok(values) = Values::load(&tools, &plan, facts) else {
        return (json!({"Error": "failed"}), String::new());
    };
    let used = names(&plan);
    let mut problems = values.problems.clone();
    let unread = values.unread.as_ref().map(|_| problems.remove(0)).unwrap_or_default();
    let sensitive = values
        .known
        .values
        .iter()
        .filter(|(_, value)| matches!(value, rig_config::Available::Sensitive(_)));
    let sensitive: Vec<_> = sensitive.map(|(name, _)| name.clone()).collect();
    let missing = values.missing(&plan);
    let unguarded = find_unguarded(&place).unwrap();
    let mut out = json!({
        "Error": "", "Unread": unread.replace(&root, "ROOT"), "Hint": values.hint(&used), "Names": list(&used),
        "Values": list(&used.iter().map(|name| value(&values.known, name, &sensitive)).collect::<Vec<_>>()),
        "Sensitive": list(&sensitive), "Problems": list(&problems), "Missing": list(&missing),
        "Hints": list(&used.iter().map(|name| values.hint(std::slice::from_ref(name))).collect::<Vec<_>>()),
        "Hidden": list(&values.hidden().iter().map(|secret| secret.expose()).collect::<Vec<_>>()),
        "Unguarded": list(&unguarded.iter().map(ToString::to_string).collect::<Vec<_>>()),
        "Ignored": is_local_ignored(&place).unwrap(), "Asked": null, "Ask": "", "Described": "",
    });
    let answers: Vec<String> = serde_json::from_value(question["Answers"].clone()).unwrap();
    if !answers.is_empty() {
        let mut prompter = Answers { answers, asked: Vec::new() };
        let mut described = Vec::new();
        let asked = [missing.as_slice(), &["UNDECLARED".into()]].concat();
        if let Err(error) = values.ask(&tools, &asked, &mut prompter, &mut described) {
            out["Ask"] = json!(error.to_string());
        }
        out["Asked"] = list(&prompter.asked);
        out["Described"] = json!(String::from_utf8(described).unwrap());
    }
    let text = |path: &str| fs::read_to_string(path).unwrap_or_default().replace(&root, "ROOT");
    out["Local"] = json!(text(&format!("{root}/repo/.env.local")));
    let mode =
        fs::metadata(format!("{root}/repo/.env.local")).map(|info| info.permissions().mode());
    out["LocalMode"] = json!(mode.map_or(0, |mode| mode & 0o777));
    out["Recorded"] = json!(text(&record));
    let shown = format!("{values:?} {} {}", out["Problems"], out["Unread"]);
    (out, shown)
}

/// A Varlock that prints the values is not asked for its version first, as Go asks it.
fn without_version_questions(recorded: &str) -> String {
    let mut asks_version = false;
    let kept = recorded.lines().filter(|line| {
        if line.starts_with("== ") {
            asks_version = line.starts_with("== --version");
        }
        !asks_version
    });
    kept.collect::<Vec<_>>().join("\n")
}

fn compare(questions: &[Json]) -> Vec<Json> {
    let input = serde_json::to_vec(questions).unwrap();
    let answers = rig_oracle::ask("./internal/values", "TestOracleLoad", &input);
    let mut answers: Vec<Json> = serde_json::from_slice(&answers).unwrap();
    assert_eq!(answers.len(), questions.len());
    for (question, go) in questions.iter().zip(&mut answers) {
        let (mut rust, shown) = answer(question);
        assert!(!shown.contains(SECRET), "{shown}");
        for said in [&mut rust, &mut *go] {
            let recorded = said["Recorded"].as_str().unwrap_or_default();
            said["Recorded"] = json!(without_version_questions(recorded));
            for list in said.as_object_mut().unwrap().values_mut() {
                if *list == json!([]) {
                    *list = Json::Null;
                }
            }
            for value in said["Values"].as_array_mut().into_iter().flatten() {
                if !value["Missing"].is_null() {
                    value["Text"] = json!("");
                }
            }
        }
        for (key, go) in go.as_object().unwrap() {
            if rust["Error"] == "failed" && key != "Error" {
                continue;
            }
            assert_eq!(&rust[key], go, "{key} of {question}");
        }
    }
    answers
}

#[test]
fn values_are_those_of_go() {
    let mut random = Random(0x0dd_ba11);
    let questions: Vec<_> = (0..300).map(|_| question(&mut random)).collect();
    let answers = compare(&questions);
    let tightened = questions.iter().zip(&answers).filter(|(question, go)| {
        question["Files"][".env.local"].is_string() && go["LocalMode"] == 0o600
    });
    assert!(tightened.count() >= 5);
    let count = |key: &str| {
        answers.iter().filter(|go| !go[key].is_null() && go[key] != "" && go[key] != false).count()
    };
    let keys = [
        "Unread",
        "Values",
        "Problems",
        "Missing",
        "Unguarded",
        "Ignored",
        "Described",
        "Ask",
        "Local",
    ];
    for key in keys {
        println!("{key}: {}", count(key));
        assert!(count(key) >= 12, "{key} came up {} times", count(key));
    }
}

#[test]
fn the_real_varlock_gives_what_it_gives_go() {
    let version = Command::new("varlock").arg("--version").output();
    if !version.is_ok_and(|output| output.status.success()) {
        assert!(std::env::var_os("CI").is_none(), "varlock is not installed");
        return;
    }
    let schema = "# Your email for git commits\n# @required @sensitive=false\nGIT_EMAIL=\n# @sensitive=false\nFORMAT=openpgp\n# @required\nTOKEN=\n";
    let more = "# @type=number(isInt=true, min=1)\nTIMEOUT=\n# @sensitive=false @type=port\nPORT=\n# @sensitive\nLOCKED=exec(\"exit 3\")\n# @sensitive\nMISUSED=exec()\n# @optional\nUNSET=\n";
    let names = ["GIT_EMAIL", "FORMAT", "TOKEN", "TIMEOUT", "PORT", "LOCKED", "MISUSED", "UNSET"];
    let calls: Vec<_> = names.iter().map(|name| json!({"Doc": {"$rig": {"env": name}}})).collect();
    let run = |local: Json, answers: &[&str]| {
        let mut files = json!({".env.schema": format!("{schema}{more}")});
        if local.is_string() {
            files[".env.local"] = local;
        }
        json!({"Files": files, "Varlock": "", "Environ": ["GIT_EMAIL=shell@example.test"], "Calls": calls, "Tracked": [], "Answers": answers})
    };
    let questions = [
        run(Json::Null, &["me@example.test", "it's \"$HOME\" ${X} C:\\new #x", "u"]),
        run(
            json!(format!(
                "GIT_EMAIL=me@example.test\nTOKEN={SECRET}\nTIMEOUT={SECRET}\nPORT=99999999\n"
            )),
            &[],
        ),
        run(json!("GIT_EMAIL=me@example.test\nTOKEN='x\nPORT=8080\n"), &[]),
        run(json!("TOKEN=a\nPORT=8080\nTIMEOUT=5\nEXTRA=1\n"), &["me@example.test"]),
    ];
    let answers = compare(&questions);
    assert_eq!(answers[1]["Values"][2]["Text"], SECRET);
    assert!(answers[1]["Problems"].as_array().unwrap().len() >= 4, "{}", answers[1]["Problems"]);
    assert!(answers[0]["Described"].as_str().unwrap().contains("Your email for git commits"));
}
