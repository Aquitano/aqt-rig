use std::collections::{BTreeSet, HashSet};
use std::fs;
use std::io::ErrorKind;
use std::path::Path;

use crate::path::RepoPath;
use crate::report::{Code, State, Stopped, list};
use crate::scope::{Scope, possible_skills, skill_folders};
use crate::source::{History, Incoming, Revision, SyncSource};

const REMEDY: &str = "sync takes it in once a trusted key signs a commit that holds the config the \
    update would give, merged with this checkout's own commits if it has any, or take it in \
    yourself with git pull";

/// A revision the checkout may move to. It exists only after the trust rules let it through, or
/// for a revision this machine made itself.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Admitted(Revision);

impl Admitted {
    pub fn revision(&self) -> &Revision {
        &self.0
    }

    pub(crate) fn own(revision: Revision) -> Self {
        Self(revision)
    }
}

/// An update as the checkout would become it.
pub(crate) struct Candidate<'a> {
    pub head: &'a Revision,
    pub remote: &'a Revision,
    /// What the checkout would hold: the remote revision, or the tested merge.
    pub content: Revision,
}

/// Lets a candidate in when nobody restricts who may change config, or when each config file it
/// changes is as every newest trusted revision has it. Only the newest count, so an untrusted
/// revision cannot bring back config that a later trusted one replaced.
pub(crate) fn admit<S: SyncSource>(
    source: &S,
    root: &Path,
    scope: &Scope,
    signers: Option<&Path>,
    candidate: Candidate<'_>,
) -> Result<Admitted, Stopped> {
    let Some(signers) = signers else { return Ok(Admitted(candidate.content)) };
    let Candidate { head, remote, content } = candidate;
    let incoming = match source.history(head, remote, signers).map_err(Stopped::unexpected)? {
        History::Checked(incoming) => incoming,
        History::CannotCheck(why) => return Err(refused(why, Vec::new())),
    };
    let Trusted { newest, stray } = Trusted::of(&incoming);
    if let Some(stray) = stray {
        let message = format!(
            "{} {:?} comes from a history that shares no commit with this checkout, and no commit \
             a key in {} signed here merges it; {REMEDY}",
            stray.revision.short(),
            stray.subject,
            signers.display(),
        );
        return Err(refused(message, Vec::new()));
    }
    let judge = Judge {
        source,
        signers,
        scope: trusted_scope(source, root, scope, head, remote, &newest)?,
    };
    let changed = judge.config_changes(head, &content)?;
    if changed.is_empty() {
        return Ok(Admitted(content));
    }
    let mut untrusted = BTreeSet::new();
    if newest.is_empty() {
        untrusted.extend(changed);
    } else {
        for trusted in newest {
            let differ: HashSet<_> = source
                .changed(trusted, &content)
                .map_err(Stopped::unexpected)?
                .into_iter()
                .collect();
            untrusted.extend(changed.iter().filter(|path| differ.contains(path)).cloned());
        }
    }
    if untrusted.is_empty() {
        return Ok(Admitted(content));
    }
    Err(judge.explain(&incoming, remote, untrusted)?)
}

/// Which incoming revisions decide. A trusted one counts only when it builds on what this checkout
/// has, since the same key signs the owner's other projects too.
struct Trusted<'a> {
    /// Those that count and that no other one that counts descends from.
    newest: Vec<&'a Revision>,
    /// A revision of another history that none that counts contains. Once the checkout had it, the
    /// trusted revisions that follow it there would count.
    stray: Option<&'a Incoming>,
}

impl<'a> Trusted<'a> {
    fn of(incoming: &'a [Incoming]) -> Self {
        let mut unrelated: HashSet<_> = incoming.iter().map(|each| &each.revision).collect();
        for each in incoming.iter().rev() {
            if each.parents.iter().any(|parent| !unrelated.contains(parent)) {
                unrelated.remove(&each.revision);
            }
        }
        let mut below: HashSet<&Revision> = HashSet::new();
        let mut found = Self { newest: Vec::new(), stray: None };
        for each in incoming {
            let covered = below.contains(&each.revision);
            let foreign = unrelated.contains(&each.revision);
            let counts = each.trusted && !foreign;
            if counts && !covered {
                found.newest.push(&each.revision);
            }
            if foreign && !covered {
                found.stray.get_or_insert(each);
            }
            if counts || covered {
                below.extend(&each.parents);
            }
        }
        found
    }
}

