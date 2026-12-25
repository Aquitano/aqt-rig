//! The files the calls write key by key or whole, and those that are given back.

use rig_config::Call;
use rig_domain::Kept;
use rig_files::{Addresses, Effect, Outcome, State, TargetFile, Why};
use rig_native::links::{Found, display};
use rig_tools::Values;

use crate::item::{self, Item, Reason};
use crate::links::{path_of, told_of_file};
use crate::report::{Gap, Level};
use crate::run::{Calls, Extent, Point, Run, Stopped};
use crate::text::{count, list};

const UP_TO_DATE: &str = "up to date";

/// An address by the name the output may give it.
struct Told {
    name: Name,
    effect: Effect,
    why: Option<Why>,
}

enum Name {
    Shown(String),
    /// A key of a file that holds a secret.
    Withheld,
}

fn addresses(outcome: &Outcome) -> Vec<Told> {
    let whole = || Name::Shown("its content".into());
    match &outcome.addresses {
        Addresses::Open(list) => list
            .iter()
            .map(|address| Told {
                name: if address.name.0.is_empty() {
                    whole()
                } else {
                    Name::Shown(address.name.to_string())
                },
                effect: address.effect,
                why: address.why,
            })
            .collect(),
        Addresses::Secret(list) => list
            .iter()
            .map(|address| Told {
                name: if outcome.format.is_edited_by_key() { Name::Withheld } else { whole() },
                effect: address.effect,
                why: address.why,
            })
            .collect(),
    }
}

/// The names of the addresses that match, or how many keys there are where they have no name to show.
fn named(addresses: &[Told], matches: impl Fn(&Told) -> bool) -> Option<String> {
    let (mut shown, mut withheld) = (Vec::new(), 0);
    for address in addresses.iter().filter(|address| matches(address)) {
        match &address.name {
            Name::Shown(name) => shown.push(name.as_str()),
            Name::Withheld => withheld += 1,
        }
    }
    let keys = count(withheld, "key", "keys");
    if withheld > 0 {
        shown.push(&keys);
    }
    (!shown.is_empty()).then(|| list(&shown))
}

impl Run<'_> {
    pub fn file_call(&mut self, calls: &Calls<'_>, call: &Call, target: &str) {
        if self.is_unsettled(call, target, "file") {
            return;
        }
        let Some(file) = calls.files.iter().find(|file| file.target == target) else { return };
        if !file.is_wanted(&calls.values.known) {
            let stored = self.state.records(target);
            if stored.is_err() {
                self.out.gap(Gap::RecordsUnread);
            }
            if !matches!(stored, Ok(Some(_))) {
                self.call_item(call, item::Action::Skip, Reason::ConditionFalse, Vec::new());
                if self.extent != Extent::Settings {
                    let text = format!("{target}: skipped, since no part of it holds here");
                    self.out.say(Level::Info, "file", text);
                }
                return;
            }
        }
        self.file(calls, file);
    }

    /// Gives back what aqt-rig wrote into files that are no longer declared at all.
    pub fn released_files(&mut self, calls: &Calls<'_>) -> Result<(), Stopped> {
        let (released, unread) = match self.files(calls).released(&calls.files) {
            Ok(released) => (released.files, released.unread),
            Err(error) => (Vec::new(), vec![error]),
        };
        for error in &unread {
            self.out.say(Level::Fail, "file", format!("read the records: {error}"));
        }
        if !unread.is_empty() {
            self.out.gap(Gap::RecordsUnread);
            self.out.fail("records");
        }
        for file in released {
            self.go_on()?;
            if !self.is_settled(&path_of(&file.target, &self.place.home)) {
                self.file(calls, &file);
            }
        }
        Ok(())
    }

    /// Writes a file, or gives back what is no longer declared in it, and says whether it failed.
    pub fn file(&mut self, calls: &Calls<'_>, file: &TargetFile<'_>) -> bool {
        if self.leaves(&file.path(&self.place.home)) {
            let text = format!("{}: left as it is for the Argus worker", file.target);
            self.out.say(Level::Info, "file", text);
            return false;
        }
        let files = self.files(calls);
        let outcome = if self.is_preview {
            files.preview(file, &mut self.after)
        } else {
            files.decide(file).apply(&mut |point| (self.passed)(Point::File(point)))
        };
        let (mut level, mut text) = describe(&outcome, self.is_preview, calls.values);
        let is_in_the_way = matches!(outcome.state, State::InTheWay(_));
        if let Found::Replaceable(to) | Found::OtherLink(to) = &outcome.found
            && (outcome.written || self.is_preview && !is_in_the_way)
        {
            let replaces = self.would("would replace", "replaced");
            text = format!("{text}; {replaces} the link to {}", to.display());
        }
        let home = &self.place.home;
        if let Some(moved) = &outcome.moved {
            text = format!("{text}; the folder in the way moved to {}", display(moved, home));
        }
        if let Some(copy) = &outcome.copy {
            let copy = display(copy, home);
            text = if self.is_preview {
                format!("{text}; would copy the old file to {copy} first")
            } else {
                format!("{text}; the old file is copied to {copy}")
            };
        }
        if let Some(back) = &outcome.folder_back {
            text = format!("{text}; {}", self.describe_copy(&back.from, false, back.how));
        }
        if let Some(error) = outcome.error() {
            level = Level::Fail;
            text = told_of_file(text, error);
        }
        match &outcome.state {
            State::NeedsValues(_) => self.out.wait(&outcome.target),
            State::InTheWay(_) => self.out.in_the_way(&outcome.path),
            State::Waiting | State::AppEdited | State::KeptLeaves => {
                self.out.report.kept.push(outcome.target.clone());
            }
            State::Created
            | State::InStep
            | State::Updated
            | State::GaveBack
            | State::Overwritten
            | State::Raced
            | State::NotApplied
            | State::BrokenLive(_)
            | State::BrokenRendering(_)
            | State::Unreadable(_) => {}
        }
        self.out.item(Item::of_file(&outcome, self.is_preview));
        if self.extent != Extent::Settings || text != UP_TO_DATE {
            self.out.say(level, "file", format!("{}: {text}", outcome.target));
        }
        if level == Level::Fail {
            self.out.fail(&outcome.target);
        }
        self.out.report.result.changes.files.extend(outcome.change());
        self.out.report.app_changed.extend(outcome.app_changed);
        level == Level::Fail
    }
}

