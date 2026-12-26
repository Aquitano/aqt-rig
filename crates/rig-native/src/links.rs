//! Links from the home folder into the repo. A plan says what happens at every path and changes
//! nothing, and executing it acts only where the path still holds what the plan saw.

use std::collections::{BTreeSet, HashMap, HashSet};
use std::ffi::OsString;
use std::fmt;
use std::fs;
use std::io::{self, ErrorKind};
use std::path::{Component, Path, PathBuf};
use std::time::{SystemTime, UNIX_EPOCH};

use crate::atomic::KEPT;
use crate::atomic::{free_path, move_aside, occupied, rename_new, with_suffix};
use crate::is_missing;
use crate::records::LinkRecord;

mod paths;

#[cfg(windows)]
pub(crate) use paths::folder_id;
use paths::{Identity, identity, inside, linkable, make_folder, parent, remove_link};
pub use paths::{
    canonical, clean, display, in_home, in_repo, is_link, link_on_the_way, located, make,
    on_the_way, reach, resolve, same_path, same_place, target, within,
};

#[derive(Debug, thiserror::Error)]
pub enum LinkError {
    #[error(
        "it is in the repo or holds it, so aqt-rig skips it; link a folder or the files in it, not both"
    )]
    InRepo,
    /// The folder as people read it.
    #[error("in the way: {0} is a link, and aqt-rig acts on no target behind one")]
    OnTheWay(String),
    #[error("{0}: source missing")]
    SourceMissing(PathBuf),
    #[error(
        "its source is a folder on a network drive, and Windows links folders as junctions, which reach only local drives; keep the repo on a local drive"
    )]
    NetworkFolder,
    #[error(
        "link {0}: this Windows account may not make file links; turn on Developer Mode in Settings, System, For developers, or run aqt-rig as an administrator"
    )]
    NoFileLinks(PathBuf),
    #[error("{0}: the path is too long for a junction")]
    TooLong(PathBuf),
    #[error("{0}: the name is not valid text, so aqt-rig cannot remember a link with it")]
    NotText(PathBuf),
    #[error(
        "{0}: a link now lies on the way to it, or it goes back into the repo, so it stays; move it back by hand"
    )]
    WayChanged(PathBuf),
    #[error("{0} changed in the meantime, so it was left as it is")]
    Raced(PathBuf),
    /// What was at the path could not go back there.
    #[error("{path}: {why}; what was there is in {kept}")]
    Stranded { path: PathBuf, kept: PathBuf, why: Box<LinkError> },
    #[error("{doing} {path}: {source}")]
    Io { doing: &'static str, path: PathBuf, source: io::Error },
}

impl LinkError {
    fn io(doing: &'static str, path: &Path) -> impl Fn(io::Error) -> Self {
        move |source| Self::Io { doing, path: path.into(), source }
    }
}

/// What is at a path where a link or file should go.
#[derive(Clone, Debug, PartialEq, Eq)]
pub enum Found {
    Nothing,
    /// A link aqt-rig recorded, a dead link, or a link into the repo.
    Replaceable(PathBuf),
    OtherLink(PathBuf),
    RealFile,
    RealFolder,
}

impl fmt::Display for Found {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        match self {
            Self::Nothing => f.write_str("nothing"),
            Self::Replaceable(_) => f.write_str("a link aqt-rig replaces"),
            Self::OtherLink(target) => write!(f, "a link to {}", target.display()),
            Self::RealFile => f.write_str("a real file"),
            Self::RealFolder => f.write_str("a real folder"),
        }
    }
}

/// Says what is at `path`. `recorded` tells whether a record holds the link there.
pub fn inspect(path: &Path, repo: &Path, recorded: bool) -> Result<Found, LinkError> {
    let info = match fs::symlink_metadata(path) {
        Ok(info) => info,
        Err(error) if is_missing(&error) => return Ok(Found::Nothing),
        Err(error) => return Err(LinkError::io("look at", path)(error)),
    };
    if !is_link(&info) {
        return Ok(if info.is_dir() { Found::RealFolder } else { Found::RealFile });
    }
    let Some(target) = target(path)? else { return Err(LinkError::Raced(path.into())) };
    let replaceable = recorded || is_dead(path) || within(&target, &canonical(repo)?);
    Ok(if replaceable { Found::Replaceable(target) } else { Found::OtherLink(target) })
}

