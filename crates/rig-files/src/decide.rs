//! Decides what becomes of a file, from what is there, what its parts want and what the records hold.

use std::cell::RefCell;
use std::collections::{BTreeMap, BTreeSet};
use std::fs;
use std::io;
use std::path::{Path, PathBuf};
use std::rc::Rc;

use rig_config::{Decision as Verdict, FileFormat, Known, Mode as Declared};
use rig_domain::{
    Address as Asked, Authority, Content, Decided as Answer, Decision, Intent, Mode, Plan, Record,
    Release,
};
use rig_native::doc;
use rig_native::is_missing;
use rig_native::links::{
    Found, LinkError, Seen, canonical, in_home, in_repo, inspect, on_the_way, reach, within,
};
use rig_native::records::{self, StateError, StateFolder, StoreRecords};

use crate::apply::{Point, Step};
use crate::error::{FileError, Unusable};
use crate::facts::Facts;
use crate::outcome::{Addresses, FolderBack, InTheWay, Outcome, State, Why};
use crate::question::Consent;
use crate::records::{FileJournal, Kept, Stored};
use crate::render::{NotRendered, Rendering, Wants, render};
use crate::store::{Done, FileStore, Held, Job, Staged, backup_of, is_taken};
use crate::target::{Part, TargetFile};

/// The home folder of a machine and all that deciding its files reads.
#[derive(Clone)]
pub struct Files<'a> {
    pub home: &'a Path,
    pub repo: &'a Path,
    pub state: &'a StateFolder,
    /// The profile the files are of, which their records name.
    pub profile: &'a str,
    pub known: &'a Known,
    /// The paths of links that aqt-rig made. A file takes the place of one without a question.
    pub links: BTreeSet<PathBuf>,
    /// The targets that `--overwrite` names.
    pub overwrite: BTreeSet<String>,
    pub consent: Consent,
}

/// The decision for one file, on the bytes it was read with. Nothing has changed yet.
#[must_use]
pub struct Decided<'a> {
    pub(crate) outcome: Outcome,
    pub(crate) facts: Option<Facts>,
    step: Option<Step<'a>>,
}

/// What is at a target, or will be once a release is made.
pub(crate) struct Place {
    pub path: PathBuf,
    pub found: Found,
    pub seen: Seen,
    /// The content, when it is not the one at the path now.
    pub content: Option<Vec<u8>>,
    /// A copy that a release moves away before the file is written.
    pub freed: Option<PathBuf>,
}

