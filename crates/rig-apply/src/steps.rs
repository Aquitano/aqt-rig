//! The steps the calls declare, and the undo of those that are no longer declared.

use std::collections::{BTreeMap, BTreeSet};

use rig_config::{Call, CallKind, Decision, Filled, Known, Waits, Withheld};
use rig_files::Why;
use rig_state::{InstalledStep, RecordedAction, State, StepChange, StepOutcome, update};
use rig_tools::{CommandFailed, Env, Outcome, Step};

use crate::item::{self, Item, Kind, Reason};
use crate::links::path_of;
use crate::report::{Gap, Level};
use crate::run::{Calls, Point, Run, Stopped};
use crate::text::list;

/// What the machine remembers of steps, as this run leaves it.
pub struct Steps {
    /// The steps whose undo apply may run.
    pub installed: Vec<InstalledStep>,
    /// What `unchanged()` checks found when their steps last succeeded.
    hashes: BTreeMap<String, String>,
    /// The hashes this run changes, and those it drops.
    new_hashes: BTreeMap<String, Option<String>>,
    /// The steps whose undo waits for a run by hand: those of the last run, until this one decides.
    pub undo_waiting: Vec<String>,
}

impl Steps {
    pub fn new(before: &State, undo_waiting: Vec<String>) -> Self {
        Self {
            installed: before.installed.clone(),
            hashes: before.unchanged.clone(),
            new_hashes: BTreeMap::new(),
            undo_waiting,
        }
    }

    /// Puts the steps and their hashes into the state, both at once: one without the other would let
    /// an `unchanged()` check pass that should fail.
    pub fn put(&self, state: &mut State) {
        state.installed = self.installed.clone();
        for (name, hash) in &self.new_hashes {
            match hash {
                Some(hash) => state.unchanged.insert(name.clone(), hash.clone()),
                None => state.unchanged.remove(name),
            };
        }
    }

    fn drop_hash(&mut self, name: &str) {
        self.hashes.remove(name);
        self.new_hashes.insert(name.into(), None);
    }

    /// Names again each undo that waited before this run, of the records an interrupt kept from
    /// being undone.
    fn keep_waiting(&mut self, before: &[String], at: std::ops::Range<usize>) {
        for InstalledStep { name, .. } in self.installed.get(at).unwrap_or_default() {
            if before.contains(name) && !self.undo_waiting.contains(name) {
                self.undo_waiting.push(name.clone());
            }
        }
    }
}

/// A step the plan declares, with whether it holds here.
#[derive(Clone, Copy)]
struct Declared<'c> {
    step: &'c rig_config::Step,
    /// It holds, or cannot be told yet.
    may_hold: bool,
}

/// Whether a declared step gets the environment of a record.
#[derive(Clone, Copy, PartialEq, Eq)]
enum SameEnv {
    Yes,
    No,
    /// A value is not known, so only a later run can tell.
    Waits,
}

/// What becomes of the record of a step.
enum Fate {
    /// Its step is declared.
    Stays,
    /// Another profile installed it, and this one declares the same step.
    Moves,
    /// Only a later run can tell.
    Waits,
    Released(Why),
}

/// The steps of a plan.
struct Plan<'c> {
    profile: &'c str,
    known: &'c Known,
    steps: Vec<Declared<'c>>,
}

impl<'c> Plan<'c> {
    fn new(calls: &'c Calls<'_>) -> Self {
        let steps = calls.plan.calls.iter().zip(&calls.verdicts);
        let steps = steps.filter_map(|(call, verdict)| match &call.kind {
            CallKind::Step(step) => {
                let may_hold = !matches!(verdict, Decision::DoesNotHold(_));
                Some(Declared { step, may_hold })
            }
            CallKind::Link(_) | CallKind::File(_) | CallKind::Clean(_) => None,
        });
        let steps = steps.collect();
        Self { profile: &calls.plan.profile, known: &calls.values.known, steps }
    }

