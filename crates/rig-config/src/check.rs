//! What a profile's calls may not ask for: a target that would move or replace the wrong thing, a
//! source outside the repo, and two calls that disagree.

use std::collections::BTreeMap;

use rig_native::doc::{self, Format};

use crate::call::{
    Action, Call, CallKind, Download, File, FileFormat, Link, Os, Shell, Site, Step,
};
use crate::problem::{Problem, Problems};
use crate::text::{clean, fold_case, inside, is_or_is_in, quote};
use crate::tree::Tree;
use crate::value::{Data, Leaf, Mode, Value};

/// Adds a problem on the line of a call.
pub(crate) fn at(found: &mut Problems, site: &Site, message: impl Into<String>) {
    found.add_once(Problem::new(clean(&site.file), site.line(), message));
}

/// The problems of one call, each after what the call is.
struct AtCall<'a> {
    call: &'a Call,
    found: &'a mut Problems,
}

impl AtCall<'_> {
    fn add(&mut self, message: impl std::fmt::Display) {
        at(self.found, &self.call.at, format!("{}: {message}", self.call.what()));
    }
}

/// The folders of aqt-rig's own files: machine.yaml with the report token, and the state.
const OWN_FOLDERS: [&str; 2] = ["~/.config/aqt-rig", "~/.local/state/aqt-rig"];

/// Says how a target touches a folder of aqt-rig's own.
pub(crate) fn touches_own_folder(target: &str, os: Option<Os>) -> Option<String> {
    let written = target_key(target, os);
    OWN_FOLDERS.into_iter().find_map(|folder| {
        let own = target_key(folder, os);
        let how = if written == own {
            "is"
        } else if inside(&written, &own) {
            "lies in"
        } else if inside(&own, &written) {
            "holds"
        } else {
            return None;
        };
        Some(format!("{how} {folder}, where aqt-rig keeps its own files"))
    })
}

/// A target as the file systems of `os` compare it. `None` is an OS no profile can be for.
pub(crate) fn target_key(target: &str, os: Option<Os>) -> String {
    let path = clean(&target.replace('\\', "/"));
    if os.is_some_and(Os::ignores_case) { fold_case(&path) } else { path }
}

/// Why a file or link may not be made at a target.
fn unsafe_target(target: &str, os: Option<Os>) -> Option<String> {
    let problem = if holds_home(target) {
        "is the home folder or a folder above it, which would move the home folder aside"
    } else if target.contains('\\') {
        "holds a backslash, which Windows reads as a folder separator; write the path with /"
    } else if names_parent(target) {
        "names .. after a name, which a link to a folder there can lead into the repo; write the path without it"
    } else {
        return touches_own_folder(target, os);
    };
    Some(problem.into())
}

/// Whether a target is the home folder or a folder above it: `~`, `~/..`, `/` or the root of a drive.
fn holds_home(target: &str) -> bool {
    let slashed = target.replace('\\', "/");
    if let Some(rest) = format!("{slashed}/").strip_prefix("~/") {
        let rest = clean(rest);
        return rest == "." || rest.replace("..", "").trim_matches('/').is_empty();
    }
    let path = clean(&slashed);
    path == "/" || (2..=3).contains(&path.len()) && path.as_bytes().get(1) == Some(&b':')
}

/// Whether a `..` follows a name. The name may be a link to a folder, and then `..` leads to that
/// folder's parent, which the path does not show.
fn names_parent(target: &str) -> bool {
    target
        .split(['/', '\\'])
        .skip_while(|name| matches!(*name, "" | "~" | "." | ".."))
        .any(|name| name == "..")
}

/// Checks each call and what spans two calls of a profile.
pub(crate) fn check_calls(tree: &Tree, os: Option<Os>, calls: &[Call], found: &mut Problems) {
    let mut seen = Seen { tree, os, ..Seen::new(tree) };
    for call in calls {
        let mut problems = AtCall { call, found: &mut *found };
        if let Some(problem) = call.target().and_then(|target| unsafe_target(target, os)) {
            problems.add(problem);
            continue;
        }
        match &call.kind {
            CallKind::Link(link) => seen.link(call, link, &mut problems),
            CallKind::File(file) => seen.file(call, file, &mut problems),
            CallKind::Step(step) => seen.step(call, step, &mut problems),
            CallKind::Clean(_) => {}
        }
    }
    for parts in seen.parts.values() {
        check_leaves(parts, found);
    }
    check_nesting(os, calls, found);
}

