use std::collections::BTreeSet;
use std::ffi::OsString;
use std::path::{Path, PathBuf};

use rig_config::{
    Action, Available, Call, CallKind, Data, Fact, FileFormat, Filled, Given, Known, Leaf, Plan,
    PlannedKind, Reference, Value, escape_html, expand_home, facts, suggest, user,
};
use rig_files::{Consent, Files, Held, TargetFile};
use rig_native::doc;
use rig_native::links::{clean, display};
use rig_tools::{Tools, Values, names};
use serde::Serialize;
use serde_json::value::RawValue;

use crate::command::{Command, Operands};
use crate::outcome::{Answer, Failure, Json, Outcome};
use crate::screen::Screen;
use crate::session::Session;

#[derive(clap::Args)]
pub struct Why {}

impl Command for Why {
    const USAGE: &'static str = "why <path>";
    const ABOUT: &'static str = "Say which line of rig.ts declared a path in the home folder";
    const EXAMPLES: &'static str = "aqt-rig why ~/.gitconfig";
    const OPERANDS: Operands = Operands::Exactly(1);

    fn run(self, operands: Vec<OsString>, session: &mut Session<'_>) -> Answer {
        let found = session.repo_to_read()?;
        let Plan { profile, os, calls, .. } = session.read_plan(&found)?;
        let path = operands.first().map(Path::new).unwrap_or(Path::new(""));
        let path = target_of(session, path);
        let (declared, others): (Vec<_>, Vec<_>) =
            calls.into_iter().partition(|call| declares(call, &path, &session.home));
        if declared.is_empty() {
            let hint = suggest(&path, others.iter().filter_map(Call::target));
            return Err(Failure::new(format!(
                "{path}: no call of profile {profile} declares it{hint}"
            )));
        }

        let plan =
            Plan { profile, os, calls: declared, inputs: Vec::new(), read: Default::default() };
        let facts = facts(&session.home, user(|name| session.machine.variable(name)), os);
        let known = if names(&plan).is_empty() {
            Known { facts, ..Known::default() }
        } else {
            let place = session.place(found.repo.clone());
            Values::load(&Tools::new(&place), &plan, facts).map_err(Failure::new)?.known
        };
        session.go_on()?;
        let state = session.state();
        let files = Files {
            home: &session.home,
            repo: &found.repo.path,
            state: &state,
            profile: &plan.profile,
            known: &known,
            links: BTreeSet::new(),
            overwrite: BTreeSet::new(),
            consent: Consent::default(),
        };
        let targets = TargetFile::of_plan(&plan);
        let declared = plan.calls.iter().map(|call| describe(call, &files, &targets));
        let declared = declared.collect::<Result<_, _>>()?;
        Ok(Box::new(Declared { path, profile: plan.profile.clone(), declared }))
    }
}

/// A path as `rig.ts` names a target: under `~/` when it is in the home folder.
fn target_of(session: &Session<'_>, path: &Path) -> String {
    let text = path.to_string_lossy();
    let target = if text == "~" || text.starts_with("~/") {
        text.into_owned()
    } else {
        let folder = session.machine.folder.clone().unwrap_or_default();
        display(&clean(&folder.join(path)), &session.home)
    };
    target.strip_suffix('/').unwrap_or(&target).to_owned()
}

/// Whether a call makes something at the path, or is a step whose check looks there.
fn declares(call: &Call, path: &str, home: &Path) -> bool {
    let at = |target: &str| -> PathBuf { clean(&expand_home(Path::new(target), home)) };
    let target = match &call.kind {
        CallKind::Link(link) => &link.target,
        CallKind::File(file) => &file.target,
        CallKind::Step(step) => match &step.check {
            Action::IsLink(target) | Action::Exists(target) => target,
            Action::OnPath(_)
            | Action::Unchanged(_)
            | Action::Command(_)
            | Action::Script(_)
            | Action::Installer(_)
            | Action::Download(_) => return false,
        },
        CallKind::Clean(_) => return false,
    };
    !target.is_empty() && at(target) == at(path)
}

/// The calls that declare a path, as `--json` prints them.
#[derive(Serialize)]
struct Declared {
    path: String,
    profile: String,
    declared: Vec<Declaration>,
}

#[derive(Serialize)]
struct Declaration {
    id: String,
    kind: PlannedKind,
    at: String,
    via: Vec<String>,
    when: Vec<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    source: Option<String>,
    #[serde(skip_serializing_if = "Vec::is_empty")]
    leaves: Vec<Origin>,
    #[serde(skip)]
    what: String,
}

/// A key that a part of a file sets, and one place its value comes from.
#[derive(Serialize)]
struct Origin {
    #[serde(skip_serializing_if = "Option::is_none")]
    mode: Option<String>,
    key: String,
    #[serde(flatten)]
    source: Source,
    /// Never the one of a secret.
    #[serde(skip_serializing_if = "Option::is_none")]
    value: Option<Box<RawValue>>,
    available: bool,
    #[serde(serialize_with = "held_name")]
    held: Held,
    /// The value is optional and unset here, so `or()` gives it.
    #[serde(skip_serializing_if = "std::ops::Not::not")]
    fallback: bool,
}

