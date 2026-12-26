use std::collections::BTreeMap;
use std::path::{Path, PathBuf};

use rig_native::doc;
use serde::Deserialize;
use serde_json::value::RawValue;

use crate::call::{CallKind, Os, Site};
use crate::check::{at, target_key, touches_own_folder};
use crate::config::Plan;
use crate::problem::Problems;
use crate::repo::expand_home;
use crate::text::{Pattern, clean, fold_case, inside, reason, suggest};
use crate::tree::{Tree, is_local};
use crate::yaml::{Node, Reader};

/// A folder in the home folder that gets skills of the repo, as an `m.skills` call declares it.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct SkillFolder {
    /// As written, under `~/`.
    pub dir: String,
    /// The folder of the repo the skills come from, as a clean slash path. Every call of a profile
    /// names the same one.
    pub from: String,
    pub only: Vec<Pattern>,
    pub exclude: Vec<Pattern>,
    /// The command each skill needs on the tool path before the folder gets it.
    pub requires: BTreeMap<String, String>,
    pub at: Site,
}

/// The skills folder an agent reads.
pub fn skill_folder_of(agent: &str) -> String {
    match agent {
        "codex" | "opencode" => "~/.agents/skills".into(),
        _ => format!("~/.{agent}/skills"),
    }
}

impl SkillFolder {
    pub fn path(&self, home: &Path) -> PathBuf {
        expand_home(Path::new(&self.dir), home)
    }

    /// Whether the folder gets a skill, named by its path from the source. A pattern matches the
    /// skill's name or that path, so `pstack/*` names every skill of the group pstack.
    pub fn gets(&self, skill: &str) -> bool {
        let named = |patterns: &[Pattern]| {
            patterns
                .iter()
                .any(|pattern| pattern.matches(last_name(skill)) || pattern.matches(skill))
        };
        (self.only.is_empty() || named(&self.only)) && !named(&self.exclude)
    }
}

pub(crate) fn last_name(path: &str) -> &str {
    path.rsplit('/').next().unwrap_or(path)
}

/// An `m.skills` call as the plan holds it.
#[derive(Clone, Debug, Deserialize)]
pub(crate) struct RawSkills {
    #[serde(default)]
    pub at: Site,
    #[serde(default)]
    pub dir: String,
    pub from: Option<String>,
    pub options: Option<Box<RawValue>>,
}

/// Reads the `m.skills` calls of a profile.
pub(crate) fn read_skills(
    tree: &Tree,
    calls: &[RawSkills],
    found: &mut Problems,
) -> Vec<SkillFolder> {
    let mut folders: Vec<SkillFolder> = Vec::new();
    for call in calls {
        let RawSkills { at: site, dir, .. } = call;
        let (file, line) = (clean(&site.file), site.line());
        let mut reader = Reader::new(&file, found);
        let mut own = reader.within(&format!("skills {dir}"));
        let cleaned = clean(dir);
        if !cleaned.starts_with("~/") || cleaned.contains("..") {
            own.add(line, "is not in the home folder; write it as ~/...");
        }
        let from = call.from.as_deref().map(clean);
        match &from {
            None => own.add(line, "names no folder of the repo to take the skills from"),
            Some(from) => {
                if let Some(problem) = source_problem(tree, from) {
                    reader
                        .within("skills")
                        .within("from")
                        .add(line, format_args!("{from} {problem}"));
                }
            }
        }
        let mut own = reader.within(&format!("skills {dir}"));
        let options = match &call.options {
            Some(options) => match doc::from_json(options.get().as_bytes()) {
                Ok(options) => Some(Node::from_plan(&options, line)),
                Err(error) => {
                    own.add(line, format_args!("cannot read its options: {}", error.message));
                    continue;
                }
            },
            None => None,
        };
        let fields = own.mapping(options.as_ref(), &["only", "exclude", "requires"]);
        let only = patterns(&mut own.within("only"), fields.get("only").copied());
        let exclude = patterns(&mut own.within("exclude"), fields.get("exclude").copied());
        let mut requires = BTreeMap::new();
        let mut reads = own.within("requires");
        for (skill, command) in reads.members(fields.get("requires").copied()) {
            if let Some(command) = reads.within(skill.name()).text(Some(command)) {
                requires.insert(skill.name().into(), command);
            }
        }
        let Some(from) = from else { continue };
        let folder =
            SkillFolder { dir: dir.clone(), from, only, exclude, requires, at: site.clone() };
        if let Some(first) = folders.first() {
            check_one_source(first, &folder, found);
        }
        folders.push(folder);
    }
    check_overlaps(&folders, found);
    folders
}

fn patterns(reader: &mut Reader<'_>, node: Option<&Node>) -> Vec<Pattern> {
    let mut patterns = Vec::new();
    for (text, line) in reader.items(node) {
        match Pattern::new(&text) {
            Ok(pattern) => patterns.push(pattern),
            Err(error) => reader.add(line, format_args!("{text} is not a glob pattern: {error}")),
        }
    }
    patterns
}

/// Why skills cannot come from a folder of the repo.
pub(crate) fn source_problem(tree: &Tree, from: &str) -> Option<&'static str> {
    if from == "." {
        Some("must be a folder inside the repo, not the repo root")
    } else if !is_local(from) || !tree.holds(from) {
        Some("is outside the repo")
    } else {
        None
    }
}

