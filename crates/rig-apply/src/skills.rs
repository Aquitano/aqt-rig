//! The links from the skills folders of agents to the skills of the repo.

use std::collections::{BTreeMap, BTreeSet};
use std::path::{Path, PathBuf};

use rig_config::Config;
use rig_native::atomic::{KEPT, with_suffix};
use rig_native::links::{self, Action, Found, LinkError, Outcome, Seen, display};
use rig_native::process;
use rig_native::records::LinkRecord;
use rig_state::{
    AgentFolder, AgentSkills, Held, LinkAction, SkillAction, SkillChange, SkillPlan, SkillRecords,
    State, UnreadableFolder, Verdict, skill_records, update,
};
use rig_tools::Place;

use crate::item::{self, Item, Kind, Reason};
use crate::links::{change_of, in_the_way, is_failed, is_real, records_after};
use crate::report::{Gap, Level};
use crate::run::{Calls, Point, Run, Stopped};
use crate::text::list;

/// The skill links, as far as the run got.
#[derive(Default)]
pub struct Skills {
    /// The saved records this run may change.
    pub recorded: SkillRecords,
    /// What a yes covers: what was in the way when the question was asked.
    agreed: BTreeMap<PathBuf, (Found, Seen)>,
    /// The records this run leaves, once it decided them.
    decided: Option<Vec<LinkRecord>>,
    /// A folder of the layout of a release before 0.8 could not be read, so a later run needs it.
    keeps_layout: bool,
}

impl Skills {
    /// Keeps what stood in the way of the links that a yes covers.
    pub fn agree(&mut self, plan: links::Plan, agreed: &BTreeSet<PathBuf>) {
        for entry in plan.entries {
            if let Action::InTheWay(found) = entry.action
                && agreed.contains(&entry.path)
            {
                self.agreed.insert(entry.path, (found, entry.seen));
            }
        }
    }

    /// Saves the records the run decided, which replace the layout of a release before 0.8 once each
    /// of its folders was read.
    pub fn put(&self, state: &mut State) {
        if let Some(records) = &self.decided {
            state.skill_links = records.clone();
            if !self.keeps_layout {
                state.skills = None;
            }
        }
    }
}

/// What happened to the links of one agent.
#[derive(Default)]
struct Counted {
    linked: usize,
    new: usize,
    moved: usize,
    in_the_way: Vec<String>,
    not_linked: Vec<String>,
}

/// Which skills of a config a machine links, and where.
pub fn skill_plan(place: &Place, config: &Config, profile: &str) -> Result<SkillPlan, String> {
    let folders = config.skills(Some(profile)).map_err(|error| error.to_string())?;
    let variable = |name: &str| place.environment.get(name);
    let path = process::tool_path(&place.home, variable);
    let has = |command: &str| process::find(command.as_ref(), &path, variable).is_some();
    SkillPlan::new(&place.home, config.tree(), folders, has).map_err(|error| error.to_string())
}