/// The calls of a profile so far. Links and files are kept by the key of their target.
struct Seen<'c> {
    tree: &'c Tree,
    os: Option<Os>,
    links: BTreeMap<String, &'c Call>,
    parts: BTreeMap<String, Vec<(&'c Call, &'c File)>>,
    steps: BTreeMap<&'c str, &'c Call>,
    undos: BTreeMap<(Shell, &'c str, String), &'c Call>,
}

impl<'c> Seen<'c> {
    fn new(tree: &'c Tree) -> Self {
        Self {
            tree,
            os: None,
            links: BTreeMap::new(),
            parts: BTreeMap::new(),
            steps: BTreeMap::new(),
            undos: BTreeMap::new(),
        }
    }

    fn link(&mut self, call: &'c Call, link: &Link, problems: &mut AtCall<'_>) {
        if !self.tree.holds(&link.source) {
            problems.add(format_args!("{} is outside the repo", link.source));
            return;
        }
        let key = target_key(&link.target, self.os);
        if let Some(earlier) = self.links.get(&key) {
            problems
                .add(format_args!("is also linked at {}; link a target once", earlier.at.short()));
        }
        if let Some((earlier, _)) = self.parts.get(&key).and_then(|parts| parts.first()) {
            problems.add(format_args!(
                "is also a file at {}; make it a link or a file",
                earlier.at.short()
            ));
        }
        self.links.insert(key, call);
    }

    fn file(&mut self, call: &'c Call, file: &'c File, problems: &mut AtCall<'_>) {
        let key = target_key(&file.target, self.os);
        if let Some(earlier) = self.links.get(&key) {
            problems.add(format_args!(
                "is also a link at {}; make it a link or a file",
                earlier.at.short()
            ));
        }
        let parts = self.parts.entry(key).or_default();
        if let Some((earlier, first)) = parts.first() {
            let (site, format) = (earlier.at.short(), file.format);
            if first.target != file.target {
                let os = self.os.map_or("", Os::name);
                problems.add(format_args!(
                    "is {} at {site}, which {os} reads as the same file; write it one way",
                    first.target
                ));
            } else if first.format != format {
                problems.add(format_args!(
                    "is {format} here and {} at {site}; one file has one format",
                    first.format
                ));
            }
        }
        if let FileFormat::Keys(format) = file.format
            && let Err(error) = doc::check(format, &file.content.shape())
        {
            problems.add(error);
        }
        parts.push((call, file));
    }

    fn step(&mut self, call: &'c Call, step: &'c Step, problems: &mut AtCall<'_>) {
        if let Some(earlier) = self.steps.insert(&step.name, call) {
            problems.add(format_args!(
                "is also declared at {}; give each step a name of its own",
                earlier.at.short()
            ));
        }
        if let Some(undo) = &step.undo {
            let env = step.env.iter().map(|(name, value)| format!("{name:?}={};", value.json()));
            let key = (undo.command.shell, undo.command.text.as_str(), env.collect());
            if let Some(earlier) = self.undos.insert(key, call) {
                problems.add(format_args!(
                    "has the same undo as {} at {}, so removing one would undo what the other installed; give each its own undo",
                    earlier.what(),
                    earlier.at.short()
                ));
            }
        }
        for action in step.actions() {
            if let Action::Download(Download { target, .. }) = action
                && let Some(problem) = unsafe_target(target, self.os)
            {
                problems.add(problem);
            }
            if let Some(path) = action.repo_file().filter(|path| !self.tree.holds(path)) {
                problems.add(format_args!("{}(): {path} is outside the repo", action.name()));
            }
        }
        check_env(step, problems);
    }
}

fn check_env(step: &Step, problems: &mut AtCall<'_>) {
    let mut names: Vec<_> = step.env.keys().collect();
    names.sort_by_key(|name| (name.to_ascii_uppercase(), *name));
    let mut before: Option<&String> = None;
    for name in names {
        if let Some(problem) = env_name_problem(name) {
            problems.add(format_args!("env: {problem}"));
        }
        if let Some(before) = before.filter(|before| fold_case(before) == fold_case(name)) {
            problems.add(format_args!(
                "env: {before} and {name} differ only in case, which Windows reads as one variable"
            ));
        }
        before = Some(name);
    }
}

