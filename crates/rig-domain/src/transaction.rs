use std::collections::BTreeMap;

use crate::decision::{
    Authority, Content, Decision, Intent, Kept, Mode, Observation, Record, Release, decide,
};

/// One file or link as a run read it.
pub trait Store {
    type Key: Clone + Ord;
    type Value: Content;
    type Error;

    /// What the address holds once the writes staged so far are made.
    fn look(&self, key: &Self::Key) -> Observation<Self::Value>;
    /// Whether the shape of the store would still keep a value out of the address with `removed`
    /// gone too.
    fn blocked_without(&self, key: &Self::Key, removed: &[Self::Key]) -> bool;
    fn stage(&mut self, key: &Self::Key, to: Option<&Self::Value>);
    /// Makes the staged writes in one write. It writes nothing and returns [`WriteError::Raced`]
    /// when an address it writes no longer holds what was read there.
    fn write(&mut self) -> Result<(), WriteError<Self::Error>>;
}

#[derive(Debug, PartialEq, Eq)]
pub enum WriteError<E> {
    Raced,
    Failed(E),
}

pub type Records<K, V> = BTreeMap<K, Record<V>>;

/// The decisions of a run that finished, or why it did not.
pub type RunResult<S, E> =
    Result<Vec<Decided<<S as Store>::Key, <S as Store>::Value>>, Failure<<S as Store>::Error, E>>;

/// Where the records of one store are kept. `save` returns only once they would survive a crash.
pub trait Journal<K, V> {
    type Error;
    fn save(&mut self, records: &Records<K, V>) -> Result<(), Self::Error>;
}

#[derive(Clone, Debug)]
pub struct Address<K, V> {
    pub key: K,
    pub intent: Intent<K, V>,
    pub record: Option<Record<V>>,
    /// The value the owner said yes to replacing, `Some(None)` for a yes to an empty address.
    pub agreed: Option<Option<V>>,
}

/// An address with what was seen there and what the rule decided.
#[derive(Clone, Debug)]
pub struct Decided<K, V> {
    pub key: K,
    pub intent: Intent<K, V>,
    pub seen: Observation<V>,
    pub decision: Decision<V>,
    held: Option<Record<V>>,
    recovered: bool,
}

/// The decisions for one store. Nothing has changed yet, so a preview stops here.
#[must_use]
pub struct Plan<S: Store> {
    store: S,
    decided: Vec<Decided<S::Key, S::Value>>,
}

/// A plan whose claims are saved. Only this can write.
#[must_use]
pub struct Claimed<S: Store, J> {
    plan: Plan<S>,
    journal: J,
    held: Records<S::Key, S::Value>,
    records: Records<S::Key, S::Value>,
    saved: bool,
}

/// A store that was written and whose records still say pending.
#[must_use]
pub struct Written<S: Store, J> {
    plan: Plan<S>,
    journal: J,
    records: Records<S::Key, S::Value>,
}

/// Why a run did not finish, and what that says about the store.
#[derive(Debug, PartialEq, Eq)]
pub enum Failure<W, J> {
    /// The claim was not saved, so nothing was written.
    Claim(J),
    /// The store changed during the run. Nothing was written, and the next run decides again.
    Raced,
    /// Nothing was written, and the records are as they were.
    Write(W),
    /// Nothing was written, but the records still hold the claim. `write` is why the store was not
    /// written, `None` for a race.
    ClaimLeft { write: Option<W>, journal: J },
    /// The store was written. The saved claim keeps the original, and the next run settles it.
    Settle(J),
}

impl<K: Clone + Ord, V: Content> Decided<K, V> {
    fn new<S>(store: &S, address: Address<K, V>, authority: Authority) -> Self
    where
        S: Store<Key = K, Value = V>,
    {
        let Address { key, intent, record, agreed } = address;
        let seen = store.look(&key);
        if matches!((&intent, &seen), (Intent::Declare { .. }, Observation::Blocked(_))) {
            return Self::blocked(key, intent, seen, record);
        }
        let recovered = record.as_ref().is_some_and(|r| r.pending.is_some());
        let held = record.map(|r| r.settled(seen.live()));
        let decision = decide(&intent, held.as_ref(), &seen, agreed.as_ref(), authority);
        Self { key, intent, seen, decision, held, recovered }
    }

    /// Nothing is learned about a blocked address, so its record stays as it was read.
    fn blocked(
        key: K,
        intent: Intent<K, V>,
        seen: Observation<V>,
        held: Option<Record<V>>,
    ) -> Self {
        Self { key, intent, seen, decision: Decision::Keep(Kept::Blocked), held, recovered: false }
    }

    fn makes_room_for(&self) -> Option<&K> {
        match (&self.intent, &self.decision) {
            (Intent::Release(Release::MakeRoom { needed_by }), Decision::GiveBack(_)) => {
                Some(needed_by)
            }
            _ => None,
        }
    }

    fn stage<S: Store<Key = K, Value = V>>(&self, store: &mut S) {
        if let Some(to) = self.decision.staged() {
            store.stage(&self.key, to);
        }
    }
}

