//! Links the calls declare, those an earlier run made, and what stands where another kind goes now.

use std::collections::{BTreeMap, BTreeSet};
use std::path::{Path, PathBuf};

use rig_config::{Call, CallKind, Clean, Decision, Link, expand_home};
use rig_files::{FileError, Files, TargetFile};
use rig_native::links::{
    self, Action, Found, GivenBack, Input, LinkError, Outcome, Want, display, in_home,
};
use rig_native::records::LinkRecord;
use rig_state::{LinkAction, LinkChange, State, is_usable, update};

use crate::item::{self, Item, Kind, Reason};
use crate::report::Level;
use crate::run::{Calls, Point, Run, Stopped, files_of};

/// The links of the calls, as far as the run got.
#[derive(Default)]
pub struct Links {
    /// Whether the run decided any, so its records replace the saved ones.
    pub planned: bool,
    /// The saved records this run may change.
    pub recorded: Vec<LinkRecord>,
    outcomes: Vec<Outcome>,
    /// The plan of each declared link, until its call.
    waiting: BTreeMap<PathBuf, links::Plan>,
    declared: BTreeSet<PathBuf>,
    /// The links someone agreed to put in place of what is there.
    agreed: BTreeSet<PathBuf>,
    pub in_place: usize,
    /// The targets that still hold something of another kind, which gets nothing new in this run.
    unsettled: BTreeSet<PathBuf>,
    settled: BTreeSet<PathBuf>,
    /// What runs that were killed left and this one dealt with, or could not.
    leftovers: BTreeSet<PathBuf>,
}

impl Links {
    pub fn records(&self) -> Vec<LinkRecord> {
        records_after(false, &self.outcomes, &self.recorded)
    }
}

/// The records to save: those of the outcomes, and those no outcome is about, so a run that stops
/// keeps them.
pub fn records_after(
    skills: bool,
    outcomes: &[Outcome],
    recorded: &[LinkRecord],
) -> Vec<LinkRecord> {
    let mut after = links::records(skills, outcomes, recorded);
    let undecided = |record: &&LinkRecord| {
        let path = links::clean(&record.path);
        outcomes.iter().all(|outcome| outcome.entry.path != path)
    };
    after.extend(recorded.iter().filter(undecided).cloned());
    after
}

/// Whether a yes moves this aside instead of removing it.
pub fn is_real(found: &Found) -> bool {
    match found {
        Found::RealFile | Found::RealFolder => true,
        Found::Nothing | Found::Replaceable(_) | Found::OtherLink(_) => false,
    }
}

/// What of the owner is where the link goes.
pub fn in_the_way(action: &Action) -> Option<&Found> {
    if let Action::InTheWay(found) = action { Some(found) } else { None }
}

/// What a link that failed says: some errors have words of their own, and any other follows `text`.
pub fn told(text: String, error: &LinkError) -> String {
    match error {
        LinkError::InRepo | LinkError::OnTheWay(_) | LinkError::NetworkFolder => error.to_string(),
        LinkError::SourceMissing(_)
        | LinkError::NoFileLinks(_)
        | LinkError::TooLong(_)
        | LinkError::NotText(_)
        | LinkError::WayChanged(_)
        | LinkError::Raced(_)
        | LinkError::Stranded { .. }
        | LinkError::Io { .. } => format!("{text}: {error}"),
    }
}

pub fn is_failed(outcome: &Outcome) -> bool {
    matches!(outcome.entry.action, Action::SourceMissing) || outcome.error().is_some()
}

/// What a link changed on the machine.
pub fn change_of(outcome: &Outcome) -> Option<LinkChange> {
    let is_made = match &outcome.entry.action {
        Action::Create | Action::Relink => outcome.error().is_none(),
        Action::InTheWay(_) => outcome.replaced && outcome.error().is_none(),
        Action::InPlace
        | Action::SourceMissing
        | Action::RemoveDead
        | Action::RemoveStale
        | Action::Forget
        | Action::MoveBack
        | Action::Unreadable(_) => false,
    };
    let path = outcome.entry.path.clone();
    if is_made {
        let (source, moved_to) = (outcome.entry.source.clone(), outcome.moved.clone());
        Some(LinkChange { action: LinkAction::Made, path, source, moved_to })
    } else {
        outcome.removed.then_some(LinkChange {
            action: LinkAction::Removed,
            path,
            source: None,
            moved_to: None,
        })
    }
}

impl<'a> Run<'a> {
    pub fn files<'f>(&self, calls: &'f Calls<'_>) -> Files<'f>
    where
        'a: 'f,
    {
        Files {
            overwrite: calls.overwrite.clone(),
            consent: self.consent.clone(),
            ..files_of(self.place, self.state, &calls.plan.profile, &calls.values.known)
        }
    }

