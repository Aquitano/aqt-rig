//! Lives through random stories on a home folder, each once by Go, once by Rust and once by both in
//! turns, and compares what they say and what they leave behind after every run.
#![cfg(unix)]
#![allow(clippy::unwrap_used)]

mod common;

use std::collections::BTreeMap;
use std::fs;
use std::os::unix::fs::{PermissionsExt, symlink};
use std::path::{Path, PathBuf};

use common::{Declared, Run, ask_go, format_named, snapshot, withhold};
use rig_config::FileFormat;
use rig_native::doc::{self, Change, parse};
use serde_json::{Value as Json, json};

const STORIES: usize = 1600;
const MARK: &str = "\"secret\":true,";
const WORKERS: usize = 4;
const ROUNDS: usize = 5;
const TARGETS: [&str; 3] = ["~/.app/settings.json", "~/.tool/config", "~/.note"];
const KEYS: [&[&str]; 8] =
    [&["a"], &["b"], &["c"], &["list"], &["o", "x"], &["o", "y"], &["o"], &["a", "deep"]];
const TEXTS: [&str; 5] =
    ["one\ntwo\nthree\n", "one\nTWO\nthree\n", "", "[user]\n  name = me\n", "x"];

/// Gives the same numbers on every run.
struct Random(u64);

impl Random {
    fn below(&mut self, end: usize) -> usize {
        self.0 ^= self.0 << 13;
        self.0 ^= self.0 >> 7;
        self.0 ^= self.0 << 17;
        usize::try_from(self.0 % end as u64).unwrap()
    }

    fn pick<T: Copy>(&mut self, from: &[T]) -> T {
        from[self.below(from.len())]
    }

    fn chance(&mut self, one_in: usize) -> bool {
        self.below(one_in) == 0
    }
}

/// Something that happens to a home folder and one target in it.
type Event = Box<dyn Fn(&Path, &Path)>;

/// What of a story does not depend on the home folder it is lived in.
struct Story {
    random: Random,
    has_secrets: bool,
    formats: [&'static str; 3],
    /// The parts of each file, by profile.
    plans: [Vec<Declared>; 2],
    run: Run,
    folder: PathBuf,
}

fn env(name: &str) -> Json {
    json!({"$rig": {"env": name}})
}

fn plain(random: &mut Random) -> Json {
    match random.below(12) {
        0 => json!(1),
        1 => json!(2.5),
        2 | 3 => json!(random.chance(2)),
        4 => json!([random.pick(&["v1", "v2"]), 3]),
        5 => json!("hunter2"),
        _ => json!(random.pick(&["v1", "v2", "v3"])),
    }
}

impl Story {
    fn new(folder: &Path, number: usize) -> Self {
        let mut random =
            Random(0x9e37_79b9_7f4a_7c15 ^ (number as u64 + 1).wrapping_mul(0x1234_5678_9abc_def1));
        for _ in 0..8 {
            random.below(2);
        }
        let mut story = Self {
            has_secrets: random.chance(4),
            formats: [
                "json",
                random.pick(&["toml", "toml", "json"]),
                random.pick(&["text", "text", "ini", "gitconfig"]),
            ],
            plans: Default::default(),
            run: Run { profile: "main".into(), ..Run::default() },
            folder: folder.join(number.to_string()),
            random,
        };
        for profile in 0..2 {
            for target in 0..TARGETS.len() {
                if !story.random.chance(5) {
                    story.declare(profile, target);
                }
            }
        }
        let values = [("PUBLIC", "shown"), ("FLAG", "on"), ("SECRET", "hunter2")];
        story.run.values = values.map(|(name, value)| (name.into(), value.into())).into();
        story.run.raw = [("OBJECT".into(), json!({"x": "v1", "z": [1]}))].into();
        story.run.sensitive = vec!["SECRET".into()];
        story.run.unset = vec!["UNSET".into()];
        for home in ["go", "rust", "both"] {
            for folder in ["home", "repo/out", "other/folder"] {
                fs::create_dir_all(story.folder.join(home).join(folder)).unwrap();
            }
        }
        story
    }