impl Run<'_> {
    /// The skill links as they stand before the calls, for the one question. Which skill an agent
    /// gets is decided again after the calls, since a step may install a command that a skill needs.
    pub fn expected_skill_links(&mut self, calls: &Calls<'_>) -> Result<links::Plan, Stopped> {
        let plan = skill_plan(self.place, calls.config, &calls.plan.profile);
        let wants = plan.map(|plan| plan.wants(&self.place.home)).unwrap_or_default();
        let recorded = self.skills.recorded.records.clone();
        self.plan_links(&wants, &recorded, true)
    }

    pub fn skill_links(&mut self, config: &Config, profile: &str) -> Result<(), Stopped> {
        let home = &self.place.home;
        let skills = match skill_plan(self.place, config, profile) {
            Ok(skills) => skills,
            Err(error) => {
                self.out.gap(Gap::SkillsUnread);
                self.out.say(Level::Fail, "skills", error);
                self.out.fail("skills");
                return Ok(());
            }
        };
        let recorded = std::mem::take(&mut self.skills.recorded);
        self.skills.keeps_layout = !recorded.unreadable.is_empty();
        let Held { decided, held, outside, unreadable } = skills.hold(recorded, home);
        for folder in outside {
            let target = display(&folder, home);
            let what = "leads out of the home folder through a link, so aqt-rig changes nothing in it; make the link on its way lead into the home folder, or remove by hand the skill links aqt-rig made there and move back what they replaced";
            self.out.say(Level::Fail, "skills", format!("{target}: {what}"));
            let item = Item::new(Kind::SkillsFolder, target, item::Action::Fail);
            self.out.item(item.because(Reason::OutsideHome).at(folder));
            self.out.fail("skills");
        }
        for UnreadableFolder { path, error } in unreadable {
            self.tell_unreadable(None, &path, &error);
        }
        let mut plan = self.plan_links(&skills.wants(home), &decided, true)?;
        let (mut asked, mut others) = (Vec::new(), Vec::new());
        for mut entry in std::mem::take(&mut plan.entries) {
            match self.skills.agreed.remove(&entry.path) {
                Some((found, seen)) if in_the_way(&entry.action) == Some(&found) => {
                    entry.seen = seen;
                    asked.push(entry);
                }
                Some(_) | None => others.push(entry),
            }
        }
        let is_settled =
            asked.is_empty() && others.iter().all(|entry| matches!(entry.action, Action::InPlace));
        if !self.is_preview {
            self.claim_skill_links(&plan, &mut asked, &mut others);
        }
        let mut outcomes = self.execute(plan.with(asked), true);
        outcomes.extend(self.execute(plan.with(others), false));
        if !self.is_preview {
            (self.passed)(Point::LinksMade);
            let mut records = records_after(true, &outcomes, &decided);
            records.extend(held);
            // No claim was saved and no record changes, so the state holds these already.
            let is_saved =
                is_settled && self.before.skills.is_none() && self.before.skill_links == records;
            self.skills.decided = Some(records);
            let saved =
                if is_saved { Ok(()) } else { update(self.state, |state| self.skills.put(state)) };
            match saved {
                Ok(()) => (self.passed)(Point::SkillsSaved),
                Err(error) => {
                    let what = "the records of the skill links wait for the end of the run";
                    self.out.say(Level::Warn, "skills", format!("{what}: {error}"));
                }
            }
        }
        self.tell_skills(&skills, &outcomes);
        Ok(())
    }

    /// Makes the skill links the last apply made and nothing else. It removes none and changes no
    /// record.
    pub fn recorded_skill_links(&mut self) -> Result<(), Stopped> {
        let (home, repo) = (&self.place.home, &self.place.repo.path);
        let skills = SkillPlan::of_records(skill_records(&self.before, home), home, repo)?;
        let plan = self.plan_links(&skills.wants(home), &[], true)?;
        let outcomes = self.execute(plan, false);
        self.tell_skills(&skills, &outcomes);
        Ok(())
    }

    /// Saves the records of the new links and of those a yes puts in place of something, before any
    /// is made. A link that replaces a recorded one is left out, since that record names the source
    /// of the link that is still there. Links whose records cannot be saved are not made.
    fn claim_skill_links(
        &mut self,
        plan: &links::Plan,
        asked: &mut Vec<links::Entry>,
        others: &mut Vec<links::Entry>,
    ) {
        let is_new = |entry: &links::Entry| {
            matches!(entry.action, Action::Create) && plan.refusal(entry).is_ok()
        };
        asked.retain_mut(|entry| {
            if !in_the_way(&entry.action).is_some_and(is_real) {
                return true;
            }
            let chosen = entry.choose_backup();
            if let Err(error) = &chosen {
                let what = "nothing replaced, there is no place to move what is in the way";
                self.tell_not_linked(entry, &format!("{what}: {error}"));
            }
            chosen.is_ok()
        });
        let claims: Vec<_> =
            asked.iter().chain(others.iter().filter(|entry| is_new(entry))).collect();
        if claims.is_empty() {
            return;
        }
        let of_skills = |state: &mut State| std::mem::take(&mut state.skill_links);
        let put = |state: &mut State, links| state.skill_links = links;
        let error = match self.claim(&claims, of_skills, put) {
            Ok(()) => return (self.passed)(Point::LinksClaimed),
            Err(error) => error,
        };
        for entry in claims {
            let what = "nothing linked or replaced, the record of the link could not be saved";
            self.tell_not_linked(entry, &format!("{what}: {error}"));
        }
        asked.clear();
        others.retain(|entry| !is_new(entry));
    }

    fn tell_not_linked(&mut self, entry: &links::Entry, why: &str) {
        let target = &entry.target;
        self.out.say(Level::Fail, "skills", format!("{target}: {why}"));
        let item = Item::new(Kind::Skill, target, item::Action::Fail);
        self.out.item(item.because(Reason::Error).at(&entry.path));
        self.out.fail(target);
    }

    fn tell_unreadable(&mut self, agent: Option<&str>, folder: &Path, error: &LinkError) {
        let target = display(folder, &self.place.home);
        let what = "cannot be looked at, so nothing in it changed";
        self.out.say(Level::Fail, "skills", format!("{target}: {what}: {error}"));
        let item = Item::new(Kind::SkillsFolder, target, item::Action::Fail);
        self.out.item(item.because(Reason::Unreadable).at(folder).of_agent(agent));
        self.out.fail("skills");
    }

    fn tell_skills(&mut self, plan: &SkillPlan, outcomes: &[Outcome]) {
        let home = &self.place.home;
        let mut wanted: BTreeMap<&Path, &Outcome> = BTreeMap::new();
        let mut unlinked: BTreeMap<String, usize> = BTreeMap::new();
        let mut folders = Vec::new();
        for outcome in outcomes {
            let path = &outcome.entry.path;
            if outcome.entry.source.is_some() {
                wanted.insert(path, outcome);
                continue;
            }
            let folder = path.parent().unwrap_or(path);
            let agent = plan.agents.iter().find(|agent| links::same_path(&agent.path, folder));
            let agent = agent.map(|agent| agent.name.as_str());
            if !self.tell_released_skill(agent, outcome) {
                continue;
            }
            let who = agent.map_or_else(|| display(folder, home), String::from);
            if agent.is_none() && !unlinked.contains_key(&who) {
                folders.push(who.clone());
            }
            *unlinked.entry(who).or_default() += 1;
        }
        for agent in &plan.agents {
            let unlinked = unlinked.get(&agent.name).copied().unwrap_or_default();
            self.tell_agent(agent, &wanted, unlinked);
        }
        for folder in folders {
            let n = unlinked.get(&folder).copied().unwrap_or_default();
            let what = self.would("to unlink", "unlinked");
            self.out.say(Level::Ok, "skills", format!("{folder}: {n} {what}"));
        }
    }

    /// Tells what became of a recorded link that is no longer wanted, when that is more than its
    /// removal, and gives whether it went or would go.
    fn tell_released_skill(&mut self, agent: Option<&str>, outcome: &Outcome) -> bool {
        let entry = &outcome.entry;
        let name = entry.path.file_name().unwrap_or_default().to_string_lossy();
        self.skill_changed(agent, &name, outcome);
        self.out.item(Item::of_link(Kind::Skill, outcome).of_agent(agent));
        let is_stale = matches!(entry.action, Action::RemoveStale);
        let is_ok = outcome.error().is_none();
        if !is_stale || entry.restore.is_some() || !is_ok {
            let (mut level, text) = self.describe_link(outcome);
            if is_failed(outcome) {
                level = Level::Fail;
                self.out.fail(&entry.target);
            }
            self.out.say(level, "skills", format!("{}: {text}", entry.target));
        }
        outcome.removed || self.is_preview && is_stale && is_ok
    }

    fn skill_changed(&mut self, agent: Option<&str>, skill: &str, outcome: &Outcome) {
        let Some(change) = change_of(outcome).filter(|_| !self.is_preview) else { return };
        self.out.report.result.changes.skills.push(SkillChange {
            action: match change.action {
                LinkAction::Made => SkillAction::Linked,
                LinkAction::Removed => SkillAction::Unlinked,
            },
            agent: agent.map(String::from),
            skill: skill.into(),
            path: change.path,
            moved_to: change.moved_to,
        });
    }

    fn tell_agent(
        &mut self,
        agent: &AgentFolder,
        outcomes: &BTreeMap<&Path, &Outcome>,
        unlinked: usize,
    ) {
        let home = &self.place.home;
        let AgentFolder { name, path, skills } = agent;
        let skills = match skills {
            AgentSkills::Decided(skills) => skills,
            AgentSkills::Unreadable(error) => {
                return self.tell_unreadable(Some(name), path, error);
            }
            AgentSkills::Blocked(target) => {
                let (at, target) = (path.display(), target.display());
                let what = format!("{at} is a link to {target}, not a folder; no skill linked");
                self.out.say(Level::Fail, "skills", format!("{name}: {what}"));
                let item = Item::new(Kind::SkillsFolder, display(path, home), item::Action::Fail);
                let item = item.because(Reason::FolderIsLink).at(path);
                self.out.item(item.of_agent(Some(name)));
                self.out.fail("skills");
                return;
            }
        };
        let mut counted = Counted::default();
        for skill in skills {
            match &skill.verdict {
                Verdict::Excluded => {}
                Verdict::CommandMissing(command) => {
                    let target = display(&skill.path, home);
                    let item = Item::new(Kind::Skill, target, item::Action::Skip);
                    let item = item.because(Reason::CommandMissing).at(&skill.path);
                    self.out.item(item.of_agent(Some(name)));
                    let why = format!("command {command} not on the tool path");
                    counted.not_linked.push(format!("{} ({why})", skill.name));
                }
                Verdict::Link => {
                    if let Some(outcome) = outcomes.get(&*links::clean(&skill.path)) {
                        self.count_skill(name, &skill.name, outcome, &mut counted);
                    } else if self.leaves(&skill.path) {
                        let target = display(&skill.path, home);
                        let text = format!("{target}: left as it is for the Argus worker");
                        self.out.say(Level::Info, "skills", text);
                    }
                }
            }
        }
        let Counted { linked, new, moved, in_the_way, not_linked } = counted;
        let mut text = format!("{name}: {linked} linked");
        if new > 0 {
            text = format!("{text}, {new} {}", self.would("to link", "newly linked"));
        }
        if unlinked > 0 {
            text = format!("{text}, {unlinked} {}", self.would("to unlink", "unlinked"));
        }
        self.out.say(Level::Ok, "skills", text);
        if !in_the_way.is_empty() {
            let what = list(&in_the_way);
            let text = format!(
                "{name}: in the way, kept: {what}; apply in a terminal asks to replace them"
            );
            self.out.say(Level::Warn, "skills", text);
        }
        if moved > 0 {
            let aside = display(&with_suffix(path, KEPT), home);
            let text = format!("{name}: {moved} in the way moved to {aside}");
            self.out.say(Level::Info, "skills", text);
        }
        if !not_linked.is_empty() {
            let text = format!("{name}: not linked: {}", list(&not_linked));
            self.out.say(Level::Info, "skills", text);
        }
    }

    fn count_skill(&mut self, agent: &str, skill: &str, outcome: &Outcome, counted: &mut Counted) {
        self.skill_changed(Some(agent), skill, outcome);
        self.out.item(Item::of_link(Kind::Skill, outcome).of_agent(Some(agent)));
        counted.moved += usize::from(outcome.moved.is_some());
        if let Some(error) = outcome.error() {
            self.out.say(Level::Fail, "skills", format!("{agent}/{skill}: {error}"));
            self.out.fail(format!("skill {agent}/{skill}"));
            return;
        }
        match &outcome.entry.action {
            Action::InPlace => counted.linked += 1,
            Action::InTheWay(found) if !outcome.replaced => {
                self.out.in_the_way(&outcome.entry.path);
                let named = format!("{skill} ({found})");
                // A list shows only its first names, so what a yes moves comes first.
                let at = if is_real(found) { 0 } else { counted.in_the_way.len() };
                counted.in_the_way.insert(at, named);
            }
            Action::SourceMissing => {}
            Action::Create
            | Action::Relink
            | Action::InTheWay(_)
            | Action::RemoveDead
            | Action::RemoveStale
            | Action::Forget
            | Action::MoveBack
            | Action::Unreadable(_) => counted.new += 1,
        }
    }
}