fn describe(outcome: &Outcome, is_preview: bool, values: &Values) -> (Level, String) {
    let would = |planned: &'static str, done: &'static str| if is_preview { planned } else { done };
    let addresses = addresses(outcome);
    let (level, mut text) = describe_state(outcome, &addresses, is_preview, values);
    let is_reset = |address: &Told| address.effect == Effect::Wrote { reset: true };
    if let Some(reset) = named(&addresses, is_reset) {
        let put_back = would("would put back", "put back");
        let put_back = format!("{put_back} {reset}, which changed outside aqt-rig");
        let writes_more = addresses.iter().any(|a| a.effect.writes() && !is_reset(a));
        text = if matches!(outcome.state, State::Updated) && !writes_more {
            put_back
        } else {
            format!("{text}; {put_back}")
        };
    }
    if !matches!(outcome.state, State::GaveBack)
        && let Some(given) = given_back(&addresses, is_preview)
    {
        text = format!("{text}; {given}");
    }
    if outcome.removed || is_preview && outcome.removes {
        let removed = would("would remove", "removed");
        text = format!("{text}; {removed} the file, which aqt-rig created");
    }
    // A release is done only once the records without it are saved. A whole file has none to name.
    if (is_preview || outcome.error().is_none())
        && outcome.format.is_edited_by_key()
        && let Some(released) = named(&addresses, |a| a.effect == Effect::Released)
    {
        let stopped = would("would stop managing", "stopped managing");
        text = format!("{text}; {stopped} {released}, kept in place");
    }
    if let Some(since) = named(&addresses, |a| a.effect == Effect::ChangedSince) {
        let kept = would("would keep", "kept");
        text = format!(
            "{text}; {kept} {since}, changed since aqt-rig wrote it, which is the app's from now on"
        );
    }
    (level, text)
}

