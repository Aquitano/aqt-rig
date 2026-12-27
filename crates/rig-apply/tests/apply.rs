//! Unattended and interrupted apply runs.
#![cfg(unix)]
#![allow(clippy::expect_used, clippy::panic, clippy::unwrap_used)]

use std::collections::BTreeSet;
use std::fs::{self, Permissions};
use std::io;
use std::os::unix::fs::{PermissionsExt, symlink};
use std::path::PathBuf;

use rig_apply::{
    Attendance, Attended, Env, Extent, Level, Options, Questions, Report, Source, SourceError,
    Stopped, is_held_by_pin, run,
};
use rig_config::{Config, Machine, NamedBy, Os, Pin, PinCheck, Release, Repo, Secret, Tree};
use rig_script::Built;
use rig_state::Moment;
use rig_sync::{Contents, Departed, Departure, RepoPath, Revision, TreeFile};
use rig_tools::{Environment, Http, Interrupt, Place, Prompter, Writers};
use serde_json::value::RawValue;
use serde_json::{Value, json};
use tempfile::TempDir;

struct Home {
    root: TempDir,
    calls: Value,
    /// The agents that get the skills of the repo.
    agents: &'static [&'static str],
}

/// A checkout without a commit.
enum NoCommit {
    AsHead,
    Departed,
    /// Its files cannot be compared.
    Broken,
}

impl Source for NoCommit {
    fn head(&self) -> Option<Revision> {
        None
    }

    fn departures(
        &self,
        _: Option<&Revision>,
        _: &[RepoPath],
        _: &Contents,
    ) -> Result<Vec<Departed>, SourceError> {
        match self {
            Self::AsHead => Ok(Vec::new()),
            Self::Departed => Ok(vec![Departed { path: "rig.ts".into(), how: Departure::Differs }]),
            Self::Broken => Err("git is gone".into()),
        }
    }

    fn changed(&self) -> Result<Vec<RepoPath>, SourceError> {
        Ok(Vec::new())
    }

    fn files(&self, _: &Revision, _: &[RepoPath]) -> Result<Vec<TreeFile>, SourceError> {
        Ok(Vec::new())
    }
}

/// Says yes and keeps what it was asked.
#[derive(Default)]
struct Yes(Vec<String>);

impl Prompter for Yes {
    fn line(&mut self, _: &str) -> io::Result<String> {
        Err(io::ErrorKind::UnexpectedEof.into())
    }

    fn secret(&mut self, _: &str) -> io::Result<Secret<String>> {
        Err(io::ErrorKind::UnexpectedEof.into())
    }
}

impl Questions for Yes {
    fn confirm(&mut self, question: &str) -> io::Result<bool> {
        self.0.push(question.into());
        Ok(true)
    }
}

impl Home {
    fn new(calls: Value) -> Self {
        let home = Self { root: tempfile::tempdir().unwrap(), calls, agents: &[] };
        home.write("repo/rig.yaml", "");
        home.write("repo/tool.conf", "tool\n");
        fs::create_dir(home.path("home")).unwrap();
        home
    }

    fn path(&self, path: &str) -> PathBuf {
        self.root.path().join(path)
    }

    fn write(&self, path: &str, text: &str) {
        let path = self.path(path);
        fs::create_dir_all(path.parent().unwrap()).unwrap();
        fs::write(path, text).unwrap();
    }

    fn read(&self, path: &str) -> String {
        fs::read_to_string(self.path(path)).unwrap()
    }

    fn apply(
        &self,
        source: &NoCommit,
        attendance: Attendance<'_>,
        dry_run: bool,
    ) -> (Report, String) {
        let options = Options { attendance, extent: Extent::Everything, dry_run };
        self.apply_while(source, options, &mut |_| {}, &Interrupt::default())
    }

