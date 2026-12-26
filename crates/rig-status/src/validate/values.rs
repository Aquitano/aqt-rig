use std::collections::{BTreeMap, BTreeSet};
use std::fs;
use std::io;
use std::path::Path;
use std::sync::LazyLock;

use regex_lite::Regex;
use rig_config::{Call, Exposed, Plan, Reference, Site, suggest};
use rig_tools::{
    Cause, Item, LOCAL, SCHEMA, Tool, Tools, Unread, declare_hint, or_pin, profile_header,
};

use super::{CheckError, Problem};

type Plans = BTreeMap<String, Plan>;

/// Finds what is left of the values per profile that aqt-rig no longer supports, and says where each
/// goes instead.
pub fn of_profiles<'a>(
    repo: &Path,
    profiles: impl Iterator<Item = &'a String> + Clone,
) -> Result<Vec<Problem>, CheckError> {
    let mut found = Vec::new();
    if let Some(line) = profile_header(repo).map_err(CheckError::Schema)? {
        let line = u32::try_from(line).unwrap_or(u32::MAX);
        found.push(Problem::new(SCHEMA, line, "aqt-rig no longer gives Varlock RIG_PROFILE or supports .env.<profile> files; move their values into module arguments in rig.ts, delete this line and the RIG_PROFILE item, and write @optional for a value that @required=forEnv() asked only of one profile"));
    }
    for entry in fs::read_dir(repo).map_err(CheckError::ValuesFiles)? {
        let entry = entry.map_err(CheckError::ValuesFiles)?;
        let file = entry.file_name().to_string_lossy().into_owned();
        let same = |name: &str| file.to_lowercase() == name.to_lowercase();
        let is_folder = entry.file_type().map_err(CheckError::ValuesFiles)?.is_dir();
        if is_folder || same(SCHEMA) || same(LOCAL) {
            continue;
        }
        for profile in profiles.clone() {
            let message = if same(&format!(".env.{profile}")) {
                format!(
                    "aqt-rig no longer supports .env.<profile> files; pass each value in it as an argument to a module that profile {profile} calls in rig.ts, then delete the file"
                )
            } else if same(&format!(".env.{profile}.local")) {
                format!(
                    "aqt-rig no longer supports .env.<profile>.local files; move each value in it into {LOCAL}, which rig.ts reads as env.NAME, or into an argument of a module that profile {profile} calls in rig.ts, then delete the file"
                )
            } else {
                continue;
            };
            found.push(Problem::new(&*file, 0, message));
        }
    }
    Ok(found)
}

#[derive(Default)]
pub struct Checked {
    pub problems: Vec<Problem>,
    /// Why there is nothing to check, when that is no problem of the config.
    pub unread: Option<String>,
}

/// Runs Varlock once, as apply does, and checks what it gives against what the calls read. A value
/// that this machine has not set yet is no problem of the repo.
pub fn check(tools: &Tools<'_>, plans: &Plans) -> io::Result<Checked> {
    let mut used: Vec<String> = Vec::new();
    for plan in plans.values() {
        used.extend(plan.values().into_iter().map(String::from));
    }
    let items = match tools.load(&used)? {
        None => BTreeMap::new(),
        Some(Ok(loaded)) => loaded.items,
        Some(Err(unread)) => return Ok(why_unread(tools, &unread)),
    };
    let repo = &tools.place().repo.path;
    let mut problems: Vec<_> =
        items.iter().filter_map(|(name, item)| broken(repo, name, item)).collect();
    problems.extend(undeclared(plans, &items));
    problems.extend(exposed(plans, &items));
    Ok(Checked { problems, unread: None })
}

fn why_unread(tools: &Tools<'_>, unread: &Unread) -> Checked {
    let unchecked = "so the values and the names rig.ts reads went unchecked";
    let note = |note| Checked { problems: Vec::new(), unread: Some(note) };
    let file = match unread {
        Unread::NotChosen => return Checked::default(),
        Unread::NotFound { hint } => {
            let hint = hint.as_ref().map(|hint| format!("; {hint}")).unwrap_or_default();
            return note(format!("varlock is not on the tool path, {unchecked}{hint}"));
        }
        Unread::NoMiseVersion { .. } => {
            let how = or_pin(
                tools.install_hint(Tool::Varlock).as_deref(),
                "with mise use, globally with -g or in a mise file in the repo",
            );
            return note(format!(
                "mise has no version of varlock for this repo, {unchecked}; {how}"
            ));
        }
        Unread::File(file) => file.to_string(),
        Unread::Schema
        | Unread::NotRun(_)
        | Unread::NoJson { .. }
        | Unread::ProfileHeader { .. } => SCHEMA.into(),
    };
    Checked { problems: vec![Problem::new(file, 0, unread.to_string())], unread: None }
}

