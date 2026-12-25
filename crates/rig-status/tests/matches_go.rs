//! Collects the status of the same machines with the Go code and compares the JSON and the text,
//! byte for byte.
#![cfg(unix)]
#![allow(clippy::unwrap_used)]

mod support;

use std::collections::BTreeMap;
use std::fs;
use std::os::unix::fs::symlink;
use std::path::Path;
use std::process::Command;
use std::rc::Rc;
use std::time::{Duration, SystemTime};

use rig_config::{Machine, NamedBy, Os};
use rig_state::Moment;
use rig_status::{
    Reader, Request, Scheduler, SchedulerError, Sources, Status, TimerState, collect, json, render,
};
use serde_json::{Value, json};
use support::{Build, Random, Scratch, assert_is_a_report, git, machine, moment, rig_ts, set_age};

/// What the scheduler of a case answers.
#[derive(Clone)]
struct Timer {
    state: Result<TimerState, SchedulerError>,
    linger: Option<bool>,
}

impl Scheduler for Timer {
    fn state(&self) -> Result<TimerState, SchedulerError> {
        self.state.clone()
    }

    fn linger(&self) -> Option<bool> {
        self.linger
    }
}

impl Timer {
    fn random(random: &mut Random) -> Option<Self> {
        let state = match random.below(8) {
            0 => return None,
            1 => Ok(TimerState::Off),
            2 => Ok(TimerState::Outdated),
            3 => Err(SchedulerError::Absent),
            4 => Err(SchedulerError::Failed("systemctl: exit status 1: <no bus>".into())),
            _ => Ok(TimerState::On),
        };
        let linger = [None, Some(true), Some(false)][random.below(3)];
        Some(Self { state, linger })
    }

    fn question(&self) -> Value {
        let (on, absent, failed) = match &self.state {
            Ok(TimerState::On) => ("on", false, ""),
            Ok(TimerState::Outdated) => ("outdated", false, ""),
            Ok(TimerState::Off) => ("off", false, ""),
            Ok(TimerState::Unknown) => ("unknown", false, ""),
            Err(SchedulerError::Absent) => ("", true, ""),
            Err(SchedulerError::Failed(why)) => ("", false, why.as_str()),
        };
        json!({"On": on, "Starts": self.linger, "Absent": absent, "Failed": failed})
    }
}

struct Case {
    name: String,
    scratch: Scratch,
    build: Rc<Build>,
    machine: Machine,
    version: &'static str,
    timer: Option<Timer>,
    named_by: NamedBy,
    now: Moment,
}

impl Case {
    fn question(&self) -> Value {
        json!({
            "Home": self.scratch.home(), "Repo": self.scratch.repo(), "Path": self.scratch.path(),
            "Version": self.version, "OS": Os::current().name(), "Now": self.now,
            "Machine": {
                "ID": self.machine.id.clone().unwrap_or_default(),
                "Profile": self.machine.profile.clone().unwrap_or_default(),
                "ExtensionsOff": self.machine.extensions_off,
            },
            "Build": self.build.question(["Path", "Reason"]),
            "Timer": self.timer.as_ref().map(Timer::question),
            "NotChosen": self.named_by == NamedBy::Folder,
        })
    }

    fn answer(&self) -> Answer {
        let place = self.scratch.place(self.named_by);
        let request = Request {
            place: &place,
            machine: &self.machine,
            os: Os::current(),
            hostname: "box",
            version: self.version,
            now: self.now,
        };
        let checkout = self.scratch.checkout();
        let timer = self.timer.as_ref().map(|timer| timer as &(dyn Scheduler + Sync));
        let sources = Sources { checkout: &checkout, scheduler: timer };
        // A command runs rig.ts only when rig.yaml has no problem, and so does Config::read.
        let build = || self.build.config(&self.scratch.repo());
        let facts = match collect(&request, &sources, build) {
            Ok(facts) => facts,
            Err(error) => return Answer { error: error.to_string(), ..Answer::default() },
        };
        let status = Status::new(facts, self.now);
        let reader = Reader {
            home: &place.home,
            user: "me",
            timer_advice: "aqt-rig timer on",
            now: self.now,
        };
        let text = render(&status.facts, &reader);
        Answer { error: String::new(), json: json(&status).unwrap(), text }
    }
}

