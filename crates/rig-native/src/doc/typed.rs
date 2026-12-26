use base64::Engine;
use base64::engine::general_purpose::STANDARD;

use super::json::{self, MAX_DEPTH, quote};
use super::{Format, Members, Number, ParseError, Value, get};

/// Writes a value with its kind named and its scalars as written, so that [`from_typed`] gives back
/// the same value of every format. Records are kept in this form, which the Go program reads too.
pub fn to_typed(value: &Value) -> String {
    let mut out = String::new();
    write(&mut out, value);
    out
}

/// Reads a value [`to_typed`] wrote.
pub fn from_typed(data: &[u8]) -> Result<Value, ParseError> {
    // A level of a value is an object, a list and a member here.
    let tree = json::read(data, 3 * (MAX_DEPTH + 1))?;
    read(&tree).map_err(|message| ParseError {
        format: Format::Json,
        line: 1,
        message: format!("a typed value holds {message}"),
    })
}

/// Quotes text as Go's encoding/json does, which escapes what HTML and JavaScript read.
pub(super) fn go_quote(text: &str) -> String {
    let mut out = String::new();
    for c in quote(text).chars() {
        match c {
            '<' | '>' | '&' | '\u{2028}' | '\u{2029}' => {
                out.push_str(&format!("\\u{:04x}", u32::from(c)));
            }
            _ => out.push(c),
        }
    }
    out
}

fn write(out: &mut String, value: &Value) {
    let (kind, text) = match value {
        Value::Object(_) => ("object", ""),
        Value::Array(_) => ("array", ""),
        Value::String(text) => ("string", text.as_str()),
        Value::Bytes(_) => ("string", ""),
        Value::Integer(number) => ("integer", number.text.as_str()),
        Value::Float(number) => ("float", number.text.as_str()),
        Value::Bool(true) => ("bool", "true"),
        Value::Bool(false) => ("bool", "false"),
        Value::Null => ("null", "null"),
        Value::Datetime(text) => ("datetime", text.as_str()),
    };
    out.push_str("{\"kind\":");
    out.push_str(&quote(kind));
    if !text.is_empty() {
        out.push_str(",\"text\":");
        out.push_str(&go_quote(text));
    }
    match value {
        Value::Bytes(bytes) if !bytes.is_empty() => {
            out.push_str(",\"bytes\":");
            out.push_str(&quote(&STANDARD.encode(bytes)));
        }
        Value::Object(members) if !members.is_empty() => {
            for (i, (key, value)) in members.iter().enumerate() {
                out.push_str(if i == 0 { ",\"members\":[" } else { "," });
                out.push_str("{\"key\":");
                out.push_str(&go_quote(key));
                out.push_str(",\"value\":");
                write(out, value);
                out.push('}');
            }
            out.push(']');
        }
        Value::Array(items) if !items.is_empty() => {
            for (i, item) in items.iter().enumerate() {
                out.push_str(if i == 0 { ",\"items\":[" } else { "," });
                write(out, item);
            }
            out.push(']');
        }
        Value::Object(_)
        | Value::Array(_)
        | Value::String(_)
        | Value::Bytes(_)
        | Value::Integer(_)
        | Value::Float(_)
        | Value::Bool(_)
        | Value::Null
        | Value::Datetime(_) => {}
    }
    out.push('}');
}

fn read(tree: &Value) -> Result<Value, &'static str> {
    let fields = tree.members().ok_or("something other than an object")?;
    let text = text_of(fields, "text")?;
    let number = || Number::from(text);
    Ok(match text_of(fields, "kind")? {
        "object" => {
            let mut members = Members::new();
            for member in list_of(fields, "members")? {
                let member = member.members().ok_or("a member that is not an object")?;
                let value = read(get(member, "value").ok_or("a member without a value")?)?;
                members.push((text_of(member, "key")?.into(), value));
            }
            Value::Object(members)
        }
        "array" => {
            Value::Array(list_of(fields, "items")?.iter().map(read).collect::<Result<_, _>>()?)
        }
        "string" => match text_of(fields, "bytes")? {
            "" => Value::String(text.into()),
            bytes => Value::text(STANDARD.decode(bytes).map_err(|_| "bytes that are not base64")?),
        },
        "integer" => Value::Integer(number()),
        "float" => Value::Float(number()),
        "bool" if text == "true" => Value::Bool(true),
        "bool" if text == "false" => Value::Bool(false),
        "null" => Value::Null,
        "datetime" => Value::Datetime(text.into()),
        _ => return Err("an unknown kind"),
    })
}

fn text_of<'a>(fields: &'a Members, name: &str) -> Result<&'a str, &'static str> {
    match get(fields, name) {
        None => Ok(""),
        Some(Value::String(text)) => Ok(text),
        Some(_) => Err("a field that is not text"),
    }
}

fn list_of<'a>(fields: &'a Members, name: &str) -> Result<&'a [Value], &'static str> {
    match get(fields, name) {
        None => Ok(&[]),
        Some(Value::Array(items)) => Ok(items),
        Some(_) => Err("a field that is not a list"),
    }
}
