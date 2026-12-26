//! Plans skill links in random home folders and compares each decision with Go's.
#![cfg(unix)]
#![allow(clippy::panic, clippy::unwrap_used)]

use std::collections::{BTreeMap, BTreeSet};
use std::fs;
use std::path::{Path, PathBuf};

use rig_config::{Pattern, Site, SkillFolder, Tree};
use rig_native::links::{Want, canonical, make};
use rig_native::records::LinkRecord;
use rig_state::{AgentSkills, SkillLayout, SkillPlan, SkillRecords, State, Verdict, skill_records};
use serde_json::{Value, json};

const CASES: u64 = 600;
const SOURCE: &str = "common/skills";
const SKILLS: [&str; 7] =
    ["alpha", "beta", "group/gamma", "group/delta", "group/Alpha", "zeta", "gone"];
const FOLDERS: [&str; 8] = [
    ".agents/skills",
    ".claude/skills",
    ".claude",
    ".alias/skills",
    ".shared/skills",
    ".old/skills",
    ".shared",
    "deep/er/skills",
];
const PATTERNS: [&str; 6] = ["alpha", "*a", "group/*", "z?ta", "[^a]*", "beta"];

struct Dice(u64);

impl Dice {
    fn below(&mut self, most: usize) -> usize {
        self.0 =
            self.0.wrapping_mul(6_364_136_223_846_793_005).wrapping_add(1_442_695_040_888_963_407);
        usize::try_from(self.0 >> 33).unwrap() % most
    }

    fn hits(&mut self, one_in: usize) -> bool {
        self.below(one_in) == 0
    }

    fn one<'a>(&mut self, from: &[&'a str]) -> &'a str {
        from[self.below(from.len())]
    }

    fn some<'a>(&mut self, from: &[&'a str], one_in: usize) -> Vec<&'a str> {
        from.iter().copied().filter(|_| self.hits(one_in)).collect()
    }
}

struct Case {
    home: PathBuf,
    repo: PathBuf,
    folders: Vec<SkillFolder>,
    records: Vec<LinkRecord>,
    layout: Option<SkillLayout>,
}

fn case(root: &Path, dice: &mut Dice) -> Case {
    let (home, repo, outside) = (root.join("home"), root.join("repo"), root.join("outside"));
    let source = repo.join(SOURCE);
    for folder in [&home, &outside.join("skills"), &repo] {
        fs::create_dir_all(folder).unwrap();
    }
    if !dice.hits(40) {
        fs::create_dir_all(source.join("group")).unwrap();
        fs::create_dir_all(source.join("empty")).unwrap();
        fs::create_dir_all(source.join("odd/SKILL.md")).unwrap();
        for skill in SKILLS.iter().filter(|skill| **skill != "gone") {
            if dice.hits(if *skill == "group/Alpha" {
                15
            } else {
                1 + usize::from(*skill == "zeta")
            }) {
                fs::create_dir_all(source.join(skill)).unwrap();
                fs::write(source.join(skill).join("SKILL.md"), "#").unwrap();
            }
        }
    }
    let links = [
        (".shared", outside.clone()),
        (".alias", home.join(".claude")),
        (".agents/skills", home.join("other")),
        (".claude/skills", outside.join("skills")),
        (".old/skills", root.join("nowhere")),
    ];
    for (path, to) in links {
        if dice.hits(3) {
            let _ = make(&home.join(path), &to);
        }
    }

    let mut records = Vec::new();
    for _ in 0..dice.below(6) {
        let (folder, skill) = (dice.one(&FOLDERS), dice.one(&SKILLS));
        let path = home.join(folder).join(skill.rsplit('/').next().unwrap());
        let skill = if dice.hits(8) { outside.join("skills") } else { source.join(skill) };
        if !dice.hits(3) {
            let _ = make(&path, &skill);
        }
        let copy = home.join(format!("copy-{}", dice.below(2)));
        if dice.hits(4) {
            fs::write(&copy, "copy").unwrap();
        }
        let record = LinkRecord { path, source: skill, moved_to: dice.hits(3).then_some(copy) };
        if !dice.hits(3) {
            records.push(record);
        }
    }

    let patterns = |names: Vec<&str>| names.into_iter().map(|n| Pattern::new(n).unwrap()).collect();
    let dirs = dice.some(&FOLDERS, 4);
    let folders = dirs.iter().map(|dir| SkillFolder {
        dir: format!("~/{dir}"),
        from: SOURCE.into(),
        only: patterns(if dice.hits(2) { dice.some(&PATTERNS, 2) } else { Vec::new() }),
        exclude: patterns(dice.some(&PATTERNS, 6)),
        requires: dice
            .some(&["alpha", "gamma", "zeta"], 3)
            .into_iter()
            .map(|skill| (skill.into(), dice.one(&["there", "missing"]).into()))
            .collect::<BTreeMap<_, _>>(),
        at: Site::default(),
    });
    let folders = folders.collect();
    let layout = dice.hits(2).then(|| SkillLayout {
        source: source.clone(),
        dirs: dice.some(&FOLDERS, 2).iter().map(|dir| home.join(dir)).collect(),
    });
    Case { home, repo, folders, records, layout }
}

