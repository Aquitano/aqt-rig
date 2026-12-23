#![allow(clippy::unwrap_used)]

use std::collections::{BTreeMap, BTreeSet};
use std::fs;
use std::io::{self, ErrorKind};
use std::path::{Path, PathBuf};

use rig_native::links::{
    Action, Entry, Found, GivenBack, Input, LinkError, Outcome, Plan, Want, canonical, display,
    in_home, in_repo, inspect, located, on_the_way, plan, records, resolve, target,
};
use rig_native::records::LinkRecord;
use serde_json::{Value, json};

fn symlink(text: &Path, at: &Path) -> io::Result<()> {
    #[cfg(unix)]
    return std::os::unix::fs::symlink(text, at);
    #[cfg(windows)]
    if at.parent().unwrap().join(text).is_dir() {
        std::os::windows::fs::symlink_dir(text, at)
    } else {
        std::os::windows::fs::symlink_file(text, at)
    }
}

/// The same numbers on every run, so a case that fails fails again.
struct Dice(u64);

impl Dice {
    fn roll(&mut self, sides: usize) -> usize {
        self.0 =
            self.0.wrapping_mul(6_364_136_223_846_793_005).wrapping_add(1_442_695_040_888_963_407);
        usize::try_from(self.0 >> 33).unwrap() % sides
    }

    fn one<'a>(&mut self, of: &[&'a str]) -> &'a str {
        of[self.roll(of.len())]
    }
}

const PLACES: [&str; 12] = [
    "home/a",
    "home/b",
    "home/dir",
    "home/dir/a",
    "home/dir/x",
    "home/dir/sub/x",
    "home/agent/skills/x",
    "home/agent/skills/y",
    "home/agent/skills",
    "home/dir/sub",
    "home/a.pre-aqt-rig",
    "home/copy",
];
const LEADS: [&str; 17] = [
    "repo/a",
    "repo/b",
    "repo/gone",
    "repo/folder",
    "repo/folder/x",
    "repo/skills/x",
    "repo/skills/group/x",
    "repo/skills/y",
    "repo",
    "outside/x",
    "outside/folder",
    "outside/gone",
    "home/a",
    "home/dir",
    "home/b/c",
    "alias/folder",
    "home",
];
const SOURCES: [&str; 7] =
    ["a", "b", "folder", "folder/x", "skills/x", "skills/group/x", "nothing"];
const LOOKS: [&str; 14] = [
    "home/dir/../a",
    "home/dir/sub/../../b",
    "home/agent/skills/x/deeper",
    "home/../repo/new",
    "repo",
    "repo/folder/y",
    "alias/new",
    "outside/x",
    "outside",
    "home",
    ".",
    "home2/x",
    "home/none/./of/it",
    "home/a/..",
];

/// Gives what is at `path` a time of its own. Go on Windows looks up which file it saw only when it
/// compares, by the path, so after a swap nothing but the time tells it that another one is there, and
/// two that are made right after each other can have the same.
#[cfg(windows)]
fn date_back(path: &Path) {
    use std::os::windows::fs::OpenOptionsExt;

    use windows_sys::Win32::Storage::FileSystem::{
        FILE_FLAG_BACKUP_SEMANTICS, FILE_FLAG_OPEN_REPARSE_POINT, FILE_WRITE_ATTRIBUTES,
    };

    // What cannot be opened, as behind a link that leads in a circle, is not swapped either.
    let Ok(file) = fs::OpenOptions::new()
        .access_mode(FILE_WRITE_ATTRIBUTES)
        .custom_flags(FILE_FLAG_BACKUP_SEMANTICS | FILE_FLAG_OPEN_REPARSE_POINT)
        .open(path)
    else {
        return;
    };
    let day = std::time::Duration::from_secs(24 * 60 * 60);
    file.set_modified(std::time::SystemTime::now() - day).unwrap();
}

/// `path` below `root` in the system's spelling, which the text of a link on Windows needs.
fn at(root: &Path, path: &str) -> PathBuf {
    root.join(path.replace('/', std::path::MAIN_SEPARATOR_STR))
}

