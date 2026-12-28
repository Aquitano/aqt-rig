use std::ffi::OsString;
use std::fs;
use std::io;
use std::path::{Path, PathBuf};

use rig_config::{SkillFolder, Tree, clashing_skills};
use rig_native::atomic::{KEPT, with_suffix};
use rig_native::links::{self, LinkError, Want, canonical, display, same_path, within};
use rig_native::records::LinkRecord;
use rig_native::{is_missing, unless_missing};
use rig_sync::{RepoPath, SKILL_FILE};

use crate::state::State;

/// Which skill goes into which agent's folder. Making it changes nothing.
#[derive(Debug, Default)]
pub struct SkillPlan {
    pub agents: Vec<AgentFolder>,
    /// The canonical folder of shared skills. A link aqt-rig did not record is replaced when it
    /// leads into it under its own name. The plan of a run that holds back has none.
    pub source: Option<PathBuf>,
}

/// A skills folder that an agent reads.
#[derive(Debug)]
pub struct AgentFolder {
    /// The folder as people read it.
    pub name: String,
    pub path: PathBuf,
    pub skills: AgentSkills,
}

#[derive(Debug)]
pub enum AgentSkills {
    /// The folder is itself a link to this path, so nothing is linked in it.
    Blocked(PathBuf),
    /// The folder could not be looked at, so nothing in it changes.
    Unreadable(LinkError),
    Decided(Vec<Skill>),
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Skill {
    pub name: String,
    /// Where its link goes.
    pub path: PathBuf,
    /// The skill's folder, from the root of the repo.
    pub source: PathBuf,
    pub verdict: Verdict,
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub enum Verdict {
    Link,
    /// `only` or `exclude` of the folder leaves it out.
    Excluded,
    /// The command it requires is not on the tool path.
    CommandMissing(String),
}

#[derive(Debug, thiserror::Error)]
pub enum SkillPlanError {
    #[error("skills: from: {from} is no folder of the repo: {error}")]
    Source { from: String, error: io::Error },
    #[error("skills: {first} and {second} in {from} would both be linked as {name}; rename one")]
    SameName { first: String, second: String, from: String, name: String },
    #[error(
        "skills: {first} and {second} link into the same folder {} through a link; give each its own folder",
        folder.display()
    )]
    SameFolder { first: String, second: String, folder: PathBuf },
    #[error("skills: {0} leads out of the home folder through a link")]
    OutsideHome(String),
    #[error("skills: {0}")]
    Unreadable(#[from] LinkError),
}

/// The skill links apply made, as far as they could be told.
#[derive(Debug, Default)]
pub struct SkillRecords {
    pub records: Vec<LinkRecord>,
    /// The folders whose links the layout of a release before 0.8 still stands for.
    pub unreadable: Vec<UnreadableFolder>,
}

#[derive(Debug)]
pub struct UnreadableFolder {
    pub path: PathBuf,
    pub error: LinkError,
}

/// What stands where an agent reads its skills. An error stays with its folder, so it stops no other.
enum Folder {
    /// A folder, or nothing yet.
    Usable,
    Link(PathBuf),
    OutsideHome,
    Unreadable(LinkError),
}

impl Folder {
    fn at(path: &Path, home: &Path) -> Self {
        let look = || {
            if !is_inside_home(home, path)? {
                return Ok(Self::OutsideHome);
            }
            Ok(links::target(path)?.map_or(Self::Usable, Self::Link))
        };
        look().unwrap_or_else(Self::Unreadable)
    }
}

/// Whether links may change in a folder of skills: it is one itself, and in the home folder with every link
/// on the way followed.
pub fn is_usable(folder: &Path, home: &Path) -> bool {
    matches!(Folder::at(folder, home), Folder::Usable)
}

/// The recorded links that a plan decides, and those that stay as they are.
#[derive(Debug, Default)]
pub struct Held {
    pub decided: Vec<LinkRecord>,
    /// Links in a folder that is a link now, or that leads out of the home folder.
    pub held: Vec<LinkRecord>,
    /// The folders that lead out of the home folder, for the owner to look at.
    pub outside: Vec<PathBuf>,
    /// The folders that could not be looked at and that the plan does not name. Their links are held.
    pub unreadable: Vec<UnreadableFolder>,
}

impl SkillPlan {
    /// Decides for each folder and each skill of the repo whether it is linked. `folders` are those
    /// of one profile, which take their skills from one place, and `has_command` looks a program up
    /// on the tool path. `tree` can be a commit that is not checked out.
    pub fn new(
        home: &Path,
        tree: &Tree,
        folders: &[SkillFolder],
        has_command: impl Fn(&str) -> bool,
    ) -> Result<Self, SkillPlanError> {
        let Some(SkillFolder { from, .. }) = folders.first() else { return Ok(Self::default()) };
        let skills = tree
            .skills(from)
            .map_err(|error| SkillPlanError::Source { from: from.clone(), error })?;
        let names: Vec<String> = skills.iter().map(ToString::to_string).collect();
        if let Some((first, second)) = clashing_skills(&names) {
            let name = second.rsplit('/').next().unwrap_or(second).into();
            let (first, second) = (first.into(), second.into());
            return Err(SkillPlanError::SameName { first, second, from: from.clone(), name });
        }
        check_apart(home, folders)?;
        let agents = folders.iter().map(|folder| {
            let path = folder.path(home);
            let skills = match Folder::at(&path, home) {
                Folder::Usable => AgentSkills::Decided(
                    skills.iter().map(|skill| decide(folder, &path, skill, &has_command)).collect(),
                ),
                Folder::Link(target) => AgentSkills::Blocked(target),
                Folder::OutsideHome => {
                    return Err(SkillPlanError::OutsideHome(folder.dir.clone()));
                }
                Folder::Unreadable(error) => AgentSkills::Unreadable(error),
            };
            Ok(AgentFolder { name: folder.dir.clone(), path, skills })
        });
        Ok(Self {
            agents: agents.collect::<Result<_, _>>()?,
            source: Some(canonical(&tree.root().join(from))?),
        })
    }

