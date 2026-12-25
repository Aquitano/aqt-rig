//! Data files that `rig.ts` imports, as the JSON their module holds. A scalar or a list at the top is
//! fine, and a number JavaScript cannot hold exactly is not.

use std::collections::HashSet;

use rig_yaml::{Event, EventData, ScalarStyle};
use serde_json::error::Category;
use serde_json::value::RawValue;
use toml_edit::{Document, Item, TableLike, Value};

const UNSAFE_NUMBER: &str = "number outside JavaScript's safe range, quote it to keep it as text";
const ANCHOR: &str = "YAML anchors and aliases are not supported";
const SAFE: f64 = 9_007_199_254_740_992.0;
/// As deep as Go's readers go.
const DEEPEST: usize = 10_000;

/// Data that does not parse, or that JavaScript cannot hold.
#[derive(Debug)]
pub struct Refused {
    pub line: u32,
    pub message: String,
}

impl Refused {
    fn new(line: usize, message: impl Into<String>) -> Self {
        Self { line: line as u32, message: message.into() }
    }
}

type Answer<T = ()> = Result<T, Refused>;

pub fn supported(name: &str) -> bool {
    [".json", ".toml", ".yaml", ".yml"].iter().any(|end| name.ends_with(end))
}

/// The JSON of a data file, whose name says its format.
pub fn to_json(name: &str, data: &[u8]) -> Answer<String> {
    let data = data.strip_prefix(b"\xef\xbb\xbf").unwrap_or(data);
    let text = std::str::from_utf8(data).map_err(|_| Refused::new(1, "expected UTF-8 data"))?;
    if name.ends_with(".json") {
        return json(text);
    }
    if name.ends_with(".toml") {
        return toml(text);
    }
    yaml(text)
}

fn line_at(text: &str, offset: usize) -> usize {
    text.as_bytes()[..offset.min(text.len())].iter().filter(|&&byte| byte == b'\n').count() + 1
}

fn write_text(out: &mut String, text: &str) {
    out.push_str(&serde_json::Value::from(text).to_string());
}

fn json(text: &str) -> Answer<String> {
    let whole: &RawValue = serde_json::from_str(text).map_err(|error| {
        let refused = unreadable_json(text, 0, &error);
        let at = text
            .split_inclusive('\n')
            .take(error.line().saturating_sub(1))
            .map(str::len)
            .sum::<usize>()
            + error.column();
        let (before, after) = text.split_at_checked(at.saturating_sub(1)).unwrap_or_default();
        let before = before.trim_end();
        match error.to_string() {
            reason if reason.starts_with("trailing characters") => {
                Refused::new(1, "parse json: text after the value")
            }
            // Go points at the comma that nothing follows.
            _ if before.ends_with(',')
                && after.starts_with(['}', ']'])
                && error.classify() == Category::Syntax =>
            {
                Refused { line: line_at(text, before.len()) as u32, ..refused }
            }
            // A word or a number that the end of its line cuts short counts to the next line there.
            _ if error.column() == 0 && error.classify() == Category::Syntax => {
                Refused { line: refused.line.saturating_sub(1).max(1), ..refused }
            }
            _ => refused,
        }
    })?;
    check_json(text)?;
    Ok(whole.get().into())
}

fn unreadable_json(text: &str, start: usize, error: &serde_json::Error) -> Refused {
    let reason = error.to_string();
    let reason = reason.rsplit_once(" at line ").map_or(reason.as_str(), |(reason, _)| reason);
    Refused::new(line_at(text, start) + error.line().max(1) - 1, format!("parse json: {reason}"))
}