#[derive(Debug, Default, PartialEq, Eq, serde::Deserialize)]
#[serde(default)]
struct Answer {
    #[serde(rename = "Error")]
    error: String,
    #[serde(rename = "JSON")]
    json: String,
    #[serde(rename = "Text")]
    text: String,
}

/// Returns the JSON of every case.
fn compare(cases: &[Case]) -> String {
    let questions: Vec<_> = cases.iter().map(Case::question).collect();
    let question = serde_json::to_vec(&questions).unwrap();
    let answers = rig_oracle::ask("./internal/status", "TestOracleStatus", &question);
    let answers: Vec<Answer> = serde_json::from_slice(&answers).unwrap();
    assert_eq!(answers.len(), cases.len());
    let (mut wrong, mut seen) = (Vec::new(), String::new());
    for (case, go) in cases.iter().zip(answers) {
        let go = Answer { json: short(&go.json), text: short(&go.text), ..go };
        let rust = case.answer();
        if rust != go {
            wrong.push(format!("{}\n{}", case.name, difference(&go, &rust)));
        }
        assert_is_a_report(&rust.json);
        seen.push_str(&rust.json);
    }
    let shown = wrong.iter().take(6).cloned().collect::<Vec<_>>().join("\n");
    assert!(wrong.is_empty(), "{} of {} differ\n{shown}", wrong.len(), cases.len());
    seen
}

/// Go tells the flags and the exit code of a git that fails, and `rig-sync` only what git says.
fn short(text: &str) -> String {
    let flags = " --porcelain=v1 -z -uall --no-renames";
    text.replace(flags, "").replace(": exit status 128: fatal", ": fatal")
}

fn difference(go: &Answer, rust: &Answer) -> String {
    let parts = [(&go.error, &rust.error), (&go.json, &rust.json), (&go.text, &rust.text)];
    let mut out = String::new();
    for (go, rust) in parts {
        let (go, rust): (Vec<_>, Vec<_>) = (go.lines().collect(), rust.lines().collect());
        let differ = (0..go.len().max(rust.len())).filter(|at| go.get(*at) != rust.get(*at));
        for at in differ.take(4) {
            let line = |of: &[&str]| of.get(at).copied().unwrap_or("(none)").to_owned();
            out.push_str(&format!("  go   {}\n  rust {}\n", line(&go), line(&rust)));
        }
    }
    out
}

/// What Go's own runs leave behind, judged on a repo where neither git nor Varlock runs.
#[test]
fn what_earlier_runs_left_reads_the_same() {
    let question = json!({"Seed": 11, "Cases": 400}).to_string();
    let runs = rig_oracle::ask("./internal/state", "TestOracleHistory", question.as_bytes());
    let runs: Vec<Value> = serde_json::from_slice(&runs).unwrap();
    let random = &mut Random(0x5eed);
    let mut cases = Vec::new();
    for (at, run) in runs.iter().enumerate() {
        let scratch = Scratch::new();
        let rig = [
            "",
            "rig: 0.10.0\n",
            "rig: \">=0.11.0\"\n",
            "rig: 0.9.0\nupgrade: { managers: [mise] }\nsync: { every: 15m }\n",
            "sync: { every: 5d }\n",
        ];
        scratch.write("repo/rig.yaml", rig[random.below(rig.len())]);
        scratch.write("repo/rig.ts", &rig_ts(&BTreeMap::from([("dev", String::new())])));
        let repo = scratch.repo().display().to_string();
        let state = run["After"].as_str().unwrap().replace("\"/r/a\"", &json!(repo).to_string());
        scratch.write("home/.local/state/aqt-rig/state.json", &state);
        let build = cases.first().map(|case: &Case| Rc::clone(&case.build));
        cases.push(Case {
            name: format!("run {at}"),
            // Every repo has the same rig.ts.
            build: build.unwrap_or_else(|| Rc::new(scratch.build())),
            machine: Machine { extensions_off: random.chance(6), ..machine(None, None) },
            version: ["0.10.0", "0.9.2", "dev"][random.below(3)],
            timer: Timer::random(random),
            named_by: NamedBy::Folder,
            now: later(random),
            scratch,
        });
    }
    assert!(cases.len() >= 1200, "only {} runs", cases.len());
    compare(&cases);
}