    /// Forgets the records made for another home folder, such as the one this was copied from,
    /// without a look at what is there.
    pub fn in_home(&mut self, kind: Kind, mut records: Vec<LinkRecord>) -> Vec<LinkRecord> {
        let home = &self.place.home;
        // One that cannot be told is planned, which says why it cannot be reached.
        let is_here = |path: &Path| in_home(path, home).unwrap_or(true);
        let foreign: Vec<_> = records
            .extract_if(.., |record| {
                !is_here(&record.path) || record.moved_to.as_deref().is_some_and(|to| !is_here(to))
            })
            .collect();
        for LinkRecord { path, .. } in foreign {
            let target = path.display().to_string();
            let what = self.would(
                "recorded outside this home folder, so aqt-rig would forget it and change nothing there",
                "recorded outside this home folder, so aqt-rig forgets it and changes nothing there",
            );
            self.out.say(Level::Info, "link", format!("{target}: {what}"));
            let item = Item::new(kind, target, item::Action::Forget).because(Reason::OutsideHome);
            self.out.item(item.at(path));
        }
        records
    }

    /// Finishes what runs that were killed left beside the links of `input`, before a plan looks at them.
    pub fn settle_leftovers(&mut self, input: &Input<'_>) {
        if self.is_preview {
            return;
        }
        let skill_links = self.before.skill_links.iter();
        let skill_folders: BTreeSet<_> =
            skill_links.filter_map(|one| folder_of(&one.path)).collect();
        for one in links::leftovers(input) {
            let Some(folder) = folder_of(&one.path) else { continue };
            let is_skipped = if input.skills {
                !is_usable(&folder, input.home)
            } else {
                // A skill link has rules of its own.
                skill_folders.contains(&folder) && !one.is_named_by(input)
            };
            if is_skipped || self.leaves(&one.path) || !self.links.leftovers.insert(one.at.clone())
            {
                continue;
            }
            let text = match one.settle(input) {
                Ok(None) => continue,
                Ok(Some(kept)) => {
                    let at = display(&kept, input.home);
                    format!("what a run that was cut off had moved away from here is in {at}")
                }
                Err(error) => format!("what a run that was cut off left beside it stays: {error}"),
            };
            let target = display(&one.path, input.home);
            self.out.say(Level::Warn, "cleanup", format!("{target}: {text}"));
        }
    }

    /// Plans links. In a dry run a target may first be freed by a release that was not made.
    pub fn plan_links(
        &mut self,
        want: &[Want],
        recorded: &[LinkRecord],
        skills: bool,
    ) -> Result<links::Plan, Stopped> {
        let (home, repo) = (&self.place.home, &self.place.repo.path);
        let input = Input { home, repo, want, clean: &[], recorded, skills };
        self.settle_leftovers(&input);
        let mut plan = links::plan(&input)?;
        // Also one in place, which would be made again if someone removes it before its turn.
        plan.entries.retain(|entry| !self.leaves(&entry.path));
        for entry in &mut plan.entries {
            if !matches!(entry.action, Action::InTheWay(_) | Action::Create) {
                continue;
            }
            match self.after.found(&entry.path, home) {
                None => {}
                Some(Ok(Found::Nothing)) => entry.action = Action::Create,
                Some(Ok(found)) => entry.action = Action::InTheWay(found),
                Some(Err(_)) => {
                    self.links.unsettled.insert(entry.path.clone());
                }
            }
        }
        Ok(plan)
    }

    /// Carries out a plan, or looks at what it would meet.
    pub fn execute(&mut self, plan: links::Plan, replace: bool) -> Vec<Outcome> {
        if self.is_preview {
            return plan.preview();
        }
        let outcomes = plan.execute(replace);
        for outcome in &outcomes {
            if let Some(error) = &outcome.leftover {
                let target = &outcome.entry.target;
                let what = "linked, but the old link moved aside is left behind";
                self.out.say(Level::Warn, "link", format!("{target}: {what}: {error}"));
            }
        }
        outcomes
    }

