//! The addresses of one decided file, and what they add up to.

use std::collections::{BTreeMap, BTreeSet};

use rig_config::Mode;
use rig_domain::{Decided, Decision, Kept};
use rig_native::doc;

use crate::outcome::{Address, Addresses, AppChanged, Effect, Outcome, State, Why};
use crate::render::Rendering;
use crate::store::Held;

/// What a decision was made of and what it came to, values and secrets included.
pub(crate) struct Facts {
    pub answers: Vec<Decided<doc::Path, Held>>,
    pub why: BTreeMap<doc::Path, Why>,
    /// The addresses that have a record.
    pub recorded: BTreeSet<doc::Path>,
    /// The keys of the file as it was read.
    pub tree: Option<doc::Value>,
    pub rendering: Rendering,
    pub live: Option<Vec<u8>>,
    /// The content after the decision, or `None` for no file.
    pub content: Option<Vec<u8>>,
    pub hides: bool,
}

/// Why nothing that was decided happened.
#[derive(Clone, Copy, PartialEq, Eq)]
pub(crate) enum Undone {
    Raced,
    NotApplied,
}

impl Facts {
    /// The addresses that ended other than quietly in step.
    pub fn addresses(&self) -> Vec<Address<doc::Path>> {
        self.after(None)
    }

    fn after(&self, undone: Option<Undone>) -> Vec<Address<doc::Path>> {
        let address = |answer: &Decided<doc::Path, Held>| {
            let effect = match (&answer.decision, undone) {
                (Decision::Keep(_) | Decision::Nothing, _) | (_, None) => {
                    Effect::of(&answer.decision)?
                }
                (_, Some(Undone::Raced)) => Effect::Raced,
                (_, Some(Undone::NotApplied)) => Effect::NotApplied,
            };
            let why = self.why.get(&answer.key).copied();
            Some(Address { name: answer.key.clone(), effect, why })
        };
        self.answers.iter().filter_map(address).collect()
    }

    pub fn sum_up(&self, outcome: &mut Outcome, undone: Option<Undone>, overwrite: bool) {
        let addresses = self.after(undone);
        let effects: Vec<Effect> = addresses.iter().map(|address| address.effect).collect();
        outcome.state = match undone {
            Some(Undone::Raced) => State::Raced,
            Some(Undone::NotApplied) => State::NotApplied,
            None => state_of(&effects, self.live.is_some(), self.tree.is_some(), overwrite),
        };
        outcome.app_changed = self.app_changed(&outcome.target);
        outcome.addresses = Addresses::new(addresses, self.hides);
    }

    fn app_changed(&self, target: &str) -> Vec<AppChanged> {
        let changed = |answer: &Decided<doc::Path, Held>| {
            let conflict = match &answer.decision {
                Decision::Keep(Kept::ChangedOutside) => false,
                Decision::Keep(Kept::Conflict) => true,
                Decision::Keep(Kept::InTheWay | Kept::Blocked)
                | Decision::Write { .. }
                | Decision::Adopt(_)
                | Decision::InStep(_)
                | Decision::GiveBack(_)
                | Decision::Release
                | Decision::Abandon
                | Decision::Nothing => return None,
            };
            let choices = match self.rendering.mode(&answer.key)? {
                Mode::Sync(choices) => choices,
                Mode::Enforce | Mode::Local => return None,
            };
            let Held::Key(value) = answer.seen.live()? else { return None };
            Some(AppChanged {
                target: target.into(),
                key: answer.key.clone(),
                allowed: choices.allow(value),
                value: value.clone(),
                conflict,
            })
        };
        self.answers.iter().filter_map(changed).collect()
    }
}

fn state_of(effects: &[Effect], had_file: bool, by_key: bool, overwrite: bool) -> State {
    let wrote = effects.iter().any(|effect| matches!(effect, Effect::Wrote { .. }));
    let kept = effects.iter().any(|effect| matches!(effect, Effect::Kept(_)));
    if wrote && !had_file {
        State::Created
    } else if kept && by_key {
        State::KeptLeaves
    } else if effects.contains(&Effect::Kept(Kept::ChangedOutside)) {
        State::AppEdited
    } else if kept {
        State::Waiting
    } else if wrote && overwrite {
        State::Overwritten
    } else if wrote {
        State::Updated
    } else if effects.contains(&Effect::GaveBack) {
        State::GaveBack
    } else {
        State::InStep
    }
}
