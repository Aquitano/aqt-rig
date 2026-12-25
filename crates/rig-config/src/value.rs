//! The values `rig.ts` puts in a plan.

use std::fmt::{self, Display, Formatter, Write};

use rig_native::doc;

use crate::text::{escape_html, quote};

/// A value of a file's data, of a step's environment or of a condition.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Value {
    /// What `enforce()`, `local()` or `sync()` around it says.
    pub mode: Option<Mode>,
    pub data: Data,
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub enum Data {
    Literal(Literal),
    List(Vec<Value>),
    /// In the order of `rig.ts`.
    Object(Vec<(String, Value)>),
    Reference(Reference),
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub enum Literal {
    Text(String),
    /// As it was written.
    Number(String),
    Bool(bool),
    Null,
}

/// A value only the machine knows.
#[derive(Clone, Debug, PartialEq, Eq)]
pub enum Reference {
    /// `env.NAME`, which `.env.schema` declares, with the fallback of `or()`.
    Env {
        name: String,
        or: Option<Box<Value>>,
    },
    Fact(Fact),
    /// Texts and values joined by ``fmt`...` ``.
    Joined(Vec<Value>),
}

/// What `rig.ts` reads as `m.home` and its like.
#[derive(Clone, Copy, Debug, PartialEq, Eq, PartialOrd, Ord)]
pub enum Fact {
    Home,
    User,
    Hostname,
    Arch,
    Wsl,
}

/// What becomes of an app's change to a value of a file.
#[derive(Clone, Debug, PartialEq, Eq)]
pub enum Mode {
    /// The declared value is written back.
    Enforce,
    /// The app's value stays on this machine.
    Local,
    /// The app's value stays, and sync shares it with every machine.
    Sync(Choices),
}

/// What a value that sync shares may be.
#[derive(Clone, Debug, PartialEq, Eq)]
pub enum Choices {
    Boolean,
    OneOf(Vec<String>),
}

impl Choices {
    pub fn allow(&self, value: &doc::Value) -> bool {
        match (self, value) {
            (Self::Boolean, doc::Value::Bool(_)) => true,
            (Self::OneOf(choices), doc::Value::String(text)) => choices.contains(text),
            (Self::Boolean | Self::OneOf(_), _) => false,
        }
    }
}

/// A value at the end of the keys of a file. Objects merge key by key, and anything else is a leaf.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Leaf {
    /// Empty for the whole content of a text file.
    pub path: doc::Path,
    pub value: Value,
    /// The nearest mode around the value. Without one a list is local and anything else enforced.
    pub mode: Mode,
}

#[derive(Clone, Debug, PartialEq, Eq, thiserror::Error)]
pub enum ValueError {
    #[error(transparent)]
    Json(#[from] doc::ParseError),
    #[error("a $rig value that is none of env, fact and fmt")]
    Unknown,
    #[error("a $rig value with the mode {}, which is neither enforce nor local", quote(.0))]
    Mode(String),
    #[error("sync() takes a boolean, or a string and the strings it may be")]
    Sync,
    #[error("sync() takes choices that are strings")]
    Choices,
    #[error("sync({0}) is not one of its choices")]
    NotAChoice(Literal),
}

impl From<Literal> for Value {
    fn from(literal: Literal) -> Self {
        Data::Literal(literal).into()
    }
}

impl From<Data> for Value {
    fn from(data: Data) -> Self {
        Self { mode: None, data }
    }
}

impl From<doc::Value> for Value {
    /// Takes every object as it is, one with the key `$rig` too.
    fn from(value: doc::Value) -> Self {
        let literal = match value {
            doc::Value::Object(members) => {
                let members = members.into_iter().map(|(key, value)| (key, value.into()));
                return Data::Object(members.collect()).into();
            }
            doc::Value::Array(items) => {
                return Data::List(items.into_iter().map(Self::from).collect()).into();
            }
            doc::Value::String(text) | doc::Value::Datetime(text) => Literal::Text(text),
            doc::Value::Bytes(text) => Literal::Text(String::from_utf8_lossy(&text).into_owned()),
            doc::Value::Integer(number) | doc::Value::Float(number) => Literal::Number(number.text),
            doc::Value::Bool(yes) => Literal::Bool(yes),
            doc::Value::Null => Literal::Null,
        };
        literal.into()
    }
}

impl Value {
    /// Reads a value of a plan: JSON, where an object with the one key `$rig` is a value of the
    /// machine or a value with its mode.
    pub fn from_plan(json: &str) -> Result<Self, ValueError> {
        Self::read(doc::from_json(json.as_bytes())?)
    }

