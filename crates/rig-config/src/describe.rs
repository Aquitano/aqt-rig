//! A plan as `aqt-rig plan --json` prints it, and how two of them differ.

use std::collections::{BTreeMap, BTreeSet, HashMap};

use serde::Serialize;
use serde_json::value::RawValue;

use crate::call::{Call, CallKind, Condition, FileFormat, Os, Site, Step, listed_path};
use crate::config::{Profile, RawPlan, RawProfile, RawSystemModule};
use crate::skills::RawSkills;
use crate::text::{escape_html, quote};
use crate::value::{Data, Reference};

/// A profile before a machine gives its values.
#[derive(Clone, Debug, PartialEq, Eq, Serialize)]
pub struct ProfilePlan {
    pub profile: String,
    pub os: Os,
    pub calls: Vec<PlannedCall>,
}

/// One call. A field the kind does not have is left out.
#[derive(Clone, Debug, PartialEq, Eq, Serialize)]
pub struct PlannedCall {
    pub id: String,
    pub kind: PlannedKind,
    pub at: Site,
    #[serde(skip_serializing_if = "Vec::is_empty")]
    pub via: Vec<Site>,
    /// The whole call on one line.
    pub call: String,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub target: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub source: Option<String>,
    #[serde(skip_serializing_if = "std::ops::Not::not")]
    pub sync: bool,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub format: Option<FileFormat>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub name: Option<String>,
    #[serde(skip_serializing_if = "Vec::is_empty")]
    pub folders: Vec<String>,
    /// The names of `.env.schema` it uses.
    #[serde(skip_serializing_if = "Vec::is_empty")]
    pub env: Vec<String>,
    #[serde(skip_serializing_if = "Vec::is_empty")]
    pub when: Vec<String>,
    #[serde(skip)]
    what: String,
    #[serde(skip)]
    does: Does,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize)]
#[serde(rename_all = "lowercase")]
pub enum PlannedKind {
    Link,
    File,
    Step,
    Clean,
    /// Apply links skills after the ordered calls.
    Skills,
}

/// What a call does, wherever `rig.ts` makes it.
#[derive(Clone, Debug, PartialEq, Eq)]
enum Does {
    Call { kind: Box<CallKind>, when: Vec<Condition> },
    Skills { from: String, options: String },
}

/// How the calls of a profile differ from those of another.
#[derive(Clone, Debug, PartialEq, Eq, Serialize)]
pub struct PlanComparison {
    pub profile: String,
    pub os: Os,
    pub from: String,
    pub from_os: Os,
    pub changes: Vec<CallChange>,
}

/// The calls of one profile that differ between two builds of `rig.ts`.
#[derive(Clone, Debug, PartialEq, Eq, Serialize)]
pub struct ProfileChanges {
    pub profile: String,
    pub calls: Vec<CallChange>,
}

#[derive(Clone, Debug, PartialEq, Eq, Serialize)]
#[serde(tag = "change", rename_all = "lowercase")]
pub enum CallChange {
    Added {
        call: String,
    },
    Changed {
        call: String,
        was: String,
    },
    Removed {
        call: String,
    },
    /// The call runs right after another one now. `None` is a call that runs first.
    Moved {
        call: String,
        #[serde(skip_serializing_if = "Option::is_none")]
        after: Option<String>,
        #[serde(skip_serializing_if = "Option::is_none")]
        was_after: Option<String>,
    },
}

#[derive(Clone, Debug, PartialEq, Eq, thiserror::Error)]
pub enum CompareError {
    #[error("read what rig.ts built: {0}")]
    Plan(String),
    #[error("profile {profile}: {problem}")]
    Call { profile: String, problem: String },
}

