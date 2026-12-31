//! What an app left where a link was. Many apps save by renaming a new file over the old one, and
//! that replaces the link, so the repo never sees the change.

use std::collections::BTreeMap;
use std::fs;
use std::path::Path;

use rig_config::{CallKind, Plan, expand_home};
use rig_native::hex;
use rig_native::links::{canonical, clean, is_link, reach, same_place, still_made};
use rig_native::records::LinkRecord;
use rig_sync::{RepoPath, Scope};
use sha2::{Digest, Sha256};

use crate::state::State;

/// Something real where aqt-rig made a link, compared with what the link led to.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Replaced {
    /// The repo holds the same.
    Same,
    /// The repo's file is still what the link last showed, so only this one has a change.
    Newer,
    /// The repo's file changed too, or nothing tells that it did not.
    Diverged,
    /// One of the two is a folder, or anything else that is no file.
    NoFile,
}

pub struct ReplacedLink<'a> {
    pub record: &'a LinkRecord,
    /// The file of the repo the link led to.
    pub source: RepoPath,
    pub how: Replaced,
}

impl ReplacedLink<'_> {
    /// Whether sync may take the file here into the repo: the profile declares this very link with
    /// `sync: true`, aqt-rig may put a link there, and sync would commit the file.
    pub fn is_shared(&self, plan: &Plan, scope: &Scope, home: &Path, repo: &Path) -> bool {
        let path = clean(&self.record.path);
        let source = clean(&self.source.local(repo));
        let is_declared = plan.calls.iter().any(|call| match &call.kind {
            CallKind::Link(link) => {
                link.sync
                    && clean(&repo.join(&link.source)) == source
                    && clean(&expand_home(Path::new(&link.target), home)) == path
            }
            CallKind::File(_) | CallKind::Step(_) | CallKind::Clean(_) => false,
        });
        is_declared && scope.owns(&self.source) && reach(&path, home, home, repo).is_ok()
    }
}

impl State {
    /// Remembers what each link in place leads to. A link that was replaced keeps what it showed last,
    /// which is what tells a change in the repo since from none.
    pub fn note_linked(&mut self) {
        let mut linked = BTreeMap::new();
        for record in &self.links {
            let Some(path) = record.path.to_str() else { continue };
            let is_made = || still_made(&record.path, record).unwrap_or(false);
            let read = if is_made() && is_file(&record.source) {
                fs::read(&record.source).ok()
            } else {
                None
            };
            // An app may have replaced the link while the file was read.
            let shown = match read.filter(|_| is_made()) {
                Some(data) => Some(content_hash(&data)),
                None => self.linked.get(path).cloned(),
            };
            linked.extend(shown.map(|shown| (path.to_owned(), shown)));
        }
        self.linked = linked;
    }

    /// The links into `repo` that something real took the place of.
    pub fn replaced_links(&self, repo: &Path) -> Vec<ReplacedLink<'_>> {
        let Ok(repo) = canonical(repo) else { return Vec::new() };
        let replaced = self.links.iter().filter_map(|record| {
            let below = record.source.strip_prefix(&repo).ok()?;
            let source = below.to_str()?.replace(std::path::MAIN_SEPARATOR, "/");
            let how = self.compare(record)?;
            Some(ReplacedLink { record, source: source.as_str().into(), how })
        });
        replaced.collect()
    }

    /// `None` for a link, for nothing, and for what cannot be looked at.
    fn compare(&self, record: &LinkRecord) -> Option<Replaced> {
        let LinkRecord { path, source, .. } = record;
        let found = fs::symlink_metadata(path).ok()?;
        // Through a linked folder above it, the path is the file of the repo itself.
        if is_link(&found) || same_place(path, source) {
            return None;
        }
        if !found.is_file() || !is_file(source) {
            return Some(Replaced::NoFile);
        }
        let (live, kept) = (fs::read(path).ok()?, fs::read(source).ok()?);
        Some(self.compare_content(record, &live, &kept))
    }

    /// Compares what is at the path of a link, `live`, with what the repo has, `kept`.
    pub fn compare_content(&self, record: &LinkRecord, live: &[u8], kept: &[u8]) -> Replaced {
        let shown = record.path.to_str().and_then(|path| self.linked.get(path));
        if live == kept {
            Replaced::Same
        } else if shown == Some(&content_hash(kept)) {
            Replaced::Newer
        } else {
            Replaced::Diverged
        }
    }
}

impl State {
    /// Remembers that the repo's file of a link holds `data` now, before the link is back.
    pub fn note_content(&mut self, record: &LinkRecord, data: &[u8]) {
        if let Some(path) = record.path.to_str() {
            self.linked.insert(path.to_owned(), content_hash(data));
        }
    }
}

fn is_file(path: &Path) -> bool {
    fs::symlink_metadata(path).is_ok_and(|found| found.is_file())
}

fn content_hash(data: &[u8]) -> String {
    hex(&Sha256::digest(data))
}
