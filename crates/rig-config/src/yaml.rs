//! YAML files as they are written, with the line of every value, and what is wrong in them.

use std::collections::{HashMap, HashSet};
use std::fmt::Display;
use std::ops::RangeInclusive;
use std::path::Path;

use base64::Engine;
use base64::prelude::BASE64_STANDARD;
use libyaml_safer::{
    Emitter, Encoding, Event, MappingStyle, ScalarStyle as WrittenStyle, SequenceStyle,
};
use rig_native::doc;
pub use rig_yaml::SyntaxError;
use rig_yaml::{EventData, ScalarStyle};

use crate::problem::{Problem, Problems};
use crate::text::{read_file, reason, suggest};

/// A file that nests deeper is refused. A tree is walked by recursion, and a stack is finite.
const MAX_DEPTH: usize = 128;
const STANDARD_TAG: &str = "tag:yaml.org,2002:";

#[derive(Clone, Debug)]
pub struct Node {
    pub line: u32,
    /// From 0.
    pub column: usize,
    /// The column after the value.
    pub end: usize,
    tag: Option<String>,
    anchor: Option<String>,
    pub data: NodeData,
}

#[derive(Clone, Debug)]
pub enum NodeData {
    Scalar { text: String, style: ScalarStyle },
    List { items: Vec<Node>, flow: bool },
    Mapping { members: Vec<(Node, Node)>, flow: bool },
    Alias { of: String, to_null: bool },
}

impl PartialEq for Node {
    /// Compares what is written and not where.
    fn eq(&self, other: &Self) -> bool {
        use NodeData::{Alias, List, Mapping, Scalar};
        let same = match (&self.data, &other.data) {
            (Scalar { text: a, style: s }, Scalar { text: b, style: t }) => a == b && s == t,
            (List { items: a, .. }, List { items: b, .. }) => a == b,
            (Mapping { members: a, .. }, Mapping { members: b, .. }) => a == b,
            (Alias { of: a, .. }, Alias { of: b, .. }) => a == b,
            (Scalar { .. } | List { .. } | Mapping { .. } | Alias { .. }, _) => false,
        };
        same && self.tag == other.tag && self.anchor == other.anchor
    }
}

impl Node {
    /// A part of what `rig.ts` built, with every value on the line of the call that took it.
    pub fn from_plan(value: &doc::Value, line: u32) -> Self {
        let scalar = |text: &str, style| NodeData::Scalar { text: text.into(), style };
        let data = match value {
            doc::Value::Object(members) => NodeData::Mapping {
                members: members
                    .iter()
                    .map(|(key, value)| {
                        let key = Self::from_plan(&doc::Value::String(key.clone()), line);
                        (key, Self::from_plan(value, line))
                    })
                    .collect(),
                flow: true,
            },
            doc::Value::Array(items) => NodeData::List {
                items: items.iter().map(|item| Self::from_plan(item, line)).collect(),
                flow: true,
            },
            doc::Value::String(text) | doc::Value::Datetime(text) => {
                scalar(text, ScalarStyle::DoubleQuoted)
            }
            doc::Value::Bytes(text) => {
                scalar(&String::from_utf8_lossy(text), ScalarStyle::DoubleQuoted)
            }
            doc::Value::Integer(number) | doc::Value::Float(number) => {
                scalar(number, ScalarStyle::Plain)
            }
            doc::Value::Bool(yes) => {
                scalar(if *yes { "true" } else { "false" }, ScalarStyle::Plain)
            }
            doc::Value::Null => scalar("null", ScalarStyle::Plain),
        };
        Self { line, column: 0, end: 0, tag: None, anchor: None, data }
    }

    fn has_tag(&self, name: &str) -> bool {
        self.tag.as_deref() == Some(name)
    }

    fn plain(&self) -> Option<&str> {
        match &self.data {
            NodeData::Scalar { text, style: ScalarStyle::Plain } if self.tag.is_none() => {
                Some(text)
            }
            NodeData::Scalar { .. }
            | NodeData::List { .. }
            | NodeData::Mapping { .. }
            | NodeData::Alias { .. } => None,
        }
    }

    pub fn is_null(&self) -> bool {
        self.has_tag("!!null")
            || self.plain().is_some_and(|text| NULLS.contains(&text))
            || matches!(self.data, NodeData::Alias { to_null: true, .. })
    }

    fn is_merge(&self) -> bool {
        self.has_tag("!!merge") || self.plain() == Some("<<")
    }

    pub fn is_scalar(&self) -> bool {
        matches!(self.data, NodeData::Scalar { .. })
    }

