use serde_json::value::RawValue;

use super::typed::go_quote;
use super::{DocError, Format, Leaf, Path, Problem, Value, in_format, integer, leaves};

/// The lines under each header, in the order the leaves first name one.
struct Sections(Vec<(String, Vec<String>)>);

impl Sections {
    fn add(&mut self, header: String, line: String) {
        match self.0.iter_mut().find(|(name, _)| *name == header) {
            Some((_, lines)) => lines.push(line),
            None => self.0.push((header, vec![line])),
        }
    }

    /// Joins the sections, with `gap` before each header that follows a line.
    fn join(self, gap: &str) -> String {
        let mut out = String::new();
        for (header, lines) in self.0 {
            if !header.is_empty() {
                if !out.is_empty() {
                    out.push_str(gap);
                }
                out.push_str(&header);
                out.push('\n');
            }
            for line in lines {
                out.push_str(&line);
                out.push('\n');
            }
        }
        out
    }
}

fn failed(path: &Path) -> impl Fn(Problem) -> DocError {
    move |problem| DocError::Leaf { path: path.clone(), problem }
}

/// Writes the leaves of an object as a whole file in the shape of .npmrc: the keys at the top
/// first, then each section after a blank line, quoted as npm's ini package reads them back.
pub fn write_ini(leaves: &[Leaf]) -> Result<String, DocError> {
    let mut sections = Sections(vec![(String::new(), Vec::new())]);
    for leaf in leaves {
        let failed = failed(&leaf.path);
        let (header, key) = ini_names(&leaf.path).map_err(&failed)?;
        let Some(Value::String(value)) = in_format(Format::Ini, leaf.value.clone()) else {
            return Err(failed(Problem::IniValue));
        };
        let value = if ini_plain(&value) { value } else { go_quote(&value) };
        sections.add(header, format!("{key}={value}"));
    }
    Ok(sections.join("\n"))
}

/// Writes the leaves of an object as a whole git config file, a variable once for each item of a
/// list, and values quoted as git reads them back.
pub fn write_gitconfig(leaves: &[Leaf]) -> Result<String, DocError> {
    let mut sections = Sections(Vec::new());
    for leaf in leaves {
        let failed = failed(&leaf.path);
        let (header, name) = git_names(&leaf.path).map_err(&failed)?;
        let values = match in_format(Format::Gitconfig, leaf.value.clone()) {
            None => continue,
            Some(Value::Array(items)) => items,
            Some(value) => vec![value],
        };
        for value in values {
            let Value::String(value) = value else {
                return Err(failed(Problem::GitValue));
            };
            if value.contains('\0') {
                return Err(failed(Problem::GitNul));
            }
            sections.add(header.clone(), format!("\t{name}{}", git_value(&value)));
        }
    }
    Ok(sections.join(""))
}

/// Says, with the path, what `desired` holds that the format cannot.
pub fn check(format: Format, desired: &Value) -> Result<(), DocError> {
    if desired.members().is_none() {
        return Err(DocError::NotObject);
    }
    for leaf in leaves(desired) {
        check_leaf(format, &leaf).map_err(failed(&leaf.path))?;
    }
    Ok(())
}

fn check_leaf(format: Format, leaf: &Leaf) -> Result<(), Problem> {
    let value = &leaf.value;
    match format {
        Format::Json => Ok(()),
        Format::Toml if holds(value, &|v| matches!(v, Value::Null)) => Err(Problem::TomlNull),
        Format::Toml if holds(value, &beyond_64_bits) => Err(Problem::TomlInteger),
        Format::Toml => Ok(()),
        Format::Ini if leaf.path.0.len() > 2 => Err(Problem::IniDepth),
        Format::Ini if matches!(value, Value::Array(_)) => Err(Problem::IniList),
        Format::Ini if !holds_text(value) => Err(Problem::IniValue),
        Format::Ini => ini_names(&leaf.path).map(drop),
        Format::Gitconfig => {
            git_names(&leaf.path)?;
            let items = match value {
                Value::Array(items) => items.as_slice(),
                Value::Object(_)
                | Value::String(_)
                | Value::Bytes(_)
                | Value::Integer(_)
                | Value::Float(_)
                | Value::Bool(_)
                | Value::Null
                | Value::Datetime(_) => std::slice::from_ref(value),
            };
            if items.iter().all(holds_text) { Ok(()) } else { Err(Problem::GitValue) }
        }
    }
}

fn holds_text(value: &Value) -> bool {
    match value {
        Value::String(_)
        | Value::Integer(_)
        | Value::Float(_)
        | Value::Bool(_)
        | Value::Datetime(_) => true,
        Value::Object(_) | Value::Array(_) | Value::Bytes(_) | Value::Null => false,
    }
}

