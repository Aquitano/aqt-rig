//! Reads the same repos and files with the Go code and compares every answer.
#![allow(clippy::unwrap_used)]

mod fixtures;

use std::collections::BTreeMap;
use std::fmt::Write;
use std::fs;
use std::path::{Path, PathBuf};

use fixtures::random::{FILES, Random, changed, plan};
use rig_config::{
    ChosenBy, CommitFile, Config, ConfigError, EntryKind, Machine, NamedBy, Os, Pin, PinCheck,
    Preference, Problems, Release, Rig, Search, SkillNames, Tree, Value as PlanValue,
    check_report_url, compare_plans, escape_html, preference_file, suggest, with_pin,
};
use rig_script::{BuildError, Built, Limits, evaluate};
use rig_sync::{RepoPath, Scope};
use serde_json::value::RawValue;
use serde_json::{Value, json};

/// What `rig.ts` of a repo gives.
enum Build {
    Runs(Result<Built, BuildError>),
    Gives(Value, BTreeMap<String, Option<Vec<u8>>>),
}

struct Case {
    name: String,
    root: PathBuf,
    build: Build,
    /// Files of a commit beside the ones on disk.
    commit: Vec<CommitFile>,
    machines: Vec<Machine>,
}

fn raw(plan: &Value) -> Box<RawValue> {
    RawValue::from_string(plan.to_string()).unwrap()
}

impl Case {
    fn new(name: impl Into<String>, root: PathBuf, build: Build) -> Self {
        let mut commit = Vec::new();
        list(&root, &RepoPath::new(""), &mut commit);
        let machine = |id: Option<&str>, profile: Option<&str>| Machine {
            id: id.map(String::from),
            profile: profile.map(String::from),
            ..Machine::default()
        };
        let mut machines =
            vec![machine(None, None), machine(None, Some("dev")), machine(None, Some("work"))];
        machines.extend((1..=12).map(|n| machine(Some(&format!("m-{n}")), Some("lin"))));
        machines.push(machine(Some("001"), None));
        Self { name: name.into(), root, build, commit, machines }
    }

    fn plan(&self) -> Option<Value> {
        match &self.build {
            Build::Runs(Ok(built)) => serde_json::from_str(built.plan.get()).ok(),
            Build::Runs(Err(_)) => None,
            Build::Gives(plan, _) => Some(plan.clone()),
        }
    }

    fn read(&self, tree: Tree) -> Config {
        Config::read(tree, || match &self.build {
            Build::Runs(Ok(built)) => {
                Ok(Built { plan: built.plan.clone(), files: built.files.clone() })
            }
            Build::Runs(Err(error)) => Err(error.clone()),
            Build::Gives(plan, files) => Ok(Built { plan: raw(plan), files: files.clone() }),
        })
    }

    fn question(&self) -> Value {
        let error = match &self.build {
            Build::Runs(Err(error)) => {
                let (path, line, message) = error
                    .problem
                    .as_ref()
                    .map_or(("", 0, ""), |p| (p.file.as_str(), p.line, p.message.as_str()));
                json!({"Path": path, "Line": line, "Message": message, "Text": error.to_string()})
            }
            Build::Runs(Ok(_)) | Build::Gives(..) => Value::Null,
        };
        let files = match &self.build {
            Build::Runs(Ok(built)) => built.files.keys().collect(),
            Build::Runs(Err(_)) => Vec::new(),
            Build::Gives(_, files) => files.keys().collect(),
        };
        let commit = self.commit.iter().map(|file| {
            let (mode, target) = match &file.kind {
                EntryKind::Folder => ("040000", ""),
                EntryKind::File => ("100644", ""),
                EntryKind::Link(target) => ("120000", str::from_utf8(target).unwrap()),
                EntryKind::Submodule => ("160000", ""),
            };
            json!({"Path": file.path.to_string(), "Mode": mode, "Target": target})
        });
        json!({
            "Root": self.root, "Plan": self.plan(), "Files": files, "BuildError": error,
            "Commit": commit.collect::<Vec<_>>(), "Machines": self.machines.iter().map(machine).collect::<Vec<_>>(),
        })
    }

    fn answer(&self) -> Value {
        let config = self.read(Tree::on_disk(&self.root));
        let checked = config.check(SkillNames::Check);
        let plans = checked.plans.iter().map(|(name, plan)| {
            let calls = plan.calls.iter().map(|call| {
                let (content, leaves) = match &call.kind {
                    rig_config::CallKind::File(file) => (file.content.json(), file.content.leaves()),
                    rig_config::CallKind::Link(_)
                    | rig_config::CallKind::Step(_)
                    | rig_config::CallKind::Clean(_) => (String::new(), Vec::new()),
                };
                let leaves = leaves.iter().map(|leaf| {
                    json!({"Path": leaf.path.0, "Value": leaf.value.to_string(), "Mode": leaf.mode.to_string()})
                });
                json!({"What": call.what(), "Content": content, "Leaves": leaves.collect::<Vec<_>>()})
            });
            let calls = calls.collect::<Vec<_>>();
            (name.clone(), json!({"OS": plan.os, "Inputs": plan.inputs, "Calls": calls}))
        });
        let commit = self.read(Tree::of_commit(&self.root, self.commit.clone()));
        let mut answer = json!({
            "Problems": problems(&checked.problems), "Plans": Value::Object(plans.collect()),
            "CommitProblems": problems(&commit.check(SkillNames::Skip).problems),
            "Load": {}, "DescribeError": {}, "Described": {}, "Compared": {}, "Skills": {},
            "Dirs": [], "Marks": [], "ScopeError": "",
            "List": if config.problems().is_empty() { config.list_profiles() } else { String::new() },
        });
        let mut names = vec!["none".to_owned()];
        if let Some(plan) = self.plan() {
            names.extend(plan["profiles"].as_object().unwrap().keys().cloned());
        }
        names.sort();
        let mut before = None;
        for name in names {
            answer["Load"][&name] = error_text(config.plan(&name, Os::Linux)).into();
            match config.describe(&name) {
                Ok(plan) => {
                    answer["Described"][&name] = json!(plan);
                    if let Some(before) = before.replace(plan.clone()) {
                        answer["Compared"][&name] = json!(plan.compare(&before));
                    }
                }
                Err(error) => answer["DescribeError"][&name] = error.to_string().into(),
            }
            answer["Skills"][&name] = skills(&config, &name);
        }
        let shared = config.shared().map_err(|error| error.to_string());
        let scope = shared.and_then(|shared| {
            Scope::read(&self.root, shared.skill_folders, shared.marks)
                .map_err(|error| error.to_string())
        });
        match scope {
            Ok(scope) => {
                let text = |paths: Vec<RepoPath>| {
                    paths.iter().map(ToString::to_string).collect::<Vec<_>>()
                };
                answer["Dirs"] = json!(text(scope.folders));
                answer["Marks"] = json!(text(scope.marks));
            }
            Err(error) => answer["ScopeError"] = error.into(),
        }
        let choose = |machine: &Machine, os| match config.choose_profile(machine, os) {
            Ok(Some(choice)) => {
                let by = match choice.by {
                    ChosenBy::Assignment => "assigned",
                    ChosenBy::Machine => "remembered",
                    ChosenBy::Default => "default",
                };
                format!("{by} {}", choice.profile)
            }
            Ok(None) => format!("none {}", config.no_default(os)),
            Err(error @ ConfigError::UnknownProfile(_)) => format!("unknown error {error}"),
            Err(error) => format!("error {error}"),
        };
        let choices = self
            .machines
            .iter()
            .flat_map(|machine| [Os::Linux, Os::Mac, Os::Windows].map(|os| choose(machine, os)));
        answer["Choices"] = json!(choices.collect::<Vec<_>>());
        answer
    }
}