    /// Gives back what a target holds of a kind it no longer has, before the one question and before
    /// anything of the new kind is made: a link where a file goes now, and a file where a link or a
    /// file of another format goes.
    pub fn settle_kind_changes(&mut self, calls: &Calls<'_>) -> Result<(), Stopped> {
        let home = &self.place.home;
        let file_paths = calls.file_paths(home);
        let old = self.links.recorded.iter();
        let old: Vec<_> =
            old.filter(|r| file_paths.contains(&links::clean(&r.path))).cloned().collect();
        let plan = self.plan_links(&[], &old, false)?;
        for one in singly(plan) {
            let Some(entry) = one.entries.first() else { continue };
            let (path, restore) = (entry.path.clone(), entry.restore.clone());
            let goes = matches!(entry.action, Action::RemoveStale | Action::MoveBack);
            self.link(one)?;
            let done = self.links.outcomes.iter().any(|o| o.entry.path == path && !is_failed(o));
            if !done {
                self.links.unsettled.insert(path);
            } else if self.is_preview && goes {
                self.after.link_goes(&path, restore);
            }
        }
        let link_paths: BTreeSet<_> = calls
            .plan
            .calls
            .iter()
            .filter(|call| matches!(call.kind, CallKind::Link(_)))
            .filter_map(|call| Some(path_of(call.target()?, home)))
            .collect();
        // A record file that cannot be read is told after the calls.
        let released = self.files(calls).released(&calls.files).unwrap_or_default();
        for file in released.files {
            let path = file.path(home);
            if !file_paths.contains(&path) && !link_paths.contains(&path) {
                continue;
            }
            self.go_on()?;
            self.links.settled.insert(path.clone());
            let failed = self.file(calls, &file);
            if failed || !self.is_preview && self.keeps_records_of(&file) {
                self.links.unsettled.insert(path);
            }
        }
        Ok(())
    }

    pub fn is_settled(&self, path: &Path) -> bool {
        self.links.settled.contains(path)
    }

    /// Whether the records of a file that was given back are still there.
    fn keeps_records_of(&self, file: &TargetFile<'_>) -> bool {
        self.state.records(&file.target).map_or(true, |stored| {
            stored.is_some_and(|stored| {
                stored.format == file.format.to_string() && !stored.records.is_empty()
            })
        })
    }

    /// Plans every link once, asks once about all that is in the way, and settles the links that are
    /// no longer declared.
    pub fn plan_and_ask(&mut self, calls: &Calls<'_>) -> Result<(), Stopped> {
        let home = &self.place.home;
        let mut wants = Vec::new();
        // A link that waits stays as it is, and one whose condition does not hold goes like one that
        // is no longer declared.
        let mut stay = calls.file_paths(home);
        for (call, verdict) in calls.plan.calls.iter().zip(&calls.verdicts) {
            let CallKind::Link(link) = &call.kind else { continue };
            let path = path_of(&link.target, home);
            match verdict {
                Decision::Holds => wants.push(Want {
                    target: link.target.clone(),
                    path,
                    source: PathBuf::from(&link.source),
                    ..Want::default()
                }),
                Decision::Undecided(_) | Decision::Exposes(_) => {
                    stay.insert(path);
                }
                Decision::DoesNotHold(_) => {}
            }
        }
        let recorded = self.links.recorded.iter();
        let recorded: Vec<_> =
            recorded.filter(|r| !stay.contains(&links::clean(&r.path))).cloned().collect();
        let plan = self.plan_links(&wants, &recorded, false)?;
        let skills = self.expected_skill_links(calls)?;
        let agreed = self.ask(calls, [&plan, &skills])?;
        self.skills.agree(skills, &agreed);
        self.links.agreed = agreed;
        for one in singly(plan) {
            let Some(entry) = one.entries.first() else { continue };
            if entry.source.is_none() {
                self.link(one)?;
            } else {
                self.links.declared.insert(entry.path.clone());
                self.links.waiting.insert(entry.path.clone(), one);
            }
        }
        Ok(())
    }

    pub fn link_call(
        &mut self,
        calls: &Calls<'_>,
        call: &Call,
        link: &Link,
        verdict: &Decision<'_>,
    ) -> Result<(), Stopped> {
        if self.is_unsettled(call, &link.target, "link")
            || self.is_held(calls, call, "link", verdict)
        {
            return Ok(());
        }
        match self.links.waiting.remove(&path_of(&link.target, &self.place.home)) {
            Some(plan) => self.link_from(plan, Some((calls, link))),
            None => Ok(()),
        }
    }

    pub fn clean_call(
        &mut self,
        calls: &Calls<'_>,
        call: &Call,
        clean: &Clean,
        verdict: &Decision<'_>,
    ) -> Result<(), Stopped> {
        if self.is_held(calls, call, "clean", verdict) {
            return Ok(());
        }
        let home = &self.place.home;
        let folders: Vec<_> =
            clean.folders.iter().map(|folder| expand_home(Path::new(folder), home)).collect();
        let repo = &self.place.repo.path;
        let input = Input { home, repo, want: &[], clean: &folders, recorded: &[], skills: false };
        self.settle_leftovers(&input);
        let is_free = |path: &PathBuf| !self.links.declared.contains(path) && !self.leaves(path);
        let mut plan = links::plan(&input)?;
        plan.entries.retain(|entry| is_free(&entry.path));
        for one in singly(plan) {
            self.link(one)?;
        }
        Ok(())
    }