fn describe_state(
    outcome: &Outcome,
    addresses: &[Told],
    is_preview: bool,
    values: &Values,
) -> (Level, String) {
    let would = |planned: &str, done: &str| String::from(if is_preview { planned } else { done });
    let waits = |names: &[String]| format!("waits for {}; {}", list(names), values.hint(names));
    match &outcome.state {
        State::Created => (Level::Ok, would("would be created", "created")),
        State::InStep => (Level::Ok, UP_TO_DATE.into()),
        State::Updated => (Level::Ok, would("would be updated", "updated")),
        State::GaveBack => (Level::Ok, given_back(addresses, is_preview).unwrap_or_default()),
        State::AppEdited => (Level::Info, "changed by an app, kept".into()),
        State::KeptLeaves => describe_kept(&outcome.target, addresses, is_preview),
        State::Waiting => {
            let is_own = |a: &Told| a.effect == Effect::Kept(Kept::InTheWay);
            let text = if addresses.iter().any(is_own) {
                "holds content aqt-rig did not write, kept; apply in a terminal asks to replace it, and keeps the old content to give back".into()
            } else {
                format!(
                    "changed outside aqt-rig, kept; an update waits (aqt-rig diff, apply --overwrite {})",
                    rig_config::shell_path(&outcome.target)
                )
            };
            (Level::Warn, text)
        }
        State::Overwritten => {
            (Level::Ok, would("would take the profile's version", "took the profile's version"))
        }
        State::BrokenLive(_) => (Level::Fail, "does not parse, kept; retried next run".into()),
        State::Unreadable(_) => (Level::Fail, "cannot be read, kept; retried next run".into()),
        State::NotApplied => {
            (Level::Fail, "not applied, nothing of it changed; retried next run".into())
        }
        State::NeedsValues(names) => (Level::Warn, waits(names)),
        State::BrokenRendering(_) => {
            (Level::Fail, "what its parts want cannot be written into it".into())
        }
        State::InTheWay(way) => {
            let found = &way.found;
            let text =
                format!("{found} is in the way, kept; apply in a terminal asks to replace it");
            let text = match &way.if_replaced {
                Some(then) => format!("{text}; {}", describe_a_yes(then, values)),
                None if way.waits.is_empty() => text,
                None if way.found == Found::RealFolder => {
                    format!("{text}; it also {}", waits(&way.waits))
                }
                None => format!("{text}; a yes leaves it for now: {}", waits(&way.waits)),
            };
            (Level::Warn, text)
        }
        State::Raced => (
            Level::Warn,
            "changed while apply ran, so nothing of it was written; the next run decides it again"
                .into(),
        ),
    }
}

/// Says what a yes to replacing a link in the way would do with what it leads to.
fn describe_a_yes(then: &Outcome, values: &Values) -> String {
    let (_, text) = describe(then, true, values);
    if then.error().is_some() || matches!(then.state, State::NeedsValues(_)) {
        format!("a yes leaves it for now: {text}")
    } else if then.changes {
        format!("a yes makes it a real file and changes its content: {text}")
    } else {
        format!("a yes makes it a real file with the content it points to, unchanged: {text}")
    }
}

/// Names what a file gives back by the reason, never by its value.
fn given_back(addresses: &[Told], is_preview: bool) -> Option<String> {
    let gave = if is_preview { "would give back" } else { "gave back" };
    let parts: Vec<_> = [Why::LineGone, Why::ConditionFalse, Why::OtherProfile]
        .into_iter()
        .filter_map(|why| {
            let given = |a: &Told| a.effect == Effect::GaveBack && a.why == Some(why);
            Some(format!("{gave} {}, since {why}", named(addresses, given)?))
        })
        .collect();
    (!parts.is_empty()).then(|| parts.join("; "))
}

/// Names the keys a file keeps of an app, and says whether the others were written.
fn describe_kept(target: &str, addresses: &[Told], is_preview: bool) -> (Level, String) {
    let kept = |kept| move |a: &Told| a.effect == Effect::Kept(kept);
    let (mut level, mut parts) = (Level::Info, Vec::new());
    if let Some(changed) = named(addresses, kept(Kept::ChangedOutside)) {
        parts.push(format!("changed by an app, kept: {changed}"));
    }
    if let Some(own) = named(addresses, kept(Kept::InTheWay)) {
        level = Level::Warn;
        let one = addresses.iter().filter(|a| kept(Kept::InTheWay)(a)).count() == 1;
        let them = if one { "it" } else { "them" };
        parts.push(format!(
            "keeps the file's own {own}; apply in a terminal asks to replace {them}"
        ));
    }
    if let Some(conflict) = named(addresses, kept(Kept::Conflict)) {
        level = Level::Warn;
        parts.push(format!(
            "keeps the app's {conflict}, changed outside aqt-rig and in the config (aqt-rig diff, apply --overwrite {})",
            rig_config::shell_path(target)
        ));
    }
    if let Some(blocked) = named(addresses, kept(Kept::Blocked)) {
        level = Level::Warn;
        parts.push(format!("keeps what is in the way of {blocked}; clear it by hand"));
    }
    if addresses.iter().any(|a| a.effect == Effect::Wrote { reset: false }) {
        let wrote = if is_preview { "would write" } else { "wrote" };
        parts.push(format!("{wrote} the other keys"));
    }
    (level, parts.join("; "))
}
