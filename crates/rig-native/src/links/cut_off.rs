//! What a run that was killed between two steps of a change to a link left beside it.

use std::collections::BTreeMap;
use std::ffi::{OsStr, OsString};
use std::fs;
use std::io::ErrorKind;
use std::path::{Path, PathBuf};
use std::time::{SystemTime, UNIX_EPOCH};

use super::paths::{look_at, parent, remove_link};
use super::{
    Input, LinkError, canonical, clean, is_link, located, reach, same_path, target, within,
};
use crate::atomic::{KEPT, free_path, rename_new, with_suffix};

/// What stands beside a link while it changes.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(super) enum Part {
    /// The link that is about to go to the path.
    New,
    /// What was at the path. It may be the owner's: a run looks at it only once it is here.
    Old,
}

/// Stands between the name of the link and the part. Releases before 0.12 wrote it too.
const OF_LINK: &str = ".aqt-rig-";

impl Part {
    fn name(self) -> &'static str {
        match self {
            Self::New => "new",
            Self::Old => "old",
        }
    }
}

/// A hidden name of its own in the folder of `path`.
pub(super) fn beside(path: &Path, part: Part) -> PathBuf {
    let now = SystemTime::now().duration_since(UNIX_EPOCH).map_or(0, |time| time.as_nanos());
    let mut name = OsString::from(".");
    name.push(path.file_name().unwrap_or_default());
    name.push(format!("{OF_LINK}{}-{now}", part.name()));
    path.with_file_name(name)
}

/// The part, and the name of the link it belongs to.
fn read_name(name: &OsStr) -> Option<(Part, &str)> {
    let (link, rest) = name.to_str()?.strip_prefix('.')?.rsplit_once(OF_LINK)?;
    let (part, named) = rest.split_once('-')?;
    let part = [Part::New, Part::Old].into_iter().find(|one| one.name() == part)?;
    let is_number = !named.is_empty() && named.bytes().all(|byte| byte.is_ascii_digit());
    (is_number && !link.is_empty()).then_some((part, link))
}

/// Something a run that was killed left beside the link at `path`.
#[derive(Debug)]
pub struct Leftover {
    pub at: PathBuf,
    pub path: PathBuf,
    part: Part,
    /// Links on the way are refused from here on: see [`reach`].
    from: PathBuf,
}

/// Finds what runs that were killed left in every folder that a plan for `input` looks into. No run may
/// be under way.
pub fn leftovers(input: &Input<'_>) -> Vec<Leftover> {
    let mut folders = BTreeMap::new();
    for want in input.want {
        let from = want.from.as_deref().unwrap_or(input.home);
        folders.entry(parent(&clean(&want.path))).or_insert_with(|| from.to_path_buf());
    }
    for record in input.recorded {
        let folder = parent(&clean(&record.path));
        let from = if input.skills { parent(&folder) } else { input.home.into() };
        folders.entry(folder).or_insert(from);
    }
    for folder in input.clean {
        folders.entry(clean(folder)).or_insert_with(|| input.home.into());
    }
    let mut found = Vec::new();
    for (folder, from) in folders {
        // Links can be made in a folder that cannot be listed, so it is no reason to complain.
        for entry in fs::read_dir(&folder).into_iter().flatten().flatten() {
            let name = entry.file_name();
            if let Some((part, link)) = read_name(&name) {
                let (at, path) = (folder.join(&name), folder.join(link));
                found.push(Leftover { at, path, part, from: from.clone() });
            }
        }
    }
    found
}

impl Leftover {
    /// Removes a link of aqt-rig's, which the plan makes again where one is wanted. Anything else is the
    /// owner's and goes back to its path, or stays beside what is there by now: then this says where.
    pub fn settle(&self, input: &Input<'_>) -> Result<Option<PathBuf>, LinkError> {
        let Self { at, path, part, from, .. } = self;
        match reach(path, from, input.home, input.repo) {
            // Behind a link it is of someone else.
            Err(LinkError::InRepo | LinkError::OnTheWay(_)) => return Ok(None),
            reached => reached?,
        }
        let Some(info) = look_at(at)? else { return Ok(None) };
        let is_ours = match part {
            // A junction starts as an empty folder.
            Part::New if !is_link(&info) && !(cfg!(windows) && info.is_dir()) => return Ok(None),
            Part::New => true,
            Part::Old => match target(at)? {
                Some(target) => {
                    within(&target, &canonical(input.repo)?) || is_recorded(input, path, &target)?
                }
                None => false,
            },
        };
        if is_ours {
            return remove_link(at).map(|()| None).map_err(LinkError::io("remove", at));
        }
        match rename_new(at, path) {
            Ok(()) => Ok(None),
            Err(error) if error.kind() == ErrorKind::AlreadyExists => {
                free_path(&with_suffix(path, KEPT), |to| rename_new(at, to))
                    .map(Some)
                    .map_err(LinkError::io("move aside", at))
            }
            Err(error) => Err(LinkError::io("move back", at)(error)),
        }
    }
}

/// Whether aqt-rig recorded that the link at `path` leads to `target`.
fn is_recorded(input: &Input<'_>, path: &Path, target: &Path) -> Result<bool, LinkError> {
    for record in input.recorded.iter().filter(|record| clean(&record.path) == path) {
        if same_path(target, &located(&record.source)?) {
            return Ok(true);
        }
    }
    Ok(false)
}