impl<'a> Files<'a> {
    /// Decides every address of a file and writes nothing. What [`Files::released`] gives for the same
    /// target has to be applied first, since it goes back before anything of the new kind is made.
    pub fn decide(&self, file: &TargetFile<'_>) -> Decided<'a> {
        let path = file.path(self.home);
        let rendering = match render(self.known, file) {
            Err(NotRendered::Exposes(names)) => {
                return ended(file, path, State::BrokenRendering(names.into()));
            }
            rendering => rendering,
        };
        let (unwanted, waits) = match &rendering {
            Ok(rendering) => (rendering.is_nothing(), Vec::new()),
            Err(NotRendered::Waits(names)) => (false, names.clone()),
            Err(NotRendered::Exposes(_) | NotRendered::Broken { .. }) => (false, Vec::new()),
        };
        let place = match self.look(&path) {
            Ok(place) => place,
            Err(error) => return ended(file, path, State::Unreadable(error.into())),
        };
        match on_the_way(&path, self.home, self.home) {
            Ok(()) => {}
            Err(LinkError::OnTheWay(_)) => {
                let refused = reach(&path, self.home, self.home, self.repo).err();
                let refused = refused.map(FileError::from);
                let found = place.found;
                return in_the_way(
                    file,
                    path,
                    InTheWay { found, refused, waits: Vec::new(), if_replaced: None },
                );
            }
            Err(error) => return ended(file, path, State::Unreadable(error.into())),
        }
        if unwanted && !matches!(place.found, Found::Nothing | Found::RealFile) {
            // A folder or a link is not what aqt-rig wrote. It stays unread, and the records go.
            return self.decide_at(file, rendering, Place { found: Found::Nothing, ..place });
        }
        if !stays(&place.found) || waits.is_empty() && self.consent.covers(&place) {
            return self.decide_at(file, rendering, place);
        }
        let refused = match in_repo(&path, self.repo) {
            Ok(false) => None,
            Ok(true) => Some(LinkError::InRepo.into()),
            Err(error) => Some(error.into()),
        };
        let found = place.found.clone();
        let is_link = matches!(found, Found::OtherLink(_));
        let if_replaced =
            (is_link && waits.is_empty()).then(|| self.decide_at(file, rendering, place).outcome);
        in_the_way(file, path, InTheWay { found, waits, refused, if_replaced })
    }

    pub(crate) fn look(&self, path: &Path) -> Result<Place, LinkError> {
        let seen = Seen::at(path)?;
        let found = inspect(path, self.repo, self.links.contains(path))?;
        Ok(Place { path: path.into(), found, seen, content: None, freed: None })
    }

    /// Decides a file whose target is free, or whose link or folder there may be replaced.
    pub(crate) fn decide_at(
        &self,
        file: &TargetFile<'_>,
        rendering: Result<Rendering, NotRendered>,
        place: Place,
    ) -> Decided<'a> {
        let (path, found) = (place.path.clone(), place.found.clone());
        match self.try_decide_at(file, rendering, place) {
            Ok(decided) => decided,
            Err(state) => {
                let mut decided = ended(file, path, state);
                decided.outcome.found = found;
                decided
            }
        }
    }

    fn try_decide_at(
        &self,
        file: &TargetFile<'_>,
        rendering: Result<Rendering, NotRendered>,
        place: Place,
    ) -> Result<Decided<'a>, State> {
        let rendering = rendering.map_err(|error| match error {
            NotRendered::Exposes(names) => State::BrokenRendering(names.into()),
            NotRendered::Waits(names) => State::NeedsValues(names),
            NotRendered::Broken { error, format, secret } => {
                State::BrokenRendering(Unusable::new(error, format, secret).into())
            }
        })?;
        let Place { path, found, seen, content, freed } = place;
        let live = match content {
            Some(content) => Some(content),
            None => self.read_live(&path, &found).map_err(State::Unreadable)?,
        };
        let unread = |error| State::Unreadable(FileError::ReadRecords(error));
        let stored = self.stored(file).map_err(unread)?;
        let asked = self.asked(file, &rendering, &stored).map_err(unread)?;
        let hides = stored.kept.secret || rendering.secret;
        let staged = Staged::read(file.format, live.as_deref(), hides)
            .map_err(|error| State::BrokenLive(error.into()))?;

        let is_folder = fs::metadata(&path).is_ok_and(|info| info.is_dir());
        let aside = is_folder.then(|| backup_of(&path, None));
        if let Some(aside) = aside.as_ref().filter(|aside| aside.to_str().is_none()) {
            return Err(State::Unreadable(LinkError::NotText(aside.clone()).into()));
        }
        let moved_to = stored.kept.moved_to.clone();
        let keeps_folder = !moved_to.is_empty()
            && in_home(Path::new(&moved_to), self.home)
                .map_err(|error| State::Unreadable(error.into()))?;
        let unrecorded = asked.addresses.iter().all(|address| address.record.is_none());
        let created = stored.kept.created || live.is_none() && unrecorded;
        let job = Rc::new(RefCell::new(Job {
            path: path.clone(),
            home: self.home,
            repo: self.repo,
            found: found.clone(),
            seen,
            live: live.clone(),
            created: stored.kept.created,
            hides,
            secret: false,
            copies: false,
            aside,
            done: Done::default(),
        }));