/// Compares what two builds of `rig.ts` ask for, profile by profile, and the system of each host. Where a call is made in the
/// TypeScript is no part of it.
pub fn compare_plans(
    before: &RawValue,
    after: &RawValue,
) -> Result<Vec<ProfileChanges>, CompareError> {
    let (before, after) = (read_plan(before)?, read_plan(after)?);
    let systems = compare_systems(&before, &after);
    let (before, after) = (describe_all(before)?, describe_all(after)?);
    let names: BTreeSet<_> = before.keys().chain(after.keys()).collect();
    let none = Vec::new();
    let changes = names.into_iter().map(|profile| {
        let calls = |plans: &BTreeMap<String, Vec<PlannedCall>>| {
            plans.get(profile).unwrap_or(&none).clone()
        };
        let calls = compare_calls(&calls(&before), &calls(&after));
        ProfileChanges { profile: profile.clone(), calls }
    });
    Ok(changes.chain(systems).filter(|changes| !changes.calls.is_empty()).collect())
}

fn read_plan(plan: &RawValue) -> Result<RawPlan, CompareError> {
    serde_json::from_str(plan.get()).map_err(|error| CompareError::Plan(error.to_string()))
}

/// What changes for root on each host, one entry for each file, step and package list.
fn compare_systems(before: &RawPlan, after: &RawPlan) -> Vec<ProfileChanges> {
    let hosts: BTreeSet<_> = before.systems.keys().chain(after.systems.keys()).collect();
    let compare = |host: &String| {
        let (old, new) = (system_calls(before, host), system_calls(after, host));
        let keys: BTreeSet<_> = old.keys().chain(new.keys()).collect();
        let calls = keys.into_iter().filter_map(|key| match (old.get(key), new.get(key)) {
            (None, Some(call)) => Some(CallChange::Added { call: call.clone() }),
            (Some(call), None) => Some(CallChange::Removed { call: call.clone() }),
            (Some(was), Some(call)) if was != call => {
                Some(CallChange::Changed { call: call.clone(), was: was.clone() })
            }
            (Some(_), Some(_)) | (None, None) => None,
        });
        ProfileChanges { profile: format!("system of {host}"), calls: calls.collect() }
    };
    hosts.into_iter().map(compare).collect()
}

/// The calls of the system modules of a host as text, by what tells each from the others.
fn system_calls(plan: &RawPlan, host: &str) -> BTreeMap<String, String> {
    let mut calls = BTreeMap::new();
    for (place, module) in plan.systems.get(host).into_iter().flatten().enumerate() {
        let RawSystemModule { name, changes, calls: made } = module;
        calls.insert(format!("{name} {place}"), format!("{changes} {name}"));
        for (at, call) in made.iter().enumerate() {
            let own = ["path", "name"].into_iter().find_map(|key| call.get(key)?.as_str());
            let key = own.map_or_else(|| at.to_string(), str::to_owned);
            calls.insert(format!("{name} {place} {key}"), format!("{name}: {call}"));
        }
    }
    calls
}

fn describe_all(raw: RawPlan) -> Result<BTreeMap<String, Vec<PlannedCall>>, CompareError> {
    let describe = |(name, raw): (String, RawProfile)| {
        let calls = raw.calls.into_iter().map(|call| {
            call.read().map_err(|problem| CompareError::Call { profile: name.clone(), problem })
        });
        let calls = calls.collect::<Result<Vec<_>, _>>()?;
        Ok((name, describe_calls(&calls, &raw.skills)))
    };
    raw.homes().map(describe).collect()
}

fn describe_calls(calls: &[Call], skills: &[RawSkills]) -> Vec<PlannedCall> {
    calls.iter().map(PlannedCall::new).chain(skills.iter().map(PlannedCall::skills)).collect()
}

impl ProfilePlan {
    pub(crate) fn new(name: &str, os: Os, profile: &Profile) -> Self {
        let calls = describe_calls(&profile.calls, &profile.raw_skills);
        Self { profile: name.into(), os, calls }
    }

    /// Whether a call has a target that `is_meant`. A call that links skills names only their folder, so
    /// none counts here: [`crate::Config::repo_links`] names each skill.
    pub fn declares(&self, is_meant: impl Fn(&str) -> bool) -> bool {
        self.at(&is_meant).next().is_some()
    }