fn list(root: &Path, folder: &RepoPath, out: &mut Vec<CommitFile>) {
    let mut names: Vec<_> =
        fs::read_dir(folder.local(root)).unwrap().map(|e| e.unwrap().file_name()).collect();
    names.sort();
    for name in names {
        let name = name.to_str().unwrap();
        let path = if folder.as_bytes().is_empty() {
            RepoPath::from(name)
        } else {
            folder.join(name.as_bytes())
        };
        let local = path.local(root);
        let kind = if local.is_symlink() {
            let target = fs::read_link(&local).unwrap();
            EntryKind::Link(target.to_str().unwrap().replace('\\', "/").into_bytes())
        } else if local.is_dir() {
            list(root, &path, out);
            continue;
        } else {
            EntryKind::File
        };
        out.push(CommitFile { path, kind });
    }
}

fn skills(config: &Config, name: &str) -> Value {
    let tried = ["review", "tstack/lint", "pstack/Review", "a-b", "\u{e9}"];
    match config.skills(Some(name)) {
        Ok(folders) => {
            let gets = folders.iter().map(|folder| {
                tried.into_iter().filter(|skill| folder.gets(skill)).collect::<Vec<_>>()
            });
            let shown = folders.iter().map(|folder| {
                let patterns = |list: &[rig_config::Pattern]| list.iter().map(|p| p.as_str().to_owned()).collect::<Vec<_>>();
                json!({
                    "Dir": folder.dir, "From": folder.from, "Only": patterns(&folder.only), "At": folder.at,
                    "Exclude": patterns(&folder.exclude), "Requires": folder.requires,
                })
            });
            json!({"Error": "", "Gets": gets.collect::<Vec<_>>(), "Folders": shown.collect::<Vec<_>>()})
        }
        Err(error) => json!({"Error": error.to_string(), "Gets": [], "Folders": []}),
    }
}

fn problems(list: &Problems) -> Value {
    let show =
        |p: &rig_config::Problem| json!({"Path": p.path, "Line": p.line, "Message": p.message});
    list.0.iter().map(show).collect()
}

fn error_text<T, E: ToString>(result: Result<T, E>) -> String {
    result.err().map_or_else(String::new, |error| error.to_string())
}

fn text(path: Option<&Path>) -> String {
    path.map_or_else(String::new, |path| path.to_str().unwrap().into())
}

fn machine(machine: &Machine) -> Value {
    json!({
        "Repo": text(machine.repo.as_deref()), "Profile": machine.profile.clone().unwrap_or_default(),
        "ID": machine.id.clone().unwrap_or_default(), "ReportURL": machine.report_url.clone().unwrap_or_default(),
        "ExtensionsOff": machine.extensions_off, "Signers": text(machine.signers.as_deref()),
        "SelfUpgrade": machine.self_upgrade,
    })
}

/// The texts of Go that are worded differently here on purpose, as they are here.
fn reworded(go: &str) -> String {
    // The path of the key already names it.
    let without_name = |go: String, open: &str, problem: &str| {
        let named = |(before, after): (&str, &str)| {
            let (path, _) = before.rsplit_once(open)?;
            Some(format!("{path}{problem}{after}"))
        };
        go.split_once(problem).and_then(named).unwrap_or(go)
    };
    let go = without_name(go.into(), ": \"", ": the name cannot be written in a gitconfig");
    let go = without_name(go, ": [", ": the key cannot be written in INI");
    // Its YAML library names itself.
    go.replace("go-yaml load error in constructor at L1.C6: ", "")
        .replace("found character that cannot start any token", "unexpected character: `@'")
        // Its JSON library names the types of the Go code.
        .replace(
            "takes a text: json: cannot unmarshal number into Go value of type string",
            "takes a text",
        )
}

/// Go writes nothing in several ways.
fn settled(value: &Value) -> Value {
    match value {
        Value::Array(items) if !items.is_empty() => items.iter().map(settled).collect(),
        Value::Object(members) if !members.is_empty() => {
            members.iter().map(|(key, value)| (key.clone(), settled(value))).collect()
        }
        Value::Array(_) | Value::Object(_) => Value::Null,
        Value::String(text) => reworded(text).into(),
        Value::Null | Value::Bool(_) | Value::Number(_) => value.clone(),
    }
}