#[derive(Clone, Serialize)]
#[serde(tag = "source", content = "name", rename_all = "lowercase")]
enum Source {
    Literal,
    Env(String),
    Fact(&'static str),
}

fn held_name<S: serde::Serializer>(held: &Held, to: S) -> Result<S::Ok, S::Error> {
    to.serialize_str(match held {
        Held::Wrote => "wrote",
        Held::Found => "found",
        Held::NotYet => "not-yet",
    })
}

fn describe(
    call: &Call,
    files: &Files<'_>,
    targets: &[TargetFile<'_>],
) -> Result<Declaration, Failure> {
    let (kind, source) = match &call.kind {
        CallKind::Link(link) => (PlannedKind::Link, Some(link.source.clone())),
        CallKind::File(_) => (PlannedKind::File, None),
        CallKind::Step(_) => (PlannedKind::Step, None),
        CallKind::Clean(_) => (PlannedKind::Clean, None),
    };
    let mut leaves = Vec::new();
    if let CallKind::File(file) = &call.kind
        && let Some(target) = targets.iter().find(|target| target.target == file.target)
    {
        let held = files.held(target).map_err(Failure::new)?;
        let holds = files.known.decide(&call.when);
        for leaf in file.content.leaves() {
            let held = held.of(&leaf.path, &holds);
            leaves.extend(origins(&leaf, file.format, files.known, held));
        }
    }
    Ok(Declaration {
        id: call.id.clone(),
        kind,
        at: call.at.to_string(),
        via: call.via.iter().map(ToString::to_string).collect(),
        when: call.when.iter().map(ToString::to_string).collect(),
        source,
        leaves,
        what: call.what(),
    })
}

/// One origin for a literal, and one for each value of the machine that a leaf reads.
fn origins(leaf: &Leaf, format: FileFormat, known: &Known, held: Held) -> Vec<Origin> {
    let mut read = Vec::new();
    reads(&leaf.value, &mut read);
    let origin = |source, Found { value, available, fallback }| Origin {
        mode: format.is_edited_by_key().then(|| leaf.mode.to_string()),
        key: leaf.path.to_string(),
        source,
        value: value.and_then(|json| RawValue::from_string(json).ok()),
        available,
        held,
        fallback,
    };
    if read.is_empty() {
        let value = Some(leaf.value.json());
        return vec![origin(Source::Literal, Found { value, available: true, fallback: false })];
    }
    read.into_iter().map(|(source, value)| origin(source, look_up(value, known))).collect()
}

/// The values of the machine in a value, those in a joined text too. A fallback is left with the value
/// it stands in for.
fn reads<'v>(value: &'v Value, found: &mut Vec<(Source, &'v Value)>) {
    match &value.data {
        Data::Literal(_) => {}
        Data::List(items) => items.iter().for_each(|item| reads(item, found)),
        Data::Object(members) => members.iter().for_each(|(_, member)| reads(member, found)),
        Data::Reference(Reference::Joined(parts)) => {
            parts.iter().for_each(|part| reads(part, found));
        }
        Data::Reference(Reference::Env { name, .. }) => {
            found.push((Source::Env(name.clone()), value));
        }
        Data::Reference(Reference::Fact(fact)) => {
            found.push((Source::Fact(Fact::name(*fact)), value));
        }
    }
}

/// What this machine has for one value.
struct Found {
    /// As JSON, and `None` when there is none to show.
    value: Option<String>,
    available: bool,
    fallback: bool,
}

fn look_up(value: &Value, known: &Known) -> Found {
    let is_unset = match &value.data {
        Data::Reference(Reference::Env { name, .. }) => matches!(
            known.values.get(name),
            Some(Available::Public(Given::Unset) | Available::Sensitive(Given::Unset))
        ),
        Data::Reference(Reference::Fact(_) | Reference::Joined(_))
        | Data::Literal(_)
        | Data::List(_)
        | Data::Object(_) => false,
    };
    // Its own value shows as a text, whatever its type, and a fallback as `rig.ts` writes it.
    let shown = match known.document(value) {
        Err(_) => return Found { value: None, available: false, fallback: false },
        Ok(Filled::Secret(_)) => None,
        Ok(Filled::Public(filled)) if is_unset => doc::to_json(&filled).ok(),
        Ok(Filled::Public(_)) => {
            known.public_text(value).ok().map(|text| serde_json::Value::from(text).to_string())
        }
    };
    Found { value: shown, available: !is_unset, fallback: is_unset }
}

impl Origin {
    fn text(&self) -> String {
        let value = self.value.as_ref().map(|value| escape_html(value.get()));
        let name = match &self.source {
            Source::Literal => return value.unwrap_or_default(),
            Source::Env(name) => format!("env.{name}"),
            Source::Fact(name) => format!("m.{name}"),
        };
        match (value, self.fallback) {
            (Some(value), true) => format!("{name}, not set here, falls back to {value}"),
            (None, true) => format!("{name}, not set here, uses fallback"),
            (Some(value), false) => format!("{name}, here {value}"),
            (None, false) if self.available => format!("{name}, set here"),
            (None, false) => format!("{name}, not set here"),
        }
    }
}

impl Outcome for Declared {
    fn tell(&self, screen: &mut Screen) {
        for Declaration { what, at, via, when, source, leaves, .. } in &self.declared {
            let mut text = format!("{what}\n  at      {at}\n");
            via.iter().for_each(|site| text += &format!("  via     {site}\n"));
            when.iter().for_each(|condition| text += &format!("  when    {condition}\n"));
            source.iter().for_each(|source| text += &format!("  source  {source}\n"));
            for leaf in leaves {
                let key = if leaf.key.is_empty() { "its content" } else { &leaf.key };
                let held = match leaf.held {
                    Held::Wrote => "aqt-rig wrote it",
                    Held::Found => "aqt-rig found it already so",
                    Held::NotYet => "aqt-rig does not hold it yet",
                };
                let mode = leaf.mode.as_ref().map(|mode| format!(" [{mode}]")).unwrap_or_default();
                text += &format!("  sets    {key}: {}; {held}{mode}\n", leaf.text());
            }
            screen.text(text);
        }
    }

    fn json(&self) -> serde_json::Result<Json> {
        Json::document(self)
    }
}