    /// Whether both plans say the same about the targets that `is_meant`, skills left out as above.
    pub fn is_same_at(&self, other: &Self, is_meant: impl Fn(&str) -> bool) -> bool {
        self.at(&is_meant).map(|call| &call.does).eq(other.at(&is_meant).map(|call| &call.does))
    }

    fn at(&self, is_meant: &impl Fn(&str) -> bool) -> impl Iterator<Item = &PlannedCall> {
        let calls = self.calls.iter().filter(|call| call.kind != PlannedKind::Skills);
        calls.filter(move |call| call.target.as_deref().is_some_and(is_meant))
    }

    pub fn compare(&self, from: &Self) -> PlanComparison {
        PlanComparison {
            profile: self.profile.clone(),
            os: self.os,
            from: from.profile.clone(),
            from_os: from.os,
            changes: compare_calls(&from.calls, &self.calls),
        }
    }
}

impl PlannedCall {
    fn new(call: &Call) -> Self {
        let what = call.what();
        let env: BTreeSet<_> =
            call.references().into_iter().filter_map(Reference::env_name).collect();
        let mut planned = Self {
            id: call.id.clone(),
            kind: PlannedKind::Clean,
            at: call.at.clone(),
            via: call.via.clone(),
            call: what.clone(),
            target: call.target().map(String::from),
            source: None,
            sync: false,
            format: None,
            name: None,
            folders: Vec::new(),
            env: env.into_iter().map(String::from).collect(),
            when: call.when.iter().map(ToString::to_string).collect(),
            what,
            does: Does::Call { kind: Box::new(call.kind.clone()), when: call.when.clone() },
        };
        match &call.kind {
            CallKind::Link(link) => {
                planned.kind = PlannedKind::Link;
                planned.call += &format!(" to {}", listed_path(&link.source));
                planned.call += if link.sync { ", sync: true" } else { "" };
                planned.source = Some(link.source.clone());
                planned.sync = link.sync;
            }
            CallKind::File(file) => {
                planned.kind = PlannedKind::File;
                planned.call += &format!(", {}: {}", file.format, file.content);
                planned.format = Some(file.format);
            }
            CallKind::Step(step) => {
                planned.kind = PlannedKind::Step;
                planned.call += &format!(": {}", describe_step(step));
                planned.name = Some(step.name.clone());
            }
            CallKind::Clean(clean) => planned.folders.clone_from(&clean.folders),
        }
        if !planned.when.is_empty() {
            planned.call += &format!(", when {}", planned.when.join(" and "));
        }
        planned
    }

    fn skills(call: &RawSkills) -> Self {
        let from = call.from.clone();
        let options = call.options.as_ref().and_then(|json| serde_json::from_str(json.get()).ok());
        let mut options: serde_json::Value = options.unwrap_or_else(|| serde_json::json!({}));
        options.sort_all_objects();
        let options = escape_html(&options.to_string());
        let what = format!("skills {}", call.dir);
        Self {
            id: format!("skills:{}", call.dir),
            kind: PlannedKind::Skills,
            at: call.at.clone(),
            via: Vec::new(),
            call: format!("{what} from {}: {options}", listed_path(&from)),
            target: Some(call.dir.clone()),
            source: None,
            sync: false,
            format: None,
            name: None,
            folders: Vec::new(),
            env: Vec::new(),
            when: Vec::new(),
            what,
            does: Does::Skills { from, options },
        }
    }

    /// The keys a part of a file sets at the top, which tell it from the other parts of the file.
    fn keys(&self) -> Vec<&str> {
        let Does::Call { kind, .. } = &self.does else { return Vec::new() };
        let CallKind::File(file) = &**kind else { return Vec::new() };
        let Data::Object(members) = &file.content.data else { return Vec::new() };
        let mut keys: Vec<_> = members.iter().map(|(key, _)| key.as_str()).collect();
        keys.sort_unstable();
        keys
    }
}

fn describe_step(step: &Step) -> String {
    let mut parts = vec![format!("check {}", step.check), format!("run {}", step.run)];
    if let Some(undo) = &step.undo {
        parts.push(format!("undo {} {}", undo.command.shell.name(), quote(&undo.command.text)));
        parts.extend(undo.strict.then(|| "strictUndo".into()));
    }
    parts.extend(step.env.iter().map(|(name, value)| format!("env {name}={value}")));
    parts.join(", ")
}

