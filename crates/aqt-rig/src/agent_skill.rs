//! The skill that teaches a coding agent aqt-rig, and its copies in folders of skills. A copy carries
//! a line that says aqt-rig wrote it, and a skill without that line is never touched.

use std::fs;
use std::io::{self};
use std::path::{Component, Path, PathBuf};

use include_dir::{Dir, include_dir};
use rig_config::{Release, expand_home, skill_folder_of};
use rig_native::atomic::{
    ChangeError, TEMPORARY, make_folder, private_draft, rename_new, write_private,
};
use rig_native::if_there;
use rig_native::links::{self, LinkError};
use serde::Serialize;

use crate::repo_files::change;

static SKILL: Dir<'_> = include_dir!("$CARGO_MANIFEST_DIR/../../skills/aqt-rig");

pub const NAME: &str = "aqt-rig";
/// The file an agent reads first. The others are what it points to.
pub const MAIN: &str = "SKILL.md";

const MARK: (&str, &str) =
    ("<!-- Written by aqt-rig ", "; aqt-rig skill install updates this file. -->");

/// What an install did at one folder.
#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize)]
#[serde(rename_all = "lowercase")]
pub enum Outcome {
    Installed,
    Updated,
    Unchanged,
    /// Something aqt-rig did not write is there, which stays.
    Foreign,
}

#[derive(Clone, Debug)]
pub struct Installed {
    /// The folder of the skill, as people name it.
    pub shown: String,
    pub outcome: Outcome,
    /// The version of the copy that was there.
    pub previous: Option<String>,
    pub version: String,
}

