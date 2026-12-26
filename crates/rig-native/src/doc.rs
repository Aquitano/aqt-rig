//! JSON and TOML files read into one tree and edited key by key, so that what aqt-rig does not own
//! stays as it was. An INI or git config file is written whole.

mod json;
mod toml;
mod typed;
mod whole;

use std::cmp::Ordering;
use std::fmt;

use num_bigint::BigInt;
use rig_domain::{Content, Observation};

pub use json::{from_json, to_json};
pub use typed::{from_typed, to_typed};
pub use whole::{check, write_gitconfig, write_ini};

/// A file format whose content is an object of keys.
#[derive(Clone, Copy, Debug, PartialEq, Eq, Hash)]
pub enum Format {
    Json,
    Toml,
    Ini,
    Gitconfig,
}

impl fmt::Display for Format {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.write_str(match self {
            Self::Json => "json",
            Self::Toml => "toml",
            Self::Ini => "ini",
            Self::Gitconfig => "gitconfig",
        })
    }
}

/// The keys of an object in the order of the file, each once.
pub type Members = Vec<(String, Value)>;

/// One tree for every format. `==` compares the content: integers by value, so 0x10 is 16, floats
/// and dates as written, and objects in any order.
#[derive(Clone, Debug)]
pub enum Value {
    Object(Members),
    Array(Vec<Value>),
    String(String),
    /// Text that is not UTF-8, which only a file kept whole can hold. See [`Value::text`].
    Bytes(Vec<u8>),
    Integer(Number),
    Float(Number),
    Bool(bool),
    Null,
    Datetime(String),
}

/// A number as it was written.
#[derive(Clone, Debug)]
pub struct Number {
    pub text: String,
    /// Where the number starts in the file it was read from, not counting a byte order mark.
    pub offset: usize,
}

impl From<&str> for Number {
    fn from(text: &str) -> Self {
        Self { text: text.into(), offset: 0 }
    }
}

impl Value {
    /// Text of any bytes, such as a whole file.
    pub fn text(bytes: Vec<u8>) -> Self {
        String::from_utf8(bytes).map_or_else(|e| Self::Bytes(e.into_bytes()), Self::String)
    }

    fn members(&self) -> Option<&Members> {
        match self {
            Self::Object(members) => Some(members),
            Self::Array(_)
            | Self::String(_)
            | Self::Bytes(_)
            | Self::Integer(_)
            | Self::Float(_)
            | Self::Bool(_)
            | Self::Null
            | Self::Datetime(_) => None,
        }
    }

    fn members_mut(&mut self) -> Option<&mut Members> {
        match self {
            Self::Object(members) => Some(members),
            Self::Array(_)
            | Self::String(_)
            | Self::Bytes(_)
            | Self::Integer(_)
            | Self::Float(_)
            | Self::Bool(_)
            | Self::Null
            | Self::Datetime(_) => None,
        }
    }
}

impl PartialEq for Value {
    fn eq(&self, other: &Self) -> bool {
        match (self, other) {
            (Self::Object(a), Self::Object(b)) => {
                // Most often both are in one order.
                let same_place = |at: usize, key: &String| {
                    b.get(at).filter(|(name, _)| name == key).map(|(_, value)| value)
                };
                a.len() == b.len()
                    && a.iter().enumerate().all(|(at, (key, value))| {
                        same_place(at, key).or_else(|| get(b, key)) == Some(value)
                    })
            }
            (Self::Array(a), Self::Array(b)) => a == b,
            (Self::String(a), Self::String(b)) | (Self::Datetime(a), Self::Datetime(b)) => a == b,
            (Self::Bytes(a), Self::Bytes(b)) => a == b,
            (Self::Integer(a), Self::Integer(b)) if a.text == b.text => true,
            (Self::Integer(a), Self::Integer(b)) => match (integer(&a.text), integer(&b.text)) {
                (Some(a), Some(b)) => a == b,
                (None, _) | (_, None) => a.text == b.text,
            },
            (Self::Float(a), Self::Float(b)) => a.text.replace('_', "") == b.text.replace('_', ""),
            (Self::Bool(a), Self::Bool(b)) => a == b,
            (Self::Null, Self::Null) => true,
            (
                Self::Object(_)
                | Self::Array(_)
                | Self::String(_)
                | Self::Bytes(_)
                | Self::Integer(_)
                | Self::Float(_)
                | Self::Bool(_)
                | Self::Null
                | Self::Datetime(_),
                _,
            ) => false,
        }
    }
}

impl Eq for Value {}