    fn read(value: doc::Value) -> Result<Self, ValueError> {
        match value {
            doc::Value::Object(members) => {
                let mut members = members
                    .into_iter()
                    .map(|(key, value)| Ok((key, Self::read(value)?)))
                    .collect::<Result<Vec<_>, ValueError>>()?;
                match members.as_slice() {
                    [(key, _)] if key == "$rig" => members
                        .pop()
                        .map_or(Err(ValueError::Unknown), |(_, marked)| marked.marked()),
                    _ => Ok(Data::Object(members).into()),
                }
            }
            doc::Value::Array(items) => {
                let items = items.into_iter().map(Self::read).collect::<Result<_, _>>()?;
                Ok(Data::List(items).into())
            }
            doc::Value::String(_)
            | doc::Value::Datetime(_)
            | doc::Value::Bytes(_)
            | doc::Value::Integer(_)
            | doc::Value::Float(_)
            | doc::Value::Bool(_)
            | doc::Value::Null => Ok(value.into()),
        }
    }

    /// Reads what `$rig` holds.
    fn marked(self) -> Result<Self, ValueError> {
        let Data::Object(mut members) = self.data else { return Err(ValueError::Unknown) };
        let keys: Vec<&str> = members.iter().map(|(key, _)| key.as_str()).collect();
        match keys.as_slice() {
            ["mode", "value", "choices"] => {
                let choices = members.pop().map(|(_, choices)| choices);
                let value = members.pop().map(|(_, value)| value);
                value
                    .zip(choices)
                    .map_or(Err(ValueError::Sync), |(value, choices)| synced(value, choices))
            }
            ["mode", "value"] => {
                let value = members.pop().map(|(_, value)| value).ok_or(ValueError::Unknown)?;
                let mode = members.pop().and_then(|(_, mode)| mode.into_text()).unwrap_or_default();
                let mode = match mode.as_str() {
                    "enforce" => Mode::Enforce,
                    "local" => Mode::Local,
                    _ => return Err(ValueError::Mode(mode)),
                };
                // The nearest mode around a value counts.
                Ok(Self { mode: value.mode.or(Some(mode)), data: value.data })
            }
            _ => Reference::read(members).map(|reference| Data::Reference(reference).into()),
        }
    }

    pub fn text(&self) -> Option<&str> {
        match &self.data {
            Data::Literal(Literal::Text(text)) => Some(text),
            Data::Literal(Literal::Number(_) | Literal::Bool(_) | Literal::Null)
            | Data::List(_)
            | Data::Object(_)
            | Data::Reference(_) => None,
        }
    }

    fn into_text(self) -> Option<String> {
        match self.data {
            Data::Literal(Literal::Text(text)) => Some(text),
            Data::Literal(Literal::Number(_) | Literal::Bool(_) | Literal::Null)
            | Data::List(_)
            | Data::Object(_)
            | Data::Reference(_) => None,
        }
    }

    /// Every value of the machine it names, those inside a joined text and a fallback included.
    pub fn references(&self) -> Vec<&Reference> {
        match &self.data {
            Data::Literal(_) => Vec::new(),
            Data::List(items) => items.iter().flat_map(Self::references).collect(),
            Data::Object(members) => {
                members.iter().flat_map(|(_, value)| value.references()).collect()
            }
            Data::Reference(reference) => reference.references(),
        }
    }

