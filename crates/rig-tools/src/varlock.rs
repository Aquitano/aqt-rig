use std::collections::{BTreeMap, BTreeSet};
use std::ffi::OsStr;
use std::fmt::{self, Display, Formatter};
use std::io;
use std::path::Path;
use std::time::Duration;

use rig_config::{Available, Given, Secret};
use rig_native::doc;
use rig_native::if_there;
use rig_native::process::{Failure, RunError};
use serde::{Deserialize, Deserializer};
use serde_json::value::RawValue;

use crate::pins::Tool;
use crate::place::How;
use crate::tools::{QUIET, Tools};

/// Declares the values of a repo.
pub const SCHEMA: &str = ".env.schema";
/// Holds this machine's own values. Git ignores it, and Varlock reads it by itself.
pub const LOCAL: &str = ".env.local";

const LIMIT: Duration = Duration::from_mins(2);

/// For the owner alone: an agent that runs `varlock load` puts parts of secrets in its transcript.
const SEE_WHY: &str =
    "; the owner can see why with varlock load in the repo, which prints parts of secret values";

/// What Varlock made of the schema and `.env.local` on this machine.
#[derive(Debug, Default)]
pub struct Loaded {
    /// The declared names, and those `.env.local` adds.
    pub items: BTreeMap<String, Item>,
    /// The text of every sensitive value, also of one that breaks its rule.
    pub(crate) hidden: Vec<Secret<String>>,
}

/// What Varlock has for one name.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Item {
    /// Unusable while there is a problem.
    pub value: Available,
    pub problem: Option<ItemProblem>,
    /// Whether a value is there, also one that breaks its rule.
    pub is_set: bool,
}

/// Why a value cannot be used.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct ItemProblem {
    pub cause: Cause,
    /// What Varlock says. `None` where it could quote a secret.
    pub message: Option<String>,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Cause {
    /// It is required and has no value.
    Missing,
    /// Its source gave none here, such as a password manager that is locked. No line is wrong.
    Unresolved,
    /// The schema calls a function in a way that fails on every machine.
    Misused,
    /// It is made of another value that has a problem of its own.
    Dependency,
    /// It breaks its rule.
    Broken,
}

/// Why Varlock gave no values at all. None of these quotes what Varlock printed.
#[derive(Debug, thiserror::Error)]
pub enum Unread {
    #[error(
        "varlock did not run, since aqt-rig only found this repo in the current folder, and its .env.schema can start programs"
    )]
    NotChosen,
    #[error("varlock is not on the tool path{}", after_semicolon(.hint.as_deref()))]
    NotFound { hint: Option<String> },
    #[error("varlock could not load {SCHEMA}: mise has no version of varlock for this folder; {}", or_pin(.hint.as_deref(), "in a mise file the profile links"))]
    NoMiseVersion { hint: Option<String> },
    #[error("varlock could not read {0}{SEE_WHY}")]
    File(EnvFile),
    #[error("varlock could not load {SCHEMA}{SEE_WHY}")]
    Schema,
    #[error("varlock could not load {SCHEMA}: {0}")]
    NotRun(#[source] Failure),
    #[error("varlock could not load {SCHEMA} ({status}){SEE_WHY}")]
    NoJson { status: String },
    #[error(
        "{SCHEMA}:{line} still says @currentEnv=$RIG_PROFILE, which aqt-rig no longer supports, so no value is read until that line goes; aqt-rig validate says where the values of .env.<profile> files go"
    )]
    ProfileHeader { line: usize },
}

/// A file Varlock reads.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum EnvFile {
    Schema,
    Local,
}