/// Says whether `is` holds for a value or for one anywhere inside it.
fn holds(value: &Value, is: &impl Fn(&Value) -> bool) -> bool {
    is(value)
        || match value {
            Value::Object(members) => members.iter().any(|(_, value)| holds(value, is)),
            Value::Array(items) => items.iter().any(|item| holds(item, is)),
            Value::String(_)
            | Value::Bytes(_)
            | Value::Integer(_)
            | Value::Float(_)
            | Value::Bool(_)
            | Value::Null
            | Value::Datetime(_) => false,
        }
}

fn beyond_64_bits(value: &Value) -> bool {
    matches!(value, Value::Integer(n) if integer(&n.text).is_none_or(|n| i64::try_from(n).is_err()))
}

/// The header and the key of a leaf as npm reads them back.
fn ini_names(path: &Path) -> Result<(String, String), Problem> {
    match path.0.as_slice() {
        [key] => Ok((String::new(), ini_key(key)?)),
        [section, key] => Ok((format!("[{}]", ini_section(section)?), ini_key(key)?)),
        [] | [_, _, _, ..] => Err(Problem::IniDepth),
    }
}

/// npm ends a key at the first =, reads a key that ends in [] as a list, and drops a key or a
/// section named __proto__, so such keys cannot be written. A line that starts with [ could be read
/// as a section, so such a key is quoted.
fn ini_key(key: &str) -> Result<String, Problem> {
    let list = key.len() > 2 && key.ends_with("[]");
    if key.is_empty() || key == "__proto__" || key.contains(['=', '\r', '\n']) || list {
        return Err(Problem::IniKey);
    }
    Ok(if ini_plain(key) && !key.starts_with('[') { key.into() } else { go_quote(key) })
}

/// npm reads a dot in a section's name as a section inside a section, which is not written here.
fn ini_section(name: &str) -> Result<String, Problem> {
    if name.is_empty() || name == "__proto__" || name.contains([']', '.', '\r', '\n']) {
        return Err(Problem::IniKey);
    }
    Ok(if ini_plain(name) { name.into() } else { go_quote(name) })
}

/// Says whether npm reads the text back as it is. JavaScript ends a line at U+2028 and U+2029 and
/// trims U+FEFF.
fn ini_plain(text: &str) -> bool {
    if text.contains(['\r', '\n', '\u{2028}', '\u{2029}', '\u{feff}']) || text.trim() != text {
        return false;
    }
    if text.starts_with('\'') && text.ends_with('\'') {
        return false;
    }
    if text.starts_with('"') && text.ends_with('"') {
        // npm keeps quoted text that is not JSON as it is.
        return serde_json::from_str::<&RawValue>(text).is_err();
    }
    // A backslash stays unless it escapes one of these.
    let mut escaped = false;
    for c in text.chars() {
        match c {
            ';' | '#' => return false,
            '\\' if escaped => return false,
            '\\' => escaped = true,
            _ => escaped = false,
        }
    }
    true
}

/// The header and the variable of a leaf. Git takes a section of letters, digits and -, a variable
/// of those that starts with a letter, and a subsection without a line break or NUL.
fn git_names(path: &Path) -> Result<(String, &str), Problem> {
    let (section, subsection, name) = match path.0.as_slice() {
        [section, name] => (section, None, name),
        [section, subsection, name] => (section, Some(subsection), name),
        [] | [_] | [_, _, _, _, ..] => return Err(Problem::GitPath),
    };
    let plain = |name: &str| name.chars().all(|c| c.is_ascii_alphanumeric() || c == '-');
    let starts_with_letter = name.starts_with(|c: char| c.is_ascii_alphabetic());
    if section.is_empty() || !plain(section) || !starts_with_letter || !plain(name) {
        return Err(Problem::GitName);
    }
    let header = match subsection {
        None => format!("[{section}]"),
        Some(sub) if sub.is_empty() || sub.contains(['\n', '\0']) => return Err(Problem::GitName),
        Some(sub) => {
            format!("[{section} \"{}\"]", sub.replace('\\', "\\\\").replace('"', "\\\""))
        }
    };
    Ok((header, name))
}

fn git_value(value: &str) -> String {
    if value.is_empty() {
        return " =".into();
    }
    let mut escaped = String::new();
    for c in value.chars() {
        match c {
            '\\' => escaped.push_str("\\\\"),
            '"' => escaped.push_str("\\\""),
            '\n' => escaped.push_str("\\n"),
            '\t' => escaped.push_str("\\t"),
            '\u{8}' => escaped.push_str("\\b"),
            _ => escaped.push(c),
        }
    }
    let space = [' ', '\t', '\n', '\r'];
    if value.contains([';', '#', '\r']) || value.starts_with(space) || value.ends_with(space) {
        format!(" = \"{escaped}\"")
    } else {
        format!(" = {escaped}")
    }
}
