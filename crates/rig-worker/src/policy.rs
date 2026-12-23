//! The worker's config, checked as a whole.

use std::collections::BTreeMap;
use std::ffi::{OsStr, OsString};
use std::fmt;
use std::io;
use std::net::{IpAddr, Ipv6Addr};
use std::ops::Deref;
use std::path::{Component, MAIN_SEPARATOR_STR, Path, PathBuf};

use serde::{Deserialize, Serialize};
use sha2::{Digest as _, Sha256};

use crate::json::{Named, Object};

const DEFAULT_TIMEOUT: u32 = 1200;
const MAX_TIMEOUT: u32 = 86_400;
const MAX_JOBS: usize = 256;

#[derive(Debug, thiserror::Error)]
pub enum PolicyError {
    #[error("read worker config: line {line}, column {column}: {problem}")]
    Json { line: usize, column: usize, problem: String },
    #[error("use a hub origin without a path, credentials or query")]
    Origin,
    #[error("the hub needs HTTPS outside localhost")]
    Insecure,
    #[error("set tokenFile, 1 to 64 slots, a volume and a nonnegative reserveGiB")]
    Basics,
    #[error("turnstashId must be a UUID")]
    TurnstashId,
    #[error("agent {0:?} needs a valid name, instructions and skills")]
    Agent(String),
    #[error("project {0:?} needs a valid name, repo and jobs")]
    Project(String),
    #[error("invalid job {0}/{1}: expected a command and a timeout of 1 to 86400 seconds")]
    Job(String, String),
    #[error("{0}/{1}: empty command argument")]
    EmptyArgument(String, String),
    #[error("a worker advertises at most 256 jobs")]
    TooManyJobs,
}

/// A complete, valid worker config. Only [`Policy::parse`] makes one.
#[derive(Clone, Debug, PartialEq)]
pub struct Policy {
    settings: Settings,
    digest: Digest,
}