fn question(case: &Case) -> Value {
    let agents = case.folders.iter().map(|folder| {
        let texts =
            |list: &[Pattern]| list.iter().map(|p| p.as_str().to_owned()).collect::<Vec<_>>();
        json!({
            "Dir": folder.dir, "From": folder.from, "Only": texts(&folder.only),
            "Exclude": texts(&folder.exclude), "Requires": folder.requires,
        })
    });
    json!({
        "Home": case.home, "Repo": case.repo, "Commands": ["there"], "Records": case.records,
        "Settings": {"Source": SOURCE, "Agents": agents.collect::<Vec<_>>()},
        "Layout": case.layout,
    })
}

/// The plan as Go's JSON has it.
fn plan_json(plan: &SkillPlan) -> Value {
    let agents = plan.agents.iter().map(|agent| {
        let (target, skills) = match &agent.skills {
            AgentSkills::Blocked(target) => (Some(target), Vec::new()),
            AgentSkills::Unreadable(error) => panic!("{error}"),
            AgentSkills::Decided(skills) => (None, skills.clone()),
        };
        let skills = skills.iter().map(|skill| {
            let (status, command) = match &skill.verdict {
                Verdict::Link => (0, ""),
                Verdict::Excluded => (1, ""),
                Verdict::CommandMissing(command) => (2, command.as_str()),
            };
            json!({
                "Name": skill.name, "Status": status, "Command": command, "Path": skill.path,
                "Source": skill.source,
            })
        });
        json!({
            "Name": agent.name, "Dir": agent.path, "Blocked": target.is_some(),
            "LinkTarget": target.map_or_else(|| json!(""), |target| json!(target)),
            "Skills": list(skills.collect()),
        })
    });
    let folder = plan.source.as_ref().map_or_else(|| json!(""), |source| json!(source));
    json!({"Agents": list(agents.collect()), "Folder": folder})
}

fn list(items: Vec<Value>) -> Value {
    if items.is_empty() { Value::Null } else { items.into() }
}

fn wants_json(wants: &[Want]) -> Value {
    let want = |want: &Want| {
        json!({
            "Target": want.target, "Path": want.path, "Source": want.source, "Backup": want.backup,
            "From": want.from,
            "Skills": want.skills.as_ref().map_or_else(|| json!(""), |skills| json!(skills)),
        })
    };
    list(wants.iter().map(want).collect())
}

fn json_list<T: serde::Serialize>(items: &[T]) -> Value {
    list(items.iter().map(|item| json!(item)).collect())
}