fn compare_calls(before: &[PlannedCall], after: &[PlannedCall]) -> Vec<CallChange> {
    let pairs = Pairs::new(before, after);
    let mut changes = Vec::new();
    for (j, now) in by_target(after) {
        let call = now.call.clone();
        match pairs.from[j].map(|i| &before[i]) {
            None => changes.push(CallChange::Added { call }),
            Some(was) if was.does != now.does => {
                changes.push(CallChange::Changed { call, was: was.call.clone() });
            }
            Some(_) => {}
        }
    }
    for (i, was) in by_target(before) {
        if pairs.to[i].is_none() {
            changes.push(CallChange::Removed { call: was.call.clone() });
        }
    }
    changes.extend(pairs.moved(before, after));
    changes
}

fn by_target(calls: &[PlannedCall]) -> Vec<(usize, &PlannedCall)> {
    let mut order: Vec<_> = calls.iter().enumerate().collect();
    order.sort_by(|(_, a), (_, b)| a.what.cmp(&b.what));
    order
}

/// Which call of one plan is which of another, by position.
struct Pairs {
    to: Vec<Option<usize>>,
    from: Vec<Option<usize>>,
}

impl Pairs {
    /// A file may have several parts. A call that did not change is paired first, then a part that
    /// sets the same keys, and then the rest in their order.
    fn new(before: &[PlannedCall], after: &[PlannedCall]) -> Self {
        let mut pairs = Self { to: vec![None; before.len()], from: vec![None; after.len()] };
        let same_part: [fn(&PlannedCall, &PlannedCall) -> bool; 3] =
            [|a, b| a.does == b.does, |a, b| a.keys() == b.keys(), |_, _| true];
        for same_part in same_part {
            for (j, now) in after.iter().enumerate() {
                if pairs.from[j].is_some() {
                    continue;
                }
                let free = |(i, was): &(usize, &PlannedCall)| {
                    pairs.to[*i].is_none() && was.what == now.what && same_part(was, now)
                };
                if let Some((i, _)) = before.iter().enumerate().find(free) {
                    (pairs.to[i], pairs.from[j]) = (Some(j), Some(i));
                }
            }
        }
        pairs
    }

    /// The fewest calls whose move explains the new order.
    fn moved(&self, before: &[PlannedCall], after: &[PlannedCall]) -> Vec<CallChange> {
        let mut order = Vec::new();
        let mut was_after = vec![None; after.len()];
        let mut previous = None;
        for (was, to) in before.iter().zip(&self.to) {
            if let Some(j) = to.filter(|_| was.kind != PlannedKind::Skills) {
                order.push(j);
                was_after[j] = previous.replace(was.what.clone());
            }
        }
        let kept = longest_in_order(&order);
        let mut changes = Vec::new();
        let mut previous = None;
        for (j, now) in after.iter().enumerate() {
            if self.from[j].is_none() || now.kind == PlannedKind::Skills {
                continue;
            }
            let after = previous.replace(now.what.clone());
            if !kept.contains(&j) {
                let was_after = was_after[j].take();
                changes.push(CallChange::Moved { call: now.call.clone(), after, was_after });
            }
        }
        changes
    }
}

/// The longest run of positions that already ascend, taking the earliest end for each length.
fn longest_in_order(order: &[usize]) -> Vec<usize> {
    // For each length the smallest end of such a run, and for each position the one before it.
    let mut ends: Vec<usize> = Vec::new();
    let mut before = HashMap::new();
    for position in order {
        let length = ends.partition_point(|end| end < position);
        before.insert(
            *position,
            length.checked_sub(1).and_then(|shorter| ends.get(shorter).copied()),
        );
        match ends.get_mut(length) {
            Some(end) => *end = *position,
            None => ends.push(*position),
        }
    }
    std::iter::successors(ends.last().copied(), |at| before.get(at).copied().flatten()).collect()
}