    pub fn is_anchored(&self) -> bool {
        self.anchor.is_some()
    }

    /// What a key is called: its text, the name of an alias, and nothing for a list or a mapping.
    pub fn name(&self) -> &str {
        match &self.data {
            NodeData::Scalar { text, .. } => text,
            NodeData::Alias { of, .. } => of,
            NodeData::List { .. } | NodeData::Mapping { .. } => "",
        }
    }

    pub fn members(&self) -> Option<&[(Self, Self)]> {
        match &self.data {
            NodeData::Mapping { members, .. } => Some(members),
            NodeData::Scalar { .. } | NodeData::List { .. } | NodeData::Alias { .. } => None,
        }
    }

    pub fn get(&self, key: &str) -> Option<&Self> {
        self.members()?.iter().find(|(name, _)| name.name() == key).map(|(_, value)| value)
    }

    fn children(&self) -> Vec<&Self> {
        match &self.data {
            NodeData::Mapping { members, .. } => {
                members.iter().flat_map(|(key, value)| [key, value]).collect()
            }
            NodeData::List { items, .. } => items.iter().collect(),
            NodeData::Scalar { .. } | NodeData::Alias { .. } => Vec::new(),
        }
    }

    /// Whether every key is written once and none merges another mapping, here and in every value.
    pub fn is_settled(&self) -> bool {
        let mut seen = HashSet::new();
        let once = self
            .members()
            .unwrap_or_default()
            .iter()
            .all(|(key, _)| !key.is_merge() && key.is_scalar() && seen.insert(key.name()));
        once && self.children().into_iter().all(Self::is_settled)
    }

    /// The value as YAML on its own.
    pub fn written(&self) -> String {
        let mut events = Vec::new();
        self.events(&mut events);
        emit(events).unwrap_or_default().trim().into()
    }

    fn events(&self, out: &mut Vec<Event>) {
        let (anchor, tag) = (self.anchor.as_deref(), self.tag.as_deref());
        let tag = tag.map(|tag| match tag.strip_prefix("!!") {
            Some(name) => format!("{STANDARD_TAG}{name}"),
            None => tag.into(),
        });
        let (tag, implicit) = (tag.as_deref(), tag.is_none());
        match &self.data {
            NodeData::Alias { of, .. } => out.push(Event::alias(of)),
            NodeData::Scalar { text, style } => {
                let style = match style {
                    ScalarStyle::Plain => WrittenStyle::Plain,
                    ScalarStyle::SingleQuoted => WrittenStyle::SingleQuoted,
                    ScalarStyle::DoubleQuoted => WrittenStyle::DoubleQuoted,
                    ScalarStyle::Literal => WrittenStyle::Literal,
                    ScalarStyle::Folded => WrittenStyle::Folded,
                };
                out.push(Event::scalar(anchor, tag, text, implicit, implicit, style));
            }
            NodeData::List { flow, .. } => {
                let style = if *flow { SequenceStyle::Flow } else { SequenceStyle::Block };
                out.push(Event::sequence_start(anchor, tag, implicit, style));
            }
            NodeData::Mapping { flow, .. } => {
                let style = if *flow { MappingStyle::Flow } else { MappingStyle::Block };
                out.push(Event::mapping_start(anchor, tag, implicit, style));
            }
        }
        for child in self.children() {
            child.events(out);
        }
        match &self.data {
            NodeData::Alias { .. } | NodeData::Scalar { .. } => {}
            NodeData::List { .. } => out.push(Event::sequence_end()),
            NodeData::Mapping { .. } => out.push(Event::mapping_end()),
        }
    }
}

const NULLS: [&str; 5] = ["", "~", "null", "Null", "NULL"];

/// The first document of a file, and where a second one starts or why it does not parse.
pub struct Documents {
    pub first: Option<Node>,
    second: Option<u32>,
}

pub fn parse(data: &[u8]) -> Result<Documents, SyntaxError> {
    let mut documents = rig_yaml::documents(data).into_iter();
    let Some(first) = documents.next().transpose()? else {
        return Ok(Documents { first: None, second: None });
    };
    let mut composer = Composer { events: first.events.into_iter(), anchors: HashMap::new() };
    // Go gives a second document that does not parse the line of the first.
    let second = documents.next().map(|second| second.map_or(first.line, |second| second.line));
    Ok(Documents { first: composer.node(0)?, second })
}

struct Composer {
    events: std::vec::IntoIter<rig_yaml::Event>,
    /// Each anchor, and whether it holds null.
    anchors: HashMap<String, bool>,
}