    /// Applies, and hands `told` the label of each line as it is said.
    fn apply_while(
        &self,
        source: &NoCommit,
        options: Options<'_>,
        told: &mut dyn FnMut(&str),
        interrupt: &Interrupt,
    ) -> (Report, String) {
        let path = format!("{}:/usr/bin:/bin", self.path("bin").display());
        let environment: Environment = [("PATH".into(), path.into())].into_iter().collect();
        let repo = Repo { path: self.path("repo"), named_by: NamedBy::Flag, skipped: None };
        let place = Place {
            home: self.path("home"),
            repo,
            environment: environment.clone(),
            interrupt: interrupt.clone(),
        };
        let skills = self.agents.iter().map(|agent| {
            json!({"at": "rig.ts:1:1", "dir": format!("~/.{agent}/skills"), "from": "skills"})
        });
        let skills: Vec<_> = skills.collect();
        let plan = json!({"profiles": {
            "main": {"os": Os::current(), "calls": self.calls, "skills": skills},
        }});
        let mut config = || {
            Config::read(Tree::on_disk(&place.repo.path), || {
                let plan = RawValue::from_string(plan.to_string()).unwrap();
                Ok(Built { plan, files: Default::default() })
            })
        };
        let mut lines = String::new();
        let mut print = |_: Level, label: &'static str, text: &str| {
            lines.push_str(&format!("{label} {text}\n"));
            told(label);
        };
        let report = run(
            Env {
                place: &place,
                http: &Http::new(&environment),
                os: Os::current(),
                machine: &Machine::default(),
                profile: Some("main".into()),
                writers: Writers::Own,
                source,
                head: None,
                is_exact: true,
                config: &mut config,
                now: &Moment::default,
                print: &mut print,
                passed: &mut |_| {},
            },
            options,
        );
        (report, lines)
    }

    fn apply_with(&self, terminal: Option<&mut dyn Questions>, dry_run: bool) -> (Report, String) {
        let attended = Attended { terminal, ..Attended::default() };
        self.apply(&NoCommit::AsHead, Attendance::Attended(attended), dry_run)
    }
}

/// A home folder with two agents that get the skill alpha.
fn two_agents(calls: Value) -> Home {
    let home = Home { agents: &["agents", "claude"], ..Home::new(calls) };
    home.write("repo/skills/alpha/SKILL.md", "---\nname: alpha\n---\n");
    home
}

/// A folder nobody can look into until this is dropped.
struct Locked(PathBuf);

impl Locked {
    fn new(folder: PathBuf) -> Self {
        fs::create_dir_all(&folder).unwrap();
        fs::set_permissions(&folder, Permissions::from_mode(0o000)).unwrap();
        Self(folder)
    }
}

impl Drop for Locked {
    fn drop(&mut self) {
        fs::set_permissions(&self.0, Permissions::from_mode(0o755)).unwrap();
    }
}

fn link(target: &str) -> Value {
    let id = format!("link:{target}");
    json!({"id": id, "kind": "link", "target": target, "source": "tool.conf"})
}

const WORKER_FILE: &str = "home/.config/argus/rig-worker.json";
const WORKER_POLICY: &str = r#"{"url":"https://hub.example","tokenFile":"token","projects":{"demo":{"repo":"~/repo","jobs":{"test":{"command":["test"]}}}}}"#;

fn worker_calls(policy: &Value) -> Value {
    let target = "~/.config/argus/rig-worker.json";
    json!([
        {"kind":"file", "id":format!("file:{target}"), "target":target, "format":"text", "doc":policy},
        {"kind":"step", "id":"step:argus-service", "name":"argus-service",
         "env":{"ARGUS_MANAGED":"1", "ARGUS_POLICY":policy}, "strictUndo":true,
         "check":{"exists":"~/installed"}, "run":{"shell":"touch \"$HOME/installed\""},
         "undo":{"shell":"rm \"$HOME/installed\""}}
    ])
}

