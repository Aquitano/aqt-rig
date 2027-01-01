//! What `hosts.ts` declares, with the files of the repo it names filled in.

use std::collections::{BTreeMap, BTreeSet};
use std::fs;
use std::path::{Component, Path};

use rig_script::{BuildError, HOSTS, Limits, evaluate_hosts};
use serde::{Deserialize, Serialize};

/// Whether the machine applies a change of a module by itself.
#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum Changes {
    Auto,
    Hold,
}

#[derive(Clone, Debug)]
pub struct Host {
    pub user: String,
    pub modules: Vec<Module>,
}

#[derive(Clone, Debug)]
pub struct Module {
    pub name: String,
    pub changes: Changes,
    pub resources: Vec<Resource>,
}

#[derive(Clone, Debug)]
pub enum Resource {
    /// The names, with the one version each has to have or `None` for any.
    Packages(BTreeMap<String, Option<String>>),
    File(File),
    Step(Step),
}

#[derive(Clone, Debug)]
pub struct File {
    /// From `/`, or from `~/` for a file of the user.
    pub path: String,
    pub body: String,
    /// Such as 644.
    pub mode: String,
    pub check: Option<String>,
    pub then: Option<String>,
}

#[derive(Clone, Debug, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Step {
    pub name: String,
    pub user: bool,
    pub check: String,
    pub run: String,
    #[serde(default)]
    pub undo: Option<String>,
}

impl Resource {
    /// What tells it from every other one of the machine. Packages never clash.
    pub fn id(&self) -> Option<String> {
        match self {
            Self::Packages(_) => None,
            Self::File(file) => Some(file.id()),
            Self::Step(step) => Some(step.id()),
        }
    }
}

impl File {
    pub fn id(&self) -> String {
        format!("file {}", self.path)
    }
}

impl Step {
    pub fn id(&self) -> String {
        format!("{} {}", if self.user { "user step" } else { "step" }, self.name)
    }
}

/// Every machine of a repo.
#[derive(Debug)]
pub struct Hosts {
    pub machines: BTreeMap<String, Host>,
    /// The files of the repo they come from.
    pub files: BTreeSet<String>,
}