#[derive(Debug, thiserror::Error)]
pub enum CodegenError {
    #[error(transparent)]
    Unread(#[from] Unread),
    #[error("varlock codegen did not run: mise has no version of varlock for this folder; {}", or_pin(.hint.as_deref(), "in a mise file the profile links"))]
    NoMiseVersion { hint: Option<String> },
    #[error(
        "varlock codegen failed for {SCHEMA} ({status}); run varlock codegen in the repo to see why"
    )]
    Failed { status: String },
    /// The schema or the types could not be written or read.
    #[error(transparent)]
    Files(#[from] io::Error),
}

impl Display for EnvFile {
    fn fmt(&self, f: &mut Formatter<'_>) -> fmt::Result {
        f.write_str(match self {
            Self::Schema => SCHEMA,
            Self::Local => LOCAL,
        })
    }
}

fn after_semicolon(hint: Option<&str>) -> String {
    hint.map(|hint| format!("; {hint}")).unwrap_or_default()
}

/// What to do about a shim of mise without a version: the download, where there is one, or a pin.
pub fn or_pin(hint: Option<&str>, place: &str) -> String {
    match hint {
        Some(hint) => format!("{hint}, or pin a version {place}"),
        None => format!("pin a version {place}"),
    }
}

struct Ran {
    stdout: Vec<u8>,
    stderr: String,
    /// `None` for one that succeeded.
    failure: Option<Failure>,
}

impl Ran {
    /// Whether the first line is the one of a mise shim that has no version for the folder.
    fn is_refused_by_mise(&self) -> bool {
        let line = self.stderr.lines().map(str::trim).find(|line| !line.is_empty());
        line == Some("mise ERROR No version is set for shim: varlock")
    }
}