/// Collects where two answers differ, by the keys that lead there.
fn compare(at: &str, go: &Value, rust: &Value, differ: &mut String) {
    match (go, rust) {
        (Value::Object(a), Value::Object(b)) => {
            let keys: std::collections::BTreeSet<_> = a.keys().chain(b.keys()).collect();
            for key in keys {
                let of = |members: &serde_json::Map<String, Value>| {
                    members.get(key).cloned().unwrap_or_default()
                };
                compare(&format!("{at}.{key}"), &of(a), &of(b), differ);
            }
        }
        (Value::Array(a), Value::Array(b)) if a.len() == b.len() => {
            for (i, (a, b)) in a.iter().zip(b).enumerate() {
                compare(&format!("{at}[{i}]"), a, b, differ);
            }
        }
        // Go shows a text of the plan as its engine escaped it. The plans here come from no engine.
        (Value::String(a), Value::String(b)) if escape_html(a) == escape_html(b) => {}
        _ if go == rust => {}
        _ => writeln!(differ, "{at}\n  go   {go}\n  rust {rust}").unwrap(),
    }
}

fn ask(question: &Value) -> Value {
    let answer =
        rig_oracle::ask("./internal/config", "TestOracleConfig", question.to_string().as_bytes());
    serde_json::from_slice(&answer).unwrap()
}

/// Asks one kind of question and compares the answers, each named by its input.
fn compare_all(kind: &str, answer: &Value, names: &[String], rust: &[Value]) {
    let go = answer[kind].as_array().unwrap();
    assert!(
        !rust.is_empty() && go.len() == rust.len(),
        "{kind}: Go answered {} of {}",
        go.len(),
        rust.len()
    );
    let mut differ = String::new();
    for ((name, go), rust) in names.iter().zip(go).zip(rust) {
        compare(name, &settled(go), &settled(rust), &mut differ);
    }
    println!("{kind}: compared {} answers with Go", rust.len());
    assert!(
        differ.is_empty(),
        "{kind} differ in {} places:\n{differ}",
        differ.matches("  rust ").count()
    );
}

fn copy(from: &Path, to: &Path) {
    fs::create_dir_all(to).unwrap();
    for entry in fs::read_dir(from).unwrap() {
        let entry = entry.unwrap();
        let target = to.join(entry.file_name());
        if entry.file_type().unwrap().is_dir() {
            copy(&entry.path(), &target);
        } else {
            fs::copy(entry.path(), target).unwrap();
        }
    }
}

fn real_folder(folder: &Path) -> PathBuf {
    rig_native::links::resolve(folder).unwrap()
}

#[test]
fn every_repo_gives_what_go_gives() {
    let folder = tempfile::tempdir().unwrap();
    let folder = real_folder(folder.path());
    let run = |root: &Path| evaluate(root, None, &Limits::default(), &mut |_| {});
    let example = folder.join("example");
    copy(&rig_oracle::repo_root().join("examples/config-repo"), &example);
    let mut cases = vec![Case::new("the example", example.clone(), Build::Runs(run(&example)))];
    assert!(cases[0].plan().is_some(), "the example builds");
    for (n, fixture) in fixtures::all().into_iter().enumerate() {
        if cfg!(windows) && !fixture.links.is_empty() {
            continue;
        }
        let root = folder.join(format!("repo {n}"));
        fixture.write(&root);
        let built = run(&root);
        let build = match fixture.patch {
            None => Build::Runs(built),
            Some(patch) => {
                let built = built.unwrap();
                let mut plan = serde_json::from_str(built.plan.get()).unwrap();
                patch(&mut plan);
                Build::Gives(plan, built.files)
            }
        };
        cases.push(Case::new(fixture.name, root, build));
    }
    let root = folder.join("random");
    for file in FILES {
        let file = root.join(file);
        fs::create_dir_all(file.parent().unwrap()).unwrap();
        fs::write(file, "").unwrap();
    }
    let mut random = Random(7);
    for n in 0..1500 {
        let mut case = Case::new(
            format!("random {n}"),
            root.clone(),
            Build::Gives(plan(&mut random), BTreeMap::from([("rig.ts".into(), None)])),
        );
        case.machines.truncate(3);
        case.commit.retain(|_| !random.chance(9));
        if random.chance(4) {
            let target = random.pick(&["base", "../base", "base/a", "gone", "/etc", "git"]);
            case.commit.retain(|file| !file.path.to_string().starts_with("git"));
            case.commit
                .push(CommitFile { path: "git".into(), kind: EntryKind::Link(target.into()) });
        }
        cases.push(case);
    }
    let question = json!({"Repos": cases.iter().map(Case::question).collect::<Vec<_>>()});
    let answer = ask(&question);
    let names: Vec<_> = cases.iter().map(|case| case.name.clone()).collect();
    let rust: Vec<_> = cases.iter().map(Case::answer).collect();
    let count = |key: &str| -> usize {
        rust.iter()
            .map(|answer| {
                answer[key].as_array().map_or_else(
                    || answer[key].as_object().map_or(0, serde_json::Map::len),
                    Vec::len,
                )
            })
            .sum()
    };
    let (found, described) = (count("Problems"), count("Described"));
    println!("{found} problems and {described} described profiles");
    assert!(
        found > 1000 && described > 100,
        "{found} problems and {described} described profiles say too little"
    );
    compare_all("Repos", &answer, &names, &rust);
}

#[test]
fn every_change_between_two_builds_is_the_one_go_finds() {
    let mut random = Random(11);
    let pairs: Vec<_> = (0..1500)
        .map(|_| {
            let before = plan(&mut random);
            let after = changed(&mut random, &before);
            (before, after)
        })
        .collect();
    let question = pairs.iter().map(|(before, after)| json!({"Before": before, "After": after}));
    let answer = ask(&json!({"Compare": question.collect::<Vec<_>>()}));
    let rust: Vec<_> = pairs
        .iter()
        .map(|(before, after)| {
            let changes = compare_plans(&raw(before), &raw(after)).unwrap();
            json!({"Error": "", "Changes": changes})
        })
        .collect();
    let names: Vec<_> = (0..pairs.len()).map(|n| format!("pair {n}")).collect();
    compare_all("Compare", &answer, &names, &rust);
}