impl Content for Value {
    fn same(&self, other: &Self) -> bool {
        self == other
    }
}

/// Reads an integer as JSON or TOML writes it.
fn integer(text: &str) -> Option<BigInt> {
    let text = text.replace('_', "");
    let (negative, digits) = match text.strip_prefix('-') {
        Some(digits) => (true, digits),
        None => (false, text.strip_prefix('+').unwrap_or(&text)),
    };
    let (radix, digits) = match digits.split_at_checked(2) {
        Some(("0x", digits)) => (16, digits),
        Some(("0o", digits)) => (8, digits),
        Some(("0b", digits)) => (2, digits),
        Some(_) | None => (10, digits),
    };
    if digits.starts_with(['+', '-']) {
        return None;
    }
    let number = BigInt::parse_bytes(digits.as_bytes(), radix)?;
    Some(if negative { -number } else { number })
}

/// Names a leaf by the object keys that lead to it. An array is a leaf: it is owned whole.
#[derive(Clone, Debug, Default, PartialEq, Eq, PartialOrd, Ord, Hash)]
pub struct Path(pub Vec<String>);

impl fmt::Display for Path {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.write_str(&self.0.join("."))
    }
}

impl<const N: usize> From<[&str; N]> for Path {
    fn from(keys: [&str; N]) -> Self {
        Self(keys.map(String::from).into())
    }
}

/// Says whether two paths name one leaf. In a gitconfig, section and variable names compare
/// without case.
pub fn same_leaf(format: Format, a: &Path, b: &Path) -> bool {
    a.0.len() == b.0.len() && overlaps(format, a, b)
}

/// Says whether two paths name one leaf or one leads into the other, so that setting one replaces
/// the other. In a gitconfig section.name and section.name.variable are independent variables.
pub fn overlaps(format: Format, a: &Path, b: &Path) -> bool {
    let git = format == Format::Gitconfig;
    if git && a.0.len() != b.0.len() {
        return false;
    }
    let last = a.0.len().saturating_sub(1);
    a.0.iter().zip(&b.0).enumerate().all(|(depth, (a, b))| {
        if git && (depth == 0 || depth == last) { a.eq_ignore_ascii_case(b) } else { a == b }
    })
}

/// Whether two leaves of one object can still overlap, as they can where names ignore case.
pub fn overlaps_itself(format: Format) -> bool {
    match format {
        Format::Gitconfig => true,
        Format::Json | Format::Toml | Format::Ini => false,
    }
}

/// Why a file could not be read. The message can quote the file, so what holds a secret shows
/// [`DocError::withheld`] instead.
#[derive(Clone, Debug, PartialEq, Eq, thiserror::Error)]
#[error("parse {format}: line {line}: {message}")]
pub struct ParseError {
    pub format: Format,
    /// Counted from 1.
    pub line: usize,
    pub message: String,
}

impl ParseError {
    fn at(format: Format, text: &str, offset: usize, message: impl Into<String>) -> Self {
        let before = text.as_bytes().get(..offset).unwrap_or(text.as_bytes());
        Self { format, line: 1 + newlines(before), message: message.into() }
    }
}

fn newlines(data: &[u8]) -> usize {
    data.iter().filter(|b| **b == b'\n').count()
}

/// Why a format cannot hold a value, or a file cannot take it.
#[derive(Clone, Debug, PartialEq, Eq, thiserror::Error)]
pub enum Problem {
    #[error("a change names a leaf, not an object")]
    NotLeaf,
    #[error("the path goes through a value that is not an object")]
    ThroughLeaf,
    #[error("the text is not UTF-8")]
    NotUtf8,
    #[error("the number has no JSON form")]
    NoJsonForm,
    #[error("TOML has no null")]
    TomlNull,
    #[error("TOML holds no integer that needs more than 64 bits")]
    TomlInteger,
    #[error("the leaf has no line of its own to edit")]
    TomlNoPlace,
    #[error("INI holds keys and sections of keys, nothing deeper")]
    IniDepth,
    #[error("INI holds only text")]
    IniValue,
    #[error("INI holds no lists")]
    IniList,
    #[error("the key cannot be written in INI")]
    IniKey,
    #[error("a gitconfig leaf is section.variable or section.subsection.variable")]
    GitPath,
    #[error("the name cannot be written in a gitconfig")]
    GitName,
    #[error("a gitconfig variable holds text or a list of text")]
    GitValue,
    #[error("git reads a value only up to a NUL byte, which this value holds")]
    GitNul,
    #[error("the result does not parse: {0}")]
    Result(ParseError),
}

