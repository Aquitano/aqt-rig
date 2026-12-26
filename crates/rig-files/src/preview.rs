//! What a dry run knows of the releases it did not make.

use std::collections::BTreeMap;
use std::fs;
use std::path::{Path, PathBuf};

use rig_native::is_missing;
use rig_native::links::{Found, LinkError, Seen, clean, in_home, is_link, on_the_way, reach};

use crate::decide::{Files, Place, ended, in_the_way};
use crate::outcome::{InTheWay, Outcome, State};
use crate::render::render;
use crate::target::TargetFile;

/// What each target would hold once a dry run had given back what is of another kind there. The
/// content may be secret, so it cannot be printed.
#[derive(Default)]
pub struct AfterRelease(BTreeMap<PathBuf, Restored>);

enum Restored {
    Nothing,
    Content(Vec<u8>),
    /// The file or folder at this path moves back.
    Moved(PathBuf),
}

impl AfterRelease {
    /// Notes that the link at `path` would go and `copy`, which it had replaced, would move back.
    pub fn link_goes(&mut self, path: &Path, copy: Option<PathBuf>) {
        self.0.insert(clean(path), copy.map_or(Restored::Nothing, Restored::Moved));
    }

    /// What would be at `path`, or `None` when nothing is released there.
    pub fn found(&self, path: &Path, home: &Path) -> Option<Result<Found, LinkError>> {
        self.0.get(&clean(path)).map(|restored| restored.found(home))
    }
}

impl Restored {
    fn found(&self, home: &Path) -> Result<Found, LinkError> {
        let copy = match self {
            Self::Nothing => return Ok(Found::Nothing),
            Self::Content(_) => return Ok(Found::RealFile),
            Self::Moved(copy) => copy,
        };
        let changed = || LinkError::WayChanged(copy.clone());
        if !in_home(copy, home)? {
            return Err(changed());
        }
        on_the_way(copy, home, home).map_err(|_| changed())?;
        match fs::symlink_metadata(copy) {
            Ok(info) if is_link(&info) => Err(changed()),
            Ok(info) if info.is_dir() => Ok(Found::RealFolder),
            Ok(_) => Ok(Found::RealFile),
            Err(error) if is_missing(&error) => Ok(Found::Nothing),
            Err(source) => Err(LinkError::Io { doing: "look at", path: copy.clone(), source }),
        }
    }
}

impl Files<'_> {
    /// What apply would do with a file, in a dry run that made none of the releases in `after`. A file
    /// that is itself given back is noted there.
    pub fn preview(&self, file: &TargetFile<'_>, after: &mut AfterRelease) -> Outcome {
        let path = file.path(self.home);
        if let Some(restored) = after.0.get(&path)
            && file.exposes(self.known).is_none()
        {
            return self.preview_after(file, path, restored);
        }
        let decided = self.decide(file);
        let outcome = decided.outcome;
        if !file.parts.is_empty() || outcome.error().is_some() {
            return outcome;
        }
        let folder = outcome.folder_back.as_ref().map(|back| Restored::Moved(back.from.clone()));
        let content = || {
            let content = decided.facts.and_then(|facts| facts.content);
            content.map_or(Restored::Nothing, Restored::Content)
        };
        if let Some(restored) = folder.or_else(|| outcome.changes.then(content)) {
            after.0.insert(path, restored);
        }
        outcome
    }

    fn preview_after(&self, file: &TargetFile<'_>, path: PathBuf, restored: &Restored) -> Outcome {
        if let Err(error) = reach(&path, self.home, self.home, self.repo) {
            let refused = Some(error.into());
            let way =
                InTheWay { found: Found::Nothing, waits: Vec::new(), refused, if_replaced: None };
            return in_the_way(file, path, way).outcome;
        }
        let found = match restored.found(self.home) {
            Ok(found) => found,
            Err(error) => return ended(file, path, State::Unreadable(error.into())).outcome,
        };
        if found == Found::RealFolder {
            let way = InTheWay { found, waits: Vec::new(), refused: None, if_replaced: None };
            return in_the_way(file, path, way).outcome;
        }
        let (at, content, freed) = match restored {
            Restored::Nothing => (path, None, None),
            Restored::Content(content) => (path, Some(content.clone()), None),
            Restored::Moved(copy) => (copy.clone(), None, Some(copy.clone())),
        };
        let seen = match Seen::at(&at) {
            Ok(seen) => seen,
            Err(error) => return ended(file, at, State::Unreadable(error.into())).outcome,
        };
        let mut outcome = self
            .decide_at(
                file,
                render(self.known, file),
                Place { path: at, found, seen, content, freed },
            )
            .outcome;
        outcome.path = file.path(self.home);
        outcome
    }
}
