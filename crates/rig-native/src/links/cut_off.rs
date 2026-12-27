//! What a run that was killed between two steps of a change to a link left beside it.

use std::collections::BTreeMap;
use std::ffi::{OsStr, OsString};
use std::fs;
use std::io::ErrorKind;
use std::path::{Path, PathBuf};
use std::time::{SystemTime, UNIX_EPOCH};

use super::paths::{look_at, parent, remove_link};
use super::{
    Input, LinkError, canonical, clean, is_dead, is_link, located, moved_skill, reach, same_path,
    target, within,
};
use crate::atomic::{KEPT, free_path, make_folder, rename_new, with_suffix};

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
    // The owner may have a name much like it, but none with the nanoseconds of this century.
    let is_number = named.len() == 19 && named.bytes().all(|byte| byte.is_ascii_digit());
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
    /// Whether `input` asks for a link at the path or has one on record there.
    pub fn is_named_by(&self, input: &Input<'_>) -> bool {
        let recorded = input.recorded.iter().map(|record| &record.path);
        let mut paths = input.want.iter().map(|want| &want.path).chain(recorded);
        paths.any(|path| clean(path) == self.path)
    }

    /// Whether a plan replaces or removes a link to `target` at the path without a question.
    fn is_replaceable(&self, input: &Input<'_>, target: &Path) -> Result<bool, LinkError> {
        let Self { at, path, .. } = self;
        for record in input.recorded.iter().filter(|record| clean(&record.path) == *path) {
            if same_path(target, &located(&record.source)?) {
                return Ok(true);
            }
        }
        if !within(target, &canonical(input.repo)?) {
            return Ok(false);
        }
        if input.skills {
            let mut wants = input.want.iter().filter(|want| clean(&want.path) == *path);
            return Ok(wants.any(|want| moved_skill(want, target)));
        }
        let folder = parent(path);
        let is_cleaned = is_dead(at) && input.clean.iter().any(|one| clean(one) == folder);
        Ok(is_cleaned || self.is_named_by(input))
    }

    /// Removes a link that a plan replaces without a question, and makes again where one is wanted.
    /// Anything else is the owner's and goes back to its path, or where a yes would have moved it when
    /// something is there by now: then this says where.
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
                Some(target) => self.is_replaceable(input, &target)?,
                None => false,
            },
        };
        if is_ours {
            return remove_link(at).map(|()| None).map_err(LinkError::io("remove", at));
        }
        match rename_new(at, path) {
            Ok(()) => Ok(None),
            Err(error) if error.kind() == ErrorKind::AlreadyExists => {
                let folder = parent(path);
                let kept = match path.file_name() {
                    // An agent would load it from its own folder.
                    Some(name) if input.skills => with_suffix(&folder, KEPT).join(name),
                    Some(_) | None => with_suffix(path, KEPT),
                };
                make_folder(&parent(&kept))
                    .map_err(LinkError::io("create the folder of", &kept))?;
                free_path(&kept, |to| rename_new(at, to))
                    .map(Some)
                    .map_err(LinkError::io("move aside", at))
            }
            Err(error) => Err(LinkError::io("move back", at)(error)),
        }
    }
}

#[cfg(test)]
mod tests {
    #![allow(clippy::unwrap_used)]

    use super::*;

    #[test]
    fn only_a_name_that_a_run_gave_is_a_leftover() {
        let given = beside(Path::new("/home/.linkrc"), Part::Old);
        assert_eq!(read_name(given.file_name().unwrap()), Some((Part::Old, ".linkrc")));
        for name in [
            ".draft.aqt-rig-old-123",
            ".draft.aqt-rig-old-",
            ".draft.aqt-rig-old-1798390091671015118.txt",
            "draft.aqt-rig-old-1798390091671015118",
            ".draft.aqt-rig-older-1798390091671015118",
            "..aqt-rig-old-1798390091671015118",
        ] {
            assert_eq!(read_name(OsStr::new(name)), None, "{name}");
        }
    }
}