/// One tree with a home folder, a repo, a way around to it and what else a link may lead to, and what
/// to ask of it. The same dice make the same case at another root.
fn case(root: &Path, dice: &mut Dice) -> Value {
    for folder in ["home/agent", "home2", "repo/folder", "repo/skills/group/x", "outside/folder"] {
        fs::create_dir_all(at(root, folder)).unwrap();
    }
    for file in ["repo/a", "repo/b", "repo/folder/x", "outside/x", "outside/folder/x"] {
        fs::write(at(root, file), file).unwrap();
    }
    if dice.roll(2) == 0 {
        fs::create_dir(at(root, "repo/skills/x")).unwrap();
    }
    symlink(Path::new("repo"), &at(root, "alias")).unwrap();
    for place in PLACES {
        let path = at(root, place);
        let _ = fs::create_dir_all(path.parent().unwrap());
        // A place whose folder is something else already stays as it is.
        let _ = match dice.roll(5) {
            0 => fs::write(&path, place),
            1 => fs::create_dir(&path),
            2 | 3 => {
                let lead = dice.one(&LEADS);
                let up = "../".repeat(place.matches('/').count());
                let relative = dice.roll(3) == 0;
                let text = if relative { at(Path::new(""), &(up + lead)) } else { at(root, lead) };
                symlink(&text, &path)
            }
            _ => Ok(()),
        };
    }
    let skills = dice.roll(3) == 0;
    let want: Vec<_> = (0..dice.roll(6))
        .map(|_| {
            let (place, source) = (dice.one(&PLACES), dice.one(&SOURCES));
            if dice.roll(3) == 0 {
                let _ = symlink(&at(root, &format!("repo/{source}")), &at(root, place));
            }
            let from = if skills { at(root, place).ancestors().nth(2).map(Path::to_path_buf) } else { None };
            let shared = skills.then(|| canonical(&at(root, "repo/skills")).unwrap());
            json!({
                "Target": format!("~/{place}"), "Path": at(root, place), "Source": source,
                "Backup": "", "From": from.unwrap_or_default(), "Skills": shared.unwrap_or_default(),
            })
        })
        .collect();
    let mut recorded = BTreeMap::new();
    for _ in 0..dice.roll(6) {
        let place = dice.one(&PLACES);
        let base = dice.one(&["repo", "alias"]);
        let source = at(root, &format!("{base}/{}", dice.one(&SOURCES)));
        if dice.roll(2) == 0 {
            let _ = symlink(&source, &at(root, place));
        }
        let mut record = json!({"path": at(root, place), "source": source});
        match dice.roll(6) {
            0 | 1 => record["moved_to"] = json!(at(root, "home/copy")),
            2 => record["moved_to"] = json!(at(root, "home/a.pre-aqt-rig")),
            3 => record["moved_to"] = json!(at(root, "outside/x")),
            _ => {}
        }
        recorded.insert(place, record);
    }
    let folders = ["home", "home/dir", "home/agent/skills", "home/none"];
    let clean: Vec<_> = (0..dice.roll(3)).map(|_| at(root, dice.one(&folders))).collect();
    let swap = (dice.roll(3) == 0)
        .then(|| json!({"From": at(root, dice.one(&PLACES)), "To": at(root, dice.one(&PLACES))}));
    #[cfg(windows)]
    if let Some(swap) = &swap {
        date_back(&path_of(&swap["From"]));
    }
    json!({
        "Home": at(root, "home"), "Repo": at(root, dice.one(&["repo", "alias"])),
        "Look": PLACES.iter().chain(&LOOKS).map(|look| at(root, look)).collect::<Vec<_>>(),
        "Want": want, "Clean": clean, "Recorded": recorded.into_values().collect::<Vec<_>>(),
        "Skills": skills, "Replace": dice.roll(2) == 0, "Swap": swap,
    })
}

fn path_of(value: &Value) -> PathBuf {
    value.as_str().unwrap().into()
}

fn paths_of(value: &Value) -> Vec<PathBuf> {
    value.as_array().unwrap().iter().map(path_of).collect()
}

/// An error as a value no answer of Go equals.
fn said<T>(result: Result<T, LinkError>, value: impl Fn(T) -> Value) -> Value {
    result.map_or_else(|error| json!(format!("Rust fails: {error}")), value)
}

/// `None` for a path behind a link that leads in a circle. Go takes it for a path that holds nothing.
fn look(path: &Path, home: &Path, repo: &Path) -> Option<Value> {
    let missing =
        |error: &io::Error| matches!(error.kind(), ErrorKind::NotFound | ErrorKind::NotADirectory);
    if fs::symlink_metadata(path).is_err_and(|error| !missing(&error)) {
        let refused = inspect(path, repo, false).is_err() && in_repo(path, repo).is_err();
        return (!refused).then(|| json!("Rust takes a path it cannot look at for something"));
    }
    Some(json!({
        "Canonical": said(canonical(path), |path| json!(path)),
        "Located": said(located(path), |path| json!(path)),
        "Target": said(target(path), |target| json!(target.unwrap_or_default())),
        "Found": said(inspect(path, repo, false), |found| json!(found.to_string())),
        "Display": display(path, home), "InHome": said(in_home(path, home), |is| json!(is)),
        "InRepo": said(in_repo(path, repo), |is| json!(is)),
        "OnTheWay": matches!(on_the_way(path, home, home), Err(LinkError::OnTheWay(_))),
    }))
}