/// A machine records one source of skills, which the next apply cleans up.
fn check_one_source(first: &SkillFolder, folder: &SkillFolder, found: &mut Problems) {
    let SkillFolder { dir, from, .. } = folder;
    if *from == first.from {
        return;
    }
    let message = if folder.at == first.at {
        format!(
            "two agents() calls of this profile take skills from {} and {from}; give each the same skills: {{ from }}",
            first.from
        )
    } else {
        format!(
            "skills {dir} takes its skills from {from}, and skills {} of the m.skills call at {} from {}; every m.skills call of a profile takes them from one folder",
            first.dir,
            first.at.short(),
            first.from
        )
    };
    at(found, &folder.at, message);
}

/// Two folders that overlap would link and remove each other's skills. Case is ignored, so that the
/// answer does not depend on the machine that checks.
fn check_overlaps(folders: &[SkillFolder], found: &mut Problems) {
    for (i, a) in folders.iter().enumerate() {
        for b in &folders[i + 1..] {
            let (x, y) = (target_key(&a.dir, Some(Os::Mac)), target_key(&b.dir, Some(Os::Mac)));
            if x != y && !inside(&x, &y) && !inside(&y, &x) {
                continue;
            }
            let message = if a.at == b.at {
                format!(
                    "skills {} overlaps {}; when agents read one skills folder, set skills: false on all but one of them",
                    b.dir, a.dir
                )
            } else {
                format!(
                    "skills {} overlaps {} of the m.skills call at {}; give each its own folder",
                    b.dir,
                    a.dir,
                    a.at.short()
                )
            };
            at(found, &b.at, message);
        }
    }
}

/// Finds two skills whose links would have one name, as file systems that ignore case see it.
pub fn clashing_skills(skills: &[String]) -> Option<(&str, &str)> {
    let mut seen: BTreeMap<String, &str> = BTreeMap::new();
    skills.iter().find_map(|skill| {
        seen.insert(fold_case(last_name(skill)), skill).map(|first| (first, skill.as_str()))
    })
}

/// Reports a skills folder that the profile also links, that lies in a folder it links, or that
/// touches aqt-rig's own files.
pub(crate) fn check_folder(folder: &SkillFolder, plan: &Plan, found: &mut Problems) {
    let os = Some(plan.os);
    let key = target_key(&folder.dir, os);
    let linked = || {
        plan.calls.iter().find_map(|call| {
            let CallKind::Link(link) = &call.kind else { return None };
            let target = target_key(&link.target, os);
            if key == target {
                Some(format!("is also linked by profile {}; drop one of them", plan.profile))
            } else if inside(&key, &target) {
                Some(format!(
                    "is inside {}, which profile {} links into the repo at {}, so its skills would be linked in the repo",
                    link.target, plan.profile, call.at.short()
                ))
            } else {
                None
            }
        })
    };
    if let Some(problem) = touches_own_folder(&folder.dir, os).or_else(linked) {
        at(found, &folder.at, format!("skills {} {problem}", folder.dir));
    }
}

/// Reports a source inside the repo that is no folder, on which apply fails.
pub(crate) fn check_source(tree: &Tree, folder: &SkillFolder, found: &mut Problems) {
    let from = &folder.from;
    if source_problem(tree, from).is_some() || tree.is_folder(from) {
        return;
    }
    let problem = if tree.is_file(from) {
        "is a file, not a folder of skills".into()
    } else {
        match tree.close_to(from) {
            hint if hint.is_empty() => {
                format!("does not exist; to keep a folder without skills, add {from}/.gitkeep")
            }
            hint => format!("does not exist{hint}"),
        }
    };
    at(found, &folder.at, format!("skills: from: {from} {problem}"));
}

/// Reports two skills of one name, and a name in `only`, `exclude` or `requires` that is no skill.
/// `known` keeps the skills of each source, or that it could not be listed.
pub(crate) fn check_names(
    tree: &Tree,
    folder: &SkillFolder,
    known: &mut BTreeMap<String, Option<Vec<String>>>,
    found: &mut Problems,
) {
    let SkillFolder { from, at: site, .. } = folder;
    if source_problem(tree, from).is_some() || !tree.is_folder(from) {
        return;
    }
    let skills = known.entry(from.clone()).or_insert_with(|| {
        let skills: Vec<String> = match tree.skills(from) {
            Ok(skills) => skills.iter().map(ToString::to_string).collect(),
            Err(error) => {
                let message = format!("skills: from: {from} cannot be listed: {}", reason(&error));
                at(found, site, message);
                return None;
            }
        };
        if let Some((a, b)) = clashing_skills(&skills) {
            let name = last_name(b);
            at(
                found,
                site,
                format!("skills: {a} and {b} in {from} would both be linked as {name}; rename one"),
            );
        }
        Some(skills)
    });
    let Some(skills) = skills else { return };
    let names: Vec<&str> = skills.iter().map(|skill| last_name(skill)).collect();
    let mut unknown = |key: &str, skill: &str| {
        let hint = suggest(skill, names.iter().copied());
        at(found, site, format!("skills: {key}: {skill} is not a skill in {from}{hint}"));
    };
    for (key, patterns) in [("only", &folder.only), ("exclude", &folder.exclude)] {
        for skill in patterns.iter().filter(|pattern| !pattern.is_glob()).map(Pattern::as_str) {
            if !names.contains(&skill) && !skills.iter().any(|path| path == skill) {
                unknown(key, skill);
            }
        }
    }
    for skill in folder.requires.keys().filter(|skill| !names.contains(&skill.as_str())) {
        unknown("requires", skill);
    }
}