/// Refuses what serde_json reads and Go does not: a name given twice, half a surrogate pair, and a number
/// JavaScript cannot hold. `text` is valid JSON.
fn check_json(text: &str) -> Answer {
    let mut open: Vec<Option<HashSet<String>>> = Vec::new();
    let mut rest = text;
    while let Some(first) = rest.chars().next() {
        let at = text.len() - rest.len();
        let mut length = first.len_utf8();
        match first {
            '{' => open.push(Some(HashSet::new())),
            '[' => open.push(None),
            '}' | ']' => drop(open.pop()),
            '"' => {
                length = string_length(rest);
                let string: String = serde_json::from_str(&rest[..length])
                    .map_err(|error| unreadable_json(text, at, &error))?;
                let names = open.last_mut().and_then(Option::as_mut);
                if let Some(names) = names.filter(|_| rest[length..].trim_start().starts_with(':'))
                    && let Some(twice) = names.replace(string)
                {
                    let name = serde_json::Value::from(twice);
                    return Err(Refused::new(
                        line_at(text, at),
                        format!("parse json: duplicate object member name {name}"),
                    ));
                }
            }
            '-' | '0'..='9' => {
                length = rest.find([',', ']', '}', ' ', '\t', '\r', '\n']).unwrap_or(rest.len());
                let number = &rest[..length];
                if !safe(number, number.contains(['.', 'e', 'E'])) {
                    return Err(Refused::new(line_at(text, at), UNSAFE_NUMBER));
                }
            }
            _ => {}
        }
        if open.len() > DEEPEST {
            return Err(Refused::new(line_at(text, at), "parse json: exceeded max depth"));
        }
        rest = &rest[length..];
    }
    Ok(())
}

/// The length of the JSON string that `text` starts with, quotes included.
pub fn string_length(text: &str) -> usize {
    let mut escaped = false;
    let end = text.bytes().skip(1).position(|byte| {
        let ends = byte == b'"' && !escaped;
        escaped = byte == b'\\' && !escaped;
        ends
    });
    end.map_or(text.len(), |end| end + 2)
}

fn safe(number: &str, float: bool) -> bool {
    if float {
        return number.parse::<f64>().is_ok_and(|number| number.abs() < SAFE);
    }
    integer(number).is_some_and(|number| number.unsigned_abs() < 1 << 53)
}

/// An integer as Go's ParseInt reads it with base 0, which takes a prefix for its base.
fn integer(text: &str) -> Option<i128> {
    let (negative, digits) = match text.as_bytes().first()? {
        b'-' => (true, &text[1..]),
        b'+' => (false, &text[1..]),
        _ => (false, text),
    };
    if digits.contains(['+', '-']) {
        return None;
    }
    let lower = digits.to_ascii_lowercase();
    let (base, digits) = match lower.get(..2) {
        Some("0x") => (16, &lower[2..]),
        Some("0o") => (8, &lower[2..]),
        Some("0b") => (2, &lower[2..]),
        _ if lower.len() > 1 && lower.starts_with('0') => (8, &lower[1..]),
        _ => (10, lower.as_str()),
    };
    let digits = digits.replace('_', "");
    let number = i128::from_str_radix(&digits, base).ok()?;
    Some(if negative { -number } else { number })
}

fn toml(text: &str) -> Answer<String> {
    let document = Document::parse(text).map_err(|error| {
        // The end of the file is the end of its last line.
        let at = error.span().map_or(0, |span| span.start).min(text.trim_end_matches('\n').len());
        Refused::new(
            line_at(text, at),
            format!("parse toml: {}", error.message().replace('\n', ", ")),
        )
    })?;
    let mut out = String::new();
    write_toml_table(&mut out, text, document.as_table())?;
    Ok(out)
}

/// Where a member first stands. toml_edit keeps the order of the headers of the tables themselves, and
/// Go that of the first header that names one.
fn first_mention(table: &dyn TableLike, key: &str, item: &Item) -> usize {
    let own = table.get_key_value(key).and_then(|(key, _)| key.span()).map(|span| span.start);
    let inner = item
        .as_table_like()
        .into_iter()
        .flat_map(|table| table.iter().map(move |(key, item)| first_mention(table, key, item)));
    own.into_iter().chain(inner).min().unwrap_or(usize::MAX)
}

fn write_toml_table(out: &mut String, text: &str, table: &dyn TableLike) -> Answer {
    let mut members: Vec<_> = table.iter().collect();
    members.sort_by_cached_key(|(key, item)| first_mention(table, key, item));
    out.push('{');
    for (index, (key, item)) in members.into_iter().enumerate() {
        if index > 0 {
            out.push(',');
        }
        write_text(out, key);
        out.push(':');
        match item {
            Item::None => out.push_str("null"),
            Item::Value(value) => write_toml(out, text, value)?,
            Item::Table(table) => write_toml_table(out, text, table)?,
            Item::ArrayOfTables(tables) => {
                out.push('[');
                for (index, table) in tables.iter().enumerate() {
                    if index > 0 {
                        out.push(',');
                    }
                    write_toml_table(out, text, table)?;
                }
                out.push(']');
            }
        }
    }
    out.push('}');
    Ok(())
}