/// A link that leads to something that cannot be read is not dead.
fn is_dead(link: &Path) -> bool {
    fs::metadata(link).is_err_and(|error| is_missing(&error))
}

/// What holds a path: nothing, or one file, folder or link. A file swapped for another of the same
/// content is something else, and so is one that was written since.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Seen(Option<Object>);

#[derive(Clone, Debug, PartialEq, Eq)]
struct Object {
    identity: Identity,
    // A new file may get the identity of the one removed before it.
    modified: Option<SystemTime>,
    link: Option<PathBuf>,
}

impl Seen {
    pub fn at(path: &Path) -> Result<Self, LinkError> {
        let failed = LinkError::io("look at", path);
        let info = match fs::symlink_metadata(path) {
            Ok(info) => info,
            Err(error) if is_missing(&error) => return Ok(Self(None)),
            Err(error) => return Err(failed(error)),
        };
        let Some(identity) = identity(path, false)? else { return Ok(Self(None)) };
        let link = if is_link(&info) { Some(fs::read_link(path).map_err(failed)?) } else { None };
        Ok(Self(Some(Object { identity, modified: info.modified().ok(), link })))
    }
}

#[derive(Debug)]
pub enum Action {
    Create,
    InPlace,
    /// Replace a link that is aqt-rig's to replace.
    Relink,
    /// Something of the owner is where the link should go. Only a yes replaces it.
    InTheWay(Found),
    SourceMissing,
    /// Remove a dead link into the repo.
    RemoveDead,
    /// Remove a link that is no longer declared, and move back what it replaced.
    RemoveStale,
    /// Drop the record of a link that is no longer the one aqt-rig made.
    Forget,
    /// Move back what a link replaced. The link itself is gone already.
    MoveBack,
    /// The path could not be looked at, so nothing happens there and its record stays.
    Unreadable(LinkError),
}

/// Asks for a link at `path` to `source`, a path in the repo.
#[derive(Clone, Debug, Default)]
pub struct Want {
    /// The path as people read it.
    pub target: String,
    pub path: PathBuf,
    pub source: PathBuf,
    /// Where a file or folder in the way moves, or `<path>.pre-aqt-rig`.
    pub backup: Option<PathBuf>,
    /// The folder below which a link on the way refuses the path, or the home folder.
    pub from: Option<PathBuf>,
    /// For a skill link, the canonical folder of shared skills. A link into it under the link's own
    /// name is replaced without a question, since the skill moved into, out of or between groups.
    pub skills: Option<PathBuf>,
}

#[derive(Debug)]
pub struct Entry {
    pub action: Action,
    pub target: String,
    pub path: PathBuf,
    /// Where the link points. A removal has none.
    pub source: Option<PathBuf>,
    pub backup: PathBuf,
    /// What a link that goes away had replaced.
    pub restore: Option<PathBuf>,
    /// What the plan saw at the path. A yes to a question asked about an earlier plan covers what
    /// that plan saw, so its entry's value belongs here.
    pub seen: Seen,
    from: PathBuf,
    /// A record may name `backup` by now, so what is in the way goes there or stays.
    backup_is_chosen: bool,
}

#[derive(Clone, Copy, Debug)]
pub struct Input<'a> {
    pub home: &'a Path,
    pub repo: &'a Path,
    pub want: &'a [Want],
    /// Folders whose dead links into the repo go.
    pub clean: &'a [PathBuf],
    pub recorded: &'a [LinkRecord],
    /// Plans skill links, which are aqt-rig's only through a record that still holds.
    pub skills: bool,
}

#[derive(Debug)]
pub struct Plan {
    pub entries: Vec<Entry>,
    home: PathBuf,
    repo: PathBuf,
    skills: bool,
}

/// What became of the copy of what a link had replaced.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum GivenBack {
    Restored,
    /// The copy no longer exists.
    Gone,
    /// The owner has something at the path, or the copy belongs to another home folder.
    Kept,
}