    fn value(&mut self) -> Json {
        let random = &mut self.random;
        if self.has_secrets && random.chance(3) {
            return if random.chance(2) {
                env("SECRET")
            } else {
                json!({"$rig": {"fmt": ["Bearer ", env("SECRET")]}})
            };
        }
        match random.below(24) {
            0 => env("PUBLIC"),
            1 => env("OBJECT"),
            2 if random.chance(4) => env("UNSET"),
            3 => json!({"$rig": {"mode": "enforce", "value": [random.pick(&["v1", "v2"])]}}),
            4 if random.chance(3) => Json::Null,
            5..=8 => json!({"$rig": {"mode": "local", "value": plain(random)}}),
            9..=11 => {
                json!({"$rig": {"mode": "sync", "value": random.chance(2), "choices": []}})
            }
            12 | 13 => {
                let value = random.pick(&["v1", "v2"]);
                json!({"$rig": {"mode": "sync", "value": value, "choices": ["v1", "v2"]}})
            }
            _ => plain(random),
        }
    }

    fn doc(&mut self, format: &str) -> Json {
        match format {
            "text" => match self.random.below(8) {
                0 => json!({"$rig": {"fmt": ["name = ", env("PUBLIC"), "\n"]}}),
                1 if self.has_secrets => json!({"$rig": {"fmt": ["key = ", env("SECRET"), "\n"]}}),
                _ => json!(self.random.pick(&TEXTS)),
            },
            "ini" | "gitconfig" => {
                let value = |story: &mut Self| match story.random.below(8) {
                    0 if story.has_secrets => env("SECRET"),
                    1 => json!(true),
                    2 => json!({"too": {"deep": 1}}),
                    _ => json!(story.random.pick(&["v1", "v2"])),
                };
                json!({"user": {"name": value(self), "mail": value(self)}})
            }
            _ => {
                let mut doc = json!({});
                for _ in 0..1 + self.random.below(5) {
                    let key = KEYS[if self.random.chance(6) {
                        6 + self.random.below(2)
                    } else {
                        self.random.below(6)
                    }];
                    let value = self.value();
                    match key {
                        [one] => doc[one] = value,
                        [one, two] if doc[one].get("$rig").is_none() => {
                            if !doc[one].is_object() {
                                doc[one] = json!({});
                            }
                            doc[one][two] = value;
                        }
                        _ => {}
                    }
                }
                doc
            }
        }
    }

    fn declare(&mut self, profile: usize, target: usize) {
        let format = self.formats[target];
        self.plans[profile].retain(|call| call.target != TARGETS[target]);
        for _ in 0..1 + usize::from(self.random.chance(3)) {
            let when = match self.random.below(12) {
                0..=2 => vec![[env("FLAG"), json!("on")]],
                3 if self.has_secrets && self.random.chance(4) => vec![[env("SECRET"), json!("x")]],
                _ => Vec::new(),
            };
            let doc = self.doc(format);
            let target = TARGETS[target].into();
            self.plans[profile].push(Declared { target, format: format.into(), when, doc });
        }
    }

