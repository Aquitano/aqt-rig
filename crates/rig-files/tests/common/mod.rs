//! Runs of apply that both programs make, each on a home folder of its own, and what they give.
#![allow(clippy::unwrap_used, clippy::panic, dead_code)]

use std::collections::BTreeMap;
use std::fs;
use std::panic::{AssertUnwindSafe, catch_unwind, resume_unwind};
use std::path::{Path, PathBuf};

use rig_config::{
    Available, Call, CallKind, Condition, Data, File, FileFormat, Given, Known, Literal, Os, Plan,
    Secret, Site, Value,
};
use rig_domain::Kept;
use rig_files::{
    About, Address, Addresses, AfterRelease, Comparison, Consent, Difference, Effect, FileAction,
    Files, Outcome, State, TargetFile, Values, Why,
};
use rig_native::doc::{self, Format, from_json, to_typed};
use rig_native::links::GivenBack;
use rig_native::records::StateFolder;
use serde::Serialize;
use serde_json::{Value as Json, json};

/// One run on one home folder.
#[derive(Clone, Debug, Default, Serialize)]
#[serde(rename_all = "PascalCase")]
pub struct Run {
    pub home: PathBuf,
    pub repo: PathBuf,
    pub profile: String,
    pub calls: Vec<Declared>,
    pub values: BTreeMap<String, String>,
    pub raw: BTreeMap<String, Json>,
    pub sensitive: Vec<String>,
    pub unset: Vec<String>,
    pub links: Vec<PathBuf>,
    pub overwrite: Vec<String>,
    pub copies: BTreeMap<PathBuf, PathBuf>,
    pub agree: bool,
    pub dry: bool,
    /// The point the run ends at: 1 claimed, 2 written, 3 based, or 0 for none.
    pub cut: u8,
}

/// A call of `rig.ts` that sets a file.
#[derive(Clone, Debug, Serialize)]
#[serde(rename_all = "PascalCase")]
pub struct Declared {
    pub target: String,
    pub format: String,
    pub when: Vec<[Json; 2]>,
    pub doc: Json,
}

fn value(json: &Json) -> Value {
    Value::from_plan(&json.to_string()).unwrap()
}

pub fn format_named(name: &str) -> FileFormat {
    match name {
        "json" => FileFormat::Keys(Format::Json),
        "toml" => FileFormat::Keys(Format::Toml),
        "ini" => FileFormat::Keys(Format::Ini),
        "gitconfig" => FileFormat::Keys(Format::Gitconfig),
        "text" => FileFormat::Text,
        _ => panic!("no format is called {name}"),
    }
}

impl Run {
    /// A run on a new home folder below `root`.
    pub fn at(root: &Path) -> Self {
        let run = Self {
            home: root.join("home"),
            repo: root.join("repo"),
            profile: "main".into(),
            ..Self::default()
        };
        for folder in [&run.home, &run.repo] {
            fs::create_dir_all(folder).unwrap();
        }
        run
    }

    pub fn declaring(&self, format: &str, target: &str, doc: Json) -> Self {
        let (target, format) = (target.into(), format.into());
        let calls = vec![Declared { target, format, when: Vec::new(), doc }];
        Self { calls, ..self.clone() }
    }

    pub fn plan(&self) -> Plan {
        let calls = self.calls.iter().map(|call| {
            let when = call.when.iter().map(|[on, is]| match (value(on).data, value(is).data) {
                (Data::Reference(on), Data::Literal(is)) => Condition { on, is },
                other => panic!("{other:?} is no condition"),
            });
            let file = File {
                target: call.target.clone(),
                format: format_named(&call.format),
                content: value(&call.doc),
            };
            Call {
                id: format!("file:{}", call.target),
                at: Site::default(),
                via: Vec::new(),
                when: when.collect(),
                kind: CallKind::File(file),
            }
        });
        let calls = calls.collect();
        Plan {
            profile: self.profile.clone(),
            os: Os::current(),
            calls,
            inputs: Vec::new(),
            read: Default::default(),
        }
    }