#[derive(Debug)]
pub struct Outcome {
    pub entry: Entry,
    /// What was in the way was replaced, as someone agreed to.
    pub replaced: bool,
    /// Where the file or folder that was in the way went.
    pub moved: Option<PathBuf>,
    /// The link was removed, also when giving back its copy then failed.
    pub removed: bool,
    pub copy: Option<GivenBack>,
    /// The new link is in place, but the old one could not be removed from where it was set aside.
    pub leftover: Option<LinkError>,
    error: Option<LinkError>,
}

impl Outcome {
    fn of(entry: Entry) -> Self {
        let (replaced, removed) = (false, false);
        Self { entry, replaced, moved: None, removed, copy: None, leftover: None, error: None }
    }

    /// Why the path does not end up as planned.
    pub fn error(&self) -> Option<&LinkError> {
        match &self.entry.action {
            Action::Unreadable(error) => Some(error),
            Action::Create
            | Action::InPlace
            | Action::Relink
            | Action::InTheWay(_)
            | Action::SourceMissing
            | Action::RemoveDead
            | Action::RemoveStale
            | Action::Forget
            | Action::MoveBack => self.error.as_ref(),
        }
    }
}

/// Decides what to do at every path.
pub fn plan(input: &Input<'_>) -> Result<Plan, LinkError> {
    let repo = canonical(input.repo)?;
    let mut plan =
        Plan { entries: Vec::new(), home: input.home.into(), repo, skills: input.skills };
    let wanted: HashSet<PathBuf> = input.want.iter().map(|want| clean(&want.path)).collect();
    let records: HashMap<PathBuf, &LinkRecord> =
        input.recorded.iter().map(|record| (clean(&record.path), record)).collect();
    // Its record says what goes back to the path, and must not go while the link stays.
    let is_recorded = |path: &PathBuf| {
        records.get(path).is_some_and(|record| still_made(path, record).unwrap_or(true))
    };
    let mut taken = HashSet::new();
    for folder in input.clean {
        match dead_links(folder, &plan.repo) {
            Ok(links) => {
                let left = |path: &PathBuf| !wanted.contains(path) && !is_recorded(path);
                for path in links.into_iter().filter(left) {
                    plan.add(&mut taken, path, None, |_| Ok(Action::RemoveDead));
                }
            }
            Err(error) => plan.add(&mut taken, clean(folder), None, |_| Err(error)),
        }
    }
    for record in input.recorded {
        let path = clean(&record.path);
        if !wanted.contains(&path) {
            plan.add(&mut taken, path, record.moved_to.clone(), |path| released(path, record));
        }
    }
    for want in input.want {
        let path = clean(&want.path);
        if !taken.insert(path.clone()) {
            continue;
        }
        let source = under(&plan.repo, &want.source);
        let (seen, action) = seen_and(&path, |path| {
            decide(want, path, &source, &plan.repo, records.get(path).copied(), input.skills)
        });
        plan.entries.push(Entry {
            action,
            target: want.target.clone(),
            backup: want.backup.clone().unwrap_or_else(|| with_suffix(&path, KEPT)),
            path,
            source: Some(source),
            restore: None,
            seen,
            from: want.from.clone().unwrap_or_else(|| plan.home.clone()),
            backup_is_chosen: false,
        });
    }
    Ok(plan)
}

fn seen_and(
    path: &Path,
    decide: impl FnOnce(&Path) -> Result<Action, LinkError>,
) -> (Seen, Action) {
    match Seen::at(path).and_then(|seen| Ok((seen, decide(path)?))) {
        Ok(decided) => decided,
        Err(error) => (Seen(None), Action::Unreadable(error)),
    }
}

fn decide(
    want: &Want,
    path: &Path,
    source: &Path,
    repo: &Path,
    record: Option<&LinkRecord>,
    skills: bool,
) -> Result<Action, LinkError> {
    if !occupied(source).map_err(LinkError::io("look at", source))? {
        return Ok(Action::SourceMissing);
    }
    if is_in_place(path, source)? {
        return Ok(Action::InPlace);
    }
    let recorded = match record {
        // Another tool may have put its own link where aqt-rig made one for a skill.
        Some(record) if skills => still_made(path, record)?,
        Some(_) => true,
        None => false,
    };
    Ok(match inspect(path, repo, recorded)? {
        Found::Nothing => Action::Create,
        Found::Replaceable(target) if skills && !recorded && !moved_skill(want, &target) => {
            Action::InTheWay(Found::OtherLink(target))
        }
        Found::Replaceable(_) => Action::Relink,
        found @ (Found::OtherLink(_) | Found::RealFile | Found::RealFolder) => {
            Action::InTheWay(found)
        }
    })
}