    /// The plan of a run that holds back: the links the last apply recorded, where their source is
    /// still a skill in `repo`. Such a run makes them again and removes none.
    pub fn of_records(made: SkillRecords, home: &Path, repo: &Path) -> Result<Self, LinkError> {
        let repo = canonical(repo)?;
        let agent = |path: &Path, skills| {
            let name = display(path, home);
            AgentFolder { name, path: path.into(), skills }
        };
        let unreadable = made.unreadable.into_iter();
        let mut agents: Vec<_> = unreadable
            .map(|folder| agent(&folder.path, AgentSkills::Unreadable(folder.error)))
            .collect();
        for LinkRecord { path, source, .. } in &made.records {
            let (Some(folder), Some(name)) = (path.parent(), path.file_name()) else { continue };
            let is_skill = within(source, &repo) && source.join(SKILL_FILE).is_file();
            if !is_skill {
                continue;
            }
            let at = match agents.iter().position(|agent| same_path(&agent.path, folder)) {
                Some(at) => at,
                None => {
                    let skills = match Folder::at(folder, home) {
                        Folder::Usable => AgentSkills::Decided(Vec::new()),
                        Folder::Link(target) => AgentSkills::Blocked(target),
                        Folder::OutsideHome => continue,
                        Folder::Unreadable(error) => AgentSkills::Unreadable(error),
                    };
                    agents.push(agent(folder, skills));
                    agents.len() - 1
                }
            };
            if let Some(AgentSkills::Decided(skills)) = agents.get_mut(at).map(|a| &mut a.skills) {
                skills.push(Skill {
                    name: name.to_string_lossy().into_owned(),
                    path: path.clone(),
                    source: source.components().skip(repo.components().count()).collect(),
                    verdict: Verdict::Link,
                });
            }
        }
        Ok(Self { agents, source: None })
    }

    /// The links to ask `rig_native::links` for.
    pub fn wants(&self, home: &Path) -> Vec<Want> {
        let mut wants = Vec::new();
        for agent in &self.agents {
            let AgentSkills::Decided(skills) = &agent.skills else { continue };
            let backups = with_suffix(&agent.path, KEPT);
            for skill in skills.iter().filter(|skill| skill.verdict == Verdict::Link) {
                wants.push(Want {
                    target: display(&skill.path, home),
                    path: skill.path.clone(),
                    source: skill.source.clone(),
                    backup: skill.path.file_name().map(|name| backups.join(name)),
                    from: Some(agent.path.clone()),
                    skills: self.source.clone(),
                });
            }
        }
        wants
    }

    /// Splits the recorded links. One in a folder that became a link stays until that is a folder
    /// again, and one in a folder that cannot be looked at until it can. One in a folder that leads out of the home folder stays while the link or the copy of
    /// what it replaced is there, so an owner who removes both by hand is asked no more.
    pub fn hold(&self, made: SkillRecords, home: &Path) -> Held {
        let mut out = Held { unreadable: made.unreadable, ..Held::default() };
        for record in made.records {
            let folder = links::clean(record.path.parent().unwrap_or(&record.path));
            match Folder::at(&folder, home) {
                Folder::Usable | Folder::Link(_) if !self.blocks(&folder) => {
                    out.decided.push(record);
                }
                Folder::Usable | Folder::Link(_) => out.held.push(record),
                Folder::OutsideHome => {
                    if !is_left(&record) {
                        continue;
                    }
                    if !out.outside.contains(&folder) {
                        out.outside.push(folder);
                    }
                    out.held.push(record);
                }
                Folder::Unreadable(error) => {
                    if out.unreadable.iter().all(|other| !same_path(&other.path, &folder)) {
                        out.unreadable.push(UnreadableFolder { path: folder, error });
                    }
                    out.held.push(record);
                }
            }
        }
        out.unreadable.retain(|folder| !self.blocks(&folder.path));
        out
    }

