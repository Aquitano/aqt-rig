//! Fills in the values only the machine knows, and keeps a secret out of everything but the content
//! of a file.

use std::collections::BTreeMap;
use std::fmt::{self, Debug, Formatter};
use std::path::Path;

use rig_native::doc;

use crate::call::{CallKind, Condition, Os};
use crate::config::Plan;
use crate::value::{Data, Fact, Literal, Reference, Value};

/// Something that holds a secret value. Neither its `Debug` nor any output shows what it holds.
#[derive(Clone, PartialEq, Eq)]
pub struct Secret<T> {
    names: Vec<String>,
    hidden: T,
}

impl<T> Secret<T> {
    /// `names` are the sensitive names of `.env.schema` it was made from.
    pub fn new(names: Vec<String>, hidden: T) -> Self {
        Self { names, hidden }
    }

    pub fn names(&self) -> &[String] {
        &self.names
    }

    /// What it holds, for a file only the user may read.
    pub fn expose(&self) -> &T {
        &self.hidden
    }
}

impl<T> Debug for Secret<T> {
    fn fmt(&self, f: &mut Formatter<'_>) -> fmt::Result {
        write!(f, "Secret({})", self.names.join(", "))
    }
}

/// A resolved value, by whether a secret went into it.
#[derive(Clone, Debug, PartialEq, Eq)]
pub enum Filled<T> {
    Public(T),
    Secret(Secret<T>),
}

/// The names a value waits for: those of `.env.schema`, and facts as `m.wsl`.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Waits(pub Vec<String>);

/// Why a value that has to be public cannot be used.
#[derive(Clone, Debug, PartialEq, Eq)]
pub enum Withheld {
    /// These sensitive values would show outside the content of a file.
    Exposes(Exposed),
    Waits(Waits),
}

/// Sensitive names that a call reads where only a public value may go.
#[derive(Clone, Debug, PartialEq, Eq, thiserror::Error)]
#[error("{}", .0.iter().map(|name| format!("env.{name} is sensitive, so it may go only into a file's content")).collect::<Vec<_>>().join("; "))]
pub struct Exposed(pub Vec<String>);

#[derive(Clone, Debug, PartialEq, Eq)]
pub enum Decision<'c> {
    Holds,
    DoesNotHold(&'c Condition),
    /// It cannot be told before these names have a value.
    Undecided(Waits),
    Exposes(Exposed),
}

/// What this machine has for a name of `.env.schema`. Varlock gives lists and objects too.
#[derive(Clone, Debug, PartialEq, Eq)]
pub enum Available {
    Public(Given<doc::Value>),
    Sensitive(Given<Secret<doc::Value>>),
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub enum Given<T> {
    Value(T),
    /// The value is optional and has none here.
    Unset,
    /// It is required and missing, breaks its rule, or could not be read. No fallback replaces it.
    Unusable,
}

/// What this machine knows of the values a plan names. A name that is missing is not declared.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct Known {
    pub values: BTreeMap<String, Available>,
    pub facts: BTreeMap<Fact, Literal>,
    /// Every secret of `.env.schema` that has a value here, one that breaks its rule too. No output
    /// may show a text that holds one.
    pub hidden: Vec<Secret<String>>,
}

/// A value with what it read on the way. A name in `missing` leaves its reference in place.
struct Resolved {
    value: Value,
    missing: Vec<String>,
    sensitive: Vec<String>,
}

impl From<Value> for Resolved {
    fn from(value: Value) -> Self {
        Self { value, missing: Vec::new(), sensitive: Vec::new() }
    }
}

pub fn add_new(names: &mut Vec<String>, more: impl IntoIterator<Item = String>) {
    for name in more {
        if !names.contains(&name) {
            names.push(name);
        }
    }
}

impl Resolved {
    fn noted_in(self, all: &mut Self) -> Value {
        add_new(&mut all.missing, self.missing);
        add_new(&mut all.sensitive, self.sensitive);
        self.value
    }

    fn filled<T>(self, as_type: impl FnOnce(&Value) -> T) -> Result<Filled<T>, Waits> {
        if !self.missing.is_empty() {
            return Err(Waits(self.missing));
        }
        let value = as_type(&self.value);
        Ok(if self.sensitive.is_empty() {
            Filled::Public(value)
        } else {
            Filled::Secret(Secret::new(self.sensitive, value))
        })
    }
}