/// Whether `path` links to `source`, or is `source` itself because a folder above it is a link into
/// the repo. Replacing it then would delete the source.
fn is_in_place(path: &Path, source: &Path) -> Result<bool, LinkError> {
    Ok(target(path)?.is_some_and(|target| same_path(&target, source)) || same_file(path, source))
}

fn same_file(a: &Path, b: &Path) -> bool {
    matches!((identity(a, true), identity(b, true)), (Ok(Some(a)), Ok(Some(b))) if a == b)
}

/// Whether `target` is where the skill of the link's name was: in the shared folder or in a group.
fn moved_skill(want: &Want, target: &Path) -> bool {
    let Some(rest) = want.skills.as_deref().and_then(|skills| inside(skills, target)) else {
        return false;
    };
    match (rest.file_name(), clean(&want.path).file_name()) {
        (Some(found), Some(wanted)) => {
            rest.components().count() <= 2 && same_path(Path::new(found), Path::new(wanted))
        }
        (None, _) | (_, None) => false,
    }
}

/// The paths of the recorded links that still lead where aqt-rig made them lead. The owner put any other
/// link there, so a file does not take its place unasked.
pub fn own_paths(records: &[LinkRecord]) -> BTreeSet<PathBuf> {
    let paths = records.iter().map(|record| (clean(&record.path), record));
    let own = paths.filter(|(path, record)| still_made(path, record).unwrap_or(false));
    own.map(|(path, _)| path).collect()
}

fn released(path: &Path, record: &LinkRecord) -> Result<Action, LinkError> {
    if still_made(path, record)? {
        return Ok(Action::RemoveStale);
    }
    let gone = !occupied(path).map_err(LinkError::io("look at", path))?;
    Ok(if gone && record.moved_to.is_some() { Action::MoveBack } else { Action::Forget })
}

/// Whether the link at `path` still points where aqt-rig made it point.
pub fn still_made(path: &Path, record: &LinkRecord) -> Result<bool, LinkError> {
    match target(path)? {
        Some(target) => Ok(same_path(&target, &located(&record.source)?)),
        None => Ok(false),
    }
}

fn dead_links(folder: &Path, repo: &Path) -> Result<Vec<PathBuf>, LinkError> {
    let failed = LinkError::io("list", folder);
    let entries = match fs::read_dir(folder) {
        Ok(entries) => entries,
        Err(error) if is_missing(&error) => return Ok(Vec::new()),
        Err(error) => return Err(failed(error)),
    };
    let mut dead = Vec::new();
    for entry in entries {
        let path = clean(&folder.join(entry.map_err(&failed)?.file_name()));
        if is_dead_into(&path, repo)? {
            dead.push(path);
        }
    }
    dead.sort();
    Ok(dead)
}

fn is_dead_into(path: &Path, repo: &Path) -> Result<bool, LinkError> {
    Ok(target(path)?.is_some_and(|target| within(&target, repo)) && is_dead(path))
}

/// A path of the repo, which a leading slash does not lead out of.
fn under(repo: &Path, source: &Path) -> PathBuf {
    let mut path = repo.to_path_buf();
    path.extend(
        source
            .components()
            .filter(|part| !matches!(part, Component::Prefix(_) | Component::RootDir)),
    );
    clean(&path)
}

impl Entry {
    /// Settles where what is in the way would move, for a record of it that is saved before the move.
    pub fn choose_backup(&mut self) -> Result<(), LinkError> {
        let is_free = |to: &Path| {
            if occupied(to)? { Err(ErrorKind::AlreadyExists.into()) } else { Ok(()) }
        };
        self.backup =
            free_path(&self.backup, is_free).map_err(LinkError::io("look at", &self.backup))?;
        self.backup_is_chosen = true;
        Ok(())
    }
}