impl Composer {
    /// The next value, or `None` at the end of the list or the mapping around it.
    fn node(&mut self, depth: usize) -> Result<Option<Node>, SyntaxError> {
        let Some(event) = self.events.next() else { return Ok(None) };
        let line = event.line;
        if depth > MAX_DEPTH {
            let message = format!("nested more than {MAX_DEPTH} levels deep");
            return Err(SyntaxError { line, message });
        }
        // An alias inside its own anchor is known there.
        self.anchors.extend(event.anchor.clone().map(|anchor| (anchor, false)));
        let data = match event.data {
            EventData::ListEnd | EventData::MappingEnd => return Ok(None),
            EventData::Alias(of) => {
                let to_null = self.anchors.get(&of).copied().unwrap_or_default();
                NodeData::Alias { of, to_null }
            }
            EventData::Scalar { text, style } => NodeData::Scalar { text, style },
            EventData::ListStart { flow } => {
                let mut items = Vec::new();
                while let Some(item) = self.node(depth + 1)? {
                    items.push(item);
                }
                NodeData::List { items, flow }
            }
            EventData::MappingStart { flow } => {
                let mut members = Vec::new();
                while let Some(key) = self.node(depth + 1)? {
                    let Some(value) = self.node(depth + 1)? else { break };
                    members.push((key, value));
                }
                NodeData::Mapping { members, flow }
            }
        };
        let tag = event.tag.map(|tag| match tag.strip_prefix(STANDARD_TAG) {
            Some(name) => format!("!!{name}"),
            None => tag,
        });
        let node =
            Node { line, column: event.column, end: event.end, tag, anchor: event.anchor, data };
        if let Some(anchor) = &node.anchor {
            self.anchors.insert(anchor.clone(), node.is_null());
        }
        Ok(Some(node))
    }
}

/// Reads one file and adds what is wrong to a list, each message after the keys that lead to it.
pub struct Reader<'a> {
    path: &'a str,
    prefix: String,
    found: &'a mut Problems,
}

/// The values of a mapping by key.
pub type Fields<'n> = HashMap<&'n str, &'n Node>;

impl<'a> Reader<'a> {
    pub fn new(path: &'a str, found: &'a mut Problems) -> Self {
        Self { path, prefix: String::new(), found }
    }