/// A time some hours or days around the runs, which Go dates from 1,790,000,000 s on.
fn later(random: &mut Random) -> Moment {
    let after = Duration::from_secs(1_790_000_000 + random.below(11_000_000) as u64);
    Moment::new(SystemTime::UNIX_EPOCH + after)
}

const MANIFEST: &str = "common/agents/upstream-skills.json";

/// Makes a repo with changes of every kind, its remote, and a home that fits it more or less.
fn machine_case(at: usize, random: &mut Random) -> Case {
    let scratch = Scratch::new();
    let mut name = vec![format!("machine {at}")];
    let mut note = |what: &str| name.push(what.into());
    let values = random.chance(2);
    let content = if values { "env.EMAIL" } else { "\"me\"" };
    let dev = format!(
        "m.text(\"~/.plain\", \"x\\n\");\nm.text(\"~/.mail\", {content});\nm.json(\"~/.app.json\", {{ ui: {{ theme: \"dark\" }}, size: 2 }});\nm.link(\"~/.notes\", \"notes.md\", {{ sync: true }});\nm.step(\"tool\", {{ check: shell`true`, run: shell`true`, env: {{ OTHER: env.OTHER }} }});\nm.skills(\"~/.claude/skills\", \"skills\", {{ exclude: [\"left-out\"], requires: {{ needs: \"no-such-command\" }} }});\nm.skills(\"~/.agents/skills\", \"skills\");"
    );
    let profiles = BTreeMap::from([("dev", dev), ("bare", String::new())]);
    scratch.write("repo/rig.ts", &rig_ts(&profiles));
    let rig = [
        "",
        "",
        "",
        "rig: 0.10.0\n",
        "sync: { every: 2h }\nupgrade: { managers: [mise] }\n",
        "sync: { evry: 2h }\n",
    ];
    let rig = rig[random.below(rig.len())];
    note(rig.trim());
    scratch.write("repo/rig.yaml", rig);
    if random.chance(14) {
        note("rig.ts broken");
        scratch.write("repo/rig.ts", "throw new Error(\"no\");\n");
    }
    scratch.write("repo/notes.md", "notes\n");
    for skill in ["alpha", "beta", "needs", "left-out", "copied", "group/inner"] {
        scratch.write(&format!("repo/skills/{skill}/SKILL.md"), &format!("# {skill}\n"));
    }
    scratch.write(
        &format!("repo/{MANIFEST}"),
        "{\"sources\":[{\"skills\":{\"copied\":\"skills/copied\"}}]}",
    );
    values_of(&scratch, random, &mut note);
    let named_by = if random.chance(12) { NamedBy::Folder } else { NamedBy::Flag };
    history_of(&scratch, random, &mut note);
    changes_of(&scratch, random, &mut note);
    home_of(&scratch, random, &mut note);
    let machine = match random.below(8) {
        0 => machine(Some("m-1"), None),
        1 => machine(Some("m-2"), Some("dev")),
        2 => machine(None, Some("gone")),
        3 => machine(None, Some("bare")),
        _ => machine(Some("m-3"), None),
    };
    if machine.id.is_some() && !random.chance(4) {
        scratch.write("repo/machines.yaml", "m-1: dev\nm-2: lost\n");
    }
    Case {
        name: name.join(", "),
        build: Rc::new(scratch.build()),
        machine,
        version: ["0.10.0", "0.9.2"][random.below(2)],
        timer: Timer::random(random),
        named_by,
        now: Moment::new(SystemTime::now()),
        scratch,
    }
}