impl Plan {
    fn add(
        &mut self,
        taken: &mut HashSet<PathBuf>,
        path: PathBuf,
        restore: Option<PathBuf>,
        decide: impl FnOnce(&Path) -> Result<Action, LinkError>,
    ) {
        if !taken.insert(path.clone()) {
            return;
        }
        let (seen, action) = seen_and(&path, decide);
        // The wants of a skill link are checked from the folder that holds its agent's folder.
        let from = if self.skills && !matches!(action, Action::RemoveDead) {
            parent(&parent(&path))
        } else {
            self.home.clone()
        };
        self.entries.push(Entry {
            action,
            target: display(&path, &self.home),
            source: None,
            backup: with_suffix(&path, KEPT),
            path,
            restore,
            seen,
            from,
            backup_is_chosen: false,
        });
    }

    /// Why no link is made or removed for the entry, whatever someone agrees to. An entry in the way
    /// that this refuses is never asked about.
    pub fn refusal(&self, entry: &Entry) -> Result<(), LinkError> {
        match entry.action {
            Action::Create | Action::Relink | Action::InTheWay(_) | Action::RemoveDead => {}
            Action::InPlace
            | Action::SourceMissing
            | Action::RemoveStale
            | Action::Forget
            | Action::MoveBack
            | Action::Unreadable(_) => return Ok(()),
        }
        reach(&entry.path, &entry.from, &self.home, &self.repo)?;
        let Some(source) = &entry.source else { return Ok(()) };
        for path in [&entry.path, source, &entry.backup] {
            if path.to_str().is_none() {
                return Err(LinkError::NotText(path.clone()));
            }
        }
        linkable(source)
    }

    /// The same plan for some of its entries.
    pub fn with(&self, entries: Vec<Entry>) -> Self {
        Self { entries, home: self.home.clone(), repo: self.repo.clone(), skills: self.skills }
    }

    /// What [`Plan::execute`] would find in its way, without a change to anything.
    pub fn preview(mut self) -> Vec<Outcome> {
        let entries = std::mem::take(&mut self.entries);
        let look = |entry| {
            let error = self.refusal(&entry).err();
            Outcome { error, ..Outcome::of(entry) }
        };
        entries.into_iter().map(look).collect()
    }

    /// Carries out the plan. What is in the way is replaced only with `replace`, which someone at a
    /// terminal decides.
    pub fn execute(mut self, replace: bool) -> Vec<Outcome> {
        let entries = std::mem::take(&mut self.entries);
        entries.into_iter().filter_map(|entry| self.carry_out(entry, replace)).collect()
    }

    fn carry_out(&self, mut entry: Entry, replace: bool) -> Option<Outcome> {
        let unchanged = match self.look_again(&mut entry) {
            Ok(Some(unchanged)) => unchanged,
            Ok(None) => return None,
            Err(error) => {
                entry.action = Action::Unreadable(error);
                false
            }
        };
        if let Err(error) = self.refusal(&entry) {
            return Some(Outcome { error: Some(error), ..Outcome::of(entry) });
        }
        let mut outcome = Outcome::of(entry);
        outcome.error = self.act(&mut outcome, replace && unchanged).err();
        Some(outcome)
    }

    /// Decides the entry again for what its path and its source hold now, since a step or an earlier
    /// entry may have changed them. `None` is a dead link that is gone or leads somewhere by now, and `false` a path that holds
    /// something no yes covers.
    fn look_again(&self, entry: &mut Entry) -> Result<Option<bool>, LinkError> {
        if matches!(entry.action, Action::Create | Action::Relink) && !source_exists(entry)? {
            entry.action = Action::SourceMissing;
        }
        let settled = match entry.action {
            Action::SourceMissing | Action::Forget | Action::MoveBack | Action::Unreadable(_) => {
                true
            }
            Action::RemoveDead if !is_dead_into(&entry.path, &self.repo)? => return Ok(None),
            Action::Create
            | Action::InPlace
            | Action::Relink
            | Action::InTheWay(_)
            | Action::RemoveDead
            | Action::RemoveStale => false,
        };
        if settled || Seen::at(&entry.path)? == entry.seen {
            return Ok(Some(true));
        }
        match entry.action {
            Action::RemoveDead => return Ok(None),
            Action::RemoveStale => {
                entry.action = Action::Forget;
                return Ok(Some(true));
            }
            Action::Create
            | Action::InPlace
            | Action::Relink
            | Action::InTheWay(_)
            | Action::SourceMissing
            | Action::Forget
            | Action::MoveBack
            | Action::Unreadable(_) => {}
        }
        if entry.source.as_ref().is_some_and(|source| same_file(&entry.path, source)) {
            entry.action = Action::InPlace;
            return Ok(Some(true));
        }
        let found = match inspect(&entry.path, &self.repo, false)? {
            Found::Nothing => {
                entry.action = Action::Create;
                return Ok(Some(true));
            }
            Found::Replaceable(target) => Found::OtherLink(target),
            found @ (Found::OtherLink(_) | Found::RealFile | Found::RealFolder) => found,
        };
        entry.action = Action::InTheWay(found);
        Ok(Some(false))
    }