fn write_toml(out: &mut String, text: &str, value: &Value) -> Answer {
    let span = value.span().unwrap_or_default();
    let written = &text[span.clone()];
    let refused = || Refused::new(line_at(text, span.start), UNSAFE_NUMBER);
    match value {
        Value::String(string) => write_text(out, string.value()),
        Value::Boolean(yes) => out.push_str(if *yes.value() { "true" } else { "false" }),
        Value::Datetime(_) => write_text(out, written),
        Value::Integer(number) if safe(written, false) => out.push_str(&number.value().to_string()),
        Value::Float(_) if safe(&written.replace('_', ""), true) => {
            out.push_str(written.replace('_', "").trim_start_matches('+'))
        }
        Value::Integer(_) | Value::Float(_) => return Err(refused()),
        Value::InlineTable(table) => {
            let mut members = Vec::new();
            for (key, value) in table {
                let mut member = String::new();
                write_text(&mut member, key);
                member.push(':');
                write_toml(&mut member, text, value)?;
                members.push(member);
            }
            out.push_str(&format!("{{{}}}", members.join(",")));
        }
        Value::Array(array) => {
            out.push('[');
            for (index, item) in array.iter().enumerate() {
                if index > 0 {
                    out.push(',');
                }
                write_toml(out, text, item)?;
            }
            out.push(']');
        }
    }
    Ok(())
}

fn yaml(text: &str) -> Answer<String> {
    let mut documents = rig_yaml::documents(text.as_bytes()).into_iter().map(|document| {
        document.map_err(|error| Refused { line: error.line, message: format!("yaml: {error}") })
    });
    let first =
        documents.next().ok_or_else(|| Refused::new(1, "yaml: no documents in stream"))??;
    if documents.next().transpose()?.is_some() {
        return Err(Refused::new(1, "yaml: expected single document, found multiple"));
    }
    let mut out = String::new();
    let mut events = first.events.into_iter();
    if let Some(event) = events.next() {
        write_yaml(&mut out, event, &mut events)?;
    }
    Ok(out)
}

fn write_yaml(out: &mut String, event: Event, events: &mut std::vec::IntoIter<Event>) -> Answer {
    let refused = |message: String| Refused { line: event.line, message };
    if event.anchor.is_some() || matches!(event.data, EventData::Alias(_)) {
        return Err(refused(ANCHOR.into()));
    }
    match event.data {
        EventData::Scalar { text, style } => {
            let plain = style == ScalarStyle::Plain;
            write_yaml_scalar(out, event.tag.as_deref(), &text, plain).map_err(refused)?;
        }
        EventData::ListStart { .. } => {
            out.push('[');
            let mut first = true;
            while let Some(item) = events.next().filter(|item| item.data != EventData::ListEnd) {
                if !std::mem::take(&mut first) {
                    out.push(',');
                }
                write_yaml(out, item, events)?;
            }
            out.push(']');
        }
        EventData::MappingStart { .. } => {
            out.push('{');
            let mut names = HashSet::new();
            while let Some(key) = events.next().filter(|key| key.data != EventData::MappingEnd) {
                let refused = |message: String| Refused { line: key.line, message };
                let plain = if let EventData::Scalar { text, style } = key.data {
                    let merges = is_merge(key.tag.as_deref(), &text, style);
                    (key.anchor.is_none() && !merges).then_some(text)
                } else {
                    None
                };
                let name = plain.ok_or_else(|| {
                    refused("expected a plain key without anchors or merges".into())
                })?;
                if !names.is_empty() {
                    out.push(',');
                }
                write_text(out, &name);
                out.push(':');
                if names.contains(&name) {
                    let name = crate::location::quoted(&name);
                    return Err(refused(format!("duplicate YAML key {name}")));
                }
                names.insert(name);
                if let Some(value) = events.next() {
                    write_yaml(out, value, events)?;
                }
            }
            out.push('}');
        }
        EventData::Alias(_) | EventData::ListEnd | EventData::MappingEnd => {}
    }
    Ok(())
}