#[test]
fn every_skill_gets_the_verdict_go_gives() {
    let root = tempfile::tempdir().unwrap();
    let root = canonical(root.path()).unwrap();
    let cases: Vec<Case> =
        (0..CASES).map(|n| case(&root.join(n.to_string()), &mut Dice(n * 7919 + 1))).collect();
    let questions: Vec<Value> = cases.iter().map(question).collect();
    let answer = rig_oracle::ask(
        "./internal/skills",
        "TestOracleSkills",
        json!(questions).to_string().as_bytes(),
    );
    let answers: Vec<Value> = serde_json::from_slice(&answer).unwrap();
    assert_eq!(answers.len(), cases.len());

    let mut seen = BTreeSet::new();
    for (n, (case, go)) in cases.iter().zip(&answers).enumerate() {
        let context = format!("case {n}: {}", questions[n]);
        let records = || SkillRecords { records: case.records.clone(), ..SkillRecords::default() };
        let error = go["Error"].as_str().unwrap();
        let made = SkillPlan::new(&case.home, &Tree::on_disk(&case.repo), &case.folders, |name| {
            name == "there"
        });
        let plan = match made {
            // Go lists the source also for a profile without skills, for which nothing asks it.
            Ok(plan) if case.folders.is_empty() => plan,
            Ok(plan) => {
                assert_eq!(error, "", "{context}");
                assert_eq!(plan_json(&plan), go["Plan"], "{context}");
                assert_eq!(wants_json(&plan.wants(&case.home)), go["Wants"], "{context}");
                seen.insert("planned".to_owned());
                plan
            }
            Err(failure) => {
                let text = failure.to_string();
                let same = text == error
                    || text.split(": ").take(3).eq(error.split(": ").take(3))
                        && text.contains("is no folder of the repo");
                assert!(same, "{text}\nGo: {error}\n{context}");
                seen.insert(text.split(' ').rev().take(3).collect());
                SkillPlan::default()
            }
        };
        if !case.folders.is_empty() {
            let held = plan.hold(records(), &case.home);
            assert!(held.unreadable.is_empty(), "{:?}", held.unreadable);
            assert_eq!(json_list(&held.decided), go["Decided"], "{context}");
            assert_eq!(json_list(&held.held), go["Held"], "{context}");
            assert_eq!(json_list(&held.outside), go["Outside"], "{context}");
            seen.extend((!held.held.is_empty()).then(|| "held".into()));
        }
        let again = SkillPlan::of_records(records(), &case.home, &case.repo).unwrap();
        assert_eq!(plan_json(&again), go["HeldPlan"], "{context}");
        assert_eq!(wants_json(&again.wants(&case.home)), go["HeldWants"], "{context}");
        let mut state = State::default();
        state.skill_links.clone_from(&case.records);
        state.skills.clone_from(&case.layout);
        let made = skill_records(&state, &case.home);
        assert!(made.unreadable.is_empty(), "{:?}", made.unreadable);
        let made = made.records;
        let adopted = go["Made"].as_array().cloned().unwrap_or_default();
        assert_eq!(json_list(&made), list(adopted), "{context}");
        seen.extend((made.len() > case.records.len()).then(|| "adopted".into()));
        for agent in &plan.agents {
            match &agent.skills {
                AgentSkills::Unreadable(error) => panic!("{error}"),
                AgentSkills::Blocked(_) => drop(seen.insert("blocked".into())),
                AgentSkills::Decided(skills) => {
                    seen.extend(skills.iter().map(|skill| format!("{:?}", skill.verdict)));
                }
            }
        }
    }
    println!("compared {} home folders with Go: {seen:?}", cases.len());
    // Three verdicts, a blocked folder, four errors, and that something was planned, held and adopted.
    assert!(seen.len() >= 11, "the cases met only {seen:?}");
}

#[test]
fn skills_that_cannot_be_listed_are_an_error() {
    let root = tempfile::tempdir().unwrap();
    let mut dice = Dice(3);
    let mut case = case(root.path(), &mut dice);
    case.folders = vec![SkillFolder {
        dir: "~/.agents/skills".into(),
        from: "nothing/here".into(),
        only: Vec::new(),
        exclude: Vec::new(),
        requires: BTreeMap::new(),
        at: Site::default(),
    }];
    let plan = SkillPlan::new(&case.home, &Tree::on_disk(&case.repo), &case.folders, |_| true);
    let text = plan.unwrap_err().to_string();
    assert!(text.starts_with("skills: from: nothing/here is no folder of the repo"), "{text}");
}