/// A value that breaks its type, on the line Varlock takes it from.
fn broken(repo: &Path, name: &str, item: &Item) -> Option<Problem> {
    let problem = item.problem.as_ref()?;
    let taken = Line::of(repo, name);
    let is_machine_made = match problem.cause {
        Cause::Missing => return None,
        Cause::Misused => false,
        // The other value is reported where it is wrong.
        Cause::Dependency => true,
        // A function such as exec() can fail on this machine alone.
        Cause::Unresolved | Cause::Broken => CALLS_FUNCTION.is_match(&taken.text),
    };
    if is_machine_made && !item.is_set {
        return None;
    }
    let shown = problem.message.as_deref().filter(|_| !item.is_sensitive());
    let message = format!("{name}: {}", shown.unwrap_or("the value is invalid"));
    Some(Problem::new(taken.file, taken.number, message))
}

#[expect(clippy::expect_used, reason = "the patterns are constant")]
fn pattern(text: &str) -> Regex {
    Regex::new(text).expect("a constant pattern")
}

/// A line whose value is a function call, such as `` TOKEN=exec(`pass show token`) ``.
static CALLS_FUNCTION: LazyLock<Regex> =
    LazyLock::new(|| pattern(r"^[^=]*=\s*[A-Za-z_][0-9A-Za-z_]*\("));
/// Varlock takes an empty value for none.
static SETS_NOTHING: LazyLock<Regex> = LazyLock::new(|| pattern(r"^[^=]*=\s*(?:#.*)?$"));

/// The line of a values file that Varlock takes a value from.
#[derive(Default)]
struct Line {
    file: &'static str,
    /// 0 when no line sets it.
    number: u32,
    text: String,
}

impl Line {
    fn of(repo: &Path, name: &str) -> Self {
        let local = Self::last(repo, LOCAL, name);
        if local.number > 0 && !SETS_NOTHING.is_match(&local.text) {
            return local;
        }
        Self::last(repo, SCHEMA, name)
    }

    /// Of several lines for a name the last one counts.
    fn last(repo: &Path, file: &'static str, name: &str) -> Self {
        let data = fs::read(repo.join(file)).unwrap_or_default();
        let text = String::from_utf8_lossy(&data);
        let lines = (1..).zip(text.split('\n'));
        let (number, text) = lines.filter(|(_, line)| sets(line, name)).last().unwrap_or_default();
        Self { file, number, text: text.into() }
    }
}

fn sets(line: &str, name: &str) -> bool {
    let line = line.trim_start();
    let exported = line.strip_prefix("export").filter(|rest| rest.starts_with(char::is_whitespace));
    [Some(line), exported].into_iter().flatten().any(|text| {
        let rest = text.trim_start().strip_prefix(name);
        rest.is_some_and(|rest| rest.trim_start().starts_with('='))
    })
}

/// The profiles that read a name at the place of a call, for each such place.
type Uses<'a> = BTreeMap<(&'a Site, &'a str), BTreeSet<&'a str>>;

fn uses<'a>(
    plans: &'a Plans,
    references: impl Fn(&'a Call) -> Vec<&'a Reference>,
    counts: impl Fn(&str) -> bool,
) -> Uses<'a> {
    let mut uses = Uses::new();
    for (profile, plan) in plans {
        for call in &plan.calls {
            for name in references(call).into_iter().filter_map(Reference::env_name) {
                if counts(name) {
                    uses.entry((&call.at, name)).or_default().insert(profile);
                }
            }
        }
    }
    uses
}

/// Each value a call reads that the schema does not declare.
fn undeclared(plans: &Plans, items: &BTreeMap<String, Item>) -> Vec<Problem> {
    let is_undeclared = |name: &str| !items.contains_key(name);
    // One declaration serves every use, and a sensitive one would fail those outside a file's content.
    let public: BTreeSet<_> = uses(plans, Call::public_references, is_undeclared)
        .into_keys()
        .map(|(_, name)| name)
        .collect();
    let uses = uses(plans, Call::references, is_undeclared);
    let problem = |((site, name), profiles): ((&Site, &str), BTreeSet<&str>)| {
        let hint = suggest(name, items.keys().map(String::as_str));
        let then = if hint.is_empty() { ";" } else { &hint };
        let message = format!(
            "{name} is not in {SCHEMA}, so Varlock gives it no value; {} it{then} help: {}",
            who(&profiles, "reads", "read"),
            declare_hint(name, public.contains(name))
        );
        Problem::new(&*site.file, site.line(), message)
    };
    uses.into_iter().map(problem).collect()
}

/// Each sensitive value a call puts outside a file's content, which apply refuses.
fn exposed(plans: &Plans, items: &BTreeMap<String, Item>) -> Vec<Problem> {
    let is_sensitive = |name: &str| items.get(name).is_some_and(Item::is_sensitive);
    let uses = uses(plans, Call::public_references, is_sensitive);
    let problem = |((site, name), profiles): ((&Site, &str), BTreeSet<&str>)| {
        let exposed = Exposed(vec![name.into()]);
        let message = format!("{exposed}; {} it there", who(&profiles, "puts", "put"));
        Problem::new(&*site.file, site.line(), message)
    };
    uses.into_iter().map(problem).collect()
}

fn who(profiles: &BTreeSet<&str>, one: &str, many: &str) -> String {
    let names = profiles.iter().copied().collect::<Vec<_>>().join(", ");
    if profiles.len() == 1 {
        format!("profile {names} {one}")
    } else {
        format!("profiles {names} {many}")
    }
}