    /// The leaves in order.
    pub fn leaves(&self) -> Vec<Leaf> {
        fn walk(path: &doc::Path, value: &Value, around: Option<&Mode>, out: &mut Vec<Leaf>) {
            let mode = value.mode.as_ref().or(around);
            if let Data::Object(members) = &value.data {
                for (key, value) in members {
                    let mut path = path.clone();
                    path.0.push(key.clone());
                    walk(&path, value, mode, out);
                }
                return;
            }
            let own = if matches!(value.data, Data::List(_)) { Mode::Local } else { Mode::Enforce };
            out.push(Leaf {
                path: path.clone(),
                value: value.data.clone().into(),
                mode: mode.cloned().unwrap_or(own),
            });
        }
        let mut out = Vec::new();
        walk(&doc::Path::default(), self, None, &mut out);
        out
    }

    /// The value as a file holds it. A value of the machine reads as text, which most of them
    /// become, so this also says what a format can hold before a machine fills it in.
    pub fn shape(&self) -> doc::Value {
        match &self.data {
            Data::Literal(literal) => literal.into(),
            Data::List(items) => doc::Value::Array(items.iter().map(Self::shape).collect()),
            Data::Object(members) => doc::Value::Object(
                members.iter().map(|(key, value)| (key.clone(), value.shape())).collect(),
            ),
            Data::Reference(_) => doc::Value::String(String::new()),
        }
    }

    /// The value as JSON without spaces and modes, so two parts of a file compare by what they set.
    pub fn json(&self) -> String {
        match &self.data {
            Data::Literal(literal) => literal.to_string(),
            Data::List(items) => {
                format!("[{}]", items.iter().map(Self::json).collect::<Vec<_>>().join(","))
            }
            Data::Object(members) => {
                let member =
                    |(key, value): &(String, Self)| format!("{}:{}", json_text(key), value.json());
                format!("{{{}}}", members.iter().map(member).collect::<Vec<_>>().join(","))
            }
            Data::Reference(reference) => format!("{{\"$rig\":{reference}}}"),
        }
    }

    /// The value as one word of text: a text as it is, and anything else as JSON.
    pub fn plain(&self) -> String {
        self.text().map_or_else(|| self.json(), String::from)
    }
}

/// Reads what `sync()` wraps.
fn synced(value: Value, choices: Value) -> Result<Value, ValueError> {
    let (Data::Literal(literal), Data::List(choices)) = (&value.data, choices.data) else {
        return Err(ValueError::Sync);
    };
    if !matches!(literal, Literal::Bool(_) | Literal::Text(_)) {
        return Err(ValueError::Sync);
    }
    let choices: Option<Vec<String>> = choices.into_iter().map(Value::into_text).collect();
    let choices = choices.ok_or(ValueError::Choices)?;
    let choices = if choices.is_empty() { Choices::Boolean } else { Choices::OneOf(choices) };
    if !choices.allow(&literal.into()) {
        return Err(ValueError::NotAChoice(literal.clone()));
    }
    Ok(Value { mode: Some(Mode::Sync(choices)), data: value.data })
}

impl Reference {
    fn read(members: Vec<(String, Value)>) -> Result<Self, ValueError> {
        let (mut env, mut or, mut fact, mut parts) = (None, None, None, None);
        for (key, value) in members {
            match key.as_str() {
                "env" => env = value.into_text(),
                "or" => or = Some(Box::new(value)),
                "fact" => fact = value.text().and_then(Fact::named),
                "fmt" => parts = Some(value),
                _ => {}
            }
        }
        match (env, fact, parts) {
            (Some(name), _, _) => Ok(Self::Env { name, or }),
            (None, Some(fact), _) => Ok(Self::Fact(fact)),
            (None, None, Some(Value { data: Data::List(parts), .. })) => Ok(Self::Joined(parts)),
            (None, None, Some(_) | None) => Err(ValueError::Unknown),
        }
    }