    fn act(&self, outcome: &mut Outcome, replace: bool) -> Result<(), LinkError> {
        let entry = &outcome.entry;
        match &entry.action {
            Action::InPlace | Action::Unreadable(_) => {}
            // Also when the source is there by now, since nothing was planned for the path.
            Action::SourceMissing => return Err(source_missing(entry)),
            Action::Create => make(&entry.path, existing_source(entry)?)?,
            Action::Relink => (_, outcome.leftover) = put_in_place(entry, false)?,
            Action::InTheWay(found) if replace => {
                let real = match found {
                    Found::RealFile | Found::RealFolder => true,
                    Found::Nothing | Found::Replaceable(_) | Found::OtherLink(_) => false,
                };
                (outcome.moved, outcome.leftover) = put_in_place(entry, real)?;
                outcome.replaced = true;
            }
            Action::InTheWay(_) => {}
            Action::RemoveDead => {
                remove_seen(entry)?;
                outcome.removed = true;
            }
            Action::RemoveStale => {
                reach(&entry.path, &entry.from, &self.home, &self.repo)?;
                if let Some(copy) = &entry.restore {
                    may_move_back(copy, &entry.path, &self.home, &entry.from, &self.repo)?;
                }
                remove_seen(entry)?;
                outcome.removed = true;
                self.put_back(outcome)?;
            }
            Action::Forget | Action::MoveBack => self.put_back(outcome)?,
        }
        Ok(())
    }

    fn put_back(&self, outcome: &mut Outcome) -> Result<(), LinkError> {
        let entry = &outcome.entry;
        match &entry.restore {
            Some(copy) => {
                let back = give_back_from(copy, &entry.path, &self.home, &entry.from, &self.repo)?;
                outcome.copy = Some(back);
            }
            // A path that cannot be looked at keeps its record.
            None => {
                occupied(&entry.path).map_err(LinkError::io("look at", &entry.path))?;
            }
        }
        Ok(())
    }
}

/// The links that are aqt-rig's after `outcomes`. A path that failed, or that something else is still
/// in the way of, keeps its record as it was. `skills` is the one of the plan's input. A link found in
/// place whose name is not valid text gets no record, since none can hold it.
pub fn records(skills: bool, outcomes: &[Outcome], before: &[LinkRecord]) -> Vec<LinkRecord> {
    let before: HashMap<PathBuf, &LinkRecord> =
        before.iter().map(|record| (clean(&record.path), record)).collect();
    let mut after = Vec::new();
    for outcome in outcomes {
        let entry = &outcome.entry;
        let record = before.get(&entry.path).copied();
        let failed = outcome.error().is_some();
        let owned = !failed
            && match &entry.action {
                Action::Create | Action::Relink => true,
                Action::InTheWay(_) => outcome.replaced,
                Action::InPlace if skills => {
                    record.is_some_and(|record| still_made(&entry.path, record).unwrap_or(true))
                }
                Action::InPlace => {
                    entry.path.to_str().is_some()
                        && entry.source.as_ref().is_some_and(|source| source.to_str().is_some())
                        && target(&entry.path).is_ok_and(|target| target.is_some())
                }
                Action::SourceMissing
                | Action::RemoveDead
                | Action::RemoveStale
                | Action::Forget
                | Action::MoveBack
                | Action::Unreadable(_) => false,
            };
        let left = failed || matches!(entry.action, Action::InTheWay(_)) && !outcome.replaced;
        match (record, &entry.source) {
            (Some(record), _) if left => after.push(record.clone()),
            (_, Some(source)) if owned => after.push(LinkRecord {
                path: entry.path.clone(),
                source: source.clone(),
                moved_to: record
                    .and_then(|record| record.moved_to.clone())
                    .or_else(|| outcome.moved.clone()),
            }),
            (Some(_) | None, _) => {}
        }
    }
    after
}