fn active_worker() -> (Home, rig_worker::Gate) {
    use rig_worker::{Authority, Digest, Gate, ManagedWorker, Policy};
    let home = Home::new(worker_calls(&json!(WORKER_POLICY)));
    home.write("home/.config/argus/token", "machine");
    let (report, lines) = home.apply_with(None, false);
    assert!(report.stopped.is_none() && report.result.failed.is_empty(), "{report:?} {lines}");
    let config = home.path(WORKER_FILE);
    let worker = ManagedWorker::new(config.clone());
    let binary = Digest::of(b"worker");
    let policy = Policy::parse(WORKER_POLICY.as_bytes(), &config, &home.path("home")).unwrap();
    worker.withdraw().unwrap().publish(&policy, &binary).unwrap();
    let gate = Gate::new(Authority::Managed { worker, binary }, home.path("home"));
    assert!(gate.grant().is_ok());
    (home, gate)
}

fn is_suspended(gate: &rig_worker::Gate) -> bool {
    matches!(gate.grant(), Err(rig_worker::Denied::Inactive(rig_worker::Inactive::Suspended)))
}

#[test]
fn removing_the_worker_closes_admission_before_an_unattended_undo() {
    let (mut home, gate) = active_worker();
    let activation = format!("{WORKER_FILE}.activation");
    let before = home.read(&activation);
    drop(home.apply_with(None, false));
    assert_eq!(home.read(&activation), before, "unchanged apply rotated the generation");
    home.calls = json!([]);
    drop(home.apply_with(None, true));
    assert_eq!(home.read(&activation), before, "a preview suspended the worker");
    let (report, lines) = home.apply(&NoCommit::AsHead, Attendance::Unattended, false);
    assert!(report.stopped.is_none(), "{report:?} {lines}");
    assert_eq!(report.result.undo_waiting, ["argus-service"]);
    assert!(home.path("home/installed").exists());
    assert!(!home.path(WORKER_FILE).exists());
    home.write(WORKER_FILE, WORKER_POLICY);
    assert!(is_suspended(&gate));
}

#[test]
fn an_interrupt_after_a_successful_undo_does_not_keep_its_record() {
    let mut home = Home::new(json!([{
        "kind": "step",
        "id": "step:owned",
        "name": "owned",
        "strictUndo": true,
        "check": {"exists": "~/still-there"},
        "run": {"shell": "touch \"$HOME/installed\""},
        "undo": {"shell": "rm \"$HOME/installed\""}
    }]));
    let (report, lines) = home.apply_with(None, false);
    assert!(report.stopped.is_none() && report.result.failed.is_empty(), "{report:?} {lines}");
    assert!(home.path("home/installed").exists());

    home.calls = json!([]);
    home.write("home/still-there", "keep");
    let interrupt = Interrupt::default();
    let raised = interrupt.clone();
    let mut told = |label: &str| {
        if label == "step" {
            raised.raise();
        }
    };
    let options = Options {
        attendance: Attendance::Attended(Attended::default()),
        extent: Extent::Everything,
        dry_run: false,
    };
    let (report, lines) = home.apply_while(&NoCommit::AsHead, options, &mut told, &interrupt);
    assert_eq!(
        report.stopped.as_ref().map(ToString::to_string).as_deref(),
        Some("interrupted"),
        "{report:?} {lines}"
    );
    assert!(!home.path("home/installed").exists(), "{lines}");

    let (report, lines) = home.apply_with(None, false);
    assert!(report.stopped.is_none() && report.result.failed.is_empty(), "{report:?} {lines}");
    assert!(!lines.contains("undo failed"), "{lines}");
}

#[test]
fn a_bad_or_unresolved_replacement_suspends_even_when_the_file_stays_unchanged() {
    for policy in [json!("{}"), json!({"$rig":{"env":"UNSET"}})] {
        let (mut home, gate) = active_worker();
        home.write("repo/.env.schema", "UNSET=\n");
        home.write("bin/varlock", "#!/bin/sh\necho '{\"config\":{}}'\n");
        fs::set_permissions(home.path("bin/varlock"), Permissions::from_mode(0o755)).unwrap();
        home.calls = worker_calls(&policy);
        let (report, lines) = home.apply_with(None, false);
        assert!(
            report.stopped.is_some() || !report.result.waiting.is_empty(),
            "{report:?} {lines}"
        );
        assert_eq!(home.read(WORKER_FILE), WORKER_POLICY);
        assert!(is_suspended(&gate));
    }
}