        let authority = if live.is_none() {
            Authority::StoreMissing
        } else if self.overwrite.contains(&file.target) {
            Authority::Overwrite
        } else {
            Authority::Normal
        };
        let tree = match &staged {
            Staged::Keys { tree, .. } => Some(tree.clone()),
            Staged::Whole(_) => None,
        };
        let mut after = staged.clone();
        let records: BTreeMap<_, _> = asked
            .addresses
            .iter()
            .filter_map(|address| Some((address.key.clone(), address.record.clone()?)))
            .collect();
        let plan = Plan::new(FileStore { staged, job: job.clone() }, asked.addresses, authority);
        plan.decided().iter().for_each(|answer| after.decided(answer));
        let content =
            after.content(&job.borrow()).map_err(|error| State::BrokenRendering(error.into()))?;

        let writes = plan.writes();
        let changes = writes && (live.is_none() || content != live);
        let removes = writes && live.is_some() && content.is_none();
        let copies = changes
            && !removes
            && found == Found::RealFile
            && live.as_ref().is_some_and(|live| !live.is_empty())
            && !stored.kept.created
            && plan.decided().iter().all(|answer| {
                records.get(&answer.key).is_none_or(|record| is_untouched(record, answer))
            });
        let secret_where = |holds: fn(&Decision<Held>) -> bool| {
            plan.decided().iter().any(|answer| {
                holds(&answer.decision) && rendering.is_secret_at(file.format, &answer.key)
            })
        };
        let finds_secret =
            secret_where(|decision| matches!(decision, Decision::Adopt(_) | Decision::InStep(_)));
        {
            let mut job = job.borrow_mut();
            job.copies = copies;
            job.secret = secret_where(|decision| matches!(decision, Decision::Write { .. }));
        }

        let facts = Facts {
            answers: plan.decided().to_vec(),
            why: asked.why,
            recorded: records.into_keys().collect(),
            tree,
            live,
            content,
            hides,
            rendering,
        };
        let mut outcome = Outcome { found, changes, removes, ..blank(file, path) };
        facts.sum_up(&mut outcome, None, authority == Authority::Overwrite);

