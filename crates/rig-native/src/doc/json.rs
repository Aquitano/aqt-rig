use std::collections::HashSet;
use std::fmt;

use serde::de::{Deserialize, Deserializer, Error, MapAccess, Visitor};
use serde_json::value::RawValue;

use super::{
    Change, DocError, Format, Members, Number, ParseError, Problem, Value, integer, utf8,
    with_line_breaks_of,
};

/// How deep a document may nest. A tree is walked by recursion, and a program has a fixed stack.
pub(super) const MAX_DEPTH: usize = 128;

/// Up to how many names of an object are compared one by one.
const FEW: usize = 16;

/// Reads any JSON value. A name that an object holds twice is an error.
pub fn from_json(data: &[u8]) -> Result<Value, ParseError> {
    read(data, MAX_DEPTH)
}

pub(super) fn read(data: &[u8], max_depth: usize) -> Result<Value, ParseError> {
    let text = utf8(Format::Json, data)?;
    let reader = Reader { text, max_depth };
    reader.value(reader.scan(text)?, 0)
}

pub(super) fn parse(data: &[u8]) -> Result<Members, ParseError> {
    if str::from_utf8(data).is_ok_and(|text| text.trim().is_empty()) {
        return Ok(Members::new());
    }
    match from_json(data)? {
        Value::Object(members) => Ok(members),
        Value::Array(_)
        | Value::String(_)
        | Value::Bytes(_)
        | Value::Integer(_)
        | Value::Float(_)
        | Value::Bool(_)
        | Value::Null
        | Value::Datetime(_) => Err(ParseError {
            format: Format::Json,
            line: 1,
            message: "the file does not hold an object at the top".into(),
        }),
    }
}

/// Member order is kept and a new key goes after the existing ones.
pub(super) fn edit(data: &[u8], changes: &[Change]) -> Result<Vec<u8>, DocError> {
    let mut tree = Value::Object(parse(data)?);
    let mut last = None;
    for change in changes {
        let failed = |problem| change.failed(problem);
        if change.writes(&tree).map_err(failed)? {
            change.try_apply(&mut tree).map_err(failed)?;
            // Only a value that a change brings can be one JSON has no form for.
            if let Some(value) = &change.value {
                to_json(value).map_err(failed)?;
            }
            last = Some(change);
        }
    }
    let Some(last) = last else {
        return Ok(data.into());
    };
    let mut out = String::new();
    write(&mut out, &tree, Some(0)).map_err(|problem| last.failed(problem))?;
    out.push('\n');
    let out = with_line_breaks_of(&String::from_utf8_lossy(data), out).into_bytes();
    parse(&out).map_err(|error| last.failed(Problem::Result(error)))?;
    Ok(out)
}

struct Reader<'a> {
    text: &'a str,
    max_depth: usize,
}

impl<'a> Reader<'a> {
    fn value(&self, raw: &'a RawValue, depth: usize) -> Result<Value, ParseError> {
        let text = raw.get();
        Ok(match text.as_bytes().first() {
            Some(b'{' | b'[') if depth == self.max_depth => {
                let message = format!("nested more than {} levels deep", self.max_depth);
                return Err(ParseError::at(Format::Json, self.text, self.offset(text), message));
            }
            Some(b'{') => {
                let RawMembers(members) = self.scan(text)?;
                let read = |(key, raw)| Ok((key, self.value(raw, depth + 1)?));
                Value::Object(members.into_iter().map(read).collect::<Result<_, _>>()?)
            }
            Some(b'[') => {
                let items: Vec<&RawValue> = self.scan(text)?;
                let read = |raw| self.value(raw, depth + 1);
                Value::Array(items.into_iter().map(read).collect::<Result<_, _>>()?)
            }
            // The scan that found this text checked it, so without an escape it holds what it means.
            Some(b'"') if !text.contains('\\') => Value::String(text.trim_matches('"').into()),
            Some(b'"') => Value::String(self.scan(text)?),
            Some(b't') => Value::Bool(true),
            Some(b'f') => Value::Bool(false),
            Some(b'n') => Value::Null,
            Some(_) | None => {
                let number = Number { text: text.into(), offset: self.offset(text) };
                if text.contains(['.', 'e', 'E']) {
                    Value::Float(number)
                } else {
                    Value::Integer(number)
                }
            }
        })
    }

    fn offset(&self, part: &str) -> usize {
        part.as_ptr().addr() - self.text.as_ptr().addr()
    }

