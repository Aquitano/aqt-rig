/// A value a store holds. Two texts that differ only in line endings can be the same content.
pub trait Content: Clone {
    fn same(&self, other: &Self) -> bool;
}

/// What is remembered of an address. `None` is an address that holds nothing.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Record<V> {
    /// What was there before the first change, which a give-back restores.
    pub before: Option<V>,
    /// What was last written there, or found there already as declared.
    pub base: Option<V>,
    /// The value a run was about to write when it saved its claim.
    pub pending: Option<V>,
    /// The address was adopted while its mode was [`Mode::Enforce`], so an app's change is undone. Beside
    /// a pending value, whose write may not have happened, an earlier run adopted it or the owner agreed
    /// to replace what was there.
    pub enforced: bool,
}

impl<V: Content> Record<V> {
    fn found(live: Option<V>) -> Self {
        Self { before: live.clone(), base: live, pending: None, enforced: false }
    }

    /// Reads a run that was cut off: its write happened only if the address holds the pending value.
    pub fn settled(&self, live: Option<&V>) -> Self {
        let written = self.pending.as_ref().filter(|pending| same(live, Some(pending)));
        Self {
            before: self.before.clone(),
            base: written.cloned().or_else(|| self.base.clone()),
            pending: None,
            enforced: self.enforced,
        }
    }

    /// Whether aqt-rig changed nothing at the address yet.
    pub fn untouched(&self) -> bool {
        same(self.before.as_ref(), self.base.as_ref())
    }
}

pub(crate) fn same<V: Content>(a: Option<&V>, b: Option<&V>) -> bool {
    match (a, b) {
        (None, None) => true,
        (Some(a), Some(b)) => a.same(b),
        (None, Some(_)) | (Some(_), None) => false,
    }
}

/// What a store that was read holds at an address.
#[derive(Clone, Debug, PartialEq, Eq)]
pub enum Observation<V> {
    Vacant,
    Present(V),
    /// The shape of the store keeps a value out, such as an object that holds keys where a single
    /// value is declared. Nobody's consent changes that.
    Blocked(Option<V>),
}

impl<V> Observation<V> {
    pub fn live(&self) -> Option<&V> {
        match self {
            Self::Vacant => None,
            Self::Present(value) => Some(value),
            Self::Blocked(value) => value.as_ref(),
        }
    }
}

/// What becomes of an app's change to a declared address.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Mode {
    Enforce,
    Local,
}

/// What becomes of an address once it is no longer declared.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Release<K> {
    /// Restore what was there before, while the address still holds what was written.
    GiveBack,
    /// Leave the value and forget the record.
    Keep,
    /// Remove a value the run created, because a declared address needs its place. It stays, with
    /// its record, while something else keeps that address blocked.
    MakeRoom { needed_by: K },
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub enum Intent<K, V> {
    Declare { value: V, mode: Mode },
    Release(Release<K>),
}

/// What the owner allows for a whole store.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Authority {
    Normal,
    /// `--overwrite` named the store, so a value nothing keeps may be replaced.
    Overwrite,
    /// The store does not exist. It is written again and its records keep their `before`.
    StoreMissing,
}

/// Why a value stays although the plan declares another.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Kept {
    InTheWay,
    ChangedOutside,
    /// Both the app and the config changed the value.
    Conflict,
    Blocked,
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub enum Decision<V> {
    /// Write `to`, after saving `claim`. `reset` says it undoes an app's change.
    Write {
        to: V,
        claim: Record<V>,
        reset: bool,
    },
    /// The address already holds the declared value and gets a record.
    Adopt(Record<V>),
    /// The address holds the declared value, which its record may not say yet.
    InStep(V),
    /// Write what was there before and drop the record.
    GiveBack(Option<V>),
    /// Drop the record and leave the value.
    Release,
    /// Drop the record: the value changed since it was written, so it stays.
    Abandon,
    Keep(Kept),
    /// No longer declared, and there is no record of it.
    Nothing,
}