        let is_link = matches!(outcome.found, Found::Replaceable(_) | Found::OtherLink(_));
        let may_write = in_repo(&outcome.path, self.repo).and_then(|inside| {
            if inside && (writes || is_link) { Err(LinkError::InRepo) } else { Ok(()) }
        });
        if let Err(error) = may_write {
            outcome.failure = Some(error.into());
            return Ok(Decided { outcome, facts: Some(facts), step: None });
        }
        if copies {
            outcome.copy = Some(backup_of(&file.path(self.home), freed.as_deref()));
        }
        let leaves_room = removes || !is_taken(&outcome.path);
        if facts.rendering.is_nothing() && !moved_to.is_empty() && leaves_room {
            outcome.folder_back = Some(FolderBack { from: moved_to.clone().into(), how: None });
        }
        let kept = stored.kept.clone();
        let respelled = Some(kept.target).filter(|old| !old.is_empty() && *old != file.target);
        let journal = FileJournal {
            state: self.state,
            file: StoreRecords {
                target: file.target.clone(),
                format: file.format.to_string(),
                secret: kept.secret,
                created,
                moved_to: if keeps_folder { moved_to } else { String::new() },
                records: Vec::new(),
            },
            addresses: asked.kept,
            respelled,
            job,
            saves: Rc::default(),
        };
        let (home, repo, state) = (self.home, self.repo, self.state);
        Ok(Decided {
            outcome,
            facts: Some(facts),
            step: Some(Step { home, repo, state, plan, journal, stored, finds_secret }),
        })
    }

    /// A link that aqt-rig may replace holds content for the file only while it leads into the repo.
    /// A folder holds none.
    fn read_live(&self, path: &Path, found: &Found) -> Result<Option<Vec<u8>>, FileError> {
        match found {
            Found::Nothing | Found::RealFolder => return Ok(None),
            Found::Replaceable(target) if !within(target, &canonical(self.repo)?) => {
                return Ok(None);
            }
            Found::Replaceable(_) | Found::OtherLink(_) | Found::RealFile => {}
        }
        let info = match fs::metadata(path) {
            Ok(info) => info,
            Err(error) if is_missing(&error) => return Ok(None),
            Err(error) => return Err(FileError::io("read", path)(error)),
        };
        if info.is_dir() && matches!(found, Found::OtherLink(_)) {
            return Ok(None);
        }
        if !info.is_file() {
            // Reading a pipe would wait for a writer.
            let error = io::Error::new(io::ErrorKind::InvalidInput, "it is no regular file");
            return Err(FileError::io("read", path)(error));
        }
        match fs::read(path) {
            Ok(live) => Ok(Some(live)),
            Err(error) if is_missing(&error) => Ok(None),
            Err(error) => Err(FileError::io("read", path)(error)),
        }
    }

    /// The addresses of a file: what its parts want, in order, then what the records hold that they
    /// no longer declare.
    fn asked(
        &self,
        file: &TargetFile<'_>,
        rendering: &Rendering,
        stored: &Stored,
    ) -> Result<AskedFile, StateError> {
        let by_key = file.format.is_edited_by_key();
        let key_of = |record: &records::Record| {
            if by_key { doc::Path(record.address.clone()) } else { doc::Path::default() }
        };
        let mut held = BTreeMap::new();
        for record in &stored.kept.records {
            let key = key_of(record);
            held.insert(key, self.record_of(file, record)?);
        }
        let declared: Vec<(doc::Path, Held, Mode)> = match &rendering.wants {
            Wants::Nothing => Vec::new(),
            Wants::Whole(text) => {
                vec![(doc::Path::default(), Held::Whole(text.clone()), Mode::Local)]
            }
            Wants::Keys(leaves) => {
                let mode = |key| match rendering.mode(key) {
                    Some(Declared::Enforce) => Mode::Enforce,
                    Some(Declared::Local | Declared::Sync(_)) | None => Mode::Local,
                };
                let wanted = leaves.iter();
                wanted
                    .map(|l| (l.path.clone(), Held::Key(l.value.clone()), mode(&l.path)))
                    .collect()
            }
        };
        let mut asked = AskedFile { addresses: Vec::new(), kept: Vec::new(), why: BTreeMap::new() };
        for (key, value, mode) in declared {
            let agreed = self.consent.value(&file.target, &key).cloned();
            asked.kept.push(Kept {
                address: key.0.clone(),
                named: rendering.named(&key),
                profile: self.profile.into(),
                key: key.clone(),
            });
            let record = held.get(&key).cloned();
            asked.addresses.push(Asked {
                key,
                intent: Intent::Declare { value, mode },
                record,
                agreed,
            });
        }
        let mut known: BTreeSet<_> = asked.kept.iter().map(|kept| kept.key.clone()).collect();
        for record in &stored.kept.records {
            let key = key_of(record);
            if !known.insert(key.clone()) {
                continue;
            }
            asked.why.insert(key.clone(), self.why_gone(file, &key, &record.profile));
            asked.kept.push(Kept {
                key: key.clone(),
                address: record.address.clone(),
                named: record.named,
                profile: record.profile.clone(),
            });
            let intent = Intent::Release(release_of(file.format, rendering, &key));
            let record = held.get(&key).cloned();
            asked.addresses.push(Asked { key, intent, record, agreed: None });
        }
        Ok(asked)
    }

    fn why_gone(&self, file: &TargetFile<'_>, key: &doc::Path, profile: &str) -> Why {
        if profile != self.profile {
            return Why::OtherProfile;
        }
        let sets = |part: &Part<'_>| match file.format {
            FileFormat::Keys(format) if file.format.is_edited_by_key() => {
                part.content.leaves().iter().any(|leaf| doc::same_leaf(format, &leaf.path, key))
            }
            FileFormat::Keys(_) | FileFormat::Text => true,
        };
        let off = |part: &Part<'_>| {
            matches!(self.known.decide(part.when), Verdict::DoesNotHold(_)) && sets(part)
        };
        if file.parts.iter().any(off) { Why::ConditionFalse } else { Why::LineGone }
    }
}