#[test]
fn restoring_a_manually_edited_policy_cannot_reactivate_an_old_grant() {
    let (home, gate) = active_worker();
    home.write(WORKER_FILE, "my edit");
    drop(home.apply_with(None, false));
    assert_eq!(home.read(WORKER_FILE), "my edit");
    home.write(WORKER_FILE, WORKER_POLICY);
    assert!(is_suspended(&gate));
}

/// Names of keys beside a secret told what the secret was for.
#[test]
fn no_output_names_a_key_of_a_file_that_holds_a_secret() {
    let content = json!({
        "zq-token": {"$rig": {"env": "TOKEN"}}, "zq-other": "wanted", "zq-more": "wanted",
    });
    let home = Home::new(json!([{
        "id": "file:~/.app.json", "kind": "file", "target": "~/.app.json", "format": "json", "doc": content,
    }]));
    home.write("repo/.env.schema", "TOKEN=\n");
    let value = json!({"config": {"TOKEN": {"value": "hunter2", "isSensitive": true}}});
    let varlock = format!("#!/bin/sh\n[ \"$1\" = --version ] && echo 1 && exit\necho '{value}'\n");
    home.write("bin/varlock", &varlock);
    fs::set_permissions(home.path("bin/varlock"), Permissions::from_mode(0o755)).unwrap();
    home.write("home/.app.json", r#"{"zq-other": "mine", "zq-more": "mine", "zq-app": 1}"#);

    let mut told = String::new();
    let mut tell = |(report, lines): (Report, String)| {
        assert!(report.stopped.is_none() && report.result.failed.is_empty(), "{report:?} {lines}");
        assert!(report.items[0].keys.iter().all(|key| key.withheld), "{:?}", report.items);
        told.push_str(&format!("{lines}{}", serde_json::to_string(&report.items).unwrap()));
        lines
    };
    let planned = tell(home.apply_with(None, true));
    assert!(planned.contains("keeps the file's own 2 keys; apply in a terminal"), "{planned}");
    let mut yes = Yes::default();
    tell(home.apply_with(Some(&mut yes), false));
    let written: Value = serde_json::from_str(&home.read("home/.app.json")).unwrap();
    assert_eq!(
        written,
        json!({"zq-other": "wanted", "zq-more": "wanted", "zq-app": 1, "zq-token": "hunter2"})
    );
    let asked = yes.0.concat();
    assert!(asked.starts_with("2 values are in the way: ~/.app.json (2 keys). "), "{asked}");
    home.write("home/.app.json", &home.read("home/.app.json").replace("wanted", "changed"));
    tell(home.apply_with(None, false));
    told.push_str(&asked);
    assert!(!told.contains("zq-") && !told.contains("hunter2"), "{told}");
}

#[test]
fn an_unattended_run_changes_nothing_while_it_cannot_compare_its_inputs() {
    let home = Home::new(json!([link("~/.tool.conf")]));
    let (report, _) = home.apply(&NoCommit::Broken, Attendance::Unattended, false);
    assert!(matches!(report.stopped, Some(Stopped::Source(_))), "{:?}", report.stopped);
    assert_eq!(report.result.error.as_deref(), Some("git is gone"));
    assert!(report.saved && fs::symlink_metadata(home.path("home/.tool.conf")).is_err());
    let (report, _) = home.apply(&NoCommit::AsHead, Attendance::Unattended, false);
    assert!(report.stopped.is_none() && home.read("home/.tool.conf") == "tool\n");
}

/// Nothing was printed and nothing was done before, so the damage could go unseen.
#[test]
fn a_state_that_cannot_be_read_stops_the_run_and_stays() {
    let home = Home::new(json!([link("~/.tool.conf")]));
    let state = "home/.local/state/aqt-rig/state.json";
    home.write(state, "{\"links\": [");
    let (report, lines) = home.apply_with(None, false);
    let stopped = report.stopped.as_ref().map(ToString::to_string).unwrap_or_default();
    assert!(stopped.starts_with("read the state: ") && stopped.contains("state.json"), "{stopped}");
    assert!(!report.saved && lines.is_empty() && home.read(state) == "{\"links\": [");
    assert!(fs::symlink_metadata(home.path("home/.tool.conf")).is_err());
}

#[test]
fn a_pin_that_another_release_meets_holds_the_run_and_says_how_to_get_that() {
    let mut lines = Vec::new();
    let mut print =
        |level: Level, label: &'static str, text: &str| lines.push((level, label, text.to_owned()));
    let pin = Pin::parse("9.0.0").unwrap();
    let install = pin.how_to_install().unwrap();
    let old = PinCheck::new(Some(pin), Release::new("0.10.0"));
    assert!(is_held_by_pin(&mut print, &old));
    let development = PinCheck::new(old.want.clone(), None);
    assert!(!is_held_by_pin(&mut print, &development));
    assert!(!is_held_by_pin(&mut print, &PinCheck::new(None, Release::new("0.10.0"))));
    assert_eq!(
        lines,
        [
            (Level::Fail, "pin", old.why_held().unwrap()),
            (Level::Info, "", install),
            (Level::Warn, "pin", development.dev_warning().unwrap()),
        ]
    );
}

#[test]
fn a_skills_folder_that_cannot_be_looked_at_stops_no_other_agent() {
    let home = two_agents(json!([]));
    drop(home.apply_with(None, false));
    home.write("repo/skills/beta/SKILL.md", "---\nname: beta\n---\n");
    let locked = Locked::new(home.path("home/.agents"));
    let (report, lines) = home.apply_with(None, false);
    assert_eq!(report.result.failed, ["skills"], "{lines}");
    assert!(lines.contains("skills ~/.agents/skills: cannot be looked at, so nothing"), "{lines}");
    assert!(lines.contains("skills ~/.claude/skills: 1 linked, 1 newly linked"), "{lines}");
    assert!(home.path("home/.claude/skills/beta/SKILL.md").exists());
    drop(locked);
    home.write("repo/skills/gamma/SKILL.md", "---\nname: gamma\n---\n");
    fs::remove_dir_all(home.path("repo/skills/alpha")).unwrap();
    let (report, lines) = home.apply_with(None, false);
    assert!(report.result.failed.is_empty(), "{lines}");
    assert!(
        lines.contains("skills ~/.agents/skills: 0 linked, 2 newly linked, 1 unlinked"),
        "{lines}"
    );
}

#[test]
fn a_run_that_holds_back_makes_the_links_of_every_folder_it_can_look_at() {
    let home = two_agents(json!([]));
    drop(home.apply_with(None, false));
    fs::remove_dir_all(home.path("home/.claude")).unwrap();
    let _locked = Locked::new(home.path("home/.agents"));
    let (report, lines) = home.apply(&NoCommit::Departed, Attendance::Unattended, false);
    assert!(report.stopped.is_none(), "{:?} {lines}", report.stopped);
    assert_eq!(report.result.failed, ["skills"], "{lines}");
    assert!(home.path("home/.claude/skills/alpha/SKILL.md").exists(), "{lines}");
}

#[test]
fn the_layout_before_0_8_stays_until_each_of_its_folders_was_read() {
    let home = two_agents(json!([link("~/.tool.conf")]));
    drop(home.apply_with(None, false));
    let state = "home/.local/state/aqt-rig/state.json";
    let mut saved: Value = serde_json::from_str(&home.read(state)).unwrap();
    let folders = [".agents/skills", ".claude/skills"].map(|dir| home.path("home").join(dir));
    saved.as_object_mut().unwrap().remove("skill_links");
    saved["skills"] = json!({"source": home.path("repo/skills"), "dirs": folders});
    home.write(state, &saved.to_string());
    fs::remove_file(home.path("home/.tool.conf")).unwrap();

    let locked = Locked::new(home.path("home/.agents"));
    let (report, lines) = home.apply_with(None, false);
    assert!(report.stopped.is_none(), "{:?} {lines}", report.stopped);
    assert_eq!(report.result.failed, ["skills"], "{lines}");
    assert_eq!(home.read("home/.tool.conf"), "tool\n");
    let kept: Value = serde_json::from_str(&home.read(state)).unwrap();
    assert_eq!(kept["skills"], saved["skills"]);

    drop(locked);
    drop(home.apply_with(None, false));
    let adopted: Value = serde_json::from_str(&home.read(state)).unwrap();
    assert!(adopted.get("skills").is_none(), "{adopted}");
    assert_eq!(adopted["skill_links"].as_array().map(Vec::len), Some(2), "{adopted}");
}

#[test]
fn a_skill_whose_backup_has_no_place_stops_no_other_skill() {
    let home = two_agents(json!([]));
    home.write("home/.claude/skills/alpha/mine", "mine");
    let _locked = Locked::new(home.path("home/.claude/skills.pre-aqt-rig"));
    let (report, lines) = home.apply_with(Some(&mut Yes::default()), false);
    assert_eq!(report.result.failed, ["~/.claude/skills/alpha"], "{lines}");
    assert!(lines.contains("~/.claude/skills/alpha: nothing replaced, "), "{lines}");
    assert!(!lines.contains("could not be saved"), "{lines}");
    assert!(home.path("home/.agents/skills/alpha/SKILL.md").exists(), "{lines}");
    assert_eq!(home.read("home/.claude/skills/alpha/mine"), "mine");
}

/// Someone can withdraw a job while the run is at work, after it found that no policy changes.
#[test]
fn a_run_of_a_rollback_makes_no_link_to_a_worker_policy_that_went_meanwhile() {
    let home = two_agents(json!([]));
    home.write("repo/skills/beta/SKILL.md", "---\nname: beta\n---\n");
    home.write("repo/skills/alpha/worker.json", "{}");
    fs::create_dir_all(home.path("home/.config")).unwrap();
    let to = "../.agents/skills/alpha";
    symlink(to, home.path("home/.config/argus")).unwrap();
    assert!(home.apply_with(None, false).0.stopped.is_none());
    let at = |skill: &str| home.path(&format!("home/.agents/skills/{skill}"));
    let records = || {
        let state: Value =
            serde_json::from_str(&home.read("home/.local/state/aqt-rig/state.json")).unwrap();
        let links = state["skill_links"].as_array().unwrap().iter().map(Value::to_string);
        links.collect::<BTreeSet<_>>()
    };
    let before = records();
    assert!(at("alpha").exists() && at("beta").exists());
    // The line on links comes right before the skills.
    let mut withdraw = |label: &str| {
        if label == "links" {
            fs::remove_file(at("alpha")).unwrap();
            fs::remove_file(at("beta")).unwrap();
        }
    };
    let attendance = Attendance::Attended(Attended::default());
    let options = Options { attendance, extent: Extent::WithoutSteps, dry_run: false };
    let (report, said) =
        home.apply_while(&NoCommit::AsHead, options, &mut withdraw, &Interrupt::default());
    assert!(report.stopped.is_none(), "{said}");
    assert!(at("alpha").symlink_metadata().is_err(), "{said}");
    assert!(at("beta").exists(), "{said}");
    assert!(said.contains("alpha: left as it is for the Argus worker"), "{said}");
    assert_eq!(records(), before);
}

/// What a killed run moved away from a policy goes back too, but not in a rollback.
#[test]
fn a_run_of_a_rollback_puts_no_worker_policy_back_that_a_killed_run_moved_away() {
    let home = two_agents(json!([]));
    let aside = "home/.config/aqt-rig/.aqt-rig-tmp-abcdef.old.worker.json";
    home.write(aside, "{}");
    fs::create_dir_all(home.path("home/.config/argus")).unwrap();
    let link = home.path("home/.config/argus/worker.json");
    symlink("../aqt-rig/worker.json", &link).unwrap();
    let apply = |extent| {
        let options = Options {
            attendance: Attendance::Attended(Attended::default()),
            extent,
            dry_run: false,
        };
        home.apply_while(&NoCommit::AsHead, options, &mut |_| {}, &Interrupt::default()).1
    };

    let said = apply(Extent::WithoutSteps);
    assert!(home.path(aside).exists() && !link.exists(), "{said}");
    let said = apply(Extent::Everything);
    assert!(!home.path(aside).exists() && link.exists(), "{said}");
}

/// The hidden name under which a run that was killed left what was at a link's path.
fn left_by_a_killed_run(name: &str) -> String {
    format!(".{name}.aqt-rig-old-1798390091671015118")
}

#[test]
fn a_link_the_owner_made_comes_back_whatever_else_is_in_its_folder() {
    let home = two_agents(json!([link("~/.claude/skills/notes"), link("~/.tool.conf")]));
    let (_, lines) = home.apply(&NoCommit::AsHead, Attendance::Unattended, false);
    assert!(home.path("home/.claude/skills/notes").exists(), "{lines}");
    home.write("repo/drafts/own/SKILL.md", "");
    let at = |name: &str| home.path("home/.claude/skills").join(name);
    for (name, to) in [("own", "repo/drafts/own"), ("gone", "repo/drafts/gone")] {
        symlink(home.path(to), at(&left_by_a_killed_run(name))).unwrap();
    }
    // These two are aqt-rig's own.
    symlink(home.path("repo/tool.conf"), at(&left_by_a_killed_run("notes"))).unwrap();
    symlink(home.path("repo/skills/alpha"), at(&left_by_a_killed_run("alpha"))).unwrap();
    let own = home.path("repo/drafts/own");
    symlink(&own, home.path("home").join(left_by_a_killed_run("own"))).unwrap();

    let (_, lines) = home.apply(&NoCommit::AsHead, Attendance::Unattended, false);
    for (name, to) in [("own", "repo/drafts/own"), ("gone", "repo/drafts/gone")] {
        assert_eq!(fs::read_link(at(name)).unwrap(), home.path(to), "{lines}");
    }
    assert_eq!(fs::read_link(home.path("home/own")).unwrap(), own, "{lines}");
    let names: BTreeSet<_> = fs::read_dir(at(""))
        .unwrap()
        .map(|entry| entry.unwrap().file_name().into_string().unwrap())
        .collect();
    assert_eq!(names, ["alpha", "gone", "notes", "own"].map(String::from).into(), "{lines}");
}

#[test]
fn nothing_goes_back_in_a_skills_folder_that_leads_out_of_the_home_folder() {
    let home = two_agents(json!([]));
    let (_, lines) = home.apply(&NoCommit::AsHead, Attendance::Unattended, false);
    assert!(home.path("home/.claude/skills/alpha").exists(), "{lines}");
    fs::rename(home.path("home/.claude"), home.path("elsewhere")).unwrap();
    symlink(home.path("elsewhere"), home.path("home/.claude")).unwrap();
    let left = format!("elsewhere/skills/{}", left_by_a_killed_run("own"));
    home.write(&left, "of someone else");

    let (_, lines) = home.apply(&NoCommit::AsHead, Attendance::Unattended, false);
    assert_eq!(home.read(&left), "of someone else", "{lines}");
    assert!(!home.path("elsewhere/skills/own").exists(), "{lines}");
}

/// The timer often runs for the settings alone, which makes no link.
#[test]
fn a_link_that_a_killed_run_moved_away_comes_back_also_when_no_link_is_planned() {
    let home = two_agents(json!([link("~/.tool.conf")]));
    drop(home.apply(&NoCommit::AsHead, Attendance::Unattended, false));
    let moved = [("home", ".tool.conf"), ("home/.claude/skills", "alpha")]
        .map(|(folder, name)| (home.path(folder).join(name), left_by_a_killed_run(name)));
    for (path, left) in &moved {
        fs::rename(path, path.with_file_name(left)).unwrap();
    }

    let attendance = Attendance::Unattended;
    let options = Options { attendance, extent: Extent::Settings, dry_run: false };
    let (_, said) =
        home.apply_while(&NoCommit::AsHead, options, &mut |_| {}, &Interrupt::default());
    for (path, _) in &moved {
        assert!(path.exists(), "{}: {said}", path.display());
    }
}