/// The schema and a Varlock that prints what one could.
fn values_of(scratch: &Scratch, random: &mut Random, note: &mut impl FnMut(&str)) {
    if random.chance(5) {
        return note("no schema");
    }
    scratch.write("repo/.env.schema", "EMAIL=\nOTHER=\n");
    let item = |value: &str| {
        format!("{{\"config\":{{\"EMAIL\":{{\"isSensitive\":true{value}}}}},\"errors\":{{}}}}")
    };
    let prints =
        |json: &str| format!("case $1 in --version) echo 1.25.0;; *) echo '{json}';; esac");
    let (what, script) = match random.below(7) {
        0 => ("no varlock", None),
        1 => ("email unset", Some(prints(&item("")))),
        2 => (
            "email broken",
            Some(prints(
                "{\"config\":{\"EMAIL\":{\"value\":\"x\"}},\"errors\":{\"configItems\":{\"EMAIL\":\"bad\"}}}",
            )),
        ),
        3 => (
            "no version for the shim",
            Some("echo 'mise ERROR No version is set for shim: varlock' >&2; exit 1".into()),
        ),
        4 => (
            "schema broken",
            Some(prints("{\"config\":{},\"errors\":{\"root\":[\".env.schema: bad\"]}}")),
        ),
        _ => ("email set", Some(prints(&item(",\"value\":\"me@example.test\"")))),
    };
    note(what);
    if let Some(script) = script {
        scratch.program("varlock", &script);
    }
}

fn history_of(scratch: &Scratch, random: &mut Random, note: &mut impl FnMut(&str)) {
    let kind = random.below(12);
    if kind == 0 {
        return note("no git");
    }
    scratch.git(&["init", "-q", "-b", "main"]);
    if kind == 1 {
        return note("no commit");
    }
    scratch.commit("config");
    if kind == 2 {
        return note("no remote");
    }
    let bare = scratch.root.path().join("remote.git");
    git(scratch.root.path(), &["init", "-q", "--bare", bare.to_str().unwrap()]);
    scratch.git(&["remote", "add", "origin", bare.to_str().unwrap()]);
    if kind == 3 {
        return note("no upstream");
    }
    scratch.git(&["push", "-q", "-u", "origin", "main"]);
    if kind == 4 {
        note("upstream gone");
        return scratch.git(&["update-ref", "-d", "refs/remotes/origin/main"]);
    }
    if random.chance(3) {
        note("behind");
        scratch.commit("theirs");
        scratch.git(&["push", "-q", "origin", "main"]);
        scratch.git(&["reset", "-q", "--hard", "HEAD^"]);
    }
    if random.chance(2) {
        note("ahead by a skill");
        scratch.write("repo/skills/alpha/more.md", "more\n");
        scratch.commit("skill");
    }
    if random.chance(4) {
        note("ahead by a deleted skill");
        fs::remove_dir_all(scratch.repo().join("skills/beta")).unwrap();
        scratch.commit("gone");
    }
    if random.chance(4) {
        note("ahead by config");
        scratch.write("repo/README.md", "read\n");
        scratch.commit("config");
    }
    if random.chance(8) {
        note("unmerged");
        scratch.git(&["checkout", "-q", "-b", "other"]);
        for (branch, text) in [("other", "one\n"), ("main", "two\n")] {
            scratch.git(&["checkout", "-q", branch]);
            scratch.write("repo/m.txt", text);
            scratch.write("repo/skills/alpha/SKILL.md", text);
            scratch.commit("both");
        }
        scratch.git(&["update-index", "--refresh"]);
        let repo = scratch.repo();
        let merge = ["-C", repo.to_str().unwrap(), "merge", "-q", "other"];
        assert!(!Command::new("git").args(merge).output().unwrap().status.success());
        return;
    }
    if random.chance(10) {
        note("detached");
        scratch.git(&["checkout", "-q", "--detach"]);
    }
}

fn changes_of(scratch: &Scratch, random: &mut Random, note: &mut impl FnMut(&str)) {
    let repo = scratch.repo();
    let has_git = repo.join(".git").exists();
    let hour = Duration::from_hours(1);
    let mut changes = |what: &str, files: &[&str]| {
        if !random.chance(3) {
            return;
        }
        note(what);
        for file in files {
            scratch.write(&format!("repo/{file}"), "changed\n");
        }
        if random.chance(3) && has_git {
            note("staged");
            scratch.git(&["add", files[0]]);
        }
        if !random.chance(3) {
            let top: Vec<_> = files[0].split('/').take(2).collect();
            let top = repo.join(top.join("/"));
            set_age(&top, hour);
        } else {
            note("just now");
        }
    };
    changes("alpha changed", &["skills/alpha/SKILL.md", "skills/alpha/new.md"]);
    changes("inner changed", &["skills/group/inner/SKILL.md"]);
    changes("copied changed", &["skills/copied/SKILL.md"]);
    changes("notes changed", &["notes.md"]);
    changes("config changed", &["z-config.txt", "a config.txt", "\"quoted\u{fc}.txt"]);
    if random.chance(4) && repo.join("skills/beta").exists() {
        note("beta deleted");
        fs::remove_dir_all(repo.join("skills/beta")).unwrap();
        set_age(&repo.join("skills"), hour);
    }
    if random.chance(6) {
        note("nested repo");
        scratch.write("repo/skills/cloned/SKILL.md", "# cloned\n");
        fs::create_dir_all(repo.join("skills/needs/lib")).unwrap();
        fs::write(repo.join("skills/needs/new.md"), "new\n").unwrap();
        git(&repo.join("skills/needs/lib"), &["init", "-q"]);
    }
}