fn env_name_problem(name: &str) -> Option<String> {
    let upper = name.to_ascii_uppercase();
    if !is_variable_name(name) {
        let name = quote(name);
        Some(format!(
            "{name} is no variable name: letters, digits and _, not starting with a digit"
        ))
    } else if matches!(upper.as_str(), "HOME" | "PATH" | "DOTFILES")
        || upper.starts_with("AQT_RIG_")
    {
        Some(format!("{name} is a variable aqt-rig sets itself; give the value another name"))
    } else {
        None
    }
}

/// Whether a shell and `.env.schema` read the name as a variable.
pub fn is_variable_name(name: &str) -> bool {
    !name.is_empty()
        && !name.starts_with(|c: char| c.is_ascii_digit())
        && name.bytes().all(|b| b.is_ascii_alphanumeric() || b == b'_')
}

/// Reports two parts of one file that set one leaf differently, or a leaf where the other sets keys.
/// A part under `m.when` may differ from the others, and is checked against itself.
fn check_leaves(parts: &[(&Call, &File)], found: &mut Problems) {
    let Some((_, first)) = parts.first() else { return };
    // The content of a text file is one leaf at no path, which every format compares alike.
    let format = match first.format {
        FileFormat::Keys(format) => format,
        FileFormat::Text => Format::Json,
    };
    let mut on_every_machine: Vec<(Leaf, &Call)> = Vec::new();
    for (call, file) in parts {
        let mut own = Vec::new();
        let conditional = !call.when.is_empty();
        let seen = if conditional { &mut own } else { &mut on_every_machine };
        let of_other_parts = seen.len();
        for leaf in file.content.leaves() {
            let compared = if doc::overlaps_itself(format) { seen.len() } else { of_other_parts };
            let compared = seen.iter().take(compared);
            for (earlier, by) in compared.filter(|(earlier, _)| clash(format, earlier, &leaf)) {
                let named = |leaf: &Leaf| {
                    if leaf.path.0.is_empty() {
                        "its content".into()
                    } else {
                        leaf.path.to_string()
                    }
                };
                let earlier_name =
                    if earlier.path == leaf.path { String::new() } else { named(earlier) + " " };
                let advice = if conditional {
                    "set it once in this call"
                } else {
                    "set it once, or inside m.when"
                };
                let modes_differ = !same_mode(&leaf.mode, &earlier.mode);
                let value = |leaf: &Leaf| {
                    let mode = modes_differ.then(|| leaf.mode.clone());
                    Value { mode, data: leaf.value.data.clone() }.to_string()
                };
                AtCall { call, found: &mut *found }.add(format_args!(
                    "sets {} to {}, which {} sets {earlier_name}to {}; {advice}",
                    named(&leaf),
                    value(&leaf),
                    by.at.short(),
                    value(earlier),
                ));
            }
            seen.push((leaf, call));
        }
    }
}

fn same_mode(a: &Mode, b: &Mode) -> bool {
    std::mem::discriminant(a) == std::mem::discriminant(b)
}

fn clash(format: Format, a: &Leaf, b: &Leaf) -> bool {
    if doc::same_leaf(format, &a.path, &b.path) {
        a.mode != b.mode
            || a.value.json() != b.value.json() && !same_in_file(format, &a.value, &b.value)
    } else {
        doc::overlaps(format, &a.path, &b.path)
    }
}

/// Whether two literals are one value in the file: INI and gitconfig hold text, so `false` and
/// `"false"` are. A value of the machine compares as written.
fn same_in_file(format: Format, a: &Value, b: &Value) -> bool {
    match (&a.data, &b.data) {
        (Data::Literal(a), Data::Literal(b)) => {
            doc::in_format(format, a.into()) == doc::in_format(format, b.into())
        }
        (Data::Literal(_) | Data::List(_) | Data::Object(_) | Data::Reference(_), _) => false,
    }
}