impl Tools<'_> {
    /// Runs Varlock once, which layers `.env.local` over the schema by itself. Its environment is
    /// without the names in `hide`, so a shell and the timer read the same values. A repo without a
    /// schema has no values and starts nothing.
    ///
    /// The outer error is a schema that may be there and cannot be looked at.
    pub fn load(&self, hide: &[String]) -> io::Result<Option<Result<Loaded, Unread>>> {
        if !self.place.repo.path.join(SCHEMA).try_exists()? {
            return Ok(None);
        }
        // Never --agent, which redacts the values, and never its other output, which shows the first
        // characters of sensitive ones.
        let args = ["load", "--format", "json-full", "--skip-cache"];
        Ok(Some(self.load_first(&args, hide).and_then(|ran| self.read(ran))))
    }

    /// The first Varlock on the path is not asked for its version when it prints the values, which
    /// is an answer too. A shim of mise without a version is passed over as it would be there.
    fn load_first(&self, args: &[&str], hide: &[String]) -> Result<Ran, Unread> {
        if !self.place.repo.is_chosen() {
            return Err(Unread::NotChosen);
        }
        let Some(first) = self.unasked_varlock() else { return self.run_varlock(args, hide) };
        let ran = self.run_this_varlock(&first, args, hide);
        if serde_json::from_slice::<Printed<'_>>(&ran.stdout).is_ok_and(|p| p.config.is_some()) {
            self.trust_varlock(first);
            return Ok(ran);
        }
        let silent = ran.is_refused_by_mise().then_some(first.as_path());
        match self.varlock_but(silent) {
            Some(found) if found.program != first => {
                Ok(self.run_this_varlock(&found.program, args, hide))
            }
            Some(_) | None => Ok(ran),
        }
    }

    /// Varlock exits 1 while a value is invalid and still prints the JSON, so only the JSON says
    /// whether it loaded.
    fn read(&self, ran: Ran) -> Result<Loaded, Unread> {
        let printed: Option<Printed<'_>> = serde_json::from_slice(&ran.stdout).ok();
        let Some((config, errors)) = printed.and_then(|p| Some((p.config?, p.errors))) else {
            return Err(match ran.failure {
                Some(failure) if !matches!(failure, Failure::Exit(_)) => Unread::NotRun(failure),
                Some(_) | None if ran.is_refused_by_mise() => {
                    Unread::NoMiseVersion { hint: self.install_hint(Tool::Varlock) }
                }
                failure => Unread::NoJson { status: status(failure.as_ref()) },
            });
        };
        let errors = errors.unwrap_or_default();
        let roots = errors.root.unwrap_or_default();
        if !roots.is_empty() {
            return Err(root_error(&roots));
        }
        loaded(config, &errors.config_items.unwrap_or_default())
    }

    /// Has Varlock write the types that the schema in `folder`, a slash path of the repo, asks for.
    pub fn codegen(&self, folder: &str) -> Result<(), CodegenError> {
        let ran = self.run_varlock(&["codegen", "--path", folder], &[])?;
        match &ran.failure {
            None => Ok(()),
            Some(_) if ran.is_refused_by_mise() => {
                Err(CodegenError::NoMiseVersion { hint: self.install_hint(Tool::Varlock) })
            }
            failure @ Some(_) => Err(CodegenError::Failed { status: status(failure.as_ref()) }),
        }
    }

    /// The description the schema gives a name. Of `varlock explain` only that line is read, since the
    /// rest shows the first characters of a sensitive value. It exits 1 while the value is invalid,
    /// which is when it is asked for.
    pub(crate) fn describe(&self, name: &str) -> Option<String> {
        let ran = self.run_varlock(&["explain", name], &[]).ok()?;
        let printed = String::from_utf8_lossy(&ran.stdout);
        let description = printed.lines().find_map(|line| line.trim().strip_prefix("Description:"));
        description.map(|text| text.trim().to_owned()).filter(|text| !text.is_empty())
    }

    /// Every run of Varlock but the question for its version. Its schema can name programs to start.
    fn run_varlock(&self, args: &[&str], hide: &[String]) -> Result<Ran, Unread> {
        if !self.place.repo.is_chosen() {
            return Err(Unread::NotChosen);
        }
        let Some(found) = self.varlock() else {
            return Err(Unread::NotFound { hint: self.missing_hint(Tool::Varlock) });
        };
        Ok(self.run_this_varlock(&found.program, args, hide))
    }

    fn run_this_varlock(&self, program: &Path, args: &[&str], hide: &[String]) -> Ran {
        // The state of an aqt-rig started under varlock run would make Varlock reuse that run's
        // values. RIG_PROFILE would make a schema from before 0.8.0 layer another file.
        let environment = self.place.environment.without(|name| {
            let upper = name.to_ascii_uppercase();
            upper.starts_with("_VARLOCK_")
                || upper.starts_with("__VARLOCK_")
                || upper == "RIG_PROFILE"
                || hide.iter().any(|hidden| hidden.eq_ignore_ascii_case(name))
        });
        let path = self.search_path();
        // Varlock colours its text when it sees CI, which breaks reading lines such as Description:.
        let mut set: Vec<(&str, &OsStr)> =
            vec![("PATH", &path), ("NO_COLOR", "1".as_ref()), ("FORCE_COLOR", "0".as_ref())];
        set.extend(QUIET.iter().map(|(name, value)| (*name, OsStr::new(value))));
        // Varlock is the one program a service token reaches: its 1Password plugin signs in with it.
        set.extend(environment.matching(is_service_token));
        let args: Vec<_> = args.iter().map(OsStr::new).collect();
        let how = How::captured(LIMIT);
        let (output, failure) = match self.place.run(program, &args, environment.with(&set), how) {
            Ok(output) => (output, None),
            Err(RunError { failure, output, .. }) => (*output, Some(failure)),
        };
        Ran {
            stdout: output.stdout.kept,
            stderr: String::from_utf8_lossy(&output.stderr.kept).into_owned(),
            failure,
        }
    }
}

fn is_service_token(name: &str) -> bool {
    ["OP_SERVICE_ACCOUNT_TOKEN", "OP_TOKEN"].iter().any(|token| name.eq_ignore_ascii_case(token))
}