const UNREADABLE: u8 = 9;

/// The number Go has for an action, and what is in the way.
fn numbered(action: &Action) -> (u8, String) {
    let number = match action {
        Action::Create => 0,
        Action::InPlace => 1,
        Action::Relink => 2,
        Action::InTheWay(found) => return (3, found.to_string()),
        Action::SourceMissing => 4,
        Action::RemoveDead => 5,
        Action::RemoveStale => 6,
        Action::Forget => 7,
        Action::MoveBack => 8,
        Action::Unreadable(_) => UNREADABLE,
    };
    (number, String::new())
}

fn planned(plan: &Plan, entry: &Entry) -> Value {
    let (action, found) = numbered(&entry.action);
    json!({
        "Target": entry.target, "Action": action, "Found": found, "Refused": plan.refusal(entry).is_err(),
        "Replaced": false, "Removed": false, "Restored": false, "Gone": false, "Fail": false, "Moved": "",
    })
}

fn carried_out(outcome: &Outcome) -> Value {
    let (action, found) = numbered(&outcome.entry.action);
    let failed = outcome.error().is_some();
    let relinked = matches!(outcome.entry.action, Action::Relink) && !failed;
    json!({
        "Target": outcome.entry.target, "Action": action, "Found": found, "Refused": false,
        "Replaced": outcome.replaced, "Removed": outcome.removed || relinked,
        "Restored": outcome.copy == Some(GivenBack::Restored),
        "Gone": outcome.copy == Some(GivenBack::Gone), "Fail": failed,
        "Moved": outcome.moved.clone().unwrap_or_default(),
    })
}

/// Go renames nothing over a folder, and on Windows over no link to a folder either, which
/// `fs::rename` replaces.
fn swap(from: &Path, to: &Path) -> String {
    let refused = fs::symlink_metadata(to).is_ok_and(|info| {
        #[cfg(windows)]
        if std::os::windows::fs::FileTypeExt::is_symlink_dir(&info.file_type()) {
            return true;
        }
        info.is_dir()
    });
    if refused {
        return "refused".into();
    }
    fs::rename(from, to).map_or_else(|error| error.to_string(), |()| "done".into())
}

/// The path of a copy that is gone, or stays because the folder it goes back to is missing.
fn not_given_back(outcome: &Outcome) -> Option<&Path> {
    let path = &outcome.entry.path;
    let stays = match outcome.error() {
        Some(LinkError::Io { doing: "move back", source, .. }) => {
            source.kind() == ErrorKind::NotFound
        }
        Some(LinkError::WayChanged(_)) => !path.parent().unwrap().exists(),
        Some(_) | None => false,
    };
    (stays || outcome.copy == Some(GivenBack::Gone)).then_some(path)
}

fn answer(case: &Value) -> Result<Value, LinkError> {
    let (home, repo) = (path_of(&case["Home"]), path_of(&case["Repo"]));
    let looks: Vec<_> =
        paths_of(&case["Look"]).iter().map(|path| look(path, &home, &repo)).collect();
    let optional = |value: &Value| Some(path_of(value)).filter(|path| !path.as_os_str().is_empty());
    let want: Vec<_> = case["Want"]
        .as_array()
        .unwrap()
        .iter()
        .map(|want| Want {
            target: want["Target"].as_str().unwrap().into(),
            path: path_of(&want["Path"]),
            source: path_of(&want["Source"]),
            backup: None,
            from: optional(&want["From"]),
            skills: optional(&want["Skills"]),
        })
        .collect();
    let recorded: Vec<LinkRecord> = serde_json::from_value(case["Recorded"].clone()).unwrap();
    let skills = case["Skills"].as_bool().unwrap();
    let clean = paths_of(&case["Clean"]);
    let input =
        Input { home: &home, repo: &repo, want: &want, clean: &clean, recorded: &recorded, skills };
    let plan = plan(&input)?;
    let entries: Vec<_> = plan.entries.iter().map(|entry| planned(&plan, entry)).collect();
    let swapped = case["Swap"]
        .as_object()
        .map(|paths| swap(&path_of(&paths["From"]), &path_of(&paths["To"])));
    let outcomes = plan.execute(case["Replace"].as_bool().unwrap());
    let errors = outcomes.iter().flat_map(|outcome| {
        let errors = [outcome.error(), outcome.leftover.as_ref()].into_iter().flatten();
        errors.map(|error| format!("{}: {error}", outcome.entry.target))
    });
    Ok(json!({
        "Looks": looks, "Plan": entries, "Results": outcomes.iter().map(carried_out).collect::<Vec<_>>(),
        "Records": records(skills, &outcomes, &recorded),
        "Leftovers": outcomes.iter().filter(|outcome| outcome.leftover.is_some()).count(),
        "Errors": errors.collect::<Vec<_>>(), "Swapped": swapped,
        "NotGivenBack": outcomes.iter().map(not_given_back).collect::<Vec<_>>(),
    }))
}