/// What a policy says, with every path resolved and every default filled in.
#[derive(Clone, Debug, PartialEq)]
pub struct Settings {
    pub origin: String,
    pub token_file: PathBuf,
    pub slots: u8,
    pub reserve_gib: f64,
    pub on_battery: bool,
    pub volume: PathBuf,
    pub config_repo: Option<PathBuf>,
    pub turnstash_id: Option<String>,
    pub agents: BTreeMap<String, Agent>,
    pub projects: BTreeMap<String, Project>,
    /// Where this config's job folders go: on the volume the reserve measures, and apart from
    /// those of a worker with another config, which takes another lock.
    pub job_folders: PathBuf,
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Agent {
    pub instructions: PathBuf,
    pub skills: PathBuf,
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Project {
    pub repo: PathBuf,
    pub fetch: bool,
    pub jobs: BTreeMap<String, Recipe>,
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Recipe {
    pub program: String,
    pub args: Vec<String>,
    pub timeout_seconds: u32,
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase", deny_unknown_fields)]
struct RawPolicy {
    url: Option<String>,
    token_file: Option<String>,
    slots: Option<i64>,
    #[serde(rename = "reserveGiB")]
    reserve_gib: Option<serde_json::Number>,
    on_battery: Option<bool>,
    volume: Option<String>,
    config_repo: Option<String>,
    turnstash_id: Option<String>,
    agents: Option<Named<Option<Object<RawAgent>>>>,
    projects: Option<Named<Option<Object<RawProject>>>>,
}

#[derive(Default, Deserialize)]
#[serde(deny_unknown_fields)]
struct RawAgent {
    instructions: Option<String>,
    skills: Option<String>,
}

#[derive(Default, Deserialize)]
#[serde(deny_unknown_fields)]
struct RawProject {
    repo: Option<String>,
    fetch: Option<bool>,
    jobs: Option<Named<Option<Object<RawRecipe>>>>,
}

#[derive(Default, Deserialize)]
#[serde(deny_unknown_fields)]
struct RawRecipe {
    command: Option<Vec<Option<String>>>,
    timeout: Option<i64>,
}

impl Policy {
    /// Reads the config `data` of `file`. Relative paths start at the folder of `file`, and `~/` at
    /// `home`.
    pub fn parse(data: &[u8], file: &Path, home: &Path) -> Result<Self, PolicyError> {
        let Object(raw) = serde_json::from_slice::<Object<RawPolicy>>(data).map_err(json_error)?;
        let origin = origin(&raw.url.unwrap_or_default())?;
        let token_file = given(raw.token_file).ok_or(PolicyError::Basics)?;
        let slots = u8::try_from(raw.slots.unwrap_or(1))
            .ok()
            .filter(|slots| (1..=64).contains(slots))
            .ok_or(PolicyError::Basics)?;
        let reserve_gib = raw
            .reserve_gib
            .map_or(Some(10.0), |reserve| reserve.as_f64())
            .filter(|reserve| *reserve >= 0.0)
            .ok_or(PolicyError::Basics)?;
        let turnstash_id = given(raw.turnstash_id);
        if turnstash_id.as_deref().is_some_and(|id| !is_any_uuid(id)) {
            return Err(PolicyError::TurnstashId);
        }
        let folder = file.parent().unwrap_or(Path::new(""));
        let resolve = |text: &str| resolve(text, folder, home);
        let volume = match raw.volume {
            None if home.is_absolute() => clean(home),
            None => join(folder, home.as_os_str()),
            Some(volume) if volume.is_empty() => return Err(PolicyError::Basics),
            Some(volume) => resolve(&volume),
        };
        let job_folders = volume
            .join(".argus-jobs")
            .join(&Digest::of(file.as_os_str().as_encoded_bytes()).as_str()[..12]);
        let settings = Settings {
            origin,
            token_file: resolve(&token_file),
            slots,
            reserve_gib,
            on_battery: raw.on_battery.unwrap_or_default(),
            volume,
            config_repo: given(raw.config_repo).map(|repo| resolve(&repo)),
            turnstash_id,
            agents: agents(raw.agents, &resolve)?,
            projects: projects(raw.projects, &resolve)?,
            job_folders,
        };
        Ok(Self { settings, digest: Digest::of(data) })
    }

    /// Which bytes this policy was read from.
    pub fn digest(&self) -> &Digest {
        &self.digest
    }

    /// Every project and task that may run, sorted.
    pub fn offers(&self) -> impl Iterator<Item = (&str, &str)> {
        self.projects
            .iter()
            .flat_map(|(id, project)| project.jobs.keys().map(|task| (id.as_str(), task.as_str())))
    }

    pub fn read_token(&self) -> Result<Token, TokenError> {
        let data = std::fs::read(&self.token_file).map_err(TokenError::Read)?;
        let first = data.split(|byte| *byte == b'\n').next().unwrap_or_default();
        let token = std::str::from_utf8(first).map_err(|_| TokenError::NotText)?.trim();
        if token.is_empty() {
            return Err(TokenError::Empty);
        }
        Ok(Token(token.into()))
    }
}

impl Deref for Policy {
    type Target = Settings;
    fn deref(&self) -> &Settings {
        &self.settings
    }
}

fn agents(
    raw: Option<Named<Option<Object<RawAgent>>>>,
    resolve: &impl Fn(&str) -> PathBuf,
) -> Result<BTreeMap<String, Agent>, PolicyError> {
    let mut agents = BTreeMap::new();
    for (id, agent) in raw.map(|named| named.0).unwrap_or_default() {
        let RawAgent { instructions, skills } = agent.map(|agent| agent.0).unwrap_or_default();
        let (Some(instructions), Some(skills), true) =
            (given(instructions), given(skills), is_name(&id))
        else {
            return Err(PolicyError::Agent(id));
        };
        let agent = Agent { instructions: resolve(&instructions), skills: resolve(&skills) };
        agents.insert(id, agent);
    }
    Ok(agents)
}

fn projects(
    raw: Option<Named<Option<Object<RawProject>>>>,
    resolve: &impl Fn(&str) -> PathBuf,
) -> Result<BTreeMap<String, Project>, PolicyError> {
    let mut projects = BTreeMap::new();
    let mut count = 0;
    for (id, project) in raw.map(|named| named.0).unwrap_or_default() {
        let RawProject { repo, fetch, jobs } = project.map(|project| project.0).unwrap_or_default();
        let (Some(repo), Some(Named(raw_jobs)), true) = (given(repo), jobs, is_name(&id)) else {
            return Err(PolicyError::Project(id));
        };
        let mut jobs = BTreeMap::new();
        for (task, raw) in raw_jobs {
            let recipe = recipe(&id, &task, raw.map(|raw| raw.0).unwrap_or_default())?;
            jobs.insert(task, recipe);
        }
        count += jobs.len();
        let fetch = fetch.unwrap_or_default();
        projects.insert(id, Project { repo: resolve(&repo), fetch, jobs });
    }
    if count > MAX_JOBS {
        return Err(PolicyError::TooManyJobs);
    }
    Ok(projects)
}

fn recipe(project: &str, task: &str, raw: RawRecipe) -> Result<Recipe, PolicyError> {
    let mut command =
        raw.command.unwrap_or_default().into_iter().map(Option::unwrap_or_default).peekable();
    let timeout = raw.timeout.map_or(Some(DEFAULT_TIMEOUT), |seconds| u32::try_from(seconds).ok());
    let (Some(timeout_seconds @ 1..=MAX_TIMEOUT), true, true) =
        (timeout, command.peek().is_some(), is_name(task))
    else {
        return Err(PolicyError::Job(project.into(), task.into()));
    };
    let empty = || PolicyError::EmptyArgument(project.into(), task.into());
    let program = command.next().filter(|program| !program.is_empty()).ok_or_else(empty)?;
    let args: Vec<_> = command.collect();
    if args.iter().any(String::is_empty) {
        return Err(empty());
    }
    Ok(Recipe { program, args, timeout_seconds })
}

fn given(text: Option<String>) -> Option<String> {
    text.filter(|text| !text.is_empty())
}

/// serde quotes a value of the wrong type, which may be private, so only names of fields are kept.
fn json_error(error: serde_json::Error) -> PolicyError {
    let text = error.to_string();
    let field = ["unknown field `", "duplicate field `"]
        .into_iter()
        .any(|kind| error.is_data() && text.starts_with(kind));
    let position = format!(" at line {} column {}", error.line(), error.column());
    let problem = if field {
        text.trim_end_matches(&position).into()
    } else if error.is_data() {
        "a value has the wrong type".into()
    } else {
        "not a single JSON object in UTF-8".into()
    };
    PolicyError::Json { line: error.line(), column: error.column(), problem }
}

fn is_name(text: &str) -> bool {
    text.len() <= 64
        && text.bytes().all(|b| b.is_ascii_alphanumeric() || matches!(b, b'_' | b'-' | b'.'))
        && !text.is_empty()
        && !text.starts_with('.')
}

/// Whether `text` is a UUID in the form with hyphens.
pub fn is_uuid(text: &str) -> bool {
    text.len() == 36
        && text.bytes().enumerate().all(|(i, byte)| match i {
            8 | 13 | 18 | 23 => byte == b'-',
            _ => byte.is_ascii_hexdigit(),
        })
}

/// Whether `text` is a UUID in one of the forms Go's uuid package takes.
fn is_any_uuid(text: &str) -> bool {
    let bare = text.len() == 32 && text.bytes().all(|byte| byte.is_ascii_hexdigit());
    let braced = || text.strip_prefix('{').and_then(|text| text.strip_suffix('}'));
    let urn = || text.split_at_checked(9).filter(|(urn, _)| urn.eq_ignore_ascii_case("urn:uuid:"));
    bare || is_uuid(text)
        || braced().is_some_and(is_uuid)
        || urn().is_some_and(|(_, id)| is_uuid(id))
}

/// The origin in `raw`, kept as it was written. A URL library would rewrite the host, and would
/// take spellings that another one reads as another host.
fn origin(raw: &str) -> Result<String, PolicyError> {
    let raw = raw.strip_suffix('#').unwrap_or(raw);
    let (scheme, rest) = raw.split_once("://").ok_or(PolicyError::Origin)?;
    let scheme = scheme.to_ascii_lowercase();
    let mut chars = scheme.chars();
    if !chars.next().is_some_and(|c| c.is_ascii_alphabetic())
        || !chars.all(|c| c.is_ascii_alphanumeric() || matches!(c, '+' | '-' | '.'))
    {
        return Err(PolicyError::Origin);
    }
    let authority = rest.strip_suffix('/').unwrap_or(rest);
    let (host, port) = split_port(authority).ok_or(PolicyError::Origin)?;
    let name = host.strip_prefix('[').and_then(|host| host.strip_suffix(']')).unwrap_or(&host);
    let local = name == "localhost"
        || name.parse::<IpAddr>().is_ok_and(|address| address.to_canonical().is_loopback());
    match scheme.as_str() {
        "https" => {}
        "http" if local => {}
        _ => return Err(PolicyError::Insecure),
    }
    Ok(format!("{scheme}://{host}{port}"))
}

/// The host with its escapes undone, and the port with its colon.
fn split_port(authority: &str) -> Option<(String, &str)> {
    let end = match authority.rfind('[') {
        None => authority.find(':').unwrap_or(authority.len()),
        Some(0) => authority.rfind(']')? + 1,
        Some(_) => return None,
    };
    let (host, port) = authority.split_at(end);
    if !port.is_empty() && !port.strip_prefix(':')?.bytes().all(|b| b.is_ascii_digit()) {
        return None;
    }
    let Some(literal) = host.strip_prefix('[').and_then(|host| host.strip_suffix(']')) else {
        return Some((unescape(host, false)?, port)).filter(|(host, _)| !host.is_empty());
    };
    let (address, zone) = match literal.find("%25") {
        Some(at) => (&literal[..at], unescape(&literal[at..], true)?),
        None => (literal, String::new()),
    };
    address.parse::<Ipv6Addr>().ok()?;
    (zone != "%").then(|| (format!("[{address}{zone}]"), port))
}

/// Undoes the escapes a host may hold: bytes outside ASCII and `%25`, and in a zone also a space and
/// what a host may hold unescaped.
fn unescape(text: &str, zone: bool) -> Option<String> {
    let plain =
        |byte: u8| byte.is_ascii_alphanumeric() || b"-_.~!$&'()*+,;=:[]<>\"".contains(&byte);
    let mut out = Vec::with_capacity(text.len());
    let mut bytes = text.bytes();
    while let Some(byte) = bytes.next() {
        if byte != b'%' {
            out.push(Some(byte).filter(|byte| plain(*byte) || !byte.is_ascii())?);
            continue;
        }
        let mut digit = || char::from(bytes.next()?).to_digit(16);
        let escaped = u8::try_from(digit()? * 16 + digit()?).ok()?;
        let allowed = match zone {
            true => escaped == b' ' || plain(escaped),
            false => !escaped.is_ascii(),
        };
        out.push(Some(escaped).filter(|byte| allowed || *byte == b'%')?);
    }
    String::from_utf8(out).ok()
}

fn resolve(text: &str, folder: &Path, home: &Path) -> PathBuf {
    if let Some(rest) = text.strip_prefix("~/") {
        return join(home, rest.as_ref());
    }
    if Path::new(text).is_absolute() { clean(Path::new(text)) } else { join(folder, text.as_ref()) }
}

/// Puts `rest` below `base`, also when it starts with a separator.
fn join(base: &Path, rest: &OsStr) -> PathBuf {
    let mut path = base.as_os_str().to_owned();
    if !path.is_empty() {
        path.push(MAIN_SEPARATOR_STR);
    }
    path.push(rest);
    clean(Path::new(&path))
}

/// Resolves `.` and `..` by their names alone.
fn clean(path: &Path) -> PathBuf {
    let mut parts: Vec<Component<'_>> = Vec::new();
    for part in path.components() {
        match (part, parts.last()) {
            (Component::CurDir, _) | (Component::ParentDir, Some(Component::RootDir)) => {}
            (Component::ParentDir, Some(Component::Normal(_))) => {
                parts.pop();
            }
            (
                Component::Prefix(_)
                | Component::RootDir
                | Component::ParentDir
                | Component::Normal(_),
                _,
            ) => parts.push(part),
        }
    }
    // PathBuf::push would let a name such as `D:` replace everything before it on Windows.
    let mut clean = OsString::new();
    let mut separate = false;
    for part in &parts {
        if separate {
            clean.push(MAIN_SEPARATOR_STR);
        }
        clean.push(part);
        separate = matches!(part, Component::Normal(_) | Component::ParentDir);
    }
    if parts.is_empty() { ".".into() } else { clean.into() }
}

/// The SHA-256 of some bytes, in hex.
#[derive(Clone, Debug, PartialEq, Eq, Serialize, Deserialize)]
#[serde(try_from = "String")]
pub struct Digest(String);

impl Digest {
    pub fn of(data: &[u8]) -> Self {
        Self(Sha256::digest(data).iter().map(|byte| format!("{byte:02x}")).collect())
    }

    pub fn as_str(&self) -> &str {
        &self.0
    }
}

impl TryFrom<String> for Digest {
    type Error = &'static str;
    fn try_from(text: String) -> Result<Self, Self::Error> {
        let hex = text.bytes().all(|byte| matches!(byte, b'0'..=b'9' | b'a'..=b'f'));
        if hex && text.len() == 64 { Ok(Self(text)) } else { Err("expected a SHA-256") }
    }
}

/// The credential of this machine at the Hub. It does not show in debug output.
#[derive(Clone, PartialEq, Eq)]
pub struct Token(String);

impl Token {
    pub fn secret(&self) -> &str {
        &self.0
    }
}

impl fmt::Debug for Token {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.write_str("Token(hidden)")
    }
}

#[derive(Debug, thiserror::Error)]
pub enum TokenError {
    #[error("read worker token: {0}")]
    Read(io::Error),
    #[error("empty worker token")]
    Empty,
    #[error("the worker token is not text")]
    NotText,
}