struct AskedFile {
    addresses: Vec<Asked<doc::Path, Held>>,
    kept: Vec<Kept>,
    why: BTreeMap<doc::Path, Why>,
}

/// A key that is no longer declared keeps its value, unless a declared key needs its place. A file
/// written whole goes back to what it was.
fn release_of(format: FileFormat, rendering: &Rendering, key: &doc::Path) -> Release<doc::Path> {
    let FileFormat::Keys(keys) = format else { return Release::GiveBack };
    if !format.is_edited_by_key() {
        return Release::GiveBack;
    }
    let leaves = match &rendering.wants {
        Wants::Keys(leaves) => leaves.as_slice(),
        Wants::Nothing | Wants::Whole(_) => &[],
    };
    match leaves.iter().find(|leaf| doc::overlaps(keys, &leaf.path, key)) {
        Some(leaf) => Release::MakeRoom { needed_by: leaf.path.clone() },
        None => Release::Keep,
    }
}

/// Whether aqt-rig changed nothing at an address yet, once a run that was cut off is counted.
fn is_untouched(record: &Record<Held>, answer: &Answer<doc::Path, Held>) -> bool {
    let live = answer.seen.live();
    let pending = record.pending.as_ref().filter(|pending| is_same(live, Some(pending)));
    is_same(record.before.as_ref(), pending.or(record.base.as_ref()))
}

fn is_same(a: Option<&Held>, b: Option<&Held>) -> bool {
    match (a, b) {
        (None, None) => true,
        (Some(a), Some(b)) => a.same(b),
        (None, Some(_)) | (Some(_), None) => false,
    }
}

/// Whether what is at a target stays until someone agrees to replace it.
pub(crate) fn stays(found: &Found) -> bool {
    match found {
        Found::OtherLink(_) | Found::RealFolder => true,
        Found::Nothing | Found::Replaceable(_) | Found::RealFile => false,
    }
}

fn blank(file: &TargetFile<'_>, path: PathBuf) -> Outcome {
    Outcome {
        target: file.target.clone(),
        path,
        format: file.format,
        state: State::InStep,
        addresses: Addresses::Open(Vec::new()),
        app_changed: Vec::new(),
        found: Found::Nothing,
        changes: false,
        removes: false,
        written: false,
        removed: false,
        moved: None,
        copy: None,
        folder_back: None,
        failure: None,
    }
}

pub(crate) fn ended<'a>(file: &TargetFile<'_>, path: PathBuf, state: State) -> Decided<'a> {
    Decided { outcome: Outcome { state, ..blank(file, path) }, facts: None, step: None }
}

pub(crate) fn in_the_way<'a>(file: &TargetFile<'_>, path: PathBuf, way: InTheWay) -> Decided<'a> {
    let found = way.found.clone();
    let mut decided = ended(file, path, State::InTheWay(Box::new(way)));
    decided.outcome.found = found;
    decided
}

impl Decided<'_> {
    /// What [`Decided::apply`] would do.
    pub fn outcome(&self) -> &Outcome {
        &self.outcome
    }

    pub fn into_outcome(self) -> Outcome {
        self.outcome
    }

    /// Writes what was decided and saves the records around it. `passed` learns of each point where
    /// the run may be cut off.
    pub fn apply(self, passed: &mut dyn FnMut(Point)) -> Outcome {
        let Self { mut outcome, facts, step } = self;
        let (Some(facts), Some(step)) = (facts, step) else { return outcome };
        (outcome.copy, outcome.folder_back) = (None, None);
        if let Err(error) = step.carry_out(&facts, &mut outcome, passed) {
            outcome.failure = Some(error);
        }
        outcome
    }
}