impl Known {
    /// The value as a file of keys holds it.
    pub fn document(&self, value: &Value) -> Result<Filled<doc::Value>, Waits> {
        self.resolve(value).filled(Value::shape)
    }

    /// The value as the content of a text file.
    pub fn text(&self, value: &Value) -> Result<Filled<String>, Waits> {
        self.resolve(value).filled(Value::plain)
    }

    /// The value as text that a command, a state file or output may show.
    pub fn public_text(&self, value: &Value) -> Result<String, Withheld> {
        let resolved = self.resolve(value);
        if !resolved.sensitive.is_empty() {
            return Err(Withheld::Exposes(Exposed(resolved.sensitive)));
        }
        if !resolved.missing.is_empty() {
            return Err(Withheld::Waits(Waits(resolved.missing)));
        }
        Ok(resolved.value.plain())
    }

    /// Whether every condition holds. A secret in any of them is refused before one is compared.
    pub fn decide<'c>(&self, conditions: &'c [Condition]) -> Decision<'c> {
        let mut all = Resolved::from(Value::from(Literal::Null));
        let values: Vec<_> = conditions
            .iter()
            .map(|condition| {
                let resolved = self.resolve_reference(&condition.on);
                let waits = !resolved.missing.is_empty();
                (condition, waits, resolved.noted_in(&mut all))
            })
            .collect();
        if !all.sensitive.is_empty() {
            return Decision::Exposes(Exposed(all.sensitive));
        }
        for (condition, waits, value) in values {
            let fails = if waits {
                self.is_unset(&condition.on)
            } else {
                value.plain() != Value::from(condition.is.clone()).plain()
            };
            if fails {
                return Decision::DoesNotHold(condition);
            }
        }
        if all.missing.is_empty() {
            Decision::Holds
        } else {
            Decision::Undecided(Waits(all.missing))
        }
    }

    /// Whether a value is left unset here and has no fallback. A condition on it does not hold, so a
    /// machine that leaves it unset never waits for it.
    fn is_unset(&self, reference: &Reference) -> bool {
        matches!(
            reference,
            Reference::Env { name, or: None }
                if self.values.get(name) == Some(&Available::Public(Given::Unset))
        )
    }

    /// The names of `.env.schema` that calls of the plan wait for here. A call whose condition does
    /// not hold waits for nothing.
    pub fn waited_for(&self, plan: &Plan) -> Vec<String> {
        let mut names = Vec::new();
        for call in &plan.calls {
            if matches!(self.decide(&call.when), Decision::DoesNotHold(_)) {
                continue;
            }
            let mut waits = Resolved::from(Value::from(Literal::Null));
            // Each value is resolved whole, since a fallback waits for nothing while the value before it
            // is set.
            match &call.kind {
                CallKind::File(file) => drop(self.resolve(&file.content).noted_in(&mut waits)),
                CallKind::Step(step) => step.env.values().for_each(|value| {
                    self.resolve(value).noted_in(&mut waits);
                }),
                CallKind::Link(_) | CallKind::Clean(_) => {}
            }
            for condition in &call.when {
                self.resolve_reference(&condition.on).noted_in(&mut waits);
            }
            // No answer gives a fact that the machine lacks.
            waits.missing.retain(|name| !name.starts_with("m."));
            add_new(&mut names, waits.missing);
        }
        names
    }

    fn resolve(&self, value: &Value) -> Resolved {
        let mut all = Resolved::from(Value::from(Literal::Null));
        let data = match &value.data {
            Data::Literal(literal) => Data::Literal(literal.clone()),
            Data::List(items) => {
                Data::List(items.iter().map(|item| self.resolve(item).noted_in(&mut all)).collect())
            }
            Data::Object(members) => Data::Object(
                members
                    .iter()
                    .map(|(key, value)| (key.clone(), self.resolve(value).noted_in(&mut all)))
                    .collect(),
            ),
            Data::Reference(reference) => return self.resolve_reference(reference),
        };
        Resolved { value: data.into(), ..all }
    }

    fn resolve_reference(&self, reference: &Reference) -> Resolved {
        let waits = |name: String| Resolved {
            missing: vec![name],
            ..Value::from(Data::Reference(reference.clone())).into()
        };
        match reference {
            Reference::Fact(fact) => match self.facts.get(fact) {
                Some(literal) => Value::from(literal.clone()).into(),
                None => waits(format!("m.{}", fact.name())),
            },
            Reference::Joined(parts) => {
                let mut all = Resolved::from(Value::from(Literal::Null));
                let text: String = parts
                    .iter()
                    .map(|part| self.resolve(part).noted_in(&mut all).plain())
                    .collect();
                Resolved { value: Literal::Text(text).into(), ..all }
            }
            Reference::Env { name, or } => {
                let (given, sensitive) = match self.values.get(name) {
                    Some(Available::Public(given)) => (given.read(|value| value), Vec::new()),
                    Some(Available::Sensitive(given)) => {
                        (given.read(Secret::expose), vec![name.clone()])
                    }
                    None => (Given::Unusable, Vec::new()),
                };
                let mut resolved = match (given, or) {
                    (Given::Value(value), _) => Value::from(value.clone()).into(),
                    (Given::Unset, Some(fallback)) => self.resolve(fallback),
                    (Given::Unset, None) | (Given::Unusable, _) => waits(name.clone()),
                };
                add_new(&mut resolved.sensitive, sensitive);
                resolved
            }
        }
    }
}