/// Everything below `root`, with where each link points as it is written.
fn tree(root: &Path) -> BTreeMap<PathBuf, String> {
    let mut found = BTreeMap::new();
    let mut folders = vec![root.to_path_buf()];
    while let Some(folder) = folders.pop() {
        for entry in fs::read_dir(folder).unwrap() {
            let path = entry.unwrap().path();
            let info = fs::symlink_metadata(&path).unwrap();
            let what = if info.is_symlink() {
                #[cfg(windows)]
                let kind = if std::os::windows::fs::FileTypeExt::is_symlink_dir(&info.file_type()) {
                    "folder link"
                } else {
                    "link"
                };
                #[cfg(unix)]
                let kind = "link";
                format!("{kind} to {}", fs::read_link(&path).unwrap().display())
            } else if info.is_dir() {
                folders.push(path.clone());
                "folder".into()
            } else {
                fs::read_to_string(&path).unwrap()
            };
            found.insert(path.strip_prefix(root).unwrap().into(), what);
        }
    }
    found
}

/// `text` without where its case is. A relative link behind another link can lead above the case.
fn rootless(text: &str, root: &Path) -> String {
    let all = root.parent().unwrap();
    text.replace(root.to_str().unwrap(), "$").replace(all.to_str().unwrap(), "$$")
}

fn without_root(value: &mut Value, root: &Path) {
    match value {
        Value::String(text) => *text = rootless(text, root),
        Value::Array(list) => list.iter_mut().for_each(|value| without_root(value, root)),
        Value::Object(members) => members.values_mut().for_each(|value| without_root(value, root)),
        Value::Null | Value::Bool(_) | Value::Number(_) => {}
    }
}

/// On Windows Go takes a folder that is missing for one that is a file, so it drops the record of a
/// copy that cannot go back there and does not notice that a copy is gone. Its answer becomes the one
/// it gives elsewhere.
fn as_with_a_missing_folder(got: &Value, wanted: &mut Value) {
    for (at, path) in got["NotGivenBack"].as_array().unwrap().iter().enumerate() {
        let ours = &got["Results"][at];
        let Some(theirs) = wanted["Results"].get_mut(at).filter(|_| !path.is_null()) else {
            continue;
        };
        let released = [Action::MoveBack, Action::Forget].map(|action| json!(numbered(&action).0));
        if !released.contains(&ours["Action"])
            || theirs["Restored"] == true
            || theirs["Gone"] == true
            || theirs["Fail"] == true
        {
            continue;
        }
        theirs["Gone"] = ours["Gone"].clone();
        theirs["Fail"] = ours["Fail"].clone();
        let kept = got["Records"].as_array().unwrap().iter().position(|link| link["path"] == *path);
        let records = wanted["Records"].as_array_mut().unwrap();
        if let Some(kept) = kept.filter(|kept| *kept <= records.len()) {
            records.insert(kept, got["Records"][kept].clone());
        }
    }
}

/// Whether the case meets an intended difference. Go keeps to a link it found in place whatever became
/// of it since. And it removes a dead link it recorded as any other when a folder to clean holds it,
/// so what the link had replaced does not come back.
fn go_does_otherwise(got: &Value, wanted: &Value) -> bool {
    let acts = |of: &Value, target: &Value, action: &Action| {
        let action = numbered(action).0;
        let entries = of.as_array().unwrap();
        entries.iter().any(|entry| entry["Target"] == *target && entry["Action"] == action)
    };
    got["Plan"].as_array().unwrap().iter().any(|entry| {
        let target = &entry["Target"];
        let was = |of, action| acts(of, target, &action);
        was(&got["Plan"], Action::InPlace) && !was(&got["Results"], Action::InPlace)
            || was(&got["Plan"], Action::RemoveStale) && was(&wanted["Plan"], Action::RemoveDead)
    })
}

/// The first thing in which two answers differ.
fn difference(at: &str, got: &Value, wanted: &Value) -> Option<String> {
    match (got, wanted) {
        (Value::Object(ours), Value::Object(theirs)) if ours.keys().eq(theirs.keys()) => ours
            .iter()
            .find_map(|(name, got)| difference(&format!("{at}.{name}"), got, &theirs[name])),
        (Value::Array(ours), Value::Array(theirs)) if ours.len() == theirs.len() => {
            let mut pairs = ours.iter().zip(theirs).enumerate();
            pairs.find_map(|(n, (got, wanted))| difference(&format!("{at}[{n}]"), got, wanted))
        }
        _ => (got != wanted).then(|| format!("{at}: {got}, in Go {wanted}")),
    }
}