#[derive(Clone, Debug, PartialEq, Eq, thiserror::Error)]
pub enum DocError {
    #[error(transparent)]
    Parse(#[from] ParseError),
    #[error("{0} is written whole, not key by key")]
    WrittenWhole(Format),
    #[error("the values are not an object of keys")]
    NotObject,
    #[error("{path}: {problem}")]
    Leaf { path: Path, problem: Problem },
}

impl DocError {
    /// What failed without any text, key or value of the file, for a file that holds a secret.
    pub fn withheld(&self) -> &'static str {
        match self {
            Self::Parse(_) => "does not parse",
            Self::WrittenWhole(_) => "is written whole, not key by key",
            Self::NotObject => "the values are not an object of keys",
            Self::Leaf { .. } => "holds a key that cannot be written",
        }
    }
}

const BYTE_ORDER_MARK: &[u8] = b"\xef\xbb\xbf";

/// Reads a JSON or TOML file. No data is an empty object.
pub fn parse(format: Format, data: &[u8]) -> Result<Value, DocError> {
    let data = data.strip_prefix(BYTE_ORDER_MARK).unwrap_or(data);
    match format {
        Format::Json => Ok(Value::Object(json::parse(data)?)),
        Format::Toml => Ok(toml::parse(data)?),
        Format::Ini | Format::Gitconfig => Err(DocError::WrittenWhole(format)),
    }
}

/// Sets one leaf, or removes it when there is no value.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Change {
    pub path: Path,
    pub value: Option<Value>,
}

impl Change {
    /// Makes the change to a tree as [`edit`] makes it to the file: it makes the objects on the way
    /// to a leaf, and removes every object a removal leaves empty.
    pub fn apply(&self, tree: &mut Value) {
        // A path through a leaf changes nothing, which `look` told the caller before.
        let _ = self.try_apply(tree);
    }

    fn try_apply(&self, tree: &mut Value) -> Result<(), Problem> {
        match &self.value {
            Some(value) => set(tree, &self.path.0, value.clone()),
            None => {
                remove(tree, &self.path.0);
                Ok(())
            }
        }
    }

    fn failed(&self, problem: Problem) -> DocError {
        DocError::Leaf { path: self.path.clone(), problem }
    }

    /// Says whether the change makes a difference to a file. A leaf may take the place of an empty
    /// object, never of one that holds anything.
    fn writes(&self, tree: &Value) -> Result<bool, Problem> {
        if self.path.0.is_empty() || matches!(self.value, Some(Value::Object(_))) {
            return Err(Problem::NotLeaf);
        }
        match find(tree, &self.path.0) {
            Found::Blocked => Ok(true),
            Found::Absent => Ok(self.value.is_some()),
            Found::Here(Value::Object(m)) if self.value.is_none() || !m.is_empty() => {
                Err(Problem::NotLeaf)
            }
            Found::Here(live) => Ok(Some(live) != self.value.as_ref()),
        }
    }
}

/// Applies the changes in order and leaves every other byte of a TOML file as it was. A JSON file
/// is written again with an indent of two spaces. Changes that make no difference write nothing.
pub fn edit(format: Format, data: &[u8], changes: &[Change]) -> Result<Vec<u8>, DocError> {
    let (mark, text) = match data.strip_prefix(BYTE_ORDER_MARK) {
        Some(text) => (BYTE_ORDER_MARK, text),
        None => (&[][..], data),
    };
    let edited = match format {
        Format::Json => json::edit(text, changes),
        Format::Toml => toml::edit(text, changes),
        Format::Ini | Format::Gitconfig => Err(DocError::WrittenWhole(format)),
    };
    Ok([mark, &edited?].concat())
}

fn utf8(format: Format, data: &[u8]) -> Result<&str, ParseError> {
    str::from_utf8(data).map_err(|error| ParseError {
        format,
        line: 1 + newlines(data.get(..error.valid_up_to()).unwrap_or(data)),
        message: Problem::NotUtf8.to_string(),
    })
}

/// Gives new lines the line ending the file already uses.
fn with_line_breaks_of(file: &str, text: String) -> String {
    if file.contains("\r\n") { text.replace('\n', "\r\n") } else { text }
}

fn get<'a>(members: &'a Members, key: &str) -> Option<&'a Value> {
    members.iter().find(|(name, _)| name == key).map(|(_, value)| value)
}

fn position(members: &Members, key: &str) -> Option<usize> {
    members.iter().position(|(name, _)| name == key)
}

enum Found<'a> {
    Here(&'a Value),
    Absent,
    /// A value that is not an object is on the way.
    Blocked,
}