    pub fn within(&mut self, key: &str) -> Reader<'_> {
        Reader {
            path: self.path,
            prefix: format!("{}{key}: ", self.prefix),
            found: &mut *self.found,
        }
    }

    pub fn add(&mut self, line: u32, message: impl Display) {
        self.found.0.push(Problem::new(self.path, line, format!("{}{message}", self.prefix)));
    }

    fn file_name(&self) -> String {
        let name = Path::new(self.path).file_name();
        name.map_or_else(String::new, |name| name.to_string_lossy().into_owned())
    }

    /// The document of a file. It is `None` for an empty file, or one that does not parse.
    pub fn parse(&mut self, data: &[u8]) -> Option<Documents> {
        match parse(data) {
            Ok(documents) => Some(documents),
            Err(SyntaxError { line, message }) => {
                self.add(line, message);
                None
            }
        }
    }

    pub fn read(&mut self, file: &Path) -> Option<Vec<u8>> {
        match read_file(file) {
            Ok(data) => Some(data),
            Err(error) => {
                self.add(0, format_args!("cannot be read: {}", reason(&error)));
                None
            }
        }
    }

    /// Takes the settings of a file that holds one document, where each is written once and as it
    /// is meant, so none hides behind another.
    pub fn settings(&mut self, documents: Option<Documents>) -> Option<Node> {
        let Documents { first, second } = documents?;
        if let Some(line) = second {
            let name = self.file_name();
            self.add(
                line,
                format_args!(
                    "a second YAML document, which {name} does not take; write every setting in one"
                ),
            );
        }
        if let Some(first) = &first {
            self.written_once(first);
        }
        first
    }

    fn written_once(&mut self, node: &Node) {
        let name = self.file_name();
        if node.is_anchored() || matches!(node.data, NodeData::Alias { .. }) {
            self.add(node.line, format_args!("an anchor or alias, which {name} does not take"));
        }
        let mut seen = HashSet::new();
        for (key, value) in node.members().unwrap_or_default() {
            let first = seen.insert(key.name());
            if key.is_merge() {
                self.add(key.line, format_args!("a merge key, which {name} does not take"));
            } else if !first {
                self.add(key.line, format_args!("{} is written twice", key.name()));
            }
            self.written_once(key);
            self.written_once(value);
        }
        if node.members().is_none() {
            node.children().into_iter().for_each(|child| self.written_once(child));
        }
    }

    /// The entries of a mapping in the order of the file.
    pub fn members<'n>(&mut self, node: Option<&'n Node>) -> &'n [(Node, Node)] {
        let Some(node) = node.filter(|node| !node.is_null()) else { return &[] };
        node.members().unwrap_or_else(|| {
            self.add(node.line, "expected a mapping");
            &[]
        })
    }

    pub fn mapping<'n>(&mut self, node: Option<&'n Node>, allowed: &[&str]) -> Fields<'n> {
        self.mapping_without(node, allowed, &[])
    }

    /// Reads a mapping that says for each key it no longer takes what became of it.
    pub fn mapping_without<'n>(
        &mut self,
        node: Option<&'n Node>,
        allowed: &[&str],
        retired: &[(&str, &str)],
    ) -> Fields<'n> {
        let mut fields = Fields::new();
        for (key, value) in self.members(node) {
            let name = key.name();
            if let Some((_, why)) = retired.iter().find(|(retired, _)| *retired == name) {
                self.within(name).add(key.line, why);
            } else if allowed.contains(&name) {
                fields.insert(name, value);
            } else {
                let hint = suggest(name, allowed.iter().copied());
                self.add(key.line, format_args!("unknown key {name}{hint}"));
            }
        }
        fields
    }

    /// A single value as bytes, which are not UTF-8 in a path that a machine wrote as `!!binary`.
    pub fn bytes(&mut self, node: Option<&Node>) -> Option<Vec<u8>> {
        let node = node.filter(|node| !node.is_null())?;
        let NodeData::Scalar { text, .. } = &node.data else {
            self.add(node.line, "expected a single value");
            return None;
        };
        if !node.has_tag("!!binary") {
            return Some(text.clone().into_bytes());
        }
        let packed: String = text.split_whitespace().collect();
        let decoded = BASE64_STANDARD.decode(packed);
        if decoded.is_err() {
            self.add(node.line, "!!binary value contains invalid base64 data");
        }
        decoded.ok()
    }

    pub fn text(&mut self, node: Option<&Node>) -> Option<String> {
        let text = String::from_utf8(self.bytes(node)?);
        if text.is_err() {
            self.add(node.map_or(0, |node| node.line), "is not UTF-8 text");
        }
        text.ok()
    }

    /// The single values of a list with their lines.
    pub fn items(&mut self, node: Option<&Node>) -> Vec<(String, u32)> {
        let Some(node) = node.filter(|node| !node.is_null()) else { return Vec::new() };
        let NodeData::List { items, .. } = &node.data else {
            self.add(node.line, "expected a list");
            return Vec::new();
        };
        items.iter().filter_map(|item| Some((self.text(Some(item))?, item.line))).collect()
    }
}