    pub fn known(&self) -> Known {
        let mut values = BTreeMap::new();
        let given = |name: &String, value: doc::Value| {
            if self.sensitive.contains(name) {
                Available::Sensitive(Given::Value(Secret::new(vec![name.clone()], value)))
            } else {
                Available::Public(Given::Value(value))
            }
        };
        for (name, text) in &self.values {
            values
                .insert(name.clone(), given(name, doc::Value::from(&Literal::Text(text.clone()))));
        }
        for (name, json) in &self.raw {
            values
                .insert(name.clone(), given(name, from_json(json.to_string().as_bytes()).unwrap()));
        }
        for name in &self.unset {
            values.insert(name.clone(), Available::Public(Given::Unset));
        }
        Known { values, ..Known::default() }
    }

    /// Gives `act` the home folder of the run and the files it declares.
    pub fn on_files<T>(&self, act: impl FnOnce(Files<'_>, &[TargetFile<'_>]) -> T) -> T {
        let (plan, known, state) = (self.plan(), self.known(), StateFolder::of(&self.home));
        let files = Files {
            home: &self.home,
            repo: &self.repo,
            state: &state,
            profile: &self.profile,
            known: &known,
            links: self.links.iter().cloned().collect(),
            overwrite: self.overwrite.iter().cloned().collect(),
            consent: Consent::default(),
        };
        act(files, &TargetFile::of_plan(&plan))
    }

    /// Makes the run in Rust and gives what [`from_go`] makes of Go's answer.
    pub fn answer(&self) -> Json {
        self.on_files(|files, declared| self.answer_of(files, declared))
    }

    fn answer_of(&self, mut files: Files<'_>, declared: &[TargetFile<'_>]) -> Json {
        let released = files.released(declared).unwrap();
        let names: Vec<_> =
            released.files.iter().map(|f| format!("{} {}", f.target, f.format)).collect();
        let all: Vec<_> = released.files.iter().chain(declared).collect();
        let compared: Vec<_> = all.iter().map(|file| comparison(files.compare(file))).collect();
        let mut questions = files.questions(declared);
        questions.sort_by_key(|question| !matches!(question.about, About::Place(_)));
        let asked: Vec<_> = questions
            .iter()
            .map(|question| {
                let (place, path) = match &question.about {
                    About::Place(found) => (found.to_string(), json!([])),
                    About::Key(key) => (String::new(), json!(key.0)),
                    About::SecretKey => (String::new(), Json::Null),
                    About::Text => (String::new(), json!([])),
                };
                json!({"target": question.target, "place": place, "path": path})
            })
            .collect();
        if self.agree {
            files.consent = Consent::to(questions);
        }
        let mut after = AfterRelease::default();
        for (path, copy) in &self.copies {
            after.link_goes(path, Some(copy.clone()));
        }
        let mut outcomes = Vec::new();
        let mut is_cut = false;
        for file in all {
            let made = catch_unwind(AssertUnwindSafe(|| {
                if self.dry {
                    return files.preview(file, &mut after);
                }
                files.decide(file).apply(&mut |point| {
                    if point as u8 + 1 == self.cut {
                        resume_unwind(Box::new("cut off"));
                    }
                })
            }));
            match made {
                Ok(made) => outcomes.push(outcome(&made)),
                Err(cut) if cut.is::<&str>() => {
                    is_cut = true;
                    break;
                }
                Err(broken) => resume_unwind(broken),
            }
        }
        json!({
            "compared": compared, "questions": asked, "released": names,
            "unread": !released.unread.is_empty(), "outcomes": outcomes, "cut": is_cut,
        })
    }
}

fn effect(effect: Effect) -> (u8, bool, bool) {
    match effect {
        Effect::Wrote { reset } => (1, reset, false),
        Effect::FoundAsDeclared => (2, false, false),
        Effect::GaveBack => (4, false, false),
        Effect::Released => (5, false, false),
        Effect::Kept(Kept::InTheWay) => (6, false, false),
        Effect::Kept(Kept::Blocked) => (6, false, true),
        Effect::Kept(Kept::ChangedOutside) => (7, false, false),
        Effect::Kept(Kept::Conflict) => (8, false, false),
        Effect::ChangedSince => (9, false, false),
        Effect::NotApplied => (10, false, false),
        Effect::Raced => (11, false, false),
    }
}

fn address<N>(address: &Address<N>, name: Json) -> Json {
    let (outcome, reset, blocked) = effect(address.effect);
    let why = match address.why {
        None => 0,
        Some(Why::LineGone) => 1,
        Some(Why::ConditionFalse) => 2,
        Some(Why::OtherProfile) => 3,
    };
    json!({"path": name, "outcome": outcome, "reset": reset, "blocked": blocked, "why": why})
}