    /// Tells a call at a target whose old kind is not given back.
    pub fn is_unsettled(&mut self, call: &Call, target: &str, label: &'static str) -> bool {
        if !self.links.unsettled.contains(&path_of(target, &self.place.home)) {
            return false;
        }
        self.out.fail(target);
        self.call_item(call, item::Action::Fail, Reason::KindUnsettled, Vec::new());
        let why = "what aqt-rig made here before as another kind could not be given back, so nothing is made here in this run";
        self.out.say(Level::Fail, label, format!("{target}: {why}"));
        true
    }

    fn link(&mut self, plan: links::Plan) -> Result<(), Stopped> {
        self.link_from(plan, None)
    }

    /// Carries out the plan of one link and tells what became of it.
    fn link_from(
        &mut self,
        mut plan: links::Plan,
        from: Option<(&Calls<'_>, &Link)>,
    ) -> Result<(), Stopped> {
        let agreed = plan.entries.iter().any(|entry| self.links.agreed.contains(&entry.path));
        if agreed && !self.is_preview {
            let of_links = |state: &mut State| std::mem::take(&mut state.links);
            let put = |state: &mut State, links| state.links = links;
            let moves = |entry: &&mut links::Entry| in_the_way(&entry.action).is_some_and(is_real);
            if let Some(entry) = plan.entries.iter_mut().find(moves) {
                let claimed = match entry.choose_backup() {
                    Ok(()) => self.claim(&[&*entry], of_links, put).map_err(|error| {
                        format!("the record of where it moves could not be saved: {error}")
                    }),
                    Err(error) => {
                        Err(format!("there is no place to move what is in the way: {error}"))
                    }
                };
                if let Err(why) = claimed {
                    let target = entry.target.clone();
                    self.out.say(Level::Fail, "link", format!("{target}: nothing replaced, {why}"));
                    let item = Item::new(Kind::Link, &target, item::Action::Fail);
                    self.out.item(item.because(Reason::Error).at(&entry.path));
                    self.out.fail(target);
                    return Ok(());
                }
                (self.passed)(Point::LinksClaimed);
            }
        }
        for outcome in self.execute(plan, agreed) {
            if outcome.moved.is_some() {
                (self.passed)(Point::LinksMade);
            }
            self.tell_link(&outcome, from);
            self.links.outcomes.push(outcome);
        }
        Ok(())
    }

    /// Saves the records of links that are about to be made, with where a file or folder in the way
    /// moves, so a run that is cut off afterwards still knows where to move it back from. A record
    /// that names a copy already keeps it, since that is what the link replaced first.
    pub fn claim(
        &self,
        entries: &[&links::Entry],
        take: impl FnOnce(&mut State) -> Vec<LinkRecord>,
        put: impl FnOnce(&mut State, Vec<LinkRecord>),
    ) -> Result<(), String> {
        let claimed = update(self.state, |state| {
            let mut records = take(state);
            for entry in entries {
                let Some(source) = &entry.source else { continue };
                let is_same = |record: &LinkRecord| links::clean(&record.path) == entry.path;
                let before = records.iter().find(|record| is_same(record));
                let moves = in_the_way(&entry.action).is_some_and(is_real);
                let moved_to = before
                    .and_then(|record| record.moved_to.clone())
                    .or_else(|| moves.then(|| entry.backup.clone()));
                records.retain(|record| !is_same(record));
                let (path, source) = (entry.path.clone(), source.clone());
                records.push(LinkRecord { path, source, moved_to });
            }
            put(state, records);
        });
        claimed.map_err(|error| error.to_string())
    }

    fn tell_link(&mut self, outcome: &Outcome, from: Option<(&Calls<'_>, &Link)>) {
        self.out.item(Item::of_link(Kind::Link, outcome));
        let mut is_in_place = matches!(outcome.entry.action, Action::InPlace);
        if !self.is_preview
            && let Some(change) = change_of(outcome)
        {
            is_in_place |= change.action == LinkAction::Made;
            self.out.report.result.changes.links.push(change);
        }
        self.links.in_place += usize::from(is_in_place);
        let target = &outcome.entry.target;
        let (mut level, mut text) = self.describe_link(outcome);
        match &outcome.entry.action {
            Action::InPlace if outcome.error().is_none() => return,
            Action::InTheWay(_) if !outcome.replaced => self.out.in_the_way(&outcome.entry.path),
            Action::SourceMissing => {
                if let Some((calls, link)) = from {
                    text = calls.config.source_missing(&link.source);
                }
            }
            Action::Create
            | Action::InPlace
            | Action::Relink
            | Action::InTheWay(_)
            | Action::RemoveDead
            | Action::RemoveStale
            | Action::Forget
            | Action::MoveBack
            | Action::Unreadable(_) => {}
        }
        if is_failed(outcome) {
            level = Level::Fail;
            self.out.fail(target);
        }
        self.out.say(level, "link", format!("{target}: {text}"));
    }

    /// What the output says of a link that is not in place.
    pub fn describe_link(&self, outcome: &Outcome) -> (Level, String) {
        let entry = &outcome.entry;
        let (mut level, text) = match &entry.action {
            Action::Create => (Level::Ok, self.would("would be created", "created").into()),
            Action::Relink => {
                let planned = "would be pointed at the repo again";
                (Level::Ok, self.would(planned, "pointed at the repo again").into())
            }
            Action::InTheWay(found) if outcome.replaced => {
                (Level::Ok, format!("{found} was in the way, replaced with a link"))
            }
            Action::InTheWay(found) => (
                Level::Warn,
                format!("{found} is in the way, kept; apply in a terminal asks to replace it"),
            ),
            Action::SourceMissing => (Level::Fail, "its source is missing from the repo".into()),
            Action::RemoveDead => {
                (Level::Ok, self.would("dead link would be removed", "dead link removed").into())
            }
            Action::RemoveStale => {
                let planned = "no longer in the profile, would be removed";
                (Level::Ok, self.would(planned, "no longer in the profile, removed").into())
            }
            Action::MoveBack => {
                (Level::Ok, "no longer in the profile, and nothing is at its path".into())
            }
            Action::Forget => (
                Level::Info,
                "no longer in the profile, and what is at its path is not the link aqt-rig put there, so it stays and aqt-rig forgets it".into(),
            ),
            Action::InPlace => (Level::Ok, "in place".into()),
            Action::Unreadable(_) => {
                (Level::Fail, "cannot be looked at, so nothing there changed".into())
            }
        };
        let mut text: String = text;
        if let Some(copy) = &entry.restore {
            let stays = matches!(entry.action, Action::Forget | Action::Unreadable(_));
            text = format!("{text}; {}", self.describe_copy(copy, stays, outcome.copy));
        }
        if let Some(moved) = &outcome.moved {
            text = format!("{text}; it moved to {}", display(moved, &self.place.home));
        }
        if let Some(error) = outcome.error() {
            level = Level::Fail;
            text = told(text, error);
        }
        (level, text)
    }

    /// Says what became of what a link or file had replaced. `stays` says that its target holds
    /// something of the owner, so a dry run does not say that it would move back.
    pub fn describe_copy(&self, copy: &Path, stays: bool, back: Option<GivenBack>) -> String {
        let home = &self.place.home;
        let at = display(copy, home);
        match back {
            None if self.is_preview && !stays && in_home(copy, home).unwrap_or(false) => {
                format!("what it replaced would move back from {at}")
            }
            Some(GivenBack::Restored) => format!("what it replaced moved back from {at}"),
            Some(GivenBack::Gone) => {
                format!("what it replaced was moved to {at}, which is gone, so nothing came back")
            }
            None | Some(GivenBack::Kept) => format!("what it replaced stays at {at}"),
        }
    }
}

fn folder_of(path: &Path) -> Option<PathBuf> {
    links::clean(path).parent().map(Path::to_path_buf)
}

/// One plan for each entry, since each is carried out at its own place in the run.
fn singly(mut plan: links::Plan) -> Vec<links::Plan> {
    let entries = std::mem::take(&mut plan.entries);
    entries.into_iter().map(|entry| plan.with(vec![entry])).collect()
}

pub fn path_of(target: &str, home: &Path) -> PathBuf {
    links::clean(&expand_home(Path::new(target), home))
}

/// The same for a file.
pub fn told_of_file(text: String, error: &FileError) -> String {
    match error {
        FileError::Exposes(_) => error.to_string(),
        FileError::Link(error) => told(text, error),
        FileError::Document(_)
        | FileError::Change(_)
        | FileError::ReadRecords(_)
        | FileError::SaveRecords(_)
        | FileError::ClaimLeft { .. }
        | FileError::AsideTaken(_)
        | FileError::Io { .. } => format!("{text}: {error}"),
    }
}