fn looks_differ(case: &Value, got: &Value, wanted: &Value) -> Option<String> {
    let mut looks = case["Look"].as_array().unwrap().iter().enumerate();
    looks.find_map(|(at, look)| {
        let got = Some(&got["Looks"][at]).filter(|got| !got.is_null())?;
        difference(&format!("look at {look}"), got, &wanted["Looks"][at])
    })
}

fn rootless_tree(root: &Path) -> BTreeMap<PathBuf, String> {
    tree(root).into_iter().map(|(path, what)| (path, rootless(&what, root))).collect()
}

fn changes_differ(got: &Value, wanted: &Value, roots: [&Path; 2]) -> Option<String> {
    let parts = ["Plan", "Results", "Records"];
    parts.iter().find_map(|part| difference(part, &got[part], &wanted[part])).or_else(|| {
        let [ours, theirs] = roots.map(rootless_tree);
        (ours != theirs).then(|| "the trees differ".into())
    })
}

/// What a case was and what became of it, for a run on a machine nobody can look at.
fn told(case: &Value, got: &Value, wanted: &Value, roots: [&Path; 2]) -> String {
    let mut lines = Vec::new();
    for part in ["Want", "Recorded", "Clean", "Swap", "Replace", "Skills", "Repo"] {
        let mut asked = case[part].clone();
        without_root(&mut asked, roots[0]);
        lines.push(format!("{part}: {asked}"));
    }
    for part in ["Swapped", "Errors"] {
        lines.push(format!("{part}: {}, in Go {}", got[part], wanted[part]));
    }
    for part in ["Plan", "Results", "Records"] {
        let (ours, theirs) = (got[part].as_array().unwrap(), wanted[part].as_array().unwrap());
        for at in 0..ours.len().max(theirs.len()) {
            let [ours, theirs] = [ours, theirs].map(|list| list.get(at).unwrap_or(&Value::Null));
            if ours != theirs {
                lines.push(format!("{part}[{at}]: {ours}, in Go {theirs}"));
            }
        }
    }
    let [ours, theirs] = roots.map(rootless_tree);
    let paths: BTreeSet<_> = ours.keys().chain(theirs.keys()).collect();
    for path in paths {
        let [ours, theirs] =
            [&ours, &theirs].map(|tree| tree.get(path).map_or("nothing", String::as_str));
        if ours != theirs {
            lines.push(format!("{}: {ours}, in Go {theirs}", path.display()));
        } else if path.starts_with("home") {
            lines.push(format!("{}: {ours}", path.display()));
        }
    }
    lines.join("\n    ")
}

#[test]
fn every_tree_is_planned_and_changed_as_in_go() {
    const CASES: u64 = 500;
    let folder = tempfile::tempdir().unwrap();
    let folder = resolve(folder.path()).unwrap();
    let make_all = |who: &str| -> Vec<(PathBuf, Value)> {
        let made = |number: u64| {
            let root = folder.join(who).join(number.to_string());
            let case = case(&root, &mut Dice(number * 7919));
            (root, case)
        };
        (0..CASES).map(made).collect()
    };
    let (ours, theirs) = (make_all("rs"), make_all("go"));
    let questions: Vec<_> = theirs.iter().map(|(_, case)| case).collect();
    let answers = rig_oracle::ask(
        "./internal/links",
        "TestOracleLinks",
        &serde_json::to_vec(&questions).unwrap(),
    );
    let answers: Vec<Value> = serde_json::from_slice(&answers).unwrap();
    let (mut seen, mut otherwise, mut wrong) = ([0; 10], 0, Vec::new());
    for (number, (((root, case), (go_root, _)), mut wanted)) in
        ours.iter().zip(&theirs).zip(answers).enumerate()
    {
        let mut got = match answer(case) {
            Ok(got) => got,
            Err(error) => {
                wrong.push(format!("case {number}: Rust has no plan: {error}"));
                continue;
            }
        };
        for result in got["Results"].as_array().unwrap() {
            seen[usize::try_from(result["Action"].as_u64().unwrap()).unwrap()] += 1;
        }
        without_root(&mut got, root);
        without_root(&mut wanted, go_root);
        if cfg!(windows) {
            as_with_a_missing_folder(&got, &mut wanted);
        }
        let results = got["Results"].as_array().unwrap();
        let unreadable = results.iter().any(|result| result["Action"] == UNREADABLE);
        let intended = !unreadable && go_does_otherwise(&got, &wanted);
        otherwise += u64::from(intended);
        let what = looks_differ(case, &got, &wanted)
            .or_else(|| (got["Leftovers"] != 0).then(|| "an old link was left".into()))
            .or_else(|| {
                let compared = !unreadable && !intended;
                compared.then(|| changes_differ(&got, &wanted, [root, go_root]))?
            });
        if let Some(what) = what {
            let told = told(case, &got, &wanted, [root, go_root]);
            wrong.push(format!("case {number}: {what}\n    {told}"));
        }
    }
    let first: Vec<_> = wrong.iter().take(20).map(String::as_str).collect();
    assert!(wrong.is_empty(), "{} of {CASES} cases differ:\n{}", wrong.len(), first.join("\n"));
    assert!(
        seen[..usize::from(UNREADABLE)].iter().all(|times| *times > 15),
        "an action hardly came up: {seen:?}"
    );
    assert!(otherwise < CASES / 20, "{otherwise} cases were not compared");
}