    /// This value and every one inside it.
    pub fn references(&self) -> Vec<&Self> {
        let mut found = vec![self];
        match self {
            Self::Env { or, .. } => {
                found.extend(or.iter().flat_map(|fallback| fallback.references()));
            }
            Self::Fact(_) => {}
            Self::Joined(parts) => found.extend(parts.iter().flat_map(Value::references)),
        }
        found
    }

    pub fn env_name(&self) -> Option<&str> {
        match self {
            Self::Env { name, .. } => Some(name),
            Self::Fact(_) | Self::Joined(_) => None,
        }
    }
}

impl Fact {
    const ALL: [Self; 5] = [Self::Home, Self::User, Self::Hostname, Self::Arch, Self::Wsl];

    fn named(name: &str) -> Option<Self> {
        Self::ALL.into_iter().find(|fact| fact.name() == name)
    }

    pub fn name(self) -> &'static str {
        match self {
            Self::Home => "home",
            Self::User => "user",
            Self::Hostname => "hostname",
            Self::Arch => "arch",
            Self::Wsl => "wsl",
        }
    }
}

impl From<&Literal> for doc::Value {
    fn from(literal: &Literal) -> Self {
        match literal {
            Literal::Text(text) => Self::String(text.clone()),
            Literal::Number(text) if text.contains(['.', 'e', 'E']) => {
                Self::Float(text.as_str().into())
            }
            Literal::Number(text) => Self::Integer(text.as_str().into()),
            Literal::Bool(yes) => Self::Bool(*yes),
            Literal::Null => Self::Null,
        }
    }
}

pub fn json_text(text: &str) -> String {
    serde_json::Value::from(text).to_string()
}

impl Display for Literal {
    fn fmt(&self, f: &mut Formatter<'_>) -> fmt::Result {
        match self {
            Self::Text(text) => f.write_str(&json_text(text)),
            Self::Number(text) => f.write_str(text),
            Self::Bool(yes) => yes.fmt(f),
            Self::Null => f.write_str("null"),
        }
    }
}

impl Display for Reference {
    /// Writes it as `rig.ts` names it.
    fn fmt(&self, f: &mut Formatter<'_>) -> fmt::Result {
        match self {
            Self::Env { name, or: None } => write!(f, "env.{name}"),
            Self::Env { name, or: Some(fallback) } => write!(f, "env.{name}.or({fallback})"),
            Self::Fact(fact) => write!(f, "m.{}", fact.name()),
            Self::Joined(parts) => {
                f.write_str("fmt`")?;
                for part in parts {
                    match part.text() {
                        Some(text) => f.write_str(
                            &text.replace('\\', "\\\\").replace('`', "\\`").replace("${", "\\${"),
                        )?,
                        None => write!(f, "${{{part}}}")?,
                    }
                }
                f.write_char('`')
            }
        }
    }
}

impl Display for Mode {
    fn fmt(&self, f: &mut Formatter<'_>) -> fmt::Result {
        f.write_str(match self {
            Self::Enforce => "enforce",
            Self::Local => "local",
            Self::Sync(_) => "sync",
        })
    }
}

impl Display for Value {
    /// Writes it in short as `rig.ts` does.
    fn fmt(&self, f: &mut Formatter<'_>) -> fmt::Result {
        match &self.mode {
            Some(mode) => write!(f, "{mode}({})", self.data),
            None => self.data.fmt(f),
        }
    }
}

impl Display for Data {
    fn fmt(&self, f: &mut Formatter<'_>) -> fmt::Result {
        match self {
            Self::Literal(literal) => f.write_str(&escape_html(&literal.to_string())),
            Self::List(items) => {
                let items: Vec<_> = items.iter().map(ToString::to_string).collect();
                write!(f, "[{}]", items.join(", "))
            }
            Self::Object(members) => {
                let members: Vec<_> =
                    members.iter().map(|(key, value)| format!("{}: {value}", quote(key))).collect();
                write!(f, "{{{}}}", members.join(", "))
            }
            Self::Reference(reference) => reference.fmt(f),
        }
    }
}