/// Go takes it for a folder without skills, and so for a repo whose skills were deleted.
#[cfg(unix)]
#[test]
fn a_folder_of_skills_that_cannot_be_listed_is_an_error() {
    use std::os::unix::fs::PermissionsExt;
    let folder = tempfile::tempdir().unwrap();
    let group = folder.path().join("skills/group");
    fs::create_dir_all(group.join("lint")).unwrap();
    fs::write(folder.path().join("rig.yaml"), "").unwrap();
    let allow = |mode| fs::set_permissions(&group, fs::Permissions::from_mode(mode)).unwrap();
    allow(0o000);
    if fs::read_dir(&group).is_ok() {
        return;
    }
    let plan = json!({"at": "rig.ts:1:1", "profiles": {"lin": {"os": "linux", "at": "rig.ts:1:1", "calls": [], "skills": [
        {"at": "rig.ts:2:1", "dir": "~/.claude/skills", "from": "skills", "options": {"only": ["lint"]}},
    ]}}});
    let config = Config::read(Tree::on_disk(folder.path()), || {
        Ok(Built { plan: raw(&plan), files: Default::default() })
    });
    let checked = config.check(SkillNames::Check);
    let listed = Tree::on_disk(folder.path()).skills("skills");
    allow(0o755);
    assert!(listed.is_err());
    assert_eq!(
        checked.problems.to_string(),
        "rig.ts:2: skills: from: skills cannot be listed: permission denied"
    );
}

/// Sync would take every own skill for config or for deleted when it is told of no folder.
#[cfg(unix)]
#[test]
fn what_sync_commits_stays_known_when_a_folder_above_it_cannot_be_read() {
    use std::os::unix::fs::PermissionsExt;
    let folder = tempfile::tempdir().unwrap();
    let root = real_folder(folder.path());
    let agents = root.join("agents");
    fs::create_dir_all(agents.join("skills/review")).unwrap();
    fs::write(agents.join("skills/review/SKILL.md"), "").unwrap();
    fs::write(agents.join("notes"), "").unwrap();
    fs::write(root.join("rig.yaml"), "").unwrap();
    std::os::unix::fs::symlink("agents/notes", root.join("inside")).unwrap();
    std::os::unix::fs::symlink("..", root.join("outside")).unwrap();
    let link = |source: &str| json!({"id": format!("link:~/{source}"), "kind": "link", "at": "rig.ts:3:1", "target": format!("~/{source}"), "source": source, "sync": true});
    let plan = json!({"at": "rig.ts:1:1", "profiles": {"lin": {
        "os": "linux", "at": "rig.ts:1:1", "calls": [link("agents/notes"), link("inside"), link("outside")],
        "skills": [{"at": "rig.ts:2:1", "dir": "~/.claude/skills", "from": "agents/skills"}],
    }}});
    let case =
        Case::new("locked", root, Build::Gives(plan, BTreeMap::from([("rig.ts".into(), None)])));
    let allow = |mode| fs::set_permissions(&agents, fs::Permissions::from_mode(mode)).unwrap();
    allow(0o000);
    if fs::read_dir(&agents).is_ok() {
        return;
    }
    let mut go = ask(&json!({"Repos": [case.question()]}));
    let mut rust = case.answer();
    let config = case.read(Tree::on_disk(&case.root));
    allow(0o755);
    let shared = config.shared().unwrap();
    assert_eq!(shared.skill_folders, [RepoPath::from("agents/skills")]);
    assert_eq!(shared.marks, [RepoPath::from("agents/notes"), RepoPath::from("inside")]);
    for answer in [&mut go["Repos"][0], &mut rust] {
        let error = answer["ScopeError"].take();
        let error = error.as_str().unwrap().to_lowercase();
        assert!(error.contains("agents/skills") && error.contains("permission denied"), "{error}");
    }
    compare_all("Repos", &go, &[case.name], &[rust]);
}