impl<T> Given<T> {
    fn read<'a>(&'a self, read: impl FnOnce(&'a T) -> &'a doc::Value) -> Given<&'a doc::Value> {
        match self {
            Self::Value(value) => Given::Value(read(value)),
            Self::Unset => Given::Unset,
            Self::Unusable => Given::Unusable,
        }
    }
}

/// The facts of this machine that `rig.ts` reads as `m.home` and its like.
pub fn facts(home: &Path, user: Option<String>, os: Os) -> BTreeMap<Fact, Literal> {
    let arch = match std::env::consts::ARCH {
        "x86_64" => "amd64",
        "aarch64" => "arm64",
        "x86" => "386",
        other => other,
    };
    let mut facts = BTreeMap::from([
        (Fact::Home, Literal::Text(home.to_string_lossy().into_owned())),
        (Fact::Hostname, Literal::Text(gethostname::gethostname().to_string_lossy().into_owned())),
        (Fact::Arch, Literal::Text(arch.into())),
    ]);
    facts.extend(user.map(|user| (Fact::User, Literal::Text(user))));
    if os == Os::Linux {
        let kernel = std::fs::read("/proc/version").unwrap_or_default();
        facts.insert(Fact::Wsl, Literal::Bool(is_wsl(&kernel)));
    }
    facts
}

/// The name a machine goes by under `hosts`.
pub fn short_hostname() -> String {
    let name = gethostname::gethostname().to_string_lossy().to_ascii_lowercase();
    name.split('.').next().unwrap_or_default().to_owned()
}

/// Whether this machine runs the distribution `wanted`, or a text such as "ubuntu, and this machine runs
/// debian". One that only builds on it, such as Linux Mint on Ubuntu, has other packages.
pub fn check_distro(wanted: &str) -> Result<(), String> {
    let text = std::fs::read_to_string("/etc/os-release").unwrap_or_default();
    let found = text.lines().find_map(|line| line.strip_prefix("ID="));
    match found.map(|id| id.trim_matches(['"', '\''])) {
        Some(id) if id == wanted => Ok(()),
        Some(id) => Err(format!("{wanted}, and this machine runs {id}")),
        None => Err(format!("{wanted}, and /etc/os-release of this machine names no distribution")),
    }
}

fn is_wsl(kernel: &[u8]) -> bool {
    String::from_utf8_lossy(kernel).to_ascii_lowercase().contains("microsoft")
}

/// The login name, by the environment first, in the order Python's `getpass` asks it.
pub fn user(environment: impl Fn(&str) -> Option<String>) -> Option<String> {
    let named = ["LOGNAME", "USER", "LNAME", "USERNAME"].into_iter().filter_map(environment);
    named.filter(|name| !name.is_empty()).chain(whoami::username().ok()).next()
}

#[cfg(test)]
mod tests {
    #[test]
    fn a_kernel_of_microsoft_is_wsl() {
        assert!(super::is_wsl(b"Linux version 4.4.0-19041-Microsoft (Microsoft@Microsoft.com)"));
        assert!(super::is_wsl(b"Linux version 5.15.90.1-microsoft-standard-WSL2"));
        assert!(!super::is_wsl(b"Linux version 7.0.0-44-generic (buildd@lcy02)"));
    }
}