/// A value to write.
pub enum Entry {
    Text(Vec<u8>),
    Mapping(Vec<(&'static str, Self)>),
}

/// Writes a mapping as the Go release does, since both keep one machine.yaml and leave a file that
/// already says the same alone.
pub fn write(mapping: Entry) -> Result<Vec<u8>, libyaml_safer::Error> {
    let mut events = Vec::new();
    entry_events(mapping, &mut events);
    emit(events).map(String::into_bytes)
}

fn entry_events(entry: Entry, out: &mut Vec<Event>) {
    match entry {
        Entry::Mapping(members) => {
            out.push(Event::mapping_start(None, None, true, MappingStyle::Block));
            for (key, value) in members {
                out.push(Event::scalar(None, None, key, true, true, WrittenStyle::Plain));
                entry_events(value, out);
            }
            out.push(Event::mapping_end());
        }
        Entry::Text(text) => match String::from_utf8(text) {
            Ok(text) => {
                let blank = text.chars().all(char::is_whitespace);
                // These are line breaks too where they are not escaped, so a literal would indent
                // what follows them.
                let breaks = text.contains(['\u{2028}', '\u{2029}']);
                let style = if text.contains('\n') && !blank && !breaks {
                    WrittenStyle::Literal
                } else if breaks || text.contains('\n') || reads_as_more_than_text(&text) {
                    WrittenStyle::DoubleQuoted
                } else {
                    WrittenStyle::Plain
                };
                out.push(Event::scalar(None, None, &text, true, true, style));
            }
            Err(bytes) => {
                let tag = format!("{STANDARD_TAG}binary");
                let text = BASE64_STANDARD.encode(bytes.as_bytes());
                let lines: Vec<&str> = text
                    .as_bytes()
                    .chunks(70)
                    .filter_map(|line| str::from_utf8(line).ok())
                    .collect();
                let (text, style) = match lines.as_slice() {
                    [line] => ((*line).into(), WrittenStyle::Plain),
                    lines => (lines.join("\n") + "\n", WrittenStyle::Literal),
                };
                out.push(Event::scalar(None, Some(&tag), &text, false, false, style));
            }
        },
    }
}

fn emit(value: Vec<Event>) -> Result<String, libyaml_safer::Error> {
    let mut out = Vec::new();
    let mut emitter = Emitter::new();
    emitter.set_output_string(&mut out);
    emitter.set_indent(4);
    emitter.set_width(-1);
    emitter.set_unicode(true);
    let start = [Event::stream_start(Encoding::Utf8), Event::document_start(None, &[], true)];
    for event in start.into_iter().chain(value) {
        emitter.emit(event)?;
    }
    emitter.emit(Event::document_end(true))?;
    emitter.emit(Event::stream_end())?;
    drop(emitter);
    Ok(String::from_utf8_lossy(&out).into_owned())
}

/// Whether a YAML reader, of version 1.1 too, takes plain text for a number, a date, a boolean, null
/// or a merge key.
fn reads_as_more_than_text(text: &str) -> bool {
    const WORDS: [&str; 6] = ["true", "false", "yes", "no", "on", "off"];
    let lower = text.to_ascii_lowercase();
    // Such a word counts in lower case, in capitals and with one capital.
    let spelled = |word: &str| {
        let rest = text.get(1..).unwrap_or_default();
        lower == word
            && (text == word || !rest.bytes().any(|b| b.is_ascii_lowercase()) || rest == &word[1..])
    };
    NULLS.contains(&text)
        || WORDS.iter().any(|word| spelled(word))
        || matches!(lower.as_str(), "y" | "n")
        || text == "<<"
        || text.starts_with(|c: char| c.is_ascii_digit() || "+-.".contains(c))
            && (is_number(text) || is_date(text))
}

fn is_number(text: &str) -> bool {
    let unsigned = text.strip_prefix(['+', '-']).unwrap_or(text);
    if [".inf", ".Inf", ".INF"].contains(&unsigned) || [".nan", ".NaN", ".NAN"].contains(&text) {
        return true;
    }
    let plain = text.replace('_', "");
    let digits = plain.strip_prefix(['+', '-']).unwrap_or(&plain);
    let lower = digits.to_ascii_lowercase();
    let based = [("0x", 16), ("0o", 8), ("0b", 2)].iter().any(|(prefix, base)| {
        lower.strip_prefix(prefix).is_some_and(|digits| u64::from_str_radix(digits, *base).is_ok())
    });
    // Base 60, as in 12:30.
    let sixty = unsigned.starts_with(|c: char| c.is_ascii_digit())
        && unsigned.contains(':')
        && unsigned.split(':').enumerate().all(|(at, part)| {
            let part = part.split('.').next().unwrap_or(part);
            let digits = part.bytes().all(|b| b.is_ascii_digit() || at == 0 && b == b'_');
            digits
                && !part.is_empty()
                && (at == 0 || part.len() < 3 && part.parse::<u8>().is_ok_and(|part| part < 60))
        });
    let float = digits.bytes().all(|b| b.is_ascii_digit() || b"+-.eE".contains(&b));
    based
        || sixty
        || float
            && digits.bytes().any(|b| b.is_ascii_digit())
            && digits.parse::<f64>().is_ok_and(f64::is_finite)
}

/// Whether the text is a date, or a date and a time.
fn is_date(text: &str) -> bool {
    let end = text.find(['T', 't', ' ']).unwrap_or(text.len());
    let (date, time) = text.split_at(end);
    let mut parts = date.split('-');
    let mut number = |digits: RangeInclusive<usize>| {
        let part = parts.next().filter(|part| digits.contains(&part.len()))?;
        part.bytes().all(|b| b.is_ascii_digit()).then(|| part.parse::<u32>().ok()).flatten()
    };
    let (Some(year), Some(month), Some(day)) = (number(4..=4), number(1..=2), number(1..=2)) else {
        return false;
    };
    let leap = year % 4 == 0 && (year % 100 != 0 || year % 400 == 0);
    let days = match month {
        2 if leap => 29,
        2 => 28,
        4 | 6 | 9 | 11 => 30,
        1..=12 => 31,
        _ => 0,
    };
    let time_like = time.is_empty()
        || time[1..].contains(':') && !time[1..].contains(|c: char| c.is_ascii_lowercase());
    parts.next().is_none() && (1..=days).contains(&day) && time_like
}