struct Homes {
    _folder: tempfile::TempDir,
    home: PathBuf,
    repo: PathBuf,
}

fn homes() -> Homes {
    let folder = tempfile::tempdir().unwrap();
    let root = resolve(folder.path()).unwrap();
    let (home, repo) = (root.join("home"), root.join("repo"));
    fs::create_dir_all(&home).unwrap();
    fs::create_dir_all(repo.join("folder")).unwrap();
    fs::write(repo.join("a"), "a").unwrap();
    fs::write(repo.join("b"), "b").unwrap();
    Homes { _folder: folder, home, repo }
}

fn plan_one(homes: &Homes, path: &Path, recorded: &[LinkRecord]) -> Plan {
    let want = Want { path: path.into(), source: "a".into(), ..Want::default() };
    let input = Input {
        home: &homes.home,
        repo: &homes.repo,
        want: &[want],
        clean: &[],
        recorded,
        skills: false,
    };
    plan(&input).unwrap()
}

#[cfg(unix)]
#[test]
fn a_path_that_cannot_be_looked_at_fails_and_keeps_its_record() {
    use std::os::unix::fs::PermissionsExt;

    let homes = homes();
    let closed = homes.home.join("closed");
    fs::create_dir(&closed).unwrap();
    let path = closed.join("link");
    fs::set_permissions(&closed, fs::Permissions::from_mode(0o000)).unwrap();
    if fs::symlink_metadata(&path).is_err_and(|error| error.kind() == ErrorKind::NotFound) {
        return; // root may look anywhere
    }
    let record = LinkRecord { path: path.clone(), source: homes.repo.join("b"), moved_to: None };
    let recorded = [record];
    let input = Input {
        home: &homes.home,
        repo: &homes.repo,
        want: &[],
        clean: std::slice::from_ref(&closed),
        recorded: &recorded,
        skills: false,
    };
    let outcomes =
        [plan_one(&homes, &path, &recorded).execute(true), plan(&input).unwrap().execute(true)];
    let looked =
        [inspect(&path, &homes.repo, true).is_err(), rig_native::links::Seen::at(&path).is_err()];
    fs::set_permissions(&closed, fs::Permissions::from_mode(0o755)).unwrap();
    assert_eq!(looked, [true, true]);
    for (outcomes, failures) in outcomes.iter().zip([1, 2]) {
        assert_eq!(outcomes.iter().filter(|outcome| outcome.error().is_some()).count(), failures);
        assert_eq!(records(false, outcomes, &recorded), recorded);
    }
}

#[cfg(unix)]
#[test]
fn a_link_whose_target_cannot_be_followed_is_the_owners_and_stops_nothing() {
    use std::os::unix::fs::PermissionsExt;

    let homes = homes();
    let closed = homes.home.join("closed");
    fs::create_dir_all(closed.join("in")).unwrap();
    let (foreign, dead) = (homes.home.join("foreign"), homes.home.join("dead"));
    symlink(&closed.join("in/x"), &foreign).unwrap();
    symlink(&homes.repo.join("gone"), &dead).unwrap();
    fs::set_permissions(&closed, fs::Permissions::from_mode(0o000)).unwrap();
    if fs::symlink_metadata(closed.join("in")).is_ok() {
        return; // root may look anywhere
    }
    let input = Input {
        home: &homes.home,
        repo: &homes.repo,
        want: &[],
        clean: std::slice::from_ref(&homes.home),
        recorded: &[],
        skills: false,
    };
    let cleaned = plan(&input).unwrap().execute(false);
    let found = inspect(&foreign, &homes.repo, false);
    let wanted = plan_one(&homes, &foreign, &[]).execute(true);
    fs::set_permissions(&closed, fs::Permissions::from_mode(0o755)).unwrap();
    assert!(cleaned.iter().all(|outcome| outcome.error().is_none()), "{cleaned:?}");
    assert!(fs::symlink_metadata(&dead).is_err(), "the dead link stayed");
    assert_eq!(found.unwrap(), Found::OtherLink(closed.join("in/x")));
    assert!(wanted[0].replaced, "{wanted:?}");
}