/// Keeps what would be removed for an address that stays blocked by something else.
fn hold_useless_room<S: Store>(store: &S, decided: &mut [Decided<S::Key, S::Value>]) {
    let mut room: BTreeMap<S::Key, Vec<S::Key>> = BTreeMap::new();
    for d in &*decided {
        if let Some(needed_by) = d.makes_room_for() {
            room.entry(needed_by.clone()).or_default().push(d.key.clone());
        }
    }
    room.retain(|needed_by, removed| store.blocked_without(needed_by, removed));
    for d in decided {
        if d.makes_room_for().is_some_and(|needed_by| room.contains_key(needed_by)) {
            d.decision = Decision::Keep(Kept::Blocked);
        }
    }
}

impl<S: Store> Plan<S> {
    /// Decides the released addresses first, so a value given back makes room for a declared one.
    pub fn new(
        mut store: S,
        addresses: Vec<Address<S::Key, S::Value>>,
        authority: Authority,
    ) -> Self {
        let (declared, released): (Vec<_>, Vec<_>) =
            addresses.into_iter().partition(|a| matches!(a.intent, Intent::Declare { .. }));
        let mut decided: Vec<_> =
            released.into_iter().map(|address| Decided::new(&store, address, authority)).collect();
        hold_useless_room(&store, &mut decided);
        for d in &decided {
            d.stage(&mut store);
        }
        for address in declared {
            let d = Decided::new(&store, address, authority);
            d.stage(&mut store);
            decided.push(d);
        }
        Self { store, decided }
    }

    /// The store with every write of the plan staged.
    pub fn store(&self) -> &S {
        &self.store
    }

    pub fn decided(&self) -> &[Decided<S::Key, S::Value>] {
        &self.decided
    }

    pub fn writes(&self) -> bool {
        self.decided.iter().any(|d| d.decision.writes())
    }

    /// Saves the records with the value each write is about to put there. A plan that writes always
    /// saves, so a store whose records cannot be saved is never written.
    pub fn claim<J>(self, mut journal: J) -> Result<Claimed<S, J>, Failure<S::Error, J::Error>>
    where
        J: Journal<S::Key, S::Value>,
    {
        let held: Records<_, _> =
            self.decided.iter().filter_map(|d| Some((d.key.clone(), d.held.clone()?))).collect();
        let mut records = held.clone();
        let mut saved = self.writes();
        for d in &self.decided {
            saved |= d.recovered;
            if let Decision::Write { claim: record, .. } | Decision::Adopt(record) = &d.decision {
                records.insert(d.key.clone(), record.clone());
                saved = true;
            }
        }
        if saved {
            journal.save(&records).map_err(Failure::Claim)?;
        }
        Ok(Claimed { plan: self, journal, held, records, saved })
    }

    /// Claims, writes and settles.
    pub fn run<J>(self, journal: J) -> RunResult<S, J::Error>
    where
        J: Journal<S::Key, S::Value>,
    {
        self.claim(journal)?.write()?.settle()
    }
}

impl<S, J> Claimed<S, J>
where
    S: Store,
    J: Journal<S::Key, S::Value>,
{
    /// Writes the store once. When that fails the records go back to what they were.
    pub fn write(mut self) -> Result<Written<S, J>, Failure<S::Error, J::Error>> {
        if self.plan.writes()
            && let Err(error) = self.plan.store.write()
        {
            let write = match error {
                WriteError::Raced => None,
                WriteError::Failed(error) => Some(error),
            };
            if self.saved
                && let Err(journal) = self.journal.save(&self.held)
            {
                return Err(Failure::ClaimLeft { write, journal });
            }
            return Err(write.map_or(Failure::Raced, Failure::Write));
        }
        Ok(Written { plan: self.plan, journal: self.journal, records: self.records })
    }
}

impl<S, J> Written<S, J>
where
    S: Store,
    J: Journal<S::Key, S::Value>,
{
    /// Saves what each address holds now and drops the records of what was given back.
    pub fn settle(mut self) -> RunResult<S, J::Error> {
        let mut changed = false;
        for d in &self.plan.decided {
            changed |= settle_one(&mut self.records, d);
        }
        if changed {
            self.journal.save(&self.records).map_err(Failure::Settle)?;
        }
        Ok(self.plan.decided)
    }
}

/// Brings one record up to what its address holds after the write, and says whether it changed.
fn settle_one<K: Ord, V: Content>(records: &mut Records<K, V>, d: &Decided<K, V>) -> bool {
    let enforce = matches!(d.intent, Intent::Declare { mode: Mode::Enforce, .. });
    let base = match &d.decision {
        Decision::GiveBack(_) | Decision::Release | Decision::Abandon => {
            return records.remove(&d.key).is_some();
        }
        Decision::Adopt(_) | Decision::Nothing | Decision::Keep(Kept::Blocked) => return false,
        Decision::Write { to, .. } | Decision::InStep(to) => Some(to),
        Decision::Keep(Kept::InTheWay | Kept::ChangedOutside | Kept::Conflict) => {
            if enforce {
                return false;
            }
            None
        }
    };
    let Some(record) = records.get_mut(&d.key) else {
        return false;
    };
    let mut changed = record.pending.take().is_some() || record.enforced != enforce;
    record.enforced = enforce;
    if let Some(base) = base
        && !record.base.as_ref().is_some_and(|b| b.same(base))
    {
        record.base = Some(base.clone());
        changed = true;
    }
    changed
}