    /// Changes the config and the machine, and says what the next run is asked to do.
    fn next_run(&mut self) {
        let profile = usize::from(self.run.profile == "other");
        for _ in 0..self.random.below(3) {
            let target = self.random.below(3);
            match self.random.below(8) {
                0 => self.plans[profile].retain(|call| call.target != TARGETS[target]),
                1 if self.random.chance(2) => {
                    let formats: &[&str] =
                        if target == 2 { &["text", "ini"] } else { &["json", "toml", "text"] };
                    self.formats[target] = self.random.pick(formats);
                    self.declare(0, target);
                    self.declare(1, target);
                }
                _ => self.declare(profile, target),
            }
        }
        if self.random.chance(6) {
            self.run.profile = if profile == 0 { "other" } else { "main" }.into();
        }
        if self.random.chance(4) {
            let flag = self.random.pick(&["on", "off"]);
            self.run.values.insert("FLAG".into(), flag.into());
        }
        if self.has_secrets && self.random.chance(5) {
            let secret = self.random.pick(&["hunter2", "hunter3"]);
            self.run.values.insert("SECRET".into(), secret.into());
        }
        let profile = usize::from(self.run.profile == "other");
        self.run.calls = self.plans[profile].clone();
        self.run.agree = self.random.chance(2);
        self.run.dry = self.random.chance(6);
        self.run.overwrite = if self.random.chance(8) {
            vec![self.random.pick(&TARGETS).into()]
        } else {
            Vec::new()
        };
        self.run.cut =
            if self.random.chance(8) { 1 + u8::try_from(self.random.below(3)).unwrap() } else { 0 };
    }

    fn roots(&self) -> [PathBuf; 3] {
        ["go", "rust", "both"].map(|name| self.folder.join(name))
    }

    /// Does to each home folder what an app or the owner might do between two runs.
    fn live_on(&mut self) {
        for _ in 0..self.random.below(4) {
            let target = self.random.below(3);
            let relative = TARGETS[target].strip_prefix("~/").unwrap();
            let live = fs::read(self.folder.join("go/home").join(relative)).ok();
            let event = self.event(target, live);
            for root in self.roots() {
                event(&root, &root.join("home").join(relative));
            }
        }
    }

    fn event(&mut self, target: usize, live: Option<Vec<u8>>) -> Event {
        let content = self.edited(target, live);
        match self.random.below(30) {
            0 | 1 => Box::new(|_, path| clear(path)),
            2 | 3 => Box::new(move |root, path| {
                put(&root.join("repo/out/file"), &content);
                link(&root.join("repo/out/file"), path);
            }),
            4 | 5 => Box::new(move |root, path| {
                put(&root.join("other/file"), &content);
                link(&root.join("other/file"), path);
            }),
            6 => Box::new(|root, path| link(&root.join("other/folder"), path)),
            7 => Box::new(|root, path| link(&root.join("nowhere"), path)),
            8 | 9 | 14 | 15 => Box::new(|_, path| {
                clear(path);
                put(&path.join("kept"), b"the owner's");
            }),
            10 => {
                let mode = self.random.pick(&[0o644, 0o755, 0o400]);
                Box::new(move |_, path| {
                    if fs::symlink_metadata(path).is_ok_and(|info| info.is_file()) {
                        fs::set_permissions(path, fs::Permissions::from_mode(mode)).unwrap();
                    }
                })
            }
            11 => Box::new(|_, path| clear(&suffixed(path))),
            12 if self.random.chance(3) => Box::new(|root, path| {
                let folder = path.parent().unwrap();
                if !folder.ends_with("home") {
                    link(&root.join("other/folder"), folder);
                }
            }),
            13 if self.random.chance(3) => Box::new(|_, path| {
                let folder = path.parent().unwrap();
                if !folder.ends_with("home") {
                    clear(folder);
                    put(folder, b"a file where a folder was");
                }
            }),
            _ => Box::new(move |_, path| {
                let is_locked = fs::metadata(path).is_ok_and(|info| info.permissions().readonly());
                if !path.is_dir() && !is_locked {
                    put(path, &content);
                }
            }),
        }
    }