fn find<'a>(tree: &'a Value, path: &[String]) -> Found<'a> {
    let mut value = tree;
    for key in path {
        let Some(members) = value.members() else {
            return Found::Blocked;
        };
        match get(members, key) {
            Some(child) => value = child,
            None => return Found::Absent,
        }
    }
    Found::Here(value)
}

/// What a tree holds at a path, an object included.
pub fn lookup<'a>(tree: &'a Value, path: &Path) -> Option<&'a Value> {
    match find(tree, &path.0) {
        Found::Here(value) if !path.0.is_empty() => Some(value),
        Found::Here(_) | Found::Absent | Found::Blocked => None,
    }
}

/// What a tree holds at a leaf's path. An empty object counts as nothing there, since a leaf may
/// take its place. An object that holds anything keeps the leaf out.
pub fn look(tree: &Value, path: &Path) -> Observation<Value> {
    if path.0.is_empty() {
        return Observation::Vacant;
    }
    match find(tree, &path.0) {
        Found::Blocked => Observation::Blocked(None),
        Found::Absent => Observation::Vacant,
        Found::Here(value) => match value.members() {
            Some(members) if members.is_empty() => Observation::Vacant,
            Some(_) => Observation::Blocked(Some(value.clone())),
            None => Observation::Present(value.clone()),
        },
    }
}

/// A value at the end of a path: anything that is not an object.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Leaf {
    pub path: Path,
    pub value: Value,
}

/// Every leaf of an object in order. An empty object has none.
pub fn leaves(tree: &Value) -> Vec<Leaf> {
    fn walk(prefix: &Path, members: &Members, out: &mut Vec<Leaf>) {
        for (key, value) in members {
            let mut path = prefix.clone();
            path.0.push(key.clone());
            match value.members() {
                Some(members) => walk(&path, members, out),
                None => out.push(Leaf { path, value: value.clone() }),
            }
        }
    }
    let mut out = Vec::new();
    if let Some(members) = tree.members() {
        walk(&Path::default(), members, &mut out);
    }
    out
}

fn set(tree: &mut Value, path: &[String], value: Value) -> Result<(), Problem> {
    let Some((key, rest)) = path.split_first() else {
        return Err(Problem::NotLeaf);
    };
    let members = tree.members_mut().ok_or(Problem::ThroughLeaf)?;
    let at = position(members, key).unwrap_or_else(|| {
        members.push((key.clone(), Value::Object(Vec::new())));
        members.len() - 1
    });
    let Some((_, child)) = members.get_mut(at) else {
        return Err(Problem::ThroughLeaf);
    };
    if rest.is_empty() {
        *child = value;
        return Ok(());
    }
    set(child, rest, value)
}

/// Takes a leaf out of an object, and with it every object the removal leaves empty.
fn remove(tree: &mut Value, path: &[String]) {
    let Some((key, rest)) = path.split_first() else {
        return;
    };
    let Some(members) = tree.members_mut() else {
        return;
    };
    let Some(at) = position(members, key) else {
        return;
    };
    if !rest.is_empty()
        && let Some((_, child)) = members.get_mut(at)
    {
        remove(child, rest);
        if child.members().is_none_or(|members| !members.is_empty()) {
            return;
        }
    }
    members.remove(at);
}

/// Gives a leaf as the format holds it. INI and gitconfig hold text, so a number or a boolean
/// becomes the text it is written as. Git holds a variable set once as one value, so an array of
/// one is that value, and an array of none is no variable.
pub fn in_format(format: Format, value: Value) -> Option<Value> {
    match (format, value) {
        (Format::Json | Format::Toml, value) => Some(value),
        (Format::Gitconfig, Value::Array(mut items)) => {
            let single = !matches!(items.last(), Some(Value::Object(_) | Value::Array(_)));
            match items.len().cmp(&1) {
                Ordering::Less => None,
                Ordering::Equal if single => items.pop().map(as_text),
                Ordering::Equal | Ordering::Greater => Some(as_text(Value::Array(items))),
            }
        }
        (Format::Ini | Format::Gitconfig, value) => Some(as_text(value)),
    }
}

fn as_text(value: Value) -> Value {
    match value {
        Value::Array(items) => Value::Array(items.into_iter().map(as_text).collect()),
        Value::Integer(number) | Value::Float(number) => Value::String(number.text),
        Value::Bool(yes) => Value::String(yes.to_string()),
        Value::Datetime(text) => Value::String(text),
        Value::Object(_) | Value::String(_) | Value::Bytes(_) | Value::Null => value,
    }
}
