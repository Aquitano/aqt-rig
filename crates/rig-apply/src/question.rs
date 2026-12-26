//! The one question of a run, asked before its first change.

use std::collections::{BTreeMap, BTreeSet};
use std::io;
use std::path::PathBuf;

use rig_files::{About, Consent, Question};
use rig_native::links;
use rig_sync::list;
use rig_tools::Prompter;

use crate::links::{in_the_way, is_real};
use crate::report::Level;
use crate::run::{Attendance, Attended, Calls, Run, Stopped};
use crate::text::count;

/// Someone at a terminal. An error is a question the person cancelled.
pub trait Questions: Prompter {
    fn confirm(&mut self, question: &str) -> io::Result<bool>;
}

impl Run<'_> {
    /// Asks once about everything in the way of the links and files, and gives the links a yes
    /// covers. What a yes cannot replace is not asked about.
    pub fn ask(
        &mut self,
        calls: &Calls<'_>,
        plans: [&links::Plan; 2],
    ) -> Result<BTreeSet<PathBuf>, Stopped> {
        // The write pass still reports conflicts. Only a possible yes needs this extra read.
        let can_agree = match &self.attendance {
            Attendance::Unattended => false,
            Attendance::Attended(Attended { terminal, replace_in_the_way, .. }) => {
                terminal.is_some() || *replace_in_the_way
            }
        };
        if self.is_preview || !can_agree {
            self.go_on()?;
            return Ok(BTreeSet::new());
        }
        let entries: Vec<_> = plans
            .into_iter()
            .flat_map(|plan| plan.entries.iter().filter(|entry| plan.refusal(entry).is_ok()))
            .filter_map(|entry| Some((entry, in_the_way(&entry.action)?)))
            .collect();
        let questions = self.files(calls).questions(&calls.files);
        let agrees = if entries.is_empty() && questions.is_empty() {
            false
        } else {
            match &mut self.attendance {
                Attendance::Unattended => false,
                Attendance::Attended(Attended { replace_in_the_way: true, .. }) => true,
                Attendance::Attended(Attended { terminal: None, .. }) => false,
                Attendance::Attended(Attended { terminal: Some(terminal), .. }) => {
                    let links = entries.iter().map(|(entry, found)| (&*entry.target, *found));
                    match terminal.confirm(&wording(links, &questions)) {
                        Ok(agrees) => agrees,
                        Err(error) => {
                            let text = format!("no answer, nothing in the way replaced: {error}");
                            self.out.say(Level::Warn, "links", text);
                            false
                        }
                    }
                }
            }
        };
        self.go_on()?;
        if !agrees {
            return Ok(BTreeSet::new());
        }
        self.consent = Consent::to(questions);
        Ok(entries.into_iter().map(|(entry, _)| entry.path.clone()).collect())
    }
}

/// Everything in the way: each file and folder a yes moves, and each value it replaces by its key,
/// never by what it is.
fn wording<'q>(
    links: impl Iterator<Item = (&'q str, &'q links::Found)>,
    questions: &'q [Question],
) -> String {
    let (mut moved, mut others, mut values) = (Vec::new(), Vec::new(), Vec::new());
    let mut hidden: BTreeMap<&str, usize> = BTreeMap::new();
    let (mut places, mut has_keys) = (0, false);
    let mut place = |target: &str, found: &links::Found| {
        places += 1;
        let of_kind = if is_real(found) { &mut moved } else { &mut others };
        of_kind.push(format!("{target} ({found})"));
    };
    links.for_each(|(target, found)| place(target, found));
    for Question { target, about, .. } in questions {
        match about {
            About::Place(found) => place(target, found),
            About::Text => values.push(format!("{target} (its content)")),
            About::Key(key) => {
                values.push(format!("{target} {key}"));
                has_keys = true;
            }
            About::SecretKey => {
                *hidden.entry(target).or_default() += 1;
                has_keys = true;
            }
        }
    }
    let secret_keys: usize = hidden.values().sum();
    let value_count = values.len() + secret_keys;
    values.extend(
        hidden.iter().map(|(target, n)| format!("{target} ({})", count(*n, "key", "keys"))),
    );
    let n = places + value_count;
    let (one, many) = match (places, value_count) {
        (0, _) => ("value is", "values are"),
        (_, 0) => ("path is", "paths are"),
        _ => ("path is", "paths and values are"),
    };
    let named: Vec<_> = moved.iter().chain(&values).chain(&others).collect();
    let mut text = format!("{} in the way: {}. ", count(n, one, many), list(&named));
    if !moved.is_empty() {
        // Each one a yes moves is named, however many there are.
        text.push_str(&format!(
            "Replacing moves {} aside to a .pre-aqt-rig path: {}. ",
            count(moved.len(), "real file or folder", "real files and folders"),
            moved.join(", ")
        ));
    }
    if has_keys {
        text.push_str("Removing a JSON or TOML setting later leaves its current value in place. ");
    }
    text + if n == 1 { "Replace it? [y/N] " } else { "Replace them all? [y/N] " }
}