fn typed(value: Option<&doc::Value>) -> Json {
    value.map_or(Json::Null, |value| serde_json::from_str(&to_typed(value)).unwrap())
}

fn comparison(comparison: Comparison) -> Json {
    let (mut diff, mut leaves, mut missing, mut place) =
        (Json::Null, json!([]), json!([]), String::new());
    let difference = match comparison.difference {
        Difference::Same => 0,
        Difference::NotGenerated => 2,
        Difference::WaitsForValues(names) => {
            missing = json!(names);
            3
        }
        Difference::CannotRender(_) => 4,
        Difference::CannotRead(_) => 5,
        Difference::Obstructed { found, waits } => {
            (place, missing) = (found.to_string(), json!(waits));
            6
        }
        Difference::Text(text) => {
            diff = json!(text);
            1
        }
        Difference::GivesBack(why) => {
            let given = Address { name: (), effect: Effect::GaveBack, why };
            let mut leaf = address(&given, json!([]));
            (leaf["recorded"], leaf["hidden"]) = (json!(true), json!(false));
            leaves = json!([leaf]);
            1
        }
        Difference::Secret(secret) => {
            leaves = secret.iter().map(|a| address(a, Json::Null)).collect();
            1
        }
        Difference::Keys(keys) => {
            let leaf = |key: &rig_files::KeyDifference| {
                let mut leaf = address(&key.address, json!(key.address.name.0));
                leaf["recorded"] = json!(key.recorded);
                leaf["hidden"] = json!(matches!(key.values, Values::Hidden));
                if let Values::Shown { wants, holds } = &key.values {
                    (leaf["want"], leaf["holds"]) = (typed(wants.as_ref()), typed(holds.as_ref()));
                }
                leaf
            };
            leaves = keys.iter().map(leaf).collect();
            1
        }
    };
    json!({
        "target": comparison.target, "difference": difference, "diff": diff, "leaves": leaves,
        "missing": missing, "place": place,
    })
}

pub fn state_number(state: &State) -> u8 {
    match state {
        State::Created => 0,
        State::InStep => 1,
        State::Updated => 2,
        State::GaveBack => 3,
        State::AppEdited => 4,
        State::KeptLeaves => 5,
        State::Waiting => 6,
        State::BrokenLive(_) => 7,
        State::Overwritten => 8,
        State::NeedsValues(_) => 9,
        State::BrokenRendering(_) => 10,
        State::Unreadable(_) => 11,
        State::InTheWay(_) => 12,
        State::Raced => 13,
        State::NotApplied => 14,
    }
}

fn outcome(outcome: &Outcome) -> Json {
    let addresses: Vec<_> = match &outcome.addresses {
        Addresses::Open(list) => list.iter().map(|a| address(a, json!(a.name.0))).collect(),
        Addresses::Secret(list) => list.iter().map(|a| address(a, Json::Null)).collect(),
    };
    let changed: Vec<_> = outcome
        .app_changed
        .iter()
        .map(|c| json!({"path": c.key.0, "holds": typed(Some(&c.value)), "allowed": c.allowed, "conflict": c.conflict}))
        .collect();
    let (mut missing, mut if_replaced) = (Vec::new(), Json::Null);
    if let State::NeedsValues(names) = &outcome.state {
        missing.clone_from(names);
    }
    if let State::InTheWay(way) = &outcome.state {
        missing.clone_from(&way.waits);
        if_replaced = way.if_replaced.as_ref().map_or(Json::Null, self::outcome);
    }
    let action = outcome.change().map(|change| match change.action {
        FileAction::Created => "created",
        FileAction::Updated => "updated",
        FileAction::Merged => "merged",
        FileAction::Overwritten => "overwritten",
        FileAction::GaveBack => "gave-back",
        FileAction::Removed => "removed",
        FileAction::LinkReplaced => "link-replaced",
        FileAction::SetAside => "set-aside",
    });
    let back = outcome.folder_back.as_ref();
    let how = back.and_then(|back| back.how);
    json!({
        "target": outcome.target, "state": state_number(&outcome.state), "addresses": addresses,
        "app_changed": changed, "written": outcome.written, "removed": outcome.removed,
        "removes": outcome.removes, "changes": outcome.changes, "missing": missing,
        "found": outcome.found.to_string(), "moved": outcome.moved, "copy": outcome.copy,
        "restore": back.map(|back| &back.from), "restored": how == Some(GivenBack::Restored),
        "gone": how == Some(GivenBack::Gone), "failed": outcome.error().is_some(),
        "if_replaced": if_replaced, "action": action,
    })
}