#[derive(Debug, thiserror::Error)]
pub enum HostsError {
    #[error(transparent)]
    Build(#[from] BuildError),
    #[error(
        "{HOSTS} must export default hosts({{ ... }}), with hosts imported from \"aqt-rig\": {0}"
    )]
    NotHosts(#[source] serde_json::Error),
    #[error("machine {machine}, module {module}: {why}")]
    Wrong { machine: String, module: String, why: String },
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct RawHost {
    user: String,
    modules: Vec<RawModule>,
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct RawModule {
    name: String,
    changes: Changes,
    calls: Vec<Call>,
}

#[derive(Deserialize)]
#[serde(tag = "kind", rename_all = "lowercase")]
enum Call {
    Packages { packages: BTreeMap<String, Option<String>> },
    File(RawFile),
    Step(Step),
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct RawFile {
    path: String,
    mode: String,
    text: Option<String>,
    from: Option<String>,
    #[serde(default)]
    values: BTreeMap<String, serde_json::Value>,
    check: Option<String>,
    then: Option<String>,
}

impl Hosts {
    /// Whether a repo declares machines at all.
    pub fn are_in(repo: &Path) -> bool {
        repo.join(HOSTS).is_file()
    }

    /// Runs `hosts.ts` and reads the files it names. Nothing of the machine is read.
    pub fn read(
        repo: &Path,
        limits: &Limits,
        print: &mut dyn FnMut(&str),
    ) -> Result<Self, HostsError> {
        let built = evaluate_hosts(repo, limits, print)?;
        let raw: BTreeMap<String, RawHost> =
            serde_json::from_str(built.plan.get()).map_err(HostsError::NotHosts)?;
        let mut files: BTreeSet<_> = built.files.into_keys().collect();
        let mut machines = BTreeMap::new();
        for (machine, RawHost { user, modules }) in raw {
            let mut seen: BTreeMap<String, String> = BTreeMap::new();
            let mut read = Vec::new();
            for RawModule { name, changes, calls } in modules {
                let wrong = |why: String| HostsError::Wrong {
                    machine: machine.clone(),
                    module: name.clone(),
                    why,
                };
                let mut resources = Vec::new();
                for call in calls {
                    let resource = match call {
                        Call::Packages { packages } => Resource::Packages(packages),
                        Call::Step(step) => Resource::Step(step),
                        Call::File(file) => {
                            files.extend(file.from.clone());
                            Resource::File(file.fill(repo).map_err(wrong)?)
                        }
                    };
                    if let Some(id) = resource.id()
                        && let Some(other) = seen.insert(id.clone(), name.clone())
                    {
                        return Err(wrong(format!("declares the {id}, as module {other} does")));
                    }
                    resources.push(resource);
                }
                read.push(Module { name, changes, resources });
            }
            machines.insert(machine, Host { user, modules: read });
        }
        Ok(Self { machines, files })
    }
}

impl RawFile {
    fn fill(self, repo: &Path) -> Result<File, String> {
        let Self { path, mode, text, from, values, check, then } = self;
        let body = match (text, from) {
            (Some(text), _) => text,
            (None, Some(from)) => filled(&from, &source(repo, &from)?, &values)?,
            (None, None) => return Err(format!("{path} has no content")),
        };
        Ok(File { path, body, mode, check, then })
    }
}

/// A file of the repo as text. A link could lead out of the commit that someone signed.
fn source(repo: &Path, from: &str) -> Result<String, String> {
    let relative = Path::new(from);
    if !relative.components().all(|part| matches!(part, Component::Normal(_))) {
        return Err(format!("from names a file inside the repo, not {from}"));
    }
    let mut path = repo.to_path_buf();
    for part in relative.components() {
        path.push(part);
        let found = fs::symlink_metadata(&path).map_err(|error| format!("read {from}: {error}"))?;
        if found.is_symlink() {
            return Err(format!("{from} goes through a link"));
        }
    }
    let text = fs::read_to_string(&path).map_err(|error| format!("read {from}: {error}"))?;
    Ok(text.replace("\r\n", "\n"))
}

/// Puts each value where `{{name}}` stands.
fn filled(
    from: &str,
    template: &str,
    values: &BTreeMap<String, serde_json::Value>,
) -> Result<String, String> {
    let mut unused: BTreeSet<_> = values.keys().map(String::as_str).collect();
    let (mut out, mut rest) = (String::new(), template);
    while let Some(start) = rest.find("{{") {
        out.push_str(&rest[..start]);
        rest = &rest[start..];
        // Anything else between braces, such as {{.Names}} for Docker, belongs to the file.
        let name = rest[2..].split_once("}}").map(|(name, _)| name).filter(|name| is_name(name));
        let Some(name) = name else {
            out.push_str("{{");
            rest = &rest[2..];
            continue;
        };
        let value = values
            .get(name.trim())
            .ok_or_else(|| format!("{from} holds {{{{{name}}}}}, which values does not give"))?;
        unused.remove(name.trim());
        out.push_str(&value.as_str().map_or_else(|| value.to_string(), str::to_owned));
        rest = &rest[name.len() + 4..];
    }
    out.push_str(rest);
    match unused.first() {
        Some(name) => Err(format!("{from} holds no {{{{{name}}}}}, which values gives")),
        None => Ok(out),
    }
}

fn is_name(text: &str) -> bool {
    let text = text.trim_matches(' ');
    text.starts_with(|first: char| first.is_ascii_alphabetic() || first == '_')
        && text.bytes().all(|byte| byte.is_ascii_alphanumeric() || byte == b'_')
}
