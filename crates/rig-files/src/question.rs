//! What stands in the way of the files of a profile, and what someone agreed to replace.

use std::collections::BTreeMap;
use std::path::PathBuf;

use rig_domain::Kept;
use rig_native::doc;
use rig_native::links::{Found, Seen, reach};

use crate::decide::{Files, Place, stays};
use crate::outcome::{Effect, State};
use crate::render::render;
use crate::store::Held;
use crate::target::TargetFile;

/// Something that a file cannot take the place of without a yes. It has no `Debug`, since it holds
/// the value it asks about.
#[derive(Clone)]
pub struct Question {
    pub target: String,
    pub about: About,
    subject: Subject,
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub enum About {
    /// A link to somewhere else or a folder is at the target.
    Place(Found),
    /// The file holds another value for this key, or none where aqt-rig found one.
    Key(doc::Path),
    /// The file holds another value for a key, and a secret, so the key is not named.
    SecretKey,
    /// The file holds another text.
    Text,
}

#[derive(Clone)]
enum Subject {
    Place { path: PathBuf, seen: Seen },
    Value { key: doc::Path, held: Option<Held> },
}

/// What someone agreed to replace. A yes covers a link, a folder or a value only while it is still
/// the one the question was asked about.
#[derive(Clone, Default)]
pub struct Consent {
    places: BTreeMap<PathBuf, (Found, Seen)>,
    values: BTreeMap<String, BTreeMap<doc::Path, Option<Held>>>,
}

impl Consent {
    pub fn to(questions: impl IntoIterator<Item = Question>) -> Self {
        let mut consent = Self::default();
        for Question { target, about, subject } in questions {
            match (subject, about) {
                (Subject::Place { path, seen }, About::Place(found)) => {
                    consent.places.insert(path, (found, seen));
                }
                (Subject::Value { key, held }, _) => {
                    consent.values.entry(target).or_default().insert(key, held);
                }
                // A question about a place always says what is there.
                (Subject::Place { .. }, About::Key(_) | About::SecretKey | About::Text) => {}
            }
        }
        consent
    }

    pub(crate) fn covers(&self, place: &Place) -> bool {
        let agreed = self.places.get(&place.path);
        agreed.is_some_and(|(found, seen)| *found == place.found && *seen == place.seen)
    }

    pub(crate) fn value(&self, target: &str, key: &doc::Path) -> Option<&Option<Held>> {
        self.values.get(target)?.get(key)
    }
}

impl Files<'_> {
    /// Asks about everything that stands in the way of files that could be written otherwise. What
    /// `--overwrite` names needs no yes.
    pub fn questions(&self, files: &[TargetFile<'_>]) -> Vec<Question> {
        let unasked = Self { consent: Consent::default(), ..self.clone() };
        files.iter().flat_map(|file| unasked.questions_of(file)).collect()
    }

    fn questions_of(&self, file: &TargetFile<'_>) -> Vec<Question> {
        let rendering = match render(self.known, file) {
            Ok(rendering) if !rendering.is_nothing() => Ok(rendering),
            Ok(_) | Err(_) => return Vec::new(),
        };
        let path = file.path(self.home);
        let Ok(place) = self.look(&path) else { return Vec::new() };
        if reach(&path, self.home, self.home, self.repo).is_err() {
            return Vec::new();
        }
        let ask = |about, subject| Question { target: file.target.clone(), about, subject };
        if stays(&place.found) {
            let about = About::Place(place.found.clone());
            let subject = Subject::Place { path, seen: place.seen.clone() };
            let is_link = matches!(place.found, Found::OtherLink(_));
            if is_link && self.decide_at(file, rendering, place).outcome.error().is_some() {
                return Vec::new();
            }
            return vec![ask(about, subject)];
        }
        if self.overwrite.contains(&file.target) {
            return Vec::new();
        }
        let decided = self.decide_at(file, rendering, place);
        let Some(facts) = &decided.facts else { return Vec::new() };
        if matches!(decided.outcome.state, State::Created) {
            return Vec::new();
        }
        let in_the_way = facts.addresses().into_iter().filter(|address| {
            address.effect == Effect::Kept(Kept::InTheWay) && address.why.is_none()
        });
        in_the_way
            .filter_map(|address| {
                let answer = facts.answers.iter().find(|answer| answer.key == address.name)?;
                let about = if facts.tree.is_none() {
                    About::Text
                } else if facts.hides {
                    About::SecretKey
                } else {
                    About::Key(address.name.clone())
                };
                let held = answer.seen.live().cloned();
                Some(ask(about, Subject::Value { key: address.name, held }))
            })
            .collect()
    }
}