#[derive(Debug, thiserror::Error)]
pub enum SkillError {
    #[error("{0} leads out of the home folder through a link")]
    LeavesHome(String),
    #[error("{folder} is a link to {}, so aqt-rig writes no skill there", to.display())]
    Linked { folder: String, to: PathBuf },
    #[error("the skills folder {0} is outside the repository")]
    Outside(String),
    #[error("the skills folder {folder}: {source}")]
    OnTheWay { folder: String, source: LinkError },
    #[error(transparent)]
    Link(#[from] LinkError),
    #[error("{doing} {}: {source}", path.display())]
    File { doing: &'static str, path: PathBuf, source: io::Error },
    #[error("update {}: {} is in the way, not a file, so the skill stays as it was", folder.display(), path.display())]
    InTheWay { folder: PathBuf, path: PathBuf },
    #[error("update {}: {source}", folder.display())]
    Update { folder: PathBuf, source: ChangeError },
}

impl SkillError {
    fn at(doing: &'static str, path: &Path) -> impl FnOnce(io::Error) -> Self {
        move |source| Self::File { doing, path: path.into(), source }
    }
}

/// The files of the skill as this program ships it, [`MAIN`] first.
pub fn files() -> Vec<(&'static str, &'static [u8])> {
    let named = SKILL.files().filter_map(|file| Some((file.path().to_str()?, file.contents())));
    let mut files: Vec<_> = named.filter(|(name, _)| name.ends_with(".md")).collect();
    files.sort_by_key(|(name, _)| (*name != MAIN, *name));
    files
}

/// The version that a copy carries.
pub fn version_tag(release: Option<&Release>) -> String {
    release.map_or_else(|| "dev".into(), ToString::to_string)
}

/// The folders of skills in the home folder that a global install writes into. Codex and OpenCode
/// share one.
pub fn global_folders() -> [String; 2] {
    ["claude", "codex"].map(skill_folder_of)
}

/// Installs the skill into each of [`global_folders`], up to the first that fails. `done` gets those
/// that worked.
pub fn install_global(
    home: &Path,
    release: Option<&Release>,
    done: &mut Vec<Installed>,
) -> Result<(), SkillError> {
    for folder in global_folders() {
        let path = expand_home(Path::new(&folder), home);
        let above = links::canonical(path.parent().unwrap_or(&path))?;
        if !links::within(&above, &links::canonical(home)?) {
            return Err(SkillError::LeavesHome(folder));
        }
        if let Some(to) = links::target(&path)? {
            return Err(SkillError::Linked { folder, to });
        }
        let shown = links::display(&path.join(NAME), home);
        done.push(install(&path, shown, release)?);
    }
    Ok(())
}

/// Installs the skill into the folder of shared skills of a repo.
pub fn install_local(
    repo: &Path,
    folder: &str,
    release: Option<&Release>,
) -> Result<Installed, SkillError> {
    let inside = links::clean(Path::new(folder));
    let is_inside =
        inside.components().all(|part| matches!(part, Component::Normal(_) | Component::CurDir));
    if !is_inside {
        return Err(SkillError::Outside(folder.into()));
    }
    let path = links::clean(&repo.join(&inside));
    links::on_the_way(&path.join(NAME), repo, repo)
        .map_err(|source| SkillError::OnTheWay { folder: folder.into(), source })?;
    let shown = links::clean(&inside.join(NAME)).to_string_lossy().replace('\\', "/");
    install(&path, shown, release)
}

/// What is at the folder of the skill.
enum Found {
    Nothing,
    /// A copy of aqt-rig's, with what each file holds that this program ships.
    Copy {
        version: String,
        files: Vec<Option<Vec<u8>>>,
    },
    Foreign,
}

fn install(
    parent: &Path,
    shown: String,
    release: Option<&Release>,
) -> Result<Installed, SkillError> {
    let version = version_tag(release);
    let folder = parent.join(NAME);
    let marked = |(name, data): (&'static str, &'static [u8])| match name {
        MAIN => (name, with_mark(&String::from_utf8_lossy(data), &version).into_bytes()),
        _ => (name, data.to_vec()),
    };
    let wanted: Vec<_> = files().into_iter().map(marked).collect();
    let (outcome, previous) = match look(&folder, &wanted)? {
        Found::Nothing => {
            make_folder(parent).map_err(SkillError::at("create", parent))?;
            create(parent, &folder, &wanted)?;
            (Outcome::Installed, None)
        }
        Found::Foreign => (Outcome::Foreign, None),
        Found::Copy { version, files } => {
            let is_same =
                |((_, wanted), found): (&(_, Vec<u8>), &Option<_>)| found.as_ref() == Some(wanted);
            let outcome = if wanted.iter().zip(&files).all(is_same) {
                Outcome::Unchanged
            } else {
                update(&folder, &wanted, &files)?;
                Outcome::Updated
            };
            (outcome, Some(version))
        }
    };
    Ok(Installed { shown, outcome, previous, version })
}

/// Follows no link: a folder or a file that is one belongs to someone else.
fn look(folder: &Path, wanted: &[(&str, Vec<u8>)]) -> Result<Found, SkillError> {
    match if_there(folder.symlink_metadata()).map_err(SkillError::at("look at", folder))? {
        None => return Ok(Found::Nothing),
        Some(found) if !found.is_dir() => return Ok(Found::Foreign),
        Some(_) => {}
    }
    let main = read_file(&folder.join(MAIN))?.unwrap_or_default();
    let Some(version) = version_of(&String::from_utf8_lossy(&main)) else {
        return Ok(Found::Foreign);
    };
    let files = wanted.iter().map(|(name, _)| read_file(&folder.join(name)));
    Ok(Found::Copy { version, files: files.collect::<Result<_, _>>()? })
}

/// The content of a file, or `None` when there is none, or something else.
fn read_file(path: &Path) -> Result<Option<Vec<u8>>, SkillError> {
    match if_there(path.symlink_metadata()).map_err(SkillError::at("look at", path))? {
        Some(found) if found.is_file() => {
            fs::read(path).map(Some).map_err(SkillError::at("read", path))
        }
        Some(_) | None => Ok(None),
    }
}

/// Makes a folder with every file in one step, since one with only some of them would count as someone
/// else's.
fn create(parent: &Path, folder: &Path, wanted: &[(&str, Vec<u8>)]) -> Result<(), SkillError> {
    let create = || {
        let draft = private_draft(TEMPORARY, parent)?;
        let whole = draft.path().join(NAME);
        make_folder(&whole)?;
        wanted.iter().try_for_each(|(name, data)| write_private(&whole.join(name), data))?;
        rename_new(&whole, folder)
    };
    create().map_err(SkillError::at("create", folder))
}

/// Writes [`MAIN`] last, so an update that fails partway leaves the old skill in charge.
fn update(
    folder: &Path,
    wanted: &[(&str, Vec<u8>)],
    found: &[Option<Vec<u8>>],
) -> Result<(), SkillError> {
    for (name, _) in wanted {
        let path = folder.join(name);
        if path.symlink_metadata().is_ok_and(|found| !found.is_file()) {
            return Err(SkillError::InTheWay { folder: folder.into(), path });
        }
    }
    for ((name, data), found) in wanted.iter().zip(found).rev() {
        change(&folder.join(name), found.as_deref(), data)
            .map_err(|source| SkillError::Update { folder: folder.into(), source })?;
    }
    Ok(())
}

/// Puts the line that marks a copy behind the front matter, which has to come first.
fn with_mark(text: &str, version: &str) -> String {
    let text = text.replace("\r\n", "\n");
    let mark = format!("{}{version}{}\n\n", MARK.0, MARK.1);
    match front_matter(&text) {
        Some((front, body)) => format!("{front}\n{mark}{}", body.trim_start_matches('\n')),
        None => mark + &text,
    }
}

/// The version in the line that marks a copy, or `None` for a skill that aqt-rig did not write.
fn version_of(text: &str) -> Option<String> {
    let text = text.replace("\r\n", "\n");
    let body = front_matter(&text).map_or(text.as_str(), |(_, body)| body);
    let line = body.trim_start_matches('\n').lines().next()?;
    let version = line.strip_prefix(MARK.0)?.strip_suffix(MARK.1)?;
    (!version.is_empty()).then(|| version.into())
}

/// Splits a text behind its front matter.
fn front_matter(text: &str) -> Option<(&str, &str)> {
    const END: &str = "\n---\n";
    let start = "---\n".len();
    let end = text.strip_prefix("---\n")?.find(END)?;
    text.split_at_checked(start + end + END.len())
}