#[cfg(target_os = "linux")]
#[test]
fn names_that_are_not_text_are_told_apart_and_never_recorded() {
    use std::ffi::OsStr;
    use std::os::unix::ffi::OsStrExt;

    let homes = homes();
    let [one, two] = [b"\xff", b"\xfe"].map(|name| homes.repo.join(OsStr::from_bytes(name)));
    fs::write(&one, "one").unwrap();
    fs::write(&two, "two").unwrap();
    let link = homes.home.join("link");
    rig_native::links::make(&link, &one).unwrap();
    assert_eq!(target(&link).unwrap(), Some(one));
    assert_ne!(target(&link).unwrap(), Some(two));

    let path = homes.home.join(OsStr::from_bytes(b"\xff"));
    let outcomes = plan_one(&homes, &path, &[]).execute(true);
    assert!(matches!(outcomes[0].error(), Some(LinkError::NotText(_))), "{outcomes:?}");
    assert!(fs::symlink_metadata(&path).is_err(), "a link was made that no record can hold");

    rig_native::links::make(&path, &homes.repo.join("a")).unwrap();
    let outcomes = plan_one(&homes, &path, &[]).execute(true);
    assert!(matches!(outcomes[0].entry.action, Action::InPlace), "{outcomes:?}");
    assert_eq!((outcomes[0].error().is_none(), records(false, &outcomes, &[])), (true, vec![]));
}

#[test]
fn a_yes_covers_only_what_the_question_was_about() {
    let homes = homes();
    let path = homes.home.join("file");
    fs::write(&path, "asked about").unwrap();
    let asked = plan_one(&homes, &path, &[]);
    fs::write(homes.home.join("new"), "came later").unwrap();
    fs::rename(homes.home.join("new"), &path).unwrap();
    let mut again = plan_one(&homes, &path, &[]);
    again.entries[0].seen = asked.entries[0].seen.clone();
    let outcomes = again.execute(true);
    assert!(!outcomes[0].replaced && outcomes[0].error().is_none(), "{outcomes:?}");
    assert!(matches!(outcomes[0].entry.action, Action::InTheWay(Found::RealFile)));
    assert_eq!(fs::read_to_string(&path).unwrap(), "came later");

    let outcomes = plan_one(&homes, &path, &[]).execute(true);
    assert_eq!(fs::read_to_string(outcomes[0].moved.as_ref().unwrap()).unwrap(), "came later");
    assert_eq!(fs::read_to_string(&path).unwrap(), "a");
}

#[test]
fn what_is_in_the_way_moves_to_the_place_that_was_chosen_or_stays() {
    let homes = homes();
    let path = homes.home.join("file");
    fs::write(&path, "agreed").unwrap();
    let mut plan = plan_one(&homes, &path, &[]);
    plan.entries[0].choose_backup().unwrap();
    let backup = plan.entries[0].backup.clone();
    fs::write(&backup, "came later").unwrap();
    let outcomes = plan.execute(true);
    assert!(outcomes[0].error().is_some(), "{outcomes:?}");
    assert_eq!(fs::read_to_string(&path).unwrap(), "agreed");
    assert_eq!(fs::read_to_string(&backup).unwrap(), "came later");
    assert_eq!(fs::read_dir(&homes.home).unwrap().count(), 2);
}

fn plan_removal(homes: &Homes, clean: &[PathBuf], recorded: &[LinkRecord]) -> Plan {
    let (home, repo) = (&homes.home, &homes.repo);
    plan(&Input { home, repo, want: &[], clean, recorded, skills: false }).unwrap()
}

#[test]
fn a_link_that_changed_after_it_was_found_in_place_is_not_recorded() {
    let homes = homes();
    let path = homes.home.join("link");
    rig_native::links::make(&path, &homes.repo.join("a")).unwrap();
    let plan = plan_one(&homes, &path, &[]);
    fs::remove_file(&path).unwrap();
    rig_native::links::make(&path, &homes.repo.join("b")).unwrap();
    let outcomes = plan.execute(true);
    assert_eq!(records(false, &outcomes, &[]), []);
    assert_eq!(target(&path).unwrap(), Some(homes.repo.join("b")));
}

#[test]
fn a_source_that_appears_after_the_plan_is_still_reported_as_missing() {
    let homes = homes();
    let path = homes.home.join("link");
    fs::remove_file(homes.repo.join("a")).unwrap();
    let plan = plan_one(&homes, &path, &[]);
    fs::write(homes.repo.join("a"), "back").unwrap();
    let outcomes = plan.execute(true);
    assert!(matches!(outcomes[0].error(), Some(LinkError::SourceMissing(_))), "{outcomes:?}");
}