/// Reports a target inside the target of a link, which would be made in the repo. A link to the very
/// file the outer link already reaches changes nothing and stays allowed.
fn check_nesting(os: Option<Os>, calls: &[Call], found: &mut Problems) {
    let links: Vec<(&Call, &Link)> = calls
        .iter()
        .filter_map(|call| match &call.kind {
            CallKind::Link(link) => Some((call, link)),
            CallKind::File(_) | CallKind::Step(_) | CallKind::Clean(_) => None,
        })
        .collect();
    for call in calls {
        let Some(target) = call.target() else { continue };
        let key = target_key(target, os);
        let around = |(_, outer): &&(&Call, &Link)| inside(&key, &target_key(&outer.target, os));
        let Some((outer_call, outer)) = links.iter().find(around) else { continue };
        let into = format!(
            "is inside {}, which {} links into the repo",
            outer.target,
            outer_call.at.short()
        );
        let mut problems = AtCall { call, found: &mut *found };
        match &call.kind {
            CallKind::Link(link) => {
                // The rest keeps its case, since it names a file under the outer source.
                let depth = target_key(&outer.target, os).split('/').count();
                let path = clean(&target.replace('\\', "/"));
                let rest: Vec<_> = path.split('/').skip(depth).collect();
                let reached = format!("{}/{}", outer.source, rest.join("/"));
                if target_key(&link.source, os) != target_key(&reached, os) {
                    problems.add(format_args!("{into}, so this link would be made in the repo; link the folder or the files in it, not both"));
                }
            }
            CallKind::File(_) => {
                problems.add(format_args!("{into}, so this file would be written into the repo"));
            }
            CallKind::Step(_) | CallKind::Clean(_) => {}
        }
    }
}

/// Reports files of the repo that the calls name and that do not exist. Apply reports each where it
/// meets it, so only validate and the check of a push fail on them.
pub(crate) fn check_sources(tree: &Tree, calls: &[Call], found: &mut Problems) {
    for call in calls {
        let sources = match &call.kind {
            CallKind::Link(link) => vec![(String::new(), link.source.as_str())],
            CallKind::Step(step) => step
                .actions()
                .into_iter()
                .filter_map(|action| Some((format!("{}(): ", action.name()), action.repo_file()?)))
                .collect(),
            CallKind::File(_) | CallKind::Clean(_) => Vec::new(),
        };
        for (label, path) in sources {
            if tree.holds(path) && !tree.exists(path) {
                AtCall { call, found: &mut *found }
                    .add(format_args!("{label}{}", tree.missing(path)));
            }
        }
    }
}

/// The path of the repo a link marks with `sync: true`.
pub(crate) fn mark_of(call: &Call) -> Option<String> {
    match &call.kind {
        CallKind::Link(link) if link.sync => Some(clean(&link.source)),
        CallKind::Link(_) | CallKind::File(_) | CallKind::Step(_) | CallKind::Clean(_) => None,
    }
}

pub(crate) fn nested(a: &str, b: &str) -> bool {
    is_or_is_in(a, b) || is_or_is_in(b, a)
}

/// Reports a path of the repo under two marks, or under a mark and a folder of skills. Sync takes the
/// marks of every profile, and would commit the path by the rules of only one of them.
pub(crate) fn check_marks<'c>(
    calls: impl Iterator<Item = &'c Call>,
    skill_folders: &[String],
    found: &mut Problems,
) {
    let mut seen: Vec<(&Call, String)> = Vec::new();
    for call in calls {
        let Some(mark) = mark_of(call) else { continue };
        if seen.iter().any(|(earlier, other)| earlier.at == call.at && *other == mark) {
            continue;
        }
        let mut problems = AtCall { call, found: &mut *found };
        for folder in skill_folders.iter().filter(|folder| nested(&mark, folder)) {
            problems.add(format_args!("marks {mark} with sync: true, and an m.skills call takes skills from {folder}, which sync commits by their own rules; a repo path may be under one such mark only"));
        }
        for (earlier, other) in
            seen.iter().filter(|(_, other)| *other != mark && nested(&mark, other))
        {
            problems.add(format_args!("marks {mark} with sync: true, and {} at {} marks {other}; a repo path may be under one such mark only", earlier.what(), earlier.at.short()));
        }
        seen.push((call, mark));
    }
}