fn status(failure: Option<&Failure>) -> String {
    match failure {
        None => "it printed no JSON".into(),
        Some(Failure::Exit(status)) => exit_status(*status),
        Some(
            failure @ (Failure::Start(_)
            | Failure::Contain(_)
            | Failure::Deadline(_)
            | Failure::Cancelled
            | Failure::OutputHeld
            | Failure::Wait(_)),
        ) => failure.to_string(),
    }
}

pub(crate) fn exit_status(status: std::process::ExitStatus) -> String {
    status.code().map_or_else(|| status.to_string(), |code| format!("exit status {code}"))
}

/// What `varlock load --format json-full` prints, as far as it is read.
#[derive(Deserialize)]
struct Printed<'a> {
    #[serde(borrow, default)]
    config: Option<BTreeMap<String, Option<PrintedItem<'a>>>>,
    #[serde(default)]
    errors: Option<PrintedErrors>,
}

#[derive(Default, Deserialize)]
#[serde(rename_all = "camelCase", default)]
struct PrintedItem<'a> {
    #[serde(borrow, deserialize_with = "written")]
    value: Option<&'a RawValue>,
    is_sensitive: bool,
    is_internal: bool,
}

#[derive(Default, Deserialize)]
#[serde(rename_all = "camelCase", default)]
struct PrintedErrors {
    root: Option<Vec<String>>,
    config_items: Option<BTreeMap<String, String>>,
}

/// Keeps a `null` that is written apart from a value that is not.
fn written<'de: 'a, 'a, D: Deserializer<'de>>(value: D) -> Result<Option<&'a RawValue>, D::Error> {
    <&RawValue>::deserialize(value).map(Some)
}

/// Its message is not taken over, since it can quote what the schema's loader printed.
fn root_error(messages: &[String]) -> Unread {
    let named = messages.iter().find_map(|message| {
        [EnvFile::Schema, EnvFile::Local].into_iter().find(|file| {
            message.strip_prefix(&file.to_string()).is_some_and(|rest| rest.starts_with(':'))
        })
    });
    named.map_or(Unread::Schema, Unread::File)
}

fn loaded(
    config: BTreeMap<String, Option<PrintedItem<'_>>>,
    errors: &BTreeMap<String, String>,
) -> Result<Loaded, Unread> {
    let mut read = Vec::new();
    for (name, item) in config {
        let item = item.unwrap_or_default();
        if item.is_internal || is_service_token(&name) {
            continue;
        }
        let value = item.value.map(|json| doc::from_json(json.get().as_bytes())).transpose();
        let value =
            value.map_err(|_| Unread::NoJson { status: "a value cannot be read".into() })?;
        read.push((name, item.is_sensitive, value, item.value.map_or("", RawValue::get)));
    }
    let hidden: Vec<Secret<String>> = read
        .iter()
        .filter(|(_, sensitive, ..)| *sensitive)
        .filter_map(|(name, _, value, json)| {
            let text = match value.as_ref()? {
                doc::Value::String(text) => text.clone(),
                doc::Value::Null => return None,
                doc::Value::Object(_)
                | doc::Value::Array(_)
                | doc::Value::Datetime(_)
                | doc::Value::Bytes(_)
                | doc::Value::Integer(_)
                | doc::Value::Float(_)
                | doc::Value::Bool(_) => (*json).to_owned(),
            };
            (!text.is_empty()).then(|| Secret::new(vec![name.clone()], text))
        })
        .collect();
    let unclear = built_from_public(&read, errors);
    let items = read.into_iter().map(|(name, sensitive, value, _)| {
        let sensitive = sensitive && !unclear.contains(&name);
        let problem = errors.get(&name).filter(|message| !message.is_empty()).map(|message| {
            let shown = !sensitive && !quotes_secret(message, &hidden);
            ItemProblem { cause: Cause::of(message), message: shown.then(|| message.clone()) }
        });
        let is_set = value.is_some();
        let given = match (&problem, value) {
            (Some(_), _) => Given::Unusable,
            (None, Some(value)) => Given::Value(value),
            (None, None) => Given::Unset,
        };
        let value = if sensitive {
            Available::Sensitive(match given {
                Given::Value(value) => Given::Value(Secret::new(vec![name.clone()], value)),
                Given::Unset => Given::Unset,
                Given::Unusable => Given::Unusable,
            })
        } else {
            Available::Public(given)
        };
        (name, Item { value, problem, is_set })
    });
    let items = items.collect();
    Ok(Loaded { items, hidden })
}