    /// Reads one level of `part`, which is a piece of the whole text.
    fn scan<T: Deserialize<'a>>(&self, part: &'a str) -> Result<T, ParseError> {
        serde_json::from_str(part).map_err(|error| {
            let message = error.to_string();
            let place = format!(" at line {} column {}", error.line(), error.column());
            let mut error_here = ParseError::at(
                Format::Json,
                self.text,
                self.offset(part),
                message.strip_suffix(&place).unwrap_or(&message),
            );
            error_here.line += error.line().saturating_sub(1);
            error_here
        })
    }
}

struct RawMembers<'a>(Vec<(String, &'a RawValue)>);

impl<'de> Deserialize<'de> for RawMembers<'de> {
    fn deserialize<D: Deserializer<'de>>(deserializer: D) -> Result<Self, D::Error> {
        struct Object;
        impl<'de> Visitor<'de> for Object {
            type Value = RawMembers<'de>;

            fn expecting(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
                f.write_str("an object")
            }

            fn visit_map<A: MapAccess<'de>>(self, mut map: A) -> Result<Self::Value, A::Error> {
                let mut members = Vec::new();
                let mut seen = HashSet::new();
                while let Some((key, value)) = map.next_entry::<String, &RawValue>()? {
                    // Most objects are small, and a set costs more than looking at a few names.
                    let is_twice = if members.len() < FEW {
                        members.iter().any(|(known, _)| *known == key)
                    } else {
                        if seen.is_empty() {
                            seen.extend(
                                members.iter().map(|(known, _): &(String, _)| known.clone()),
                            );
                        }
                        !seen.insert(key.clone())
                    };
                    if is_twice {
                        return Err(A::Error::custom("an object holds one name twice"));
                    }
                    members.push((key, value));
                }
                Ok(RawMembers(members))
            }
        }
        deserializer.deserialize_map(Object)
    }
}

/// Writes a value as JSON on one line. A number stays as written where JSON allows it, and a date
/// becomes a string.
pub fn to_json(value: &Value) -> Result<String, Problem> {
    let mut out = String::new();
    write(&mut out, value, None)?;
    Ok(out)
}

/// `indent` is how deep the line of `value` is, or `None` to write on one line.
fn write(out: &mut String, value: &Value, indent: Option<usize>) -> Result<(), Problem> {
    let inner = indent.map(|depth| depth + 1);
    let new_line = |out: &mut String, depth: Option<usize>| {
        if let Some(depth) = depth {
            out.push('\n');
            out.extend(std::iter::repeat_n("  ", depth));
        }
    };
    match value {
        Value::Object(members) => {
            out.push('{');
            for (i, (key, value)) in members.iter().enumerate() {
                if i > 0 {
                    out.push(',');
                }
                new_line(out, inner);
                out.push_str(&quote(key));
                out.push_str(if indent.is_some() { ": " } else { ":" });
                write(out, value, inner)?;
            }
            if !members.is_empty() {
                new_line(out, indent);
            }
            out.push('}');
        }
        Value::Array(items) => {
            out.push('[');
            for (i, item) in items.iter().enumerate() {
                if i > 0 {
                    out.push(',');
                }
                new_line(out, inner);
                write(out, item, inner)?;
            }
            if !items.is_empty() {
                new_line(out, indent);
            }
            out.push(']');
        }
        Value::String(text) | Value::Datetime(text) => out.push_str(&quote(text)),
        Value::Bytes(_) => return Err(Problem::NotUtf8),
        Value::Integer(number) => {
            let decimal = || integer(&number.text).map(|n| n.to_string());
            out.push_str(
                &json_number(&number.text)
                    .or_else(|| json_number(&decimal()?))
                    .ok_or(Problem::NoJsonForm)?,
            );
        }
        Value::Float(number) => {
            let plain = number.text.replace('_', "");
            let plain = plain.strip_prefix('+').unwrap_or(&plain);
            out.push_str(&json_number(plain).ok_or(Problem::NoJsonForm)?);
        }
        Value::Bool(yes) => out.push_str(if *yes { "true" } else { "false" }),
        Value::Null => out.push_str("null"),
    }
    Ok(())
}

fn json_number(text: &str) -> Option<String> {
    let number = text.starts_with(|c: char| c == '-' || c.is_ascii_digit());
    (number && serde_json::from_str::<&RawValue>(text).is_ok()).then(|| text.into())
}

pub(super) fn quote(text: &str) -> String {
    serde_json::Value::from(text).to_string()
}