#[test]
fn a_dead_link_that_leads_somewhere_again_is_not_cleaned_up() {
    let homes = homes();
    let path = homes.home.join("link");
    symlink(&homes.repo.join("gone"), &path).unwrap();
    let plan = plan_removal(&homes, std::slice::from_ref(&homes.home), &[]);
    assert!(matches!(plan.entries[0].action, Action::RemoveDead));
    fs::write(homes.repo.join("gone"), "back").unwrap();
    assert!(plan.execute(true).is_empty());
    assert_eq!(fs::read_to_string(&path).unwrap(), "back");
}

#[test]
fn a_recorded_dead_link_that_leads_somewhere_again_goes_with_its_record() {
    let homes = homes();
    let (path, source) = (homes.home.join("link"), homes.repo.join("gone"));
    symlink(&source, &path).unwrap();
    let recorded = [LinkRecord { path: path.clone(), source: source.clone(), moved_to: None }];
    let plan = plan_removal(&homes, std::slice::from_ref(&homes.home), &recorded);
    fs::write(&source, "back").unwrap();
    let outcomes = plan.execute(false);
    assert!(outcomes.len() == 1 && outcomes[0].removed, "{outcomes:?}");
    assert!(fs::symlink_metadata(&path).is_err(), "the link stayed without a record");
    assert_eq!(records(false, &outcomes, &recorded), []);
}

#[test]
fn a_recorded_dead_link_in_a_folder_to_clean_gives_back_what_it_replaced() {
    let homes = homes();
    let (path, copy) = (homes.home.join("link"), homes.home.join("copy"));
    let source = homes.repo.join("gone");
    symlink(&source, &path).unwrap();
    fs::write(&copy, "the owner's").unwrap();
    let record = LinkRecord { path: path.clone(), source, moved_to: Some(copy) };
    let outcomes =
        plan_removal(&homes, std::slice::from_ref(&homes.home), &[record]).execute(false);
    assert_eq!(outcomes[0].copy, Some(GivenBack::Restored), "{outcomes:?}");
    assert_eq!(fs::read_to_string(&path).unwrap(), "the owner's");
}

#[test]
fn a_copy_stays_below_a_file_and_keeps_its_record_while_its_folder_is_missing() {
    let homes = homes();
    let (folder, copy) = (homes.home.join("dir"), homes.home.join("copy"));
    fs::write(&copy, "the owner's").unwrap();
    let recorded = [LinkRecord {
        path: folder.join("sub"),
        source: homes.repo.join("a"),
        moved_to: Some(copy.clone()),
    }];
    let outcomes = plan_removal(&homes, &[], &recorded).execute(false);
    assert!(outcomes[0].error().is_some(), "{outcomes:?}");
    assert_eq!(records(false, &outcomes, &recorded), recorded);

    fs::write(&folder, "a file").unwrap();
    let plan = plan_removal(&homes, &[], &recorded);
    assert!(matches!(plan.entries[0].action, Action::MoveBack));
    let outcomes = plan.execute(false);
    assert!(outcomes[0].error().is_none(), "{outcomes:?}");
    assert_eq!(outcomes[0].copy, Some(GivenBack::Kept));
    assert_eq!(fs::read_to_string(&copy).unwrap(), "the owner's");
}

#[cfg(windows)]
#[test]
fn a_folder_link_is_a_junction_that_leads_and_goes_like_a_link() {
    let homes = homes();
    let (junction, source) = (homes.home.join("folder"), homes.repo.join("folder"));
    fs::write(source.join("file"), "text").unwrap();
    rig_native::links::make(&junction, &source).unwrap();
    assert_eq!(fs::read_to_string(junction.join("file")).unwrap(), "text");
    assert_eq!(target(&junction).unwrap(), Some(source.clone()));
    assert_eq!(canonical(&junction.join("new")).unwrap(), source.join("new"));
    assert!(in_repo(&junction.join("new"), &homes.repo).unwrap());

    // A relative link below a junction is read from where the junction is.
    symlink(Path::new(r"..\a"), &source.join("up")).unwrap();
    assert_eq!(target(&junction.join("up")).unwrap(), Some(homes.home.join("a")));

    let record = LinkRecord { path: junction.clone(), source, moved_to: None };
    let input = Input {
        home: &homes.home,
        repo: &homes.repo,
        want: &[],
        clean: &[],
        recorded: &[record],
        skills: false,
    };
    let outcomes = plan(&input).unwrap().execute(false);
    assert!(outcomes[0].removed, "{outcomes:?}");
    assert!(fs::symlink_metadata(&junction).is_err());
    assert!(homes.repo.join("folder").join("file").exists(), "the source went with the junction");
}