/// The names without a value here that are built from a public one, such as an address from a host that is
/// not set yet. Varlock calls each of them sensitive until it can resolve it, whatever the schema says, so
/// these wait like the value they need. One built from a sensitive value stays sensitive.
fn built_from_public(
    read: &[(String, bool, Option<doc::Value>, &str)],
    errors: &BTreeMap<String, String>,
) -> BTreeSet<String> {
    let sensitive: BTreeMap<&str, bool> =
        read.iter().map(|(name, sensitive, ..)| (name.as_str(), *sensitive)).collect();
    let needed = |name: &str| errors.get(name).and_then(|message| dependency(message));
    let is_public = |name: &String| {
        let mut chain = std::iter::successors(needed(name), |name| needed(name)).take(read.len());
        chain.any(|name| needed(name).is_none() && sensitive.get(name) == Some(&false))
    };
    let unset = read.iter().filter(|(_, _, value, _)| value.is_none());
    unset.map(|(name, ..)| name).filter(|name| is_public(name)).cloned().collect()
}

/// Whether the message about a public value holds a secret one, such as that of a value made of it. A
/// text of fewer than four characters is in many messages by chance and says little.
fn quotes_secret(message: &str, hidden: &[Secret<String>]) -> bool {
    hidden.iter().any(|secret| secret.expose().len() >= 4 && message.contains(secret.expose()))
}

impl Item {
    pub fn is_sensitive(&self) -> bool {
        match self.value {
            Available::Sensitive(_) => true,
            Available::Public(_) => false,
        }
    }

    pub(crate) fn cause(&self) -> Option<Cause> {
        self.problem.as_ref().map(|problem| problem.cause)
    }

    /// Says what is wrong with the value `name` without quoting a secret.
    pub fn explain(&self, name: &str) -> Option<String> {
        let problem = self.problem.as_ref()?;
        Some(match (problem.cause, &problem.message) {
            (Cause::Missing, _) => format!("{name} is required and has no value"),
            (_, Some(message)) => format!("{name}: {message}"),
            (Cause::Unresolved, None) => format!(
                "{name} got no value from the source {SCHEMA} names, such as a password manager that is locked{SEE_WHY}"
            ),
            (Cause::Misused | Cause::Dependency | Cause::Broken, None) if self.is_sensitive() => {
                format!(
                    "{name} breaks its rule in {SCHEMA}; the value is sensitive, so Varlock's message is not shown"
                )
            }
            (Cause::Misused | Cause::Dependency | Cause::Broken, None) => format!(
                "{name} breaks its rule in {SCHEMA}; Varlock's message quotes a secret, so it is not shown"
            ),
        })
    }
}

impl Cause {
    pub(crate) fn of(message: &str) -> Self {
        if message == "Value is required but is currently empty" {
            Self::Missing
        } else if is_misused(message) {
            Self::Misused
        } else if after_function(message).is_some()
            || message.starts_with("error resolving value: ")
        {
            Self::Unresolved
        } else if dependency(message).is_some() {
            Self::Dependency
        } else {
            Self::Broken
        }
    }
}

/// The value that the message says another one could not do without.
fn dependency(message: &str) -> Option<&str> {
    let name = message.strip_prefix("Dependency ")?.strip_suffix(" is invalid")?;
    (!name.is_empty() && !name.contains(char::is_whitespace)).then_some(name)
}