fn text(json: &Json) -> Json {
    if json.as_str().is_some_and(str::is_empty) { Json::Null } else { json.clone() }
}

fn list(json: &Json) -> Json {
    if json.is_null() { json!([]) } else { json.clone() }
}

fn go_address(go: &Json) -> Json {
    json!({
        "path": list(&go["Path"]), "outcome": go["Outcome"], "reset": go["Reset"],
        "blocked": go["Blocked"], "why": go["Why"],
    })
}

fn items(json: &Json) -> impl Iterator<Item = &Json> {
    json.as_array().into_iter().flatten()
}

fn go_comparison(go: &Json) -> Json {
    let leaf = |go: &Json| {
        let mut leaf = go_address(go);
        let is_hidden = go["Hidden"] == true;
        leaf["recorded"] = json!(go["Recorded"] == true);
        leaf["hidden"] = json!(is_hidden);
        if !is_hidden && go["Outcome"] != 4 {
            (leaf["want"], leaf["holds"]) = (go["Want"].clone(), go["Holds"].clone());
        }
        leaf
    };
    json!({
        "target": go["Target"], "difference": go["Difference"], "diff": text(&go["Diff"]),
        "leaves": items(&go["Leaves"]).map(leaf).collect::<Vec<_>>(), "missing": list(&go["Missing"]),
        "place": if go["Difference"] == 6 { go["Found"].clone() } else { json!("") },
        "hidden": go["Hidden"],
    })
}

fn go_outcome(go: &Json) -> Json {
    let changed: Vec<_> = items(&go["Addresses"])
        .filter(|a| a["Synced"] == true)
        .map(|a| json!({"path": a["Path"], "holds": a["Holds"], "allowed": a["Allowed"] == true, "conflict": a["Outcome"] == 8}))
        .collect();
    let (mut missing, mut if_replaced) = (list(&go["Missing"]), Json::Null);
    if !go["IfReplaced"].is_null() {
        if go["IfReplaced"]["State"] == 9 {
            missing = list(&go["IfReplaced"]["Missing"]);
        } else {
            if_replaced = go_outcome(&go["IfReplaced"]);
        }
    }
    json!({
        "target": go["Target"], "state": go["State"],
        "addresses": items(&go["Addresses"]).map(go_address).collect::<Vec<_>>(),
        "app_changed": changed, "written": go["Written"], "removed": go["Removed"],
        "removes": go["Removes"], "changes": go["Changes"], "missing": missing,
        "found": go["Found"], "moved": text(&go["Moved"]), "copy": text(&go["Copy"]),
        "restore": text(&go["Restore"]), "restored": go["Restored"], "gone": go["CopyGone"],
        "failed": go["Failed"], "if_replaced": if_replaced, "action": text(&go["Action"]),
    })
}

/// Go's answer in the form of [`Run::answer`].
pub fn from_go(go: &Json) -> Json {
    let question =
        |q: &Json| json!({"target": q["Target"], "place": q["Place"], "path": list(&q["Path"])});
    json!({
        "compared": items(&go["Compared"]).map(go_comparison).collect::<Vec<_>>(),
        "questions": items(&go["Questions"]).map(question).collect::<Vec<_>>(),
        "released": list(&go["Released"]), "unread": go["Unread"],
        "outcomes": items(&go["Outcomes"]).map(go_outcome).collect::<Vec<_>>(), "cut": go["Cut"],
    })
}

/// Whether an address of Go says what one of Rust does. Go names only the keys that `rig.ts` wrote once
/// they are no longer declared, and says so once for all the keys below. Rust names every key of a file
/// that never held a secret, and none of another.
fn stands_for(go: &Json, rust: &Json) -> bool {
    let is_same = |name: &str| match name {
        "path" if rust["path"].is_null() => true,
        "path" if go["why"] != 0 => {
            let keys = |address: &Json| items(&address["path"]).cloned().collect::<Vec<_>>();
            keys(rust).starts_with(&keys(go))
        }
        "recorded" | "hidden" | "want" | "holds" if rust["path"].is_null() => true,
        _ => go[name] == rust[name],
    };
    let names = go.as_object().into_iter().chain(rust.as_object()).flat_map(|of| of.keys());
    names.into_iter().all(|name| is_same(name))
}