fn is_merge(tag: Option<&str>, value: &str, style: ScalarStyle) -> bool {
    match tag {
        Some(tag) => short_tag(tag) == "!!merge",
        None => value == "<<" && style == ScalarStyle::Plain,
    }
}

fn short_tag(tag: &str) -> String {
    tag.strip_prefix("tag:yaml.org,2002:").map_or_else(|| tag.into(), |name| format!("!!{name}"))
}

/// What a plain YAML scalar is, as Go's YAML reads YAML 1.1 and 1.2.
enum Scalar {
    Null,
    Bool(bool),
    Integer(i128),
    Float(f64),
    Merge,
    Text,
}

impl Scalar {
    fn read(value: &str) -> Self {
        match value {
            "" | "~" | "null" | "Null" | "NULL" => return Self::Null,
            "true" | "True" | "TRUE" => return Self::Bool(true),
            "false" | "False" | "FALSE" => return Self::Bool(false),
            ".nan" | ".NaN" | ".NAN" => return Self::Float(f64::NAN),
            ".inf" | ".Inf" | ".INF" | "+.inf" | "+.Inf" | "+.INF" => {
                return Self::Float(f64::INFINITY);
            }
            "-.inf" | "-.Inf" | "-.INF" => return Self::Float(f64::NEG_INFINITY),
            "-0" | "-0.0" => return Self::Float(-0.0),
            "<<" => return Self::Merge,
            _ => {}
        }
        let plain = value.replace('_', "");
        let numeric = match value.as_bytes()[0] {
            b'.' => value,
            b'+' | b'-' | b'0'..=b'9' => plain.as_str(),
            _ => return Self::Text,
        };
        if !numeric.starts_with('.')
            && let Some(number) = integer(numeric)
                .filter(|&number| number >= i64::MIN.into() && number <= u64::MAX.into())
        {
            return Self::Integer(number);
        }
        let float = numeric.bytes().all(|byte| byte.is_ascii_digit() || b"+-.eE".contains(&byte));
        match numeric.parse::<f64>() {
            // One that is too large is still a number, so it is refused instead of read as text.
            Ok(number) if float => Self::Float(number.clamp(f64::MIN, f64::MAX)),
            _ => Self::Text,
        }
    }

    fn tag(&self) -> &'static str {
        match self {
            Self::Null => "!!null",
            Self::Bool(_) => "!!bool",
            Self::Integer(_) => "!!int",
            Self::Float(_) => "!!float",
            Self::Merge => "!!merge",
            Self::Text => "!!str",
        }
    }
}

fn write_yaml_scalar(
    out: &mut String,
    tag: Option<&str>,
    value: &str,
    plain: bool,
) -> Result<(), String> {
    let tag = tag.map(short_tag);
    let scalar = match tag.as_deref() {
        Some("!") => {
            write_text(out, value);
            return Ok(());
        }
        Some("!!str" | "!!timestamp") => Scalar::Text,
        Some("!!null" | "!!bool" | "!!int" | "!!float") | None if plain || tag.is_some() => {
            Scalar::read(value)
        }
        None => Scalar::Text,
        Some(other) => return Err(format!("unsupported YAML tag {other}")),
    };
    if let Some(tag) = tag.filter(|tag| tag != "!!timestamp" && tag != scalar.tag())
        && !(tag == "!!float" && matches!(scalar, Scalar::Integer(_)))
    {
        return Err(format!("yaml: cannot construct {} `{value}` as a {tag}", scalar.tag()));
    }
    match scalar {
        Scalar::Null => out.push_str("null"),
        Scalar::Bool(yes) => out.push_str(if yes { "true" } else { "false" }),
        Scalar::Integer(number) if number.unsigned_abs() < 1 << 53 => {
            out.push_str(&number.to_string())
        }
        Scalar::Float(number) if number.abs() < SAFE => out.push_str(&format!("{number:?}")),
        Scalar::Float(number) if !number.is_finite() => {
            let name = if number.is_nan() {
                "NaN"
            } else if number > 0.0 {
                "+Inf"
            } else {
                "-Inf"
            };
            return Err(format!("json: unsupported value: {name}"));
        }
        Scalar::Integer(_) | Scalar::Float(_) => return Err(UNSAFE_NUMBER.into()),
        Scalar::Merge => return Err("unsupported YAML tag !!merge".into()),
        Scalar::Text => write_text(out, value),
    }
    Ok(())
}