/// The function that `name(): ` at the start names, and what follows.
fn after_function(message: &str) -> Option<(&str, &str)> {
    let (name, rest) = message.split_once("(): ")?;
    is_word(name).then_some((name, rest))
}

fn is_word(text: &str) -> bool {
    !text.is_empty() && text.bytes().all(|b| b.is_ascii_alphanumeric() || b == b'_')
}

/// Whether Varlock says that a function is called in a way that fails on every machine: with the wrong
/// arguments, for a name the schema does not have, or as `forEnv()`, since aqt-rig sets no current
/// environment. A function it does not know is none of these, since a plugin may not have loaded.
fn is_misused(message: &str) -> bool {
    if message.starts_with("After switching to key-value function args") {
        return true;
    }
    let Some((function, rest)) = after_function(message) else { return false };
    let starts = |beginnings: &[&str]| beginnings.iter().any(|text| rest.starts_with(text));
    let counts = ["expects exactly ", "expects at least ", "expects at most "];
    let counted = counts.iter().filter_map(|text| rest.strip_prefix(text)).any(|rest| {
        let digits = rest.bytes().take_while(u8::is_ascii_digit).count();
        digits > 0 && rest.as_bytes().get(digits) == Some(&b' ')
    });
    counted
        || starts(&[
            "Resolver does not support key-value args",
            "Resolver expects only key-value args",
        ])
        || wants_static(rest)
        || match function {
            "forEnv" | "ref" | "regex" | "randomNum" | "randomHex" | "randomString" => true,
            "generateOtp" => starts(&["digits ", "period ", "algorithm ", "encoding "]),
            "cache" => starts(&["cannot cache "]),
            _ => false,
        }
}

/// Whether it says that an argument has to be written out, after words that name the argument.
fn wants_static(rest: &str) -> bool {
    let rest = match rest.split_once("() ") {
        Some((name, after)) if is_word(name) => after,
        Some(_) | None => rest,
    };
    let words = |text: &str| text.bytes().all(|b| b.is_ascii_alphanumeric() || b"_ ".contains(&b));
    [
        "must be a static ",
        "must be a single static ",
        "expects a static ",
        "expects a single static ",
    ]
    .iter()
    .any(|text| rest.find(text).and_then(|at| rest.get(..at)).is_some_and(words))
}

/// The line of the schema's header, the comments before its `# ---` line or first item, whose
/// decorators say `@currentEnv=$RIG_PROFILE`. Before 0.8.0 it had Varlock read `.env.<profile>`.
pub fn profile_header(repo: &Path) -> io::Result<Option<usize>> {
    let Some(schema) = if_there(std::fs::read(repo.join(SCHEMA)))? else { return Ok(None) };
    for (index, line) in String::from_utf8_lossy(&schema).split('\n').enumerate() {
        let line = line.trim();
        let Some(comment) = line.strip_prefix('#').map(str::trim_start) else {
            if line.is_empty() {
                continue;
            }
            return Ok(None);
        };
        if names_profile(comment) {
            return Ok(Some(index + 1));
        }
        if comment.len() >= 3 && comment.bytes().all(|b| b == b'-') {
            return Ok(None);
        }
    }
    Ok(None)
}

fn names_profile(comment: &str) -> bool {
    comment.starts_with('@')
        && comment.match_indices("@currentEnv").any(|(at, decorator)| {
            let (before, rest) = comment.split_at(at);
            let value = rest
                .strip_prefix(decorator)
                .and_then(|rest| rest.trim_start().strip_prefix('='))
                .and_then(|rest| rest.trim_start().strip_prefix("$RIG_PROFILE"));
            let ends =
                |rest: &str| !rest.starts_with(|c: char| c.is_ascii_alphanumeric() || c == '_');
            (before.is_empty() || before.ends_with(char::is_whitespace)) && value.is_some_and(ends)
        })
}