/// Moves the copy of what was at `path` back, once the line that moved it aside is gone. The way to
/// both must still be the one the copy was moved along. An error keeps the record of the copy.
pub fn give_back(
    copy: &Path,
    path: &Path,
    home: &Path,
    repo: &Path,
) -> Result<GivenBack, LinkError> {
    give_back_from(copy, path, home, home, repo)
}

fn give_back_from(
    copy: &Path,
    path: &Path,
    home: &Path,
    from: &Path,
    repo: &Path,
) -> Result<GivenBack, LinkError> {
    if !in_home(copy, home)? {
        return Ok(GivenBack::Kept);
    }
    way_unchanged(copy, path, home, from, repo)?;
    match fs::symlink_metadata(path) {
        Ok(_) => return Ok(GivenBack::Kept),
        Err(error) if is_missing(&error) && below_a_file(path) => return Ok(GivenBack::Kept),
        Err(error) if is_missing(&error) => {}
        Err(error) => return Err(LinkError::io("look at", path)(error)),
    }
    if !occupied(copy).map_err(LinkError::io("look at", copy))? {
        return Ok(GivenBack::Gone);
    }
    not_a_link(copy)?;
    match rename_new(copy, path) {
        Ok(()) => Ok(GivenBack::Restored),
        Err(error) if error.kind() == ErrorKind::AlreadyExists => Ok(GivenBack::Kept),
        Err(error) => Err(LinkError::io("move back", copy)(error)),
    }
}

/// Whether a folder above `path` is a file of the owner. Windows gives the same error for that as for
/// a folder that does not exist.
fn below_a_file(path: &Path) -> bool {
    let above = path.ancestors().skip(1).find_map(|folder| fs::metadata(folder).ok());
    above.is_some_and(|info| !info.is_dir())
}

fn may_move_back(
    copy: &Path,
    path: &Path,
    home: &Path,
    from: &Path,
    repo: &Path,
) -> Result<(), LinkError> {
    way_unchanged(copy, path, home, from, repo)?;
    not_a_link(copy)
}

fn way_unchanged(
    copy: &Path,
    path: &Path,
    home: &Path,
    from: &Path,
    repo: &Path,
) -> Result<(), LinkError> {
    match on_the_way(copy, from, home).and_then(|()| reach(path, from, home, repo)) {
        Err(LinkError::InRepo | LinkError::OnTheWay(_)) => Err(LinkError::WayChanged(copy.into())),
        other => other,
    }
}

fn not_a_link(copy: &Path) -> Result<(), LinkError> {
    match fs::symlink_metadata(copy) {
        Ok(info) if is_link(&info) => Err(LinkError::WayChanged(copy.into())),
        Ok(_) => Ok(()),
        Err(error) if is_missing(&error) => Ok(()),
        Err(error) => Err(LinkError::io("look at", copy)(error)),
    }
}

fn source_exists(entry: &Entry) -> Result<bool, LinkError> {
    match &entry.source {
        Some(source) => occupied(source).map_err(LinkError::io("look at", source)),
        None => Ok(false),
    }
}

fn existing_source(entry: &Entry) -> Result<&Path, LinkError> {
    match &entry.source {
        Some(source) if source_exists(entry)? => Ok(source),
        Some(_) | None => Err(source_missing(entry)),
    }
}

fn source_missing(entry: &Entry) -> LinkError {
    LinkError::SourceMissing(entry.source.as_ref().unwrap_or(&entry.path).clone())
}

/// Makes the new link beside what is there before that is set aside, so a link that cannot be made
/// leaves everything as it was. Returns where a real file or folder went, and why an old link stayed.
fn put_in_place(
    entry: &Entry,
    real: bool,
) -> Result<(Option<PathBuf>, Option<LinkError>), LinkError> {
    let staged = beside(&entry.path, "new");
    make(&staged, existing_source(entry)?)?;
    let placed = swap(entry, &staged, real);
    if placed.is_err() {
        // What failed is reported. The link that was never used is only clutter.
        let _ = remove_link(&staged);
    }
    placed
}