    /// The file after an app or the owner wrote it.
    fn edited(&mut self, target: usize, live: Option<Vec<u8>>) -> Vec<u8> {
        let live = live.unwrap_or_default();
        let FileFormat::Keys(format @ (doc::Format::Json | doc::Format::Toml)) =
            format_named(self.formats[target])
        else {
            return match self.random.below(5) {
                0 => [live.as_slice(), b"an app's line\n"].concat(),
                1 => String::from_utf8_lossy(&live).replace('\n', "\r\n").into_bytes(),
                2 => b"hunter2 \xff\n".to_vec(),
                _ => self.random.pick(&TEXTS).into(),
            };
        };
        if self.random.chance(15) {
            return b"{ broken".to_vec();
        }
        let empty: &[u8] = if format == doc::Format::Json { b"{}" } else { b"" };
        let mut content = if self.random.chance(6)
            || parse(format, &live).is_err()
            || live.is_empty()
        {
            if format == doc::Format::Toml { b"# the owner's\n".to_vec() } else { empty.to_vec() }
        } else {
            live
        };
        for _ in 0..1 + self.random.below(3) {
            let key = self.random.pick(&KEYS);
            let value = (!self.random.chance(4)).then(|| plain(&mut self.random));
            let value = value.map(|v| doc::from_json(v.to_string().as_bytes()).unwrap());
            let path = doc::Path(key.iter().map(|key| (*key).into()).collect());
            if let Ok(next) = doc::edit(format, &content, &[Change { path, value }]) {
                content = next;
            }
        }
        content
    }

    fn run_in(&self, root: &Path) -> Run {
        let mut run = Run { home: root.join("home"), repo: root.join("repo"), ..self.run.clone() };
        if self.run.dry && self.run.profile == "other" {
            let path = run.home.join(".app/settings.json");
            run.copies = BTreeMap::from([(path.clone(), suffixed(&path))]);
        }
        if self.run.dry && self.run.agree {
            run.links = vec![run.home.join(".note")];
        }
        run
    }
}

fn suffixed(path: &Path) -> PathBuf {
    PathBuf::from(format!("{}.pre-aqt-rig", path.display()))
}

fn clear(path: &Path) {
    let _ = fs::remove_file(path).or_else(|_| fs::remove_dir_all(path));
}

fn make_folder(folder: &Path) {
    if !folder.is_dir() {
        make_folder(folder.parent().unwrap());
        clear(folder);
        fs::create_dir(folder).unwrap();
    }
}

fn put(path: &Path, content: &[u8]) {
    make_folder(path.parent().unwrap());
    fs::write(path, content).unwrap();
}

fn link(to: &Path, path: &Path) {
    make_folder(path.parent().unwrap());
    clear(path);
    symlink(to, path).unwrap();
}

/// `answer` with the path of its home folder read as ROOT.
fn without_root(answer: &Json, root: &Path) -> Json {
    serde_json::from_str(&answer.to_string().replace(root.to_str().unwrap(), "ROOT")).unwrap()
}

/// Whether Rust left a key alone that the shape of a file keeps out, where Go may settle its record or
/// remove a key next to it for nothing.
fn keeps_blocked(rust: &Json) -> bool {
    let has_blocked = |addresses: &Json| {
        addresses.as_array().into_iter().flatten().any(|address| address["blocked"] == true)
    };
    let outcomes = rust["outcomes"].as_array().unwrap().iter();
    let compared = rust["compared"].as_array().unwrap().iter();
    compared.map(|compared| &compared["leaves"]).any(has_blocked)
        || outcomes
            .flat_map(|outcome| [&outcome["addresses"], &outcome["if_replaced"]["addresses"]])
            .any(has_blocked)
}

/// Whether the homes are the same but for the mark of a secret in records of Rust. Go gives a file no mark
/// when it finds the secret there already.
fn is_marked_only_by_rust(go: &BTreeMap<String, String>, rust: &BTreeMap<String, String>) -> bool {
    let unmarked = |home: &BTreeMap<String, String>| -> BTreeMap<String, String> {
        let what = |(name, what): (&String, &String)| {
            let marked = rust.get(name).is_some_and(|what| what.contains(MARK));
            (name.clone(), if marked { what.replace(MARK, "") } else { what.clone() })
        };
        home.iter().map(what).collect()
    };
    unmarked(go) == unmarked(rust)
}

/// How often each thing was compared.
#[derive(Debug, Default)]
struct Tally {
    ended: usize,
    runs: usize,
    by_state: BTreeMap<u64, usize>,
    differences: BTreeMap<u64, usize>,
    outcomes: BTreeMap<u64, usize>,
    withheld: usize,
    cut: usize,
    dry: usize,
    app_changed: usize,
    folders_back: usize,
    copies: usize,
    ended_blocked: usize,
    ended_cut: usize,
    ended_marked: usize,
    failures: Vec<String>,
}

impl Tally {
    fn add(&mut self, other: Self) {
        for (all, more) in [
            (&mut self.by_state, other.by_state),
            (&mut self.differences, other.differences),
            (&mut self.outcomes, other.outcomes),
        ] {
            for (what, count) in more {
                *all.entry(what).or_default() += count;
            }
        }
        for (all, more) in [
            (&mut self.ended, other.ended),
            (&mut self.runs, other.runs),
            (&mut self.withheld, other.withheld),
            (&mut self.cut, other.cut),
            (&mut self.dry, other.dry),
            (&mut self.app_changed, other.app_changed),
            (&mut self.folders_back, other.folders_back),
            (&mut self.copies, other.copies),
            (&mut self.ended_blocked, other.ended_blocked),
            (&mut self.ended_cut, other.ended_cut),
            (&mut self.ended_marked, other.ended_marked),
        ] {
            *all += more;
        }
    }