impl<V> Decision<V> {
    /// The value to stage, when this decision writes: `Some(None)` removes the address.
    pub(crate) fn staged(&self) -> Option<Option<&V>> {
        match self {
            Self::Write { to, .. } => Some(Some(to)),
            Self::GiveBack(to) => Some(to.as_ref()),
            Self::Adopt(_)
            | Self::InStep(_)
            | Self::Release
            | Self::Abandon
            | Self::Keep(_)
            | Self::Nothing => None,
        }
    }

    pub fn writes(&self) -> bool {
        self.staged().is_some()
    }
}

/// Decides one address. `record` is already settled, and `agreed` is the value the owner said yes
/// to replacing, which covers the address only while it still holds that value.
pub(crate) fn decide<K, V: Content>(
    intent: &Intent<K, V>,
    record: Option<&Record<V>>,
    seen: &Observation<V>,
    agreed: Option<&Option<V>>,
    authority: Authority,
) -> Decision<V> {
    match intent {
        Intent::Release(how) => release(how, record, seen.live()),
        Intent::Declare { value, mode } => match seen {
            Observation::Blocked(_) => Decision::Keep(Kept::Blocked),
            Observation::Vacant | Observation::Present(_) => {
                let live = seen.live();
                let yes = agreed.is_some_and(|agreed| same(agreed.as_ref(), live));
                declare(value, *mode, record, live, yes, authority)
            }
        },
    }
}

fn release<K, V: Content>(
    how: &Release<K>,
    record: Option<&Record<V>>,
    live: Option<&V>,
) -> Decision<V> {
    let created = |r: &Record<V>| r.before.is_none() && same(live, r.base.as_ref());
    match how {
        Release::Keep => return Decision::Release,
        Release::MakeRoom { .. } if !record.is_some_and(created) => return Decision::Release,
        Release::MakeRoom { .. } | Release::GiveBack => {}
    }
    let Some(record) = record else {
        return Decision::Nothing;
    };
    if record.untouched() || same(live, record.before.as_ref()) {
        Decision::Release
    } else if same(live, record.base.as_ref()) {
        Decision::GiveBack(record.before.clone())
    } else {
        Decision::Abandon
    }
}

fn declare<V: Content>(
    want: &V,
    mode: Mode,
    record: Option<&Record<V>>,
    live: Option<&V>,
    yes: bool,
    authority: Authority,
) -> Decision<V> {
    let enforce = mode == Mode::Enforce;
    let adopted = enforce && record.is_some_and(|r| r.enforced);
    // Nothing there that only the owner could agree to replace.
    let unasked = authority == Authority::StoreMissing
        || record.map_or(live.is_none(), |r| same(live, r.base.as_ref()));
    // A yes to an address that was never adopted starts over: what is there becomes `before`.
    let record = record.filter(|_| !(enforce && !adopted && yes));

    let write = |basis: Record<V>, reset| Decision::Write {
        to: want.clone(),
        claim: Record {
            pending: Some(want.clone()),
            enforced: adopted || enforce && !unasked,
            ..basis
        },
        reset,
    };

    if same(live, Some(want)) {
        return match record {
            Some(_) => Decision::InStep(want.clone()),
            None => Decision::Adopt(Record { enforced: enforce, ..Record::found(live.cloned()) }),
        };
    }
    let overwrite = authority != Authority::Normal;
    let Some(record) = record else {
        return if live.is_none() || yes || overwrite {
            write(Record::found(live.cloned()), false)
        } else {
            Decision::Keep(Kept::InTheWay)
        };
    };
    if same(live, record.base.as_ref()) {
        return write(record.clone(), false);
    }
    if enforce && !adopted && !overwrite {
        return Decision::Keep(Kept::InTheWay);
    }

    // A record nothing was changed under takes the value found as its `before` at the first write,
    // since that is what was there before.
    let store_missing = authority == Authority::StoreMissing;
    let untouched = !store_missing && record.untouched();
    let unchanged_config = same(Some(want), record.base.as_ref());
    if adopted || overwrite || yes && untouched && !unchanged_config {
        let basis = if untouched { Record::found(live.cloned()) } else { record.clone() };
        write(basis, adopted && !store_missing)
    } else if unchanged_config {
        Decision::Keep(Kept::ChangedOutside)
    } else if untouched {
        Decision::Keep(Kept::InTheWay)
    } else {
        Decision::Keep(Kept::Conflict)
    }
}