fn swap(
    entry: &Entry,
    staged: &Path,
    real: bool,
) -> Result<(Option<PathBuf>, Option<LinkError>), LinkError> {
    let path = &entry.path;
    let aside = if real {
        let folder = parent(&entry.backup);
        make_folder(&folder).map_err(LinkError::io("create", &folder))?;
        let aside = if entry.backup_is_chosen {
            move_aside(path, &entry.backup).map(|()| entry.backup.clone())
        } else {
            free_path(&entry.backup, |to| move_aside(path, to))
        };
        is_what_was_seen(entry, aside.map_err(LinkError::io("move aside", path))?)?
    } else {
        take_aside(entry)?
    };
    if let Err(error) = rename_new(staged, path) {
        let why = if error.kind() == ErrorKind::AlreadyExists {
            LinkError::Raced(path.clone())
        } else {
            LinkError::io("link", path)(error)
        };
        return Err(returned(&aside, path, why));
    }
    if real {
        return Ok((Some(aside), None));
    }
    Ok((None, remove_link(&aside).map_err(LinkError::io("remove", &aside)).err()))
}

fn remove_seen(entry: &Entry) -> Result<(), LinkError> {
    let aside = take_aside(entry)?;
    remove_link(&aside)
        .map_err(|error| returned(&aside, &entry.path, LinkError::io("remove", &entry.path)(error)))
}

/// Moves the link the plan saw out of the way.
fn take_aside(entry: &Entry) -> Result<PathBuf, LinkError> {
    let aside = beside(&entry.path, "old");
    move_aside(&entry.path, &aside).map_err(LinkError::io("move aside", &entry.path))?;
    is_what_was_seen(entry, aside)
}

/// Gives back `aside`, which was just moved there, when it is what the plan saw. Anything else came to
/// the path since and goes back.
fn is_what_was_seen(entry: &Entry, aside: PathBuf) -> Result<PathBuf, LinkError> {
    let path = &entry.path;
    match Seen::at(&aside) {
        Ok(seen) if seen == entry.seen => Ok(aside),
        Ok(_) => Err(returned(&aside, path, LinkError::Raced(path.clone()))),
        Err(error) => Err(returned(&aside, path, error)),
    }
}

/// Puts `aside` back at `path` and returns `why`, which says where it is when that fails too.
fn returned(aside: &Path, path: &Path, why: LinkError) -> LinkError {
    match rename_new(aside, path) {
        Ok(()) => why,
        Err(_) => LinkError::Stranded { path: path.into(), kept: aside.into(), why: why.into() },
    }
}

fn beside(path: &Path, what: &str) -> PathBuf {
    let now = SystemTime::now().duration_since(UNIX_EPOCH).map_or(0, |time| time.as_nanos());
    let mut name = OsString::from(".");
    name.push(path.file_name().unwrap_or_default());
    name.push(format!(".aqt-rig-{what}-{now}"));
    path.with_file_name(name)
}

#[cfg(test)]
mod tests {
    #![allow(clippy::unwrap_used)]

    use super::*;

    #[test]
    fn a_file_saved_right_before_it_is_moved_aside_goes_back() {
        let folder = tempfile::tempdir().unwrap();
        let (repo, home) = (folder.path().join("repo"), folder.path().join("home"));
        let path = home.join("file");
        fs::create_dir_all(&repo).unwrap();
        fs::create_dir_all(&home).unwrap();
        fs::write(repo.join("a"), "a").unwrap();
        fs::write(&path, "agreed").unwrap();
        let want = [Want { path: path.clone(), source: "a".into(), ..Want::default() }];
        let (clean, recorded) = (&[], &[]);
        let input = Input { home: &home, repo: &repo, want: &want, clean, recorded, skills: false };
        let plan = plan(&input).unwrap();
        fs::write(home.join("new"), "saved since").unwrap();
        fs::rename(home.join("new"), &path).unwrap();

        let error = put_in_place(&plan.entries[0], true).unwrap_err();
        assert!(matches!(error, LinkError::Raced(_)), "{error}");
        assert_eq!(fs::read_to_string(&path).unwrap(), "saved since");
        assert_eq!(fs::read_dir(&home).unwrap().count(), 1);
    }
}