/// Takes the names of keys out of Go's answer where the Rust answer withholds them, and says how
/// often it did.
pub fn withhold(go: &mut Json, rust: &Json) -> usize {
    let mut withheld = 0;
    let mut names = |go: &mut Json, rust: &Json| {
        let (Some(go), Some(rust)) = (go.as_array_mut(), rust.as_array()) else { return };
        let is_told = rust.iter().all(|rust| go.iter().any(|go| stands_for(go, rust)))
            && go.iter().all(|go| rust.iter().any(|rust| stands_for(go, rust)));
        if is_told {
            withheld += rust.iter().filter(|rust| rust["path"].is_null()).count();
            go.clone_from(rust);
        }
    };
    // Go also asks about a value of a file whose parts cannot be written into it, where a yes does
    // nothing.
    let unwritable: Vec<_> = items(&go["compared"])
        .filter(|compared| compared["difference"] == 4)
        .map(|compared| compared["target"].clone())
        .collect();
    let questions = go["questions"].as_array_mut().unwrap();
    questions.retain(|q| !unwritable.contains(&q["target"]) || q["place"] != "");
    names(&mut go["questions"], &rust["questions"]);
    for (go, rust) in
        go["outcomes"].as_array_mut().unwrap().iter_mut().zip(items(&rust["outcomes"]))
    {
        names(&mut go["addresses"], &rust["addresses"]);
        names(&mut go["if_replaced"]["addresses"], &rust["if_replaced"]["addresses"]);
        if go["if_replaced"].get("target").is_none() {
            go["if_replaced"] = Json::Null;
        }
    }
    for (go, rust) in
        go["compared"].as_array_mut().unwrap().iter_mut().zip(items(&rust["compared"]))
    {
        let is_secret = items(&rust["leaves"]).any(|leaf| leaf["path"].is_null());
        // Go drops the values that a file waits for when a link is in its way.
        if go["place"].as_str().is_some_and(|place| place.starts_with("a link")) {
            go["missing"] = rust["missing"].clone();
        }
        // Go says of a text file only that it is hidden.
        if go["hidden"] == true && items(&go["leaves"]).next().is_none() && is_secret {
            go["leaves"] = rust["leaves"].clone();
        }
        names(&mut go["leaves"], &rust["leaves"]);
        assert!(go["hidden"] != true || is_secret, "Go hides what Rust shows: {rust}");
        go.as_object_mut().unwrap().shift_remove("hidden");
    }
    withheld
}

/// Everything below `root`, by path: what a file holds with its mode, or where a link leads. The
/// path of `root` itself reads as ROOT.
#[cfg(unix)]
pub fn snapshot(root: &Path) -> BTreeMap<String, String> {
    use std::os::unix::fs::PermissionsExt;
    fn walk(root: &Path, folder: &Path, out: &mut BTreeMap<String, String>) {
        let shown = root.to_str().unwrap();
        for entry in fs::read_dir(folder).unwrap() {
            let path = entry.unwrap().path();
            let info = fs::symlink_metadata(&path).unwrap();
            let mode = info.permissions().mode() & 0o777;
            let what = if info.is_symlink() {
                format!("link to {}", fs::read_link(&path).unwrap().display())
            } else if info.is_dir() {
                walk(root, &path, out);
                format!("folder {mode:o}")
            } else {
                format!("{mode:o} {}", String::from_utf8_lossy(&fs::read(&path).unwrap()))
            };
            let name = path.strip_prefix(root).unwrap().to_str().unwrap().to_owned();
            out.insert(name, what.replace(shown, "ROOT"));
        }
    }
    let mut out = BTreeMap::new();
    walk(root, root, &mut out);
    out
}

pub fn ask_go(runs: &[Run]) -> Vec<Json> {
    let question = serde_json::to_vec(runs).unwrap();
    let answer = rig_oracle::ask("./internal/generated", "TestOracleGenerated", &question);
    let answers: Vec<Json> = serde_json::from_slice(&answer).unwrap();
    assert_eq!(answers.len(), runs.len());
    answers.iter().map(from_go).collect()
}