/// A lone surrogate is text to `rig.ts` and to no reader of its plan.
#[test]
fn settings_that_cannot_be_read_are_a_problem_and_link_no_skill() {
    let folder = tempfile::tempdir().unwrap();
    fs::write(folder.path().join("rig.yaml"), "").unwrap();
    fs::create_dir_all(folder.path().join("skills/private")).unwrap();
    let read = |options: &str, default: &str| {
        let plan = format!(
            r#"{{"at": "rig.ts:1:1", "default": {default}, "profiles": {{"lin": {{"os": "linux", "at": "rig.ts:1:1", "calls": [], "skills": [
                {{"at": "rig.ts:2:1", "dir": "~/.claude/skills", "from": "skills", "options": {options}}}
            ]}}}}}}"#
        );
        Config::read(Tree::on_disk(folder.path()), || {
            Ok(Built { plan: RawValue::from_string(plan).unwrap(), files: Default::default() })
        })
    };
    let config = read(r#"{"exclude": ["a\ud800", "private"]}"#, "{}");
    let problem = config.skills(Some("lin")).unwrap_err().to_string();
    assert!(
        problem.starts_with("rig.ts:2: skills ~/.claude/skills: cannot read its options: "),
        "{problem}"
    );
    assert_eq!(config.problems().to_string(), problem);
    let problem = read("{}", r#"{"linux": "a\ud800"}"#).problems().to_string();
    assert!(problem.starts_with("rig.ts:1: default: cannot be read: "), "{problem}");
}

const RIG_FILES: [&str; 93] = [
    "",
    "# nothing\n",
    "---\n",
    "sync:\n  every: 5m\nupgrade:\n  every: daily\n  managers: [mise]\n",
    "sync: {every: soon}\n",
    "upgrade: {managers: [apt, mise, brew-formula]}\n",
    "upgrade: {managers: []}\n",
    "upgrade: {managers: }\n",
    "upgrade: {managers: mise}\n",
    "upgrade: {managers: [[mise], ~, mise]}\n",
    "upgrade: {every: dayly}\n",
    "upgrade: {every: [daily]}\n",
    "upgrade: {evry: daily}\n",
    "sync: {brnach: main}\n",
    "sync: {branch: 001}\n",
    "sync: {branch: \"\"}\n",
    "sync: {branch: }\n",
    "timers: {}\n",
    "snyc: {}\n",
    "sync: [a]\n",
    "- a\n",
    "text\n",
    "~\n",
    "config: ts\n",
    "profiles: {lin: {os: linux}}\ndefault: {linux: lin}\n",
    "modules: {shell: {dir: files}}\nskills: {source: shared}\nhooks: {pre-push: true}\n",
    "sync: {quiet: 5m, commit: [skills], manifest: copied.json}\n",
    "sync: {quite: 5m}\n",
    "x-a: &a {every: 5m}\nsync: *a\n",
    "sync: *a\n",
    "sync: {every: 5m}\nsync: {}\n",
    "sync: {}\n---\nprofiles: {}\n",
    "sync: {}\n---\nprofiles: [\n",
    "\n\n--- \nsync: {}\n...\n---\n",
    "sync: {}\n...\nx: y\n",
    "<<: {rig: 0.6.1}\nsync: {}\n",
    "rig: \"0.6.1\"\n",
    "rig: 0.6.1\n",
    "rig: \">=0.6.1\"\n",
    "rig: >=0.6.1\n",
    "rig: \">= 0.6.1\"\n",
    "rig: \">=v0.6.1\"\n",
    "rig: \">=\"\n",
    "rig: v0.6.1\n",
    "rig: \">=0.6\"\n",
    "rig: latest\n",
    "rig: 1.0\n",
    "rig:\n",
    "rig: \"\"\n",
    "rig: [0.6.1]\n",
    "rig: {release: \"0.7.0\"}\n",
    "rig:\n  release: 0.7.0\n  and: [a, 'b']\n",
    "rig:\n  - 0.7.0\n",
    "rig: !!str 1.0\n",
    "rig: !!binary MC42LjE=\n",
    "rig: !!binary '?'\n",
    "rig: 0.6.1\ntimers: {}\n",
    "timers: {}\n",
    "timers: {}\ntimers: {}\n",
    "a: b: c\n",
    "a: [\n",
    "a: {b: c\n",
    "a: \"b\n",
    "a: 'b\n",
    "a:\n\t- b\n",
    "a: b\n c: d\n",
    "a: %x\n",
    "a: @x\n",
    "a: |\n  x\n b\n",
    "%YAML 1.1\n---\nsync: {}\n",
    "a: \"\\x\"\n",
    "a: &\n",
    "a: !<x\n",
    "? a\n: b\n? [c]\n: d\n",
    "a: [!b,c]\n",
    "sync: {branch: !!str 1, every: \"!x, 5m\"} # !y, z\nupgrade: {every: ! daily}\n",
    "sync: {branch: \"a !b, c\", every: !!str,}\n",
    "rig: 0.6.1",
    "sync: {}\n\t\nupgrade: {}\n",
    "sync:\n  every: 5m\n\t\n  branch: x\n",
    "sync:\n  every: 5m\n  \t\n  branch: x\n",
    "sync: {}\n\t# note\n",
    "sync: {}\n\t",
    "sync:\n  branch: a\n \t\r\n    b\n",
    "sync:\n\t# note\n  branch: x\n",
    "sync: {every: 5m,\n\t# note\n branch: x}\n",
    "\u{feff}\t\nsync: {branch: \"!a, b\", every: !!str,}\n\t# !y, z\n",
    "sync:\n  branch: |\n    a\n    \t\n    \t# b\n    c\n",
    "sync:\n  branch: \"a\n\t\n\t# b\"\n",
    "a: \"b\\",
    "sync:\n  branch: |\n    a",
    "sync:\n  branch: |+\n    a\n\n  ",
    "sync:\n\tbranch: x\n",
];

const EVERY: [&str; 30] = [
    "10m",
    "1h30m",
    "1.5h",
    "0",
    "-5m",
    "59s",
    "59.5s",
    "60s",
    "+2m",
    "1h1m1s1ms1us1ns",
    "1\u{b5}s",
    "1\u{3bc}s",
    "1500us",
    "1500ns",
    "1ms",
    ".5h",
    "5.m",
    ".m",
    "1",
    "1d",
    "m",
    "1h ",
    "9999999h",
    "2562047h",
    "1.2.3h",
    "-1.5s",
    "1h-1m",
    "90000ms",
    "0.000000001s",
    "-0",
];

#[test]
fn every_rig_yaml_reads_as_go_reads_it() {
    let every = EVERY.iter().map(|every| format!("sync:\n  every: {every}\n"));
    let files: Vec<_> = RIG_FILES.iter().map(ToString::to_string).chain(every).collect();
    let folder = tempfile::tempdir().unwrap();
    let rust = files.iter().map(|file| {
        let (rig, found) = Rig::parse(file.as_bytes());
        fs::write(folder.path().join("rig.yaml"), file).unwrap();
        let (loaded, again) = Rig::load(folder.path());
        assert_eq!((&rig, &found), (&loaded, &again), "{file}");
        let shown = |pin: Option<Pin>| pin.map_or_else(String::new, |pin| pin.to_string());
        let pin_of = Rig::pin_of(folder.path());
        json!({
            "Pin": shown(rig.pin.clone()), "Branch": rig.sync.branch, "Every": rig.sync.every.as_nanos(),
            "Period": rig.upgrade.every.name(), "Named": rig.upgrade.managers.is_some(),
            "Managers": rig.upgrade.by_hand().iter().map(|m| m.name()).collect::<Vec<_>>(),
            "Problems": problems(&found), "PinOf": shown(pin_of.clone().unwrap_or_default()), "PinError": error_text(pin_of),
        })
    });
    let rust: Vec<_> = rust.collect();
    let mut answer = ask(&json!({"Rigs": files}));
    // Go keeps a wrong time and period beside the problem that stops every command.
    for (go, rust) in answer["Rigs"].as_array_mut().unwrap().iter_mut().zip(&rust) {
        if !rust["Problems"].as_array().unwrap().is_empty() {
            go["Every"] = rust["Every"].clone();
            go["Period"] = rust["Period"].clone();
        }
    }
    // The YAML libraries have words of their own, and ours points at a bracket or a quote that nothing closes.
    let mut refused = 0;
    let answers = answer["Rigs"].as_array_mut().unwrap().iter_mut().zip(&rust);
    for ((go, rust), file) in answers.zip(&files) {
        if let Some(Err(_)) = rig_yaml::documents(file.as_bytes()).first() {
            assert_eq!(go["Problems"].as_array().unwrap().len(), 1, "{file:?}: {go}");
            assert_ne!(go["PinError"], "", "{file:?}");
            assert_ne!(rust["PinError"], "", "{file:?}");
            for field in ["Problems", "PinError"] {
                go[field] = rust[field].clone();
            }
            refused += 1;
        }
    }
    assert!(refused > 10, "{refused} files do not parse");
    let names: Vec<_> = files.iter().map(|file| format!("{file:?}")).collect();
    compare_all("Rigs", &answer, &names, &rust);
}

const MACHINE_FILES: [&str; 48] = [
    "",
    "repo: ~/conf\nprofile: dev\n",
    "repo: ~\n",
    "repo: \"~\"\n",
    "repo: ~/a/../b/\n",
    "repo: relative\nprofile: 001\n",
    "repo: [a]\nprofile: {a: b}\n",
    "repo: !!binary L2EvYg==\n",
    "id: m-7f3a\nreport: {url: 'http://127.0.0.1:8080/api/report'}\n",
    "extensions: off\nself_upgrade: on\nsigners: ~/.ssh/allowed_signers\n",
    "extensions: on\nself_upgrade: off\nsigners: \"~\"\n",
    "extensions: \"off\"\n",
    "repository: x\n",
    "id: m 1\n",
    "id: \"\"\n",
    "id: [x]\n",
    "id:\n",
    "id: m-7f3a\nreport: {url: 'http://hub.example/report'}\n",
    "report: {url: 'ftp://hub.example/report'}\n",
    "report: {}\n",
    "report:\n",
    "report: x\n",
    "report: {url: }\n",
    "report: {url: [x]}\n",
    "report: {ulr: x}\n",
    "signers: allowed_signers\n",
    "signers:\n",
    "signers: [x]\n",
    "extensions: of\n",
    "extensions:\n",
    "extensions: \"a\\tb\\u200b\\\"\"\n",
    "extensions: [off]\n",
    "self_upgrade: yes\n",
    "extensions: off\nextensions: on\n",
    "x-a: &a {extensions: on}\n<<: *a\n",
    "id: &extensions m-1\n*extensions : on\n",
    "id: m-1\n---\nextensions: off\n",
    "x-a: {<<: {extensions: on}}\n",
    "report: {url: 'https://a.example/r', url: 'https://b.example/r'}\n",
    "x: [&a 1, *a]\n",
    "\"<<\": 1\n",
    "- repo\n",
    "repo: a\n  b: c\n",
    "id: m-1 # comment\n",
    "\u{feff}id: m-1\n",
    "id: m-1\r\nprofile: dev\r\n",
    "repo: /r\n\t\nprofile: dev\n",
    "repo: /r\nprofile: dev\n\t# note\n",
];

#[test]
fn every_machine_yaml_reads_as_go_reads_it() {
    let home = tempfile::tempdir().unwrap();
    let home = real_folder(home.path());
    let file = rig_config::machine_file(&home);
    fs::create_dir_all(file.parent().unwrap()).unwrap();
    let answer = ask(&json!({"Machines": MACHINE_FILES.as_slice(), "Home": home}));
    let rust = MACHINE_FILES.map(|text| {
        fs::write(&file, text).unwrap();
        let read = Machine::load(&home);
        json!({"Machine": machine(read.as_ref().unwrap_or(&Machine::default())), "Error": error_text(read)})
    });
    let names = MACHINE_FILES.map(|text| format!("{text:?}"));
    compare_all("Machines", &answer, &names, &rust);
}

/// A second read could find other text, so an empty file would pass for one without `signers`. A pipe
/// gives its text once, and whoever opens it again waits.
#[cfg(unix)]
#[test]
fn machine_yaml_is_read_once() {
    let home = tempfile::tempdir().unwrap();
    let file = rig_config::machine_file(home.path());
    fs::create_dir_all(file.parent().unwrap()).unwrap();
    let made = std::process::Command::new("mkfifo").arg(&file).status().unwrap();
    assert!(made.success());
    let (send, loaded) = std::sync::mpsc::channel();
    let at = home.path().to_owned();
    std::thread::spawn(move || send.send(Machine::load(&at)).unwrap());
    fs::write(&file, "signers: /allowed\n").unwrap();
    let machine = loaded.recv_timeout(std::time::Duration::from_secs(10)).unwrap().unwrap();
    assert_eq!(machine.signers, Some("/allowed".into()));
}

#[test]
fn a_saved_machine_yaml_has_the_bytes_go_writes_and_reads_back() {
    let words = "plain|a b|#: x|a: b|a #b|- a|-|?|~|null|true|Yes|yEs|off|y|N|<<|1|1.0|1e3|0x1f|0o7|0b1|1_000|+1|-|-1|.5|.|.inf|-.INF|.nan|+.nan|1.2.3|12:30|1:2:3|1:99|2026-12-01|2026-1-2|2026-13-01|2026-02-30|2026-12-01T10:00:00Z|2026-12-01 10:00:00|001|0x|1e|'a'|\"a\"|a'b|{a}|[a]|a,b|&a|*a|!a|%a|@a|`a|a:|:a|a\\b|C:\\Users\\a b|é|\u{a0}|\u{200b}x|\u{feff}|a\tb|\ta| a|a |a\nb|\n|\n\n|a\n|\n a|\u{85}|\u{7f}|\u{1}|=|a=b|https://x.example/r?a=b#c|...|---|--- a|a\r\nb";
    let mut machines: Vec<_> = words
        .split('|')
        .map(|word| Machine {
            repo: Some(word.into()),
            profile: Some(word.into()),
            ..Machine::default()
        })
        .collect();
    machines.push(Machine::default());
    machines.push(Machine {
        repo: Some("/r".into()),
        profile: Some("p".into()),
        id: Some("1".into()),
        report_url: Some("https://hub.example/r".into()),
        extensions_off: true,
        signers: Some(std::env::temp_dir().join("s")),
        self_upgrade: true,
    });
    machines.push(Machine {
        profile: Some("long ".repeat(40)),
        id: Some("on".into()),
        ..Machine::default()
    });
    let answer = ask(&json!({"Save": machines.iter().map(machine).collect::<Vec<_>>()}));
    let rust = machines.iter().map(|machine| {
        let home = tempfile::tempdir().unwrap();
        assert!(machine.save(home.path()).unwrap());
        assert!(!machine.save(home.path()).unwrap(), "the same settings write nothing");
        let data = fs::read_to_string(rig_config::machine_file(home.path())).unwrap();
        let read = Machine::load(home.path());
        // A path that starts with ~ is read as one in the home folder.
        let home_path = machine.repo.as_ref().is_some_and(|repo| repo.starts_with("~"));
        if !home_path {
            assert_eq!(read.as_ref(), Ok(machine), "{data}");
        }
        data.into()
    });
    let rust: Vec<_> = rust.collect();
    let names: Vec<_> = machines.iter().map(|machine| format!("{:?}", machine.profile)).collect();
    compare_all("Save", &answer, &names, &rust);
}

/// The YAML libraries write these texts in different bytes.
#[test]
fn a_machine_yaml_with_rare_letters_is_read_back() {
    let home = tempfile::tempdir().unwrap();
    for word in ["\u{1f600}", "\u{2028}", "a\u{2029}b"] {
        let machine =
            Machine { repo: Some(word.into()), profile: Some(word.into()), ..Machine::default() };
        assert!(machine.save(home.path()).unwrap());
        assert_eq!(Machine::load(home.path()), Ok(machine));
    }
}

#[cfg(target_os = "linux")]
#[test]
fn a_repo_whose_path_is_not_utf_8_is_saved_and_read_back() {
    use std::os::unix::ffi::OsStringExt;
    let home = tempfile::tempdir().unwrap();
    for length in [1, 60] {
        let repo = std::ffi::OsString::from_vec([b"/r/".to_vec(), vec![0xff; length]].concat());
        let machine =
            Machine { repo: Some(repo.into()), profile: Some("p".into()), ..Machine::default() };
        assert!(machine.save(home.path()).unwrap());
        assert_eq!(Machine::load(home.path()), Ok(machine));
    }
}

#[test]
fn every_pin_gets_the_verdict_go_gives() {
    let pins = [
        "",
        "0.6.1",
        "0.7.0-rc.1",
        ">=0.6.1",
        ">=0.9.0",
        ">=0.10.0",
        ">=0.6",
        ">= 0.6.1",
        ">=v0.6.1",
        "v0.6.1",
        "latest",
        "1.0",
        "0.06.1",
        ">=0.06.1",
        "99999999999999999999.0.0",
        ">=0.6.1 ",
        "1..2",
        "1.2.3.4",
    ];
    let lines = [
        "0.6.0 (commit abc)",
        "dev",
        "0.6.1 (commit abc, built 2026-12-01)",
        "0.6.0",
        "0.7.0",
        "dev (commit abc)",
        "0.6.1-rc.1",
        "",
        "0.10.0 (commit abc)",
        "1.0.0",
        "0.9.9",
        "0.6.1",
    ];
    let cases: Vec<_> = pins.iter().flat_map(|pin| lines.map(|line| (*pin, line))).collect();
    let answer = ask(
        &json!({"Pins": cases.iter().map(|(pin, line)| json!({"Pin": pin, "Line": line})).collect::<Vec<_>>()}),
    );
    let rust = cases.iter().map(|(pin, line)| {
        let read = Pin::parse(pin);
        let want = match &read {
            Ok(pin) => Some(pin.clone()),
            Err(_) if pin.is_empty() => None,
            Err(_) => Some(Pin::Unreadable((*pin).into())),
        };
        let install = want.as_ref().and_then(Pin::how_to_install);
        let check = PinCheck::new(want, Release::of_version_line(line));
        json!({
            "Verdict": check.verdict, "Holds": check.holds(), "Met": check.is_met(), "Problem": error_text(read),
            "Newer": check.newer().map(ToString::to_string).unwrap_or_default(), "Install": install.unwrap_or_default(),
            "Held": check.why_held().unwrap_or_default(), "Warning": check.dev_warning().unwrap_or_default(),
        })
    });
    let rust: Vec<_> = rust.collect();
    let names: Vec<_> = cases.iter().map(|case| format!("{case:?}")).collect();
    compare_all("Pins", &answer, &names, &rust);
}

#[test]
fn a_pin_is_written_where_go_writes_it() {
    let files = [
        "# settings\nsync:\n  branch: main\n",
        "sync: {branch: main}",
        "# settings\r\nsync:\r\n  branch: main\r\n",
        "rig: 0.6.1 # the fleet\r\n\r\nsync: {}\r\n",
        "",
        "rig: \"0.6.1\"",
        "rig: '0.6.1'   #x\n",
        "rig:\n  0.6.1\n",
        "rig: >-\n  0.6.1\n",
        "{sync: {branch: main}}\n",
        "{rig: 0.6.1}\n",
        "- a\n",
        "a: @x\n",
        "rig: 0.6.1\nrig: 0.6.2\n",
        "rig: # none yet\n",
        "rig: |\n  0.6.1",
        "a: 1\na: 2\n",
        "sync: {}\n---\na: b\n",
        "\"rig\": 0.6.1\n",
        "rig: [0.6.1]\n",
        "rig: \n",
        "rig: ~\nsync: {}\n",
        "# only\n",
        "sync: {} # last",
        "\u{feff}rig: 0.6.1 # \u{e9}\n",
        "x: \u{1f600}\nrig: 0.6.1 # y\n",
        "a: &a 1\nb: *a\n",
        "rig: 0.6.1 \n",
        "sync: {}\n...\n",
        "rig : 0.6.1\n",
    ];
    let pins = ["0.7.0", ">=0.7.0"];
    let cases: Vec<_> = files.iter().flat_map(|file| pins.map(|pin| (*file, pin))).collect();
    let answer = ask(
        &json!({"SetPins": cases.iter().map(|(data, pin)| json!({"Data": data, "Pin": pin})).collect::<Vec<_>>()}),
    );
    let rust = cases.iter().map(|(data, pin)| {
        match with_pin(data.as_bytes(), &Pin::parse(pin).unwrap()) {
            Ok(data) => String::from_utf8(data).unwrap().into(),
            Err(error) => format!("error {error}").into(),
        }
    });
    let rust: Vec<_> = rust.collect();
    let names: Vec<_> = cases.iter().map(|case| format!("{case:?}")).collect();
    compare_all("SetPins", &answer, &names, &rust);
}

#[test]
fn a_command_works_on_the_repo_go_finds() {
    let home = tempfile::tempdir().unwrap();
    let home = real_folder(home.path());
    for name in ["flag", "env", "here", "remembered", ".dotfiles"] {
        fs::create_dir_all(home.join(name).join("base/deeper")).unwrap();
        fs::write(home.join(name).join("rig.yaml"), "").unwrap();
    }
    let bare = home.join("bare");
    fs::create_dir_all(bare.join("folder")).unwrap();
    let mut cases = Vec::new();
    for home in [&home, &bare] {
        for flag in ["", "flag", "bare", "~/flag/../env"] {
            for env in ["", "env"] {
                for dir in
                    ["", "here", "here/base/deeper", "bare/folder", "remembered/base", ".dotfiles"]
                {
                    for repo in ["", "remembered", "bare", "~/.dotfiles"] {
                        cases.push((home, flag, env, dir, repo));
                    }
                }
            }
        }
    }
    let path = |name: &str| match name {
        "" => None,
        _ if name.starts_with('~') => Some(PathBuf::from(name)),
        _ => Some(name.split('/').fold(home.clone(), |path, part| path.join(part))),
    };
    let question = cases.iter().map(|(home, flag, env, dir, repo)| {
        let remembered = Machine { repo: path(repo), ..Machine::default() };
        json!({
            "Flag": text(path(flag).as_deref()), "Env": text(path(env).as_deref()), "Dir": text(path(dir).as_deref()),
            "Home": home, "Machine": machine(&remembered),
        })
    });
    let answer = ask(&json!({"Finds": question.collect::<Vec<_>>()}));
    let rust = cases.iter().map(|(home, flag, env, dir, repo)| {
        let (flag, env, dir) = (path(flag), path(env), path(dir));
        let machine = Machine { repo: path(repo), ..Machine::default() };
        let search = Search {
            flag: flag.as_deref(), environment: env.as_deref(), current_folder: dir.as_deref(), machine: &machine, home,
        };
        match search.find() {
            Ok(repo) => {
                let source = match repo.named_by {
                    NamedBy::Flag => 0,
                    NamedBy::Environment => 1,
                    NamedBy::Folder => 2,
                    NamedBy::Machine => 3,
                    NamedBy::Dotfiles => 4,
                };
                json!({"Path": repo.path, "Skipped": text(repo.skipped.as_deref()), "Error": "", "Source": source, "Chosen": repo.is_chosen()})
            }
            Err(error) => json!({"Path": "", "Skipped": "", "Error": error.to_string(), "Source": 0, "Chosen": true}),
        }
    });
    let rust: Vec<_> = rust.collect();
    let names: Vec<_> = cases.iter().map(|case| format!("{case:?}")).collect();
    compare_all("Finds", &answer, &names, &rust);
}

#[test]
fn names_urls_and_shared_values_are_what_go_makes_of_them() {
    let known = ["lin", "linux", "work", "\u{e9}t\u{e9}", "", "review", "common/agents/skills"];
    let names = [
        "lni",
        "lin",
        "linxu",
        "wrok",
        "ete",
        "x",
        "",
        "rewiev",
        "reviews",
        "common/agent/skils",
        "nothing alike",
    ];
    let suggested: Vec<_> =
        names.iter().flat_map(|name| known.map(|known| (*name, known))).collect();
    let urls = [
        "https://hub.example/api",
        "HTTPS://hub.example",
        "http://localhost",
        "http://localhost:8080/x",
        "http://127.0.0.1",
        "http://127.9.9.9:1/",
        "http://[::1]:8/x",
        "http://[::ffff:127.0.0.1]/",
        "http://hub.example",
        "http://localhost.example",
        "http://10.0.0.1",
        "ftp://hub.example",
        "hub.example/api",
        "",
        "https://",
        "https:/x",
        "https:x",
        "//hub.example",
        "https://hub.example:port/",
        "https://a b.example",
        "https://hub.example/a b",
        "https://hub.example/%zz",
        "https://hub.example/%20",
        "https://user:pw@hub.example/",
        "https://hub.example/#x",
        "https://[::1",
        "https://hub.example\n",
        "https://h%41b.example",
        "https://h%c3%a9.example",
        "https://\u{e9}.example",
        "://x",
        "1http://x",
        "https://a:1:2/",
        "https://a?b",
        "http://localhost?x#y",
        "https://a\\b",
        "https://a/\\b",
        "https://a^b",
        "http://0x7f.1",
        "https://[1.2.3.4]/",
    ];
    let target = "~/.app.json";
    let encoded: Vec<(Vec<&str>, PlanValue)> = [
        (vec!["ui", "theme"], "\"light\"".to_owned()),
        (vec!["a"], "true".into()),
        (vec!["a.b", "\u{e9}\"\\\n<&>\u{200b}"], "\"<&>\\u2028\"".into()),
        (vec![], "false".into()),
        (vec!["a"], format!("\"{}\"", "\\\"".repeat(2100))),
        (vec!["a"], format!("\"{}\"", "x".repeat(4030))),
    ]
    .into_iter()
    .map(|(key, value)| (key, PlanValue::from_plan(&value).unwrap()))
    .collect();
    let answer = ask(&json!({
        "Suggest": suggested.iter().map(|(name, known)| json!({"Name": name, "Known": known})).collect::<Vec<_>>(),
        "ReportURL": urls.as_slice(),
        "Encode": encoded.iter().map(|(key, value)| json!({"Target": target, "Key": key, "Value": value.json()})).collect::<Vec<_>>(),
    }));
    let rust: Vec<Value> =
        suggested.iter().map(|(name, known)| suggest(name, [*known, "zzzzzzzzz"]).into()).collect();
    compare_all(
        "Suggest",
        &answer,
        &suggested.iter().map(|case| format!("{case:?}")).collect::<Vec<_>>(),
        &rust,
    );
    let rust: Vec<Value> =
        urls.iter().map(|url| error_text(check_report_url(url)).into()).collect();
    compare_all("ReportURL", &answer, &urls.map(|url| format!("{url:?}")), &rust);
    let rust = encoded.iter().map(|(key, value)| {
        let key = rig_native::doc::Path(key.iter().map(ToString::to_string).collect());
        let rig_config::Data::Literal(value) = value.data.clone() else { unreachable!() };
        let file = preference_file(target, &key);
        let data = match (Preference { target: target.into(), key, value }).encode() {
            Ok(data) => String::from_utf8(data).unwrap(),
            Err(error) => format!("error {error}"),
        };
        json!([file, data])
    });
    let rust: Vec<_> = rust.collect();
    compare_all(
        "Encode",
        &answer,
        &(0..rust.len()).map(|n| format!("value {n}")).collect::<Vec<_>>(),
        &rust,
    );
}