/// What counts as a skill for this decision. An untrusted revision can add a skill in a new
/// folder. It cannot turn a folder that holds config into one.
fn trusted_scope<S: SyncSource>(
    source: &S,
    root: &Path,
    scope: &Scope,
    head: &Revision,
    remote: &Revision,
    newest: &[&Revision],
) -> Result<Scope, Stopped> {
    let mut scope = scope.clone();
    let mut existing = BTreeSet::new();
    for trusted in std::iter::once(head).chain(newest.iter().copied()) {
        let files = source.files(trusted, &scope.folders).map_err(Stopped::unexpected)?;
        scope.add_skills_of(&files);
        existing.extend(possible_skills(&files, &scope.folders));
    }
    let files = source.files(remote, &scope.folders).map_err(Stopped::unexpected)?;
    for folder in skill_folders(&files, &scope.folders) {
        if existing.contains(&folder) {
            continue;
        }
        let path = folder.local(root);
        let is_new = match fs::symlink_metadata(&path) {
            Err(error) => error.kind() == ErrorKind::NotFound,
            // On a file system that ignores case, a skill renamed only in case is found under its
            // old name.
            Ok(found) => {
                found.is_dir()
                    && existing.iter().any(|old| {
                        scope.skills.contains(old) && same_folder(&path, &old.local(root))
                    })
            }
        };
        if is_new {
            scope.skills.insert(folder);
        }
    }
    Ok(scope)
}

fn same_folder(a: &Path, b: &Path) -> bool {
    matches!((fs::canonicalize(a), fs::canonicalize(b)), (Ok(a), Ok(b)) if a == b)
}

struct Judge<'a, S> {
    source: &'a S,
    signers: &'a Path,
    scope: Scope,
}

impl<S: SyncSource> Judge<'_, S> {
    /// The changed files outside skills. A file marked `sync: true` counts, since a program may
    /// read it as code.
    fn config_changes(&self, from: &Revision, to: &Revision) -> Result<Vec<RepoPath>, Stopped> {
        let mut changed = self.source.changed(from, to).map_err(Stopped::unexpected)?;
        changed.retain(|path| self.scope.skill_of(path).is_none());
        Ok(changed)
    }

    /// Names the oldest untrusted revision that brings one of the files in, or the files alone.
    fn explain(
        &self,
        incoming: &[Incoming],
        remote: &Revision,
        untrusted: BTreeSet<RepoPath>,
    ) -> Result<Stopped, Stopped> {
        let signers = self.signers.display();
        for each in incoming.iter().rev().filter(|each| !each.trusted) {
            let mut files = self.introduced(each)?;
            files.retain(|path| untrusted.contains(path));
            if !files.is_empty() {
                let message = format!(
                    "{} {:?} changes {}, and no key in {signers} signed it; {REMEDY}",
                    each.revision.short(),
                    each.subject,
                    list(&files),
                );
                return Ok(refused(message, files));
            }
        }
        let files: Vec<_> = untrusted.into_iter().collect();
        let message = format!(
            "taking in {} would change {} to what the newest commits a key in {signers} signed do \
             not hold; {REMEDY}",
            remote.short(),
            list(&files),
        );
        Ok(refused(message, files))
    }

    /// The config in which a revision differs from each of its parents, so a merge that keeps one
    /// side's config introduces nothing.
    fn introduced(&self, each: &Incoming) -> Result<Vec<RepoPath>, Stopped> {
        let mut first = Vec::new();
        for (i, parent) in each.parents.iter().enumerate() {
            let files = self.config_changes(parent, &each.revision)?;
            if files.is_empty() {
                return Ok(files);
            }
            if i == 0 {
                first = files;
            }
        }
        Ok(first)
    }
}

fn refused(message: String, files: Vec<RepoPath>) -> Stopped {
    Stopped::new(State::Blocked, Code::UpdateRefused, message).about(files)
}