    fn blocks(&self, folder: &Path) -> bool {
        self.agents.iter().any(|agent| match agent.skills {
            AgentSkills::Blocked(_) | AgentSkills::Unreadable(_) => same_path(&agent.path, folder),
            AgentSkills::Decided(_) => false,
        })
    }
}

/// The skill links apply made. While the state still has the layout of a release before 0.8, which
/// recorded no single link, that includes each link in its folders that leads to the skill of its own
/// name.
pub fn skill_records(state: &State, home: &Path) -> SkillRecords {
    let mut made = SkillRecords { records: state.skill_links.clone(), unreadable: Vec::new() };
    let Some(layout) = state.skills.as_ref().filter(|layout| !layout.source.as_os_str().is_empty())
    else {
        return made;
    };
    let mut unreadable =
        |path: &Path, error| made.unreadable.push(UnreadableFolder { path: path.into(), error });
    let source = match canonical(&layout.source) {
        Ok(source) => source,
        Err(error) => {
            unreadable(&layout.source, error);
            return made;
        }
    };
    for folder in &layout.dirs {
        let links = match Folder::at(folder, home) {
            Folder::Usable => skill_links_in(folder, &source),
            Folder::Link(_) | Folder::OutsideHome => continue,
            Folder::Unreadable(error) => Err(error),
        };
        match links {
            Ok(links) => {
                for link in links {
                    if !made.records.iter().any(|record| same_path(&record.path, &link.path)) {
                        made.records.push(link);
                    }
                }
            }
            Err(error) => unreadable(folder, error),
        }
    }
    made
}

/// The links in `folder` that lead to the skill of their own name in `source`.
fn skill_links_in(folder: &Path, source: &Path) -> Result<Vec<LinkRecord>, LinkError> {
    let mut found = Vec::new();
    for name in names(folder)? {
        let link =
            LinkRecord { path: folder.join(&name), source: source.join(&name), moved_to: None };
        if links::target(&link.path)?.is_some_and(|target| same_path(&target, &link.source)) {
            found.push(link);
        }
    }
    Ok(found)
}

fn names(folder: &Path) -> Result<Vec<OsString>, LinkError> {
    let failed = |source| LinkError::Io { doing: "list", path: folder.into(), source };
    let entries = unless_missing(fs::read_dir(folder)).map_err(failed)?;
    let Some(entries) = entries else { return Ok(Vec::new()) };
    let mut names: Vec<_> =
        entries.map(|entry| Ok(entry?.file_name())).collect::<io::Result<_>>().map_err(failed)?;
    names.sort();
    Ok(names)
}

fn decide(
    folder: &SkillFolder,
    path: &Path,
    skill: &RepoPath,
    has_command: impl Fn(&str) -> bool,
) -> Skill {
    let name = RepoPath::new(skill.name());
    let missing = folder.requires.get(&name.to_string()).filter(|command| !has_command(command));
    let verdict = match missing {
        _ if !folder.gets(&skill.to_string()) => Verdict::Excluded,
        Some(command) => Verdict::CommandMissing(command.clone()),
        None => Verdict::Link,
    };
    Skill {
        name: name.to_string(),
        path: name.local(path),
        source: skill.local(&links::clean(Path::new(&folder.from))),
        verdict,
    }
}

/// Refuses two folders that are one, or one inside the other, once links are followed, which the
/// check of the config cannot see. One whose real path cannot be told gets no link, so it is no
/// other's folder.
fn check_apart(home: &Path, folders: &[SkillFolder]) -> Result<(), SkillPlanError> {
    let real =
        folders.iter().filter_map(|folder| Some((folder, canonical(&folder.path(home)).ok()?)));
    let real: Vec<_> = real.collect();
    let mut rest = real.iter();
    while let Some((a, x)) = rest.next() {
        if let Some((b, _)) = rest.clone().find(|(_, y)| holds(x, y) || holds(y, x)) {
            let (first, second) = (a.dir.clone(), b.dir.clone());
            return Err(SkillPlanError::SameFolder { first, second, folder: x.clone() });
        }
    }
    Ok(())
}

/// Compares names as [`same_path`] does, so without case where file systems ignore it.
fn holds(folder: &Path, path: &Path) -> bool {
    path.ancestors().any(|above| same_path(above, folder))
}

/// Whether what holds `folder` is in the home folder with every link followed. `folder` itself may be
/// a link, which blocks it.
fn is_inside_home(home: &Path, folder: &Path) -> Result<bool, LinkError> {
    let above = folder.parent().unwrap_or(folder);
    Ok(within(&canonical(above)?, &canonical(home)?))
}

/// Whether the link of a record or what it replaced is still there. What cannot be read counts as
/// there.
fn is_left(record: &LinkRecord) -> bool {
    links::still_made(&record.path, record).unwrap_or(true)
        || record.moved_to.as_ref().is_some_and(
            |copy| !matches!(fs::symlink_metadata(copy), Err(error) if is_missing(&error)),
        )
}