fn home_of(scratch: &Scratch, random: &mut Random, note: &mut impl FnMut(&str)) {
    let (home, repo) = (scratch.home(), scratch.repo());
    let texts: [(&str, &[&str]); 3] = [
        (".plain", &["x\n", "y\n"]),
        (".mail", &["me", "me@example.test", "other"]),
        (
            ".app.json",
            &["{\"ui\":{\"theme\":\"dark\"},\"size\":2}", "{\"size\":3,\"mine\":1}", "{"],
        ),
    ];
    for (file, contents) in texts {
        match random.below(5) {
            0 => {}
            1 => {
                note("a folder in the way");
                fs::create_dir(home.join(file)).unwrap();
            }
            _ => {
                scratch.write(&format!("home/{file}"), random.pick(contents));
            }
        }
    }
    let skills = home.join(".claude/skills");
    match random.below(5) {
        0 => {}
        1 => {
            note("skills blocked");
            fs::create_dir_all(home.join("elsewhere")).unwrap();
            fs::create_dir_all(home.join(".claude")).unwrap();
            symlink(home.join("elsewhere"), &skills).unwrap();
        }
        _ => {
            for skill in ["alpha", "beta", "copied", "group/inner"] {
                let link = skills.join(skill.rsplit('/').next().unwrap());
                fs::create_dir_all(&skills).unwrap();
                match random.below(4) {
                    0 => {}
                    1 => fs::create_dir(link).unwrap(),
                    _ => symlink_to(&repo.join("skills").join(skill), &link),
                }
            }
        }
    }
}

fn symlink_to(source: &Path, link: &Path) {
    symlink(source, link).unwrap();
}

#[test]
fn machines_have_the_same_status() {
    let random = &mut Random(0xface_feed);
    let cases: Vec<_> = (0..240).map(|at| machine_case(at, random)).collect();
    let seen = compare(&cases);
    // The machines are of no use when they do not differ in what a status says.
    for part in [
        "\"unpushed_own_skills_only\": true",
        "\"why\": \"copied-skill\"",
        "\"why\": \"quiet\"",
        "\"why\": \"staged\"",
        "\"why\": \"nested-repo\"",
        "\"why\": \"outside-skills\"",
        "\"difference\": \"differs\"",
        "\"difference\": \"not-generated\"",
        "\"difference\": \"waits-for-values\"",
        "\"difference\": \"unreadable\"",
        "\"difference\": \"in-the-way\"",
        "\"why\": \"command-missing\"",
        "\"why\": \"in-the-way\"",
        "\"why\": \"not-linked-yet\"",
        "\"blocked\": true",
        "\"behind\": 1",
        "\"unpushed\": 3",
        "\"profile_source\": \"assigned\"",
        "\"aqt_rig_pin_verdict\": \"mismatch\"",
    ] {
        assert!(seen.contains(part), "no machine has {part}");
    }
}

#[test]
fn a_state_that_cannot_be_read_stops_the_status() {
    let scratch = Scratch::new();
    scratch.write("repo/rig.yaml", "");
    scratch.write("repo/rig.ts", &rig_ts(&BTreeMap::from([("dev", String::new())])));
    scratch.write("home/.local/state/aqt-rig/state.json", "{\"links\":");
    let case = Case {
        name: "damaged".into(),
        build: Rc::new(scratch.build()),
        machine: machine(None, None),
        version: "dev",
        timer: None,
        named_by: NamedBy::Flag,
        now: moment("2026-12-23T10:00:00Z"),
        scratch,
    };
    let error = case.answer().error;
    assert!(error.contains("state.json"), "{error}");
}