    fn count(&mut self, answer: &Json) {
        self.runs += 1;
        self.cut += usize::from(answer["cut"] == true);
        for outcome in answer["outcomes"].as_array().unwrap() {
            *self.by_state.entry(outcome["state"].as_u64().unwrap()).or_default() += 1;
            self.app_changed += outcome["app_changed"].as_array().unwrap().len();
            self.folders_back += usize::from(outcome["restored"] == true);
            self.copies += usize::from(outcome["copy"].is_string());
            for address in outcome["addresses"].as_array().unwrap() {
                *self.outcomes.entry(address["outcome"].as_u64().unwrap()).or_default() += 1;
            }
        }
        for compared in answer["compared"].as_array().unwrap() {
            *self.differences.entry(compared["difference"].as_u64().unwrap()).or_default() += 1;
        }
    }
}

/// Makes one run of each story and gives the stories that go on.
fn round(stories: Vec<Story>, tally: &mut Tally) -> Vec<Story> {
    let mut stories = stories;
    let mut questions = Vec::new();
    let mut turns = Vec::new();
    for story in &mut stories {
        story.live_on();
        story.next_run();
        let [go, _, both] = story.roots();
        questions.push(story.run_in(&go));
        let is_gos = story.random.chance(2);
        turns.push(is_gos);
        if is_gos {
            questions.push(story.run_in(&both));
        }
    }
    let mut answers = ask_go(&questions).into_iter();
    let mut going_on = Vec::new();
    for (story, is_gos) in stories.into_iter().zip(turns) {
        let [go_root, rust_root, both_root] = story.roots();
        let mut go = without_root(&answers.next().unwrap(), &go_root);
        let rust = without_root(&story.run_in(&rust_root).answer(), &rust_root);
        let both = if is_gos {
            let mut both = without_root(&answers.next().unwrap(), &both_root);
            withhold(&mut both, &rust);
            both
        } else {
            without_root(&story.run_in(&both_root).answer(), &both_root)
        };
        tally.withheld += withhold(&mut go, &rust);
        let [go_home, rust_home, both_home] =
            [go_root, rust_root, both_root].map(|root| snapshot(&root));
        let is_same = go == rust && both == rust && go_home == rust_home && both_home == rust_home;
        if !is_same && keeps_blocked(&rust) {
            tally.ended_blocked += 1;
            continue;
        }
        // Go notes that what it found as declared is enforced in a second save, so a run cut off before
        // that leaves the note out.
        let unnoted = |home: &BTreeMap<String, String>| -> Vec<String> {
            home.values().map(|what| what.replace("\"enforced\":true,", "")).collect()
        };
        let is_late = both == rust
            && go == rust
            && unnoted(&go_home) == unnoted(&rust_home)
            && unnoted(&both_home) == unnoted(&rust_home);
        if !is_same && is_late && matches!(story.run.cut, 1 | 2) {
            tally.ended_cut += 1;
            continue;
        }
        if !is_same
            && go == rust
            && both == rust
            && [&go_home, &both_home].iter().all(|home| is_marked_only_by_rust(home, &rust_home))
        {
            tally.ended_marked += 1;
            continue;
        }
        if !is_same {
            let mut what = format!("{} after {:#?}\n", story.folder.display(), story.run);
            for (who, other, homes) in [("Go", &go, &go_home), ("both", &both, &both_home)] {
                what += &difference(who, &format!("{other:#}"), &format!("{rust:#}"));
                what += &difference(who, &format!("{homes:#?}"), &format!("{rust_home:#?}"));
            }
            tally.failures.push(what);
            continue;
        }
        tally.dry += usize::from(story.run.dry);
        tally.count(&rust);
        going_on.push(story);
    }
    going_on
}

fn difference(who: &str, other: &str, rust: &str) -> String {
    let diff = similar::TextDiff::from_lines(other, rust);
    diff.unified_diff().context_radius(6).header(who, "Rust").to_string()
}

/// Lives through some of the stories and gives how many reached their end.
fn live(folder: &Path, numbers: std::ops::Range<usize>) -> Tally {
    let mut tally = Tally::default();
    let mut stories: Vec<_> = numbers.map(|number| Story::new(folder, number)).collect();
    for _ in 0..ROUNDS {
        stories = round(stories, &mut tally);
        let failures = &tally.failures;
        assert!(failures.is_empty(), "{} stories differ:\n{}", failures.len(), failures.join("\n"));
    }
    tally.ended = stories.len();
    tally
}

#[test]
fn every_story_goes_as_in_go() {
    let folder = tempfile::tempdir().unwrap();
    let each = STORIES / WORKERS;
    let mut all = Tally::default();
    std::thread::scope(|scope| {
        let folder = folder.path();
        let workers: Vec<_> = (0..WORKERS)
            .map(|worker| scope.spawn(move || live(folder, worker * each..(worker + 1) * each)))
            .collect();
        for worker in workers {
            all.add(worker.join().unwrap());
        }
    });
    println!("{STORIES} stories: {all:?}");
    assert!(all.ended >= 1500, "only {} stories were compared to their end", all.ended);
    assert!(all.ended_blocked <= STORIES / 20, "{} stories ended early", all.ended_blocked);
    assert!(
        (1..=STORIES / 20).contains(&all.ended_marked),
        "{} stories ended at a secret found as declared",
        all.ended_marked
    );
    for state in [0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 12, 14] {
        assert!(all.by_state.get(&state).is_some_and(|n| *n >= 50), "too few of state {state}");
    }
    for difference in 0..=6 {
        let count = all.differences.get(&difference);
        assert!(count.is_some_and(|n| *n >= 100), "too few of difference {difference}");
    }
    for outcome in [1, 2, 4, 5, 6, 7, 8, 9, 10] {
        assert!(
            all.outcomes.get(&outcome).is_some_and(|n| *n >= 50),
            "too few of outcome {outcome}"
        );
    }
    for (what, count, least) in [
        ("cut runs", all.cut, 300),
        ("dry runs", all.dry, 500),
        ("copies", all.copies, 300),
        ("app's changes to share", all.app_changed, 50),
        ("folders moved back", all.folders_back, 10),
        ("files with a secret", all.withheld, 500),
    ] {
        assert!(count >= least, "only {count} {what}");
    }
}
