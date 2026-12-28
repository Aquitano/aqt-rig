//! A declared value that needs the place of an object, such as `a` where the file holds `a.b`.

#![allow(clippy::unwrap_used)]

use std::collections::BTreeMap;
use std::convert::Infallible;

use rig_domain::{
    Address, Authority, Content, Decision, Intent, Journal, Kept, Mode, Observation, Plan, Record,
    Records, Release, Store, WriteError,
};

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
struct Text(&'static str);

impl Content for Text {
    fn same(&self, other: &Self) -> bool {
        self == other
    }
}

/// Dotted keys, where a key is blocked while another one lies below it.
#[derive(Clone)]
struct Document(BTreeMap<&'static str, Text>);

impl Store for &mut Document {
    type Key = &'static str;
    type Value = Text;
    type Error = Infallible;

    fn look(&self, key: &&'static str) -> Observation<Text> {
        match self.0.get(key) {
            Some(value) => Observation::Present(*value),
            None if self.blocked_without(key, &[]) => Observation::Blocked(None),
            None => Observation::Vacant,
        }
    }

    fn blocked_without(&self, key: &&'static str, removed: &[&'static str]) -> bool {
        let below = |other: &str| other.strip_prefix(key).is_some_and(|rest| rest.starts_with('.'));
        self.0.keys().any(|other| below(other) && !removed.contains(other))
    }

    fn stage(&mut self, key: &&'static str, to: Option<&Text>) {
        match to {
            Some(value) => self.0.insert(key, *value),
            None => self.0.remove(key),
        };
    }

    fn write(&mut self) -> Result<(), WriteError<Infallible>> {
        Ok(())
    }
}

struct Saved<'a>(&'a mut Records<&'static str, Text>);

impl Journal<&'static str, Text> for Saved<'_> {
    type Error = Infallible;

    fn save(&mut self, records: &Records<&'static str, Text>) -> Result<(), Infallible> {
        *self.0 = records.clone();
        Ok(())
    }
}

#[test]
fn a_created_value_goes_only_when_that_makes_room() {
    let ours = Text("ours");
    let created = Record { before: None, base: Some(ours), pending: None, enforced: true };
    for app_owned in [false, true] {
        let mut file = Document([("a.b", ours), ("a.c", ours)].into());
        if app_owned {
            file.0.insert("a.app", Text("theirs"));
        }
        let before = file.0.clone();
        let mut records: Records<_, _> =
            [("a.b", created.clone()), ("a.c", created.clone())].into();
        let room = |key| Address {
            key,
            intent: Intent::Release(Release::MakeRoom { needed_by: "a" }),
            record: Some(created.clone()),
            agreed: None,
        };
        let scalar = Address {
            key: "a",
            intent: Intent::Declare { value: Text("new"), mode: Mode::Enforce },
            record: None,
            agreed: None,
        };
        let plan =
            Plan::new(&mut file, vec![scalar, room("a.b"), room("a.c")], Authority::Overwrite);
        let decided = plan.decided().to_vec();
        plan.claim(Saved(&mut records)).unwrap().write().unwrap().settle().unwrap();
        if app_owned {
            assert!(decided.iter().all(|d| d.decision == Decision::Keep(Kept::Blocked)));
            assert_eq!(file.0, before);
            assert_eq!(records.keys().copied().collect::<Vec<_>>(), ["a.b", "a.c"]);
        } else {
            assert_eq!(file.0, [("a", Text("new"))].into());
            assert_eq!(records.keys().copied().collect::<Vec<_>>(), ["a"]);
        }
    }
}