    fn step(&self, name: &str) -> Option<Declared<'c>> {
        self.steps.iter().copied().find(|declared| declared.step.name == name)
    }

    /// A released record is never moved, since its undo is owed however the step changes later.
    fn fate(&self, record: &InstalledStep, records: &[InstalledStep]) -> Fate {
        let declared = self.step(&record.name);
        if record.profile == self.profile {
            return match declared {
                None => Fate::Released(Why::LineGone),
                Some(Declared { may_hold: false, .. }) => Fate::Released(Why::ConditionFalse),
                Some(_) => Fate::Stays,
            };
        }
        let is_taken = records.iter().any(|r| r.name == record.name && r.profile == self.profile);
        let may_move = declared.filter(|d| {
            d.may_hold && !record.released && !is_taken && is_same_command(d.step, record)
        });
        match may_move.map(|declared| self.same_env(declared.step, record)) {
            Some(SameEnv::Yes) => Fate::Moves,
            Some(SameEnv::Waits) => Fate::Waits,
            Some(SameEnv::No) | None => Fate::Released(Why::OtherProfile),
        }
    }

    fn same_env(&self, step: &rig_config::Step, record: &InstalledStep) -> SameEnv {
        if step.env.len() != record.env.len() {
            return SameEnv::No;
        }
        let mut same = SameEnv::Yes;
        for (name, value) in &step.env {
            let Some(before) = record.env.get(name) else { return SameEnv::No };
            let is_same = match self.known.text(value) {
                Ok(Filled::Public(text)) => text == *before,
                Ok(Filled::Secret(text)) => text.expose() == before,
                Err(Waits(_)) => {
                    same = SameEnv::Waits;
                    continue;
                }
            };
            if !is_same {
                return SameEnv::No;
            }
        }
        same
    }

    /// The steps the records of this profile were renamed to, by the place of the record: the one
    /// declared step without a record that is the same, when no other record could be it too.
    fn renames(&self, records: &[InstalledStep]) -> Vec<(usize, &'c str, SameEnv)> {
        let here = || records.iter().enumerate().filter(|(_, r)| r.profile == self.profile);
        let taken: BTreeSet<_> = here().map(|(_, record)| record.name.as_str()).collect();
        let candidates = |record: &InstalledStep| -> Vec<(&'c str, SameEnv)> {
            let free = self.steps.iter().filter(|declared| {
                declared.may_hold
                    && !taken.contains(declared.step.name.as_str())
                    && is_same_command(declared.step, record)
            });
            free.map(|declared| (&*declared.step.name, self.same_env(declared.step, record)))
                .filter(|(_, same)| *same != SameEnv::No)
                .collect()
        };
        let orphans: Vec<_> = here()
            .filter(|(_, record)| self.step(&record.name).is_none())
            .map(|(at, record)| (at, candidates(record)))
            .collect();
        orphans
            .iter()
            .filter_map(|(at, found)| {
                let [(name, same)] = found[..] else { return None };
                let rivals = orphans.iter().filter(|(_, o)| o.iter().any(|(n, _)| *n == name));
                (rivals.count() == 1).then_some((*at, name, same))
            })
            .collect()
    }
}

fn is_same_command(step: &rig_config::Step, record: &InstalledStep) -> bool {
    RecordedAction::from(&step.run) == record.run
        || step.undo.as_ref().is_some_and(|undo| RecordedAction::from(&undo.command) == record.undo)
}

impl Run<'_> {
    /// Undoes, latest first and before the calls, each installed step that is no longer declared for
    /// this machine. An unattended run leaves every undo, with its record as it was.
    pub fn undo_released(&mut self, calls: &Calls<'_>) -> Result<(), Stopped> {
        self.go_on()?;
        let before = std::mem::take(&mut self.steps.undo_waiting);
        let plan = Plan::new(calls);
        let waiting = self.rename_records(&plan);
        for at in (0..self.steps.installed.len()).rev() {
            let Some(record) = self.steps.installed.get(at).cloned() else { continue };
            let is_here = record.profile == plan.profile;
            if is_here && waiting.contains(&record.name) {
                continue;
            }
            let mut step = record.clone();
            let why = match plan.fate(&record, &self.steps.installed) {
                Fate::Waits => continue,
                Fate::Stays => {
                    step.released = false;
                    None
                }
                Fate::Moves => {
                    step.profile = plan.profile.into();
                    None
                }
                Fate::Released(why) => {
                    step.released = !is_here;
                    Some(why)
                }
            };
            let name = step.name.clone();
            if let Some(why) = why.filter(|_| self.is_unattended()) {
                let what = "undo waits for aqt-rig apply run by hand, since";
                self.out.say(Level::Warn, "step", format!("{name}: {what} {why}"));
                let item = Item::new(Kind::Step, &name, item::Action::Wait);
                self.out.item(item.because(Reason::UndoByHand));
                self.steps.undo_waiting.push(name);
                continue;
            }
            if let Some(kept) = self.steps.installed.get_mut(at) {
                *kept = step.clone();
            }
            if step.profile != record.profile {
                self.save_steps();
            }
            let Some(why) = why else { continue };
            if let Err(stopped) = self.go_on() {
                self.steps.keep_waiting(&before, 0..at + 1);
                return Err(stopped);
            }
            match self.run_step(|run| {
                let undone = run.undo(&step, why);
                if undone {
                    run.steps.installed.remove(at);
                } else if run.go_on().is_err() {
                    run.steps.keep_waiting(&before, at..at + 1);
                }
                run.save_steps();
            }) {
                Ok(()) => {}
                Err(stopped) => {
                    self.steps.keep_waiting(&before, 0..at);
                    return Err(stopped);
                }
            }
        }
        Ok(())
    }

    /// Gives each record of this profile the name its step has now, and returns the names of those
    /// whose step waits for a value, which wait with it.
    fn rename_records(&mut self, plan: &Plan<'_>) -> BTreeSet<String> {
        let mut waiting = BTreeSet::new();
        let mut has_renamed = false;
        for (at, name, same) in plan.renames(&self.steps.installed) {
            let Some(record) = self.steps.installed.get_mut(at) else { continue };
            if same == SameEnv::Waits {
                waiting.insert(record.name.clone());
                continue;
            }
            has_renamed = true;
            let old = std::mem::replace(&mut record.name, name.into());
            if let Some(hash) = self.steps.hashes.remove(&old) {
                self.steps.hashes.insert(name.into(), hash.clone());
                self.steps.new_hashes.extend([(name.into(), Some(hash)), (old.clone(), None)]);
            }
            let now = self.would("would now be step", "now step");
            self.out.say(Level::Info, "step", format!("{old}: {now} {name}, kept installed"));
        }
        if has_renamed {
            self.save_steps();
        }
        waiting
    }

    /// Runs the undo of a step and says whether the step is gone.
    fn undo(&mut self, step: &InstalledStep, why: Why) -> bool {
        let InstalledStep { name, undo, env, .. } = step;
        let item = |action, reason| Item::new(Kind::Step, name, action).because(reason);
        let command = undo.command();
        if self.is_preview {
            self.out.item(item(item::Action::Undo, Reason::from(why)));
            self.out.say(Level::Warn, "step", format!("{name}: would be undone, since {why}"));
            self.print_command(undo, env);
            return false;
        }
        let undone = match &command {
            Some(command) => self
                .runner
                .undo(command, env)
                .map_err(|CommandFailed { error, took }| (error.to_string(), took)),
            None => Err((format!("this release cannot run {}()", undo.kind), None)),
        };
        let mut outcome = StepOutcome::Undone;
        let took = match undone {
            Ok(took) => {
                self.out.say(Level::Ok, "step", format!("{name}: undone, since {why}"));
                Some(took)
            }
            Err((_, Some(took))) if self.is_gone(step) => {
                let what = "undo failed, but it was already gone, so its record goes";
                self.out.say(Level::Ok, "step", format!("{name}: {what}"));
                Some(took)
            }
            Err((error, took)) => {
                let what = "undo failed, the next run tries again";
                self.out.say(Level::Fail, "step", format!("{name}: {what}: {error}"));
                self.out.fail(name);
                outcome = StepOutcome::Failed;
                took
            }
        };
        if let Some(took) = took {
            self.step_changed(name, outcome, took);
        }
        if outcome == StepOutcome::Failed {
            self.out.item(item(item::Action::Fail, Reason::Error));
            return false;
        }
        self.out.item(item(item::Action::Undo, Reason::from(why)));
        self.steps.drop_hash(name);
        true
    }

    /// Whether what the step installed is gone although its undo failed. A check that cannot tell, or
    /// that an interrupt cut short, never says so.
    fn is_gone(&self, step: &InstalledStep) -> bool {
        let Some(check) = step.check.as_ref().and_then(RecordedAction::action) else {
            return false;
        };
        self.go_on().is_ok()
            && matches!(self.runner.is_present(&check, &step.env), Ok(false))
            && self.go_on().is_ok()
    }

    pub fn step_call(
        &mut self,
        calls: &Calls<'_>,
        call: &Call,
        step: &rig_config::Step,
        verdict: &Decision<'_>,
    ) {
        if self.is_held(calls, call, "step", verdict) {
            return;
        }
        let name = &step.name;
        let hash = self.steps.hashes.get(name).cloned();
        let filled = match Step::fill(step, &calls.values.known, hash) {
            Ok(filled) => filled,
            Err(Withheld::Exposes(exposed)) => {
                self.out.fail(name);
                self.call_item(call, item::Action::Fail, Reason::ExposesValue, Vec::new());
                return self.out.say(Level::Fail, "step", format!("{name}: {exposed}"));
            }
            Err(Withheld::Waits(Waits(names))) => {
                self.out.wait(name);
                let text =
                    format!("{name}: waits for {}; {}", list(&names), calls.values.hint(&names));
                self.out.say(Level::Warn, "step", text);
                return self.call_item(call, item::Action::Wait, Reason::WaitsForValues, names);
            }
        };
        let outcome = self.runner.run(&filled, self.is_preview);
        self.tell_step(step, &filled.env, &outcome);
        let is_installed = matches!(outcome, Outcome::Installed { .. });
        let mut is_changed = self.keep_installed(calls, step, filled.env, is_installed);
        if let Outcome::Installed { hash: Some(hash), .. } = outcome {
            self.steps.new_hashes.insert(name.clone(), Some(hash));
            is_changed = true;
        }
        if is_changed {
            self.save_steps();
        }
    }

    fn tell_step(&mut self, step: &rig_config::Step, env: &Env, outcome: &Outcome) {
        let name = &step.name;
        let (action, reason) = match outcome {
            Outcome::Present => (item::Action::None, None),
            Outcome::Installed { .. } | Outcome::WouldRun(_) => {
                (item::Action::Run, Some(Reason::CheckFailed))
            }
            Outcome::Unchecked => (item::Action::Skip, Some(Reason::CheckNotRun)),
            Outcome::CheckFailed(_) | Outcome::Failed { .. } => {
                (item::Action::Fail, Some(Reason::Error))
            }
        };
        self.out.item(Item::new(Kind::Step, name, action).because(reason));
        match outcome {
            Outcome::Present => self.out.say(Level::Ok, "step", format!("{name}: present")),
            Outcome::Installed { why, took, .. } => {
                self.out.say(Level::Ok, "step", format!("{name}: installed, since {why}"));
                self.step_changed(name, StepOutcome::Installed, *took);
            }
            Outcome::WouldRun(why) => {
                self.out.say(Level::Warn, "step", format!("{name}: would run, since {why}"));
                self.print_command(&(&step.run).into(), env);
            }
            Outcome::Unchecked => {
                self.out.gap(Gap::ChecksNotRun);
                let what = "unchecked, since its check runs a command of a repo aqt-rig only found in the current folder; it runs this when the check fails:";
                self.out.say(Level::Warn, "step", format!("{name}: {what}"));
                self.print_command(&(&step.run).into(), env);
            }
            Outcome::CheckFailed(error) => {
                self.out.say(Level::Fail, "step", format!("{name}: failed: {error}"));
                self.out.fail(name);
            }
            Outcome::Failed { failed, .. } => {
                self.out.say(Level::Fail, "step", format!("{name}: failed: {failed}"));
                self.out.fail(name);
                if let Some(took) = failed.took {
                    self.step_changed(name, StepOutcome::Failed, took);
                }
            }
        }
    }

    fn step_changed(&mut self, name: &str, outcome: StepOutcome, took: std::time::Duration) {
        let change = StepChange { name: name.into(), outcome, took };
        self.out.report.result.changes.steps.push(change);
    }

    /// Prints a command as written, and the names in its environment.
    fn print_command(&mut self, action: &RecordedAction, env: &Env) {
        let RecordedAction { kind, arg } = action;
        if action.command().is_some() {
            for line in arg.lines() {
                self.out.say(Level::Info, "", format!("  {}", line.trim_end_matches('\r')));
            }
        } else {
            self.out.say(Level::Info, "", format!("  {kind}({arg})"));
        }
        if !env.is_empty() {
            let names: Vec<_> = env.keys().map(String::as_str).collect();
            let text = format!("  with {} in its environment", names.join(", "));
            self.out.say(Level::Info, "", text);
        }
    }

    /// Keeps the undo of a step that aqt-rig installed, and says whether the records changed. An
    /// edited undo takes effect at once. A strict one stays with the version that ran.
    fn keep_installed(
        &mut self,
        calls: &Calls<'_>,
        step: &rig_config::Step,
        env: Env,
        is_installed: bool,
    ) -> bool {
        let profile = &calls.plan.profile;
        let records = &mut self.steps.installed;
        let at = records.iter().position(|r| r.name == step.name && r.profile == *profile);
        let Some(undo) = &step.undo else {
            return at.map(|at| records.remove(at)).is_some();
        };
        let Some(record) = at.and_then(|at| records.get_mut(at)) else {
            if is_installed {
                let mut new = InstalledStep::new(&step.name, profile, &step.run, &undo.command);
                new.env = env;
                records.push(if undo.strict { new } else { new.with_check(&step.check) });
            }
            return is_installed;
        };
        if undo.strict && !is_installed {
            // The check that passes now is no proof that the version that ran is gone.
            return record.check.take().is_some();
        }
        let before = record.clone();
        record.run = (&step.run).into();
        record.undo = RecordedAction::from(&undo.command);
        record.check = None;
        record.env = env;
        record.released = false;
        if !undo.strict {
            *record = record.clone().with_check(&step.check);
        }
        let (is_changed, has_new_undo) = (*record != before, record.undo != before.undo);
        if has_new_undo {
            let what = self.would("undo would change", "undo changed");
            self.out.say(Level::Info, "step", format!("{}: {what}", step.name));
        }
        is_changed
    }

    /// Saves the steps as the run leaves them so far, so a run that is cut off keeps them. The end of
    /// the run saves them again.
    fn save_steps(&mut self) {
        if self.is_preview {
            return;
        }
        match update(self.state, |state| self.steps.put(state)) {
            Ok(()) => (self.passed)(Point::StepsSaved),
            Err(error) => {
                let what =
                    "the records of steps could not be saved yet, the end of the run tries again";
                self.out.say(Level::Warn, "step", format!("{what}: {error}"));
            }
        }
    }

    /// Tells a call that does not hold, waits or would show a secret, and says whether it is one.
    pub fn is_held(
        &mut self,
        calls: &Calls<'_>,
        call: &Call,
        label: &'static str,
        verdict: &Decision<'_>,
    ) -> bool {
        let name = name_of(call);
        match verdict {
            Decision::Holds => return false,
            Decision::DoesNotHold(condition) => {
                self.call_item(call, item::Action::Skip, Reason::ConditionFalse, Vec::new());
                let text = format!("{name}: skipped, since {condition} does not hold here");
                self.out.say(Level::Info, label, text);
            }
            Decision::Undecided(Waits(names)) => {
                self.out.wait(name);
                let (waited, hint) = (list(names), calls.values.hint(names));
                self.call_item(call, item::Action::Wait, Reason::WaitsForValues, names.clone());
                let text = format!("{name}: waits for {waited}, which m.when needs; {hint}");
                self.out.say(Level::Warn, label, text);
            }
            Decision::Exposes(exposed) => {
                self.out.fail(name);
                self.call_item(call, item::Action::Fail, Reason::ExposesValue, Vec::new());
                self.out.say(Level::Fail, label, format!("{name}: {exposed}"));
            }
        }
        true
    }

    /// The item of a call that never reached its link, file or step.
    pub fn call_item(
        &mut self,
        call: &Call,
        action: item::Action,
        reason: Reason,
        missing: Vec<String>,
    ) {
        let (kind, folders) = match &call.kind {
            CallKind::Link(_) => (Kind::Link, Vec::new()),
            CallKind::File(_) => (Kind::File, Vec::new()),
            CallKind::Step(_) => (Kind::Step, Vec::new()),
            CallKind::Clean(clean) => (Kind::Clean, clean.folders.clone()),
        };
        let item = Item::new(kind, name_of(call), action).because(reason);
        let path = call.target().map(|target| path_of(target, &self.place.home));
        self.out.item(Item { folders, missing, path, ..item });
    }
}

fn name_of(call: &Call) -> &str {
    match &call.kind {
        CallKind::Link(link) => &link.target,
        CallKind::File(file) => &file.target,
        CallKind::Step(step) => &step.name,
        CallKind::Clean(_) => "",
    }
}
