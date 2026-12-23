//! toml_edit reads the file and says where things are. The edits are cut into the text here,
//! because toml_edit writes comments, quotes and the order of tables in its own way.

use std::collections::{HashMap, HashSet};
use std::ops::Range;

use toml_edit::{Document, Item, Table};

use super::{
    Change, DocError, Format, Found, Members, Number, ParseError, Problem, Value, find, get,
    position, remove, set, utf8, with_line_breaks_of,
};

type Keys = Vec<String>;

/// The root or one [table]: the lines from its header to the next header.
struct Section {
    path: Keys,
    start: usize,
    header_end: usize,
    end: usize,
    /// Where the line of its last key ends.
    last_end: usize,
    indent: String,
    entries: usize,
    /// An array of tables is one leaf, so nothing in it is edited key by key.
    editable: bool,
    comment: String,
}

struct Entry {
    section: usize,
    line: Range<usize>,
    value: Range<usize>,
    inline: bool,
}

struct TomlFile {
    text: String,
    root: Value,
    /// The root comes first.
    sections: Vec<Section>,
    entries: HashMap<Keys, Entry>,
    /// The section whose lines hold the keys of an object: its own [table], or the one where dotted
    /// keys made it. An object only a deeper header made has none.
    owners: HashMap<Keys, usize>,
}

pub(super) fn parse(data: &[u8]) -> Result<Value, ParseError> {
    Ok(TomlFile::read(utf8(Format::Toml, data)?.into())?.root)
}

pub(super) fn edit(data: &[u8], changes: &[Change]) -> Result<Vec<u8>, DocError> {
    let mut file = TomlFile::read(utf8(Format::Toml, data)?.into())?;
    for change in changes {
        let failed = |problem| change.failed(problem);
        if change.writes(&file.root).map_err(failed)? {
            let text = file.apply(&change.path.0, change.value.as_ref()).map_err(failed)?;
            file = TomlFile::read(text).map_err(|error| failed(Problem::Result(error)))?;
        }
    }
    Ok(file.text.into_bytes())
}

/// A header or a key with its value, which toml_edit keeps in tables and Go reads in file order.
struct Expression<'a> {
    path: Keys,
    /// Where the header is, or the last part of the key.
    at: Range<usize>,
    holds: Holds<'a>,
}

enum Holds<'a> {
    Table,
    ArrayTable,
    Value(&'a toml_edit::Value),
}

fn expressions<'a>(table: &'a Table, path: &Keys, out: &mut Vec<Expression<'a>>) {
    for (name, item) in table {
        let mut path = path.clone();
        path.push(name.into());
        match item {
            Item::None => {}
            Item::Value(value) => {
                let at = table.key(name).and_then(toml_edit::Key::span).unwrap_or_default();
                out.push(Expression { path, at, holds: Holds::Value(value) });
            }
            Item::Table(table) => {
                expressions(table, &path, out);
                if !table.is_implicit() && !table.is_dotted() {
                    let at = table.span().unwrap_or_default();
                    out.push(Expression { path, at, holds: Holds::Table });
                }
            }
            Item::ArrayOfTables(tables) => {
                for table in tables {
                    expressions(table, &path, out);
                    let at = table.span().unwrap_or_default();
                    out.push(Expression { path: path.clone(), at, holds: Holds::ArrayTable });
                }
            }
        }
    }
}

impl TomlFile {
    fn read(text: String) -> Result<Self, ParseError> {
        // One byte order mark is gone by now, and toml_edit passes over a second one.
        if text.starts_with('\u{feff}') {
            let message = "a byte order mark is not at the start of the file";
            return Err(ParseError::at(Format::Toml, &text, 0, message));
        }
        let document = Document::parse(text.as_str()).map_err(|error| {
            let at = error.span().map_or(0, |span| span.start);
            ParseError::at(Format::Toml, &text, at, error.message())
        })?;
        let mut in_order = Vec::new();
        expressions(document.as_table(), &Keys::new(), &mut in_order);
        in_order.sort_by_key(|e| e.at.start);

        let mut file = Self {
            text: String::new(),
            root: Value::Object(Members::new()),
            sections: vec![Section {
                path: Keys::new(),
                start: 0,
                header_end: 0,
                end: 0,
                last_end: 0,
                indent: String::new(),
                entries: 0,
                editable: true,
                comment: String::new(),
            }],
            entries: HashMap::new(),
            owners: HashMap::from([(Keys::new(), 0)]),
        };
        // The objects that dotted keys made in the section being read.
        let mut dotted = HashSet::new();
        for Expression { path, at, holds } in in_order {
            match holds {
                Holds::Value(value) => file.key_value(&text, path, at, value, &mut dotted)?,
                Holds::Table => file.header(&text, path, at, false)?,
                Holds::ArrayTable => file.header(&text, path, at, true)?,
            }
            if !matches!(holds, Holds::Value(_)) {
                dotted.clear();
            }
        }
        let last = file.sections.len() - 1;
        file.sections[last].end = text.len();
        file.text = text;
        Ok(file)
    }

    fn header(
        &mut self,
        text: &str,
        path: Keys,
        at: Range<usize>,
        array: bool,
    ) -> Result<(), ParseError> {
        let (members, in_array) = open(&mut self.root, if array { parent(&path) } else { &path })
            .ok_or_else(|| through_leaf(text, at.start))?;
        if let (true, Some(key)) = (array, path.last()) {
            let i = position(members, key).unwrap_or_else(|| {
                members.push((key.clone(), Value::Array(Vec::new())));
                members.len() - 1
            });
            let Value::Array(items) = &mut members[i].1 else {
                return Err(through_leaf(text, at.start));
            };
            items.push(Value::Object(Members::new()));
        }
        let start = line_start(text, at.start);
        let end = line_end(text, at.end);
        let after = &text[at.end..end];
        let comment = after.find('#').map_or("", |i| after[i..].trim_end_matches(['\r', '\n']));
        let index = self.sections.len();
        self.sections[index - 1].end = start;
        let editable = !array && !in_array;
        if editable {
            self.owners.insert(path.clone(), index);
        }
        self.sections.push(Section {
            path,
            start,
            header_end: end,
            end,
            last_end: end,
            indent: String::new(),
            entries: 0,
            editable,
            comment: comment.into(),
        });
        Ok(())
    }

    fn key_value(
        &mut self,
        text: &str,
        path: Keys,
        at: Range<usize>,
        value: &toml_edit::Value,
        dotted: &mut HashSet<Keys>,
    ) -> Result<(), ParseError> {
        let index = self.sections.len() - 1;
        let section = &mut self.sections[index];
        for depth in section.path.len() + 1..path.len() {
            let object = &path[..depth];
            let (above, _) =
                open(&mut self.root, parent(object)).ok_or_else(|| through_leaf(text, at.start))?;
            // toml_edit lets a dotted key add to a table that a deeper header made. TOML does not.
            if object.last().is_some_and(|key| get(above, key).is_some())
                && !dotted.contains(object)
            {
                let message = "a dotted key adds to a table that a header made";
                return Err(ParseError::at(Format::Toml, text, at.start, message));
            }
            dotted.insert(object.into());
            if section.editable {
                self.owners.entry(object.into()).or_insert(index);
            }
        }
        let (members, _) =
            open(&mut self.root, parent(&path)).ok_or_else(|| through_leaf(text, at.start))?;
        if let Some(key) = path.last() {
            members.push((key.clone(), value_of(text, value)?));
        }

        let span = value.span().unwrap_or_default();
        let line = line_start(text, at.start)..line_end(text, span.end);
        section.last_end = line.end;
        if section.editable {
            let before = &text[line.start..at.start];
            let indent = before.len() - before.trim_start_matches([' ', '\t']).len();
            section.indent = before[..indent].into();
            section.entries += 1;
            let inline = value.is_inline_table();
            self.entries.insert(path, Entry { section: index, line, value: span, inline });
        }
        Ok(())
    }

    /// Makes a change that makes a difference, and gives the new text.
    fn apply(&self, path: &[String], value: Option<&Value>) -> Result<String, Problem> {
        if let Some(entry) = self.entries.get(path) {
            return match value {
                None => Ok(self.remove_entry(entry)),
                Some(value) => Ok(splice(&self.text, entry.value.clone(), &toml_text(value)?)),
            };
        }
        let found = find(&self.root, path);
        if matches!(found, Found::Blocked) {
            return Err(Problem::ThroughLeaf);
        }
        for depth in 1..path.len() {
            let (above, rest) = path.split_at(depth);
            if let Some(entry) = self.entries.get(above).filter(|entry| entry.inline) {
                return self.edit_inline(above, entry, rest, value);
            }
        }
        match (found, value) {
            (Found::Here(live), _) => {
                if let Some(section) = self.owner(path).filter(|section| section.path == path) {
                    return self.replace_table(section, path, value.ok_or(Problem::NotLeaf)?);
                }
                match live {
                    Value::Array(_) => self.replace_array_tables(path, value),
                    Value::Object(_)
                    | Value::String(_)
                    | Value::Bytes(_)
                    | Value::Integer(_)
                    | Value::Float(_)
                    | Value::Bool(_)
                    | Value::Null
                    | Value::Datetime(_) => Err(Problem::TomlNoPlace),
                }
            }
            (Found::Absent | Found::Blocked, None) => Ok(self.text.clone()),
            (Found::Absent | Found::Blocked, Some(value)) => {
                self.insert(path, value, "", &self.text)
            }
        }
    }

    fn owner(&self, path: &[String]) -> Option<&Section> {
        self.owners.get(path).map(|index| &self.sections[*index])
    }

    /// Puts a leaf where an empty [table] stands. A comment on the header moves to its own line
    /// above the new key.
    fn replace_table(
        &self,
        section: &Section,
        path: &[String],
        value: &Value,
    ) -> Result<String, Problem> {
        let rest = Self::read(splice(&self.text, section.start..section.header_end, ""))
            .map_err(Problem::Result)?;
        rest.insert(path, value, &section.comment, &self.text)
    }

    /// Removes an array of [[tables]] with every table under it, and writes a new value as one
    /// line.
    fn replace_array_tables(
        &self,
        path: &[String],
        value: Option<&Value>,
    ) -> Result<String, Problem> {
        let mut text = String::new();
        let mut kept = 0;
        for (i, section) in self.sections.iter().enumerate() {
            if !section.path.starts_with(path) {
                continue;
            }
            let more = self.sections.get(i + 1).is_some_and(|next| next.path.starts_with(path));
            text.push_str(&self.text[kept..section.start]);
            kept = if more {
                section.end
            } else {
                first_comment(&self.text, section.last_end..section.end)
            };
        }
        text.push_str(&self.text[kept..]);
        match value {
            None => Ok(text),
            Some(value) => {
                Self::read(text).map_err(Problem::Result)?.insert(path, value, "", &self.text)
            }
        }
    }

    /// Writes an inline table again with the change made in it. One that the change leaves empty
    /// goes with its line.
    fn edit_inline(
        &self,
        path: &[String],
        entry: &Entry,
        rest: &[String],
        value: Option<&Value>,
    ) -> Result<String, Problem> {
        let Found::Here(table) = find(&self.root, path) else {
            return Err(Problem::TomlNoPlace);
        };
        let mut table = table.clone();
        match value {
            Some(value) => set(&mut table, rest, value.clone())?,
            None => {
                remove(&mut table, rest);
                if table.members().is_some_and(Members::is_empty) {
                    return Ok(self.remove_entry(entry));
                }
            }
        }
        Ok(splice(&self.text, entry.value.clone(), &toml_text(&table)?))
    }

    /// Takes out the lines of an entry. A [table] that is left without keys and comments goes too,
    /// unless its header line has a comment. Comments above the next header belong to that header.
    fn remove_entry(&self, entry: &Entry) -> String {
        let section = &self.sections[entry.section];
        let out = splice(&self.text, entry.line.clone(), "");
        if entry.section == 0 || section.entries > 1 || !section.comment.is_empty() {
            return out;
        }
        let end = if section.end < self.text.len() {
            comments_above(&self.text, section.end).max(entry.line.end)
        } else {
            section.end
        };
        let above = &self.text[section.header_end..entry.line.start];
        let below = &self.text[entry.line.end..end];
        if !above.trim().is_empty() || !below.trim().is_empty() {
            return out;
        }
        splice(&out, section.start..end - entry.line.len(), "")
    }

    /// Adds a leaf the file does not hold after the last key of the section that holds its
    /// object's keys, or in a new [table] at the end. New lines end as those of `endings` do, since
    /// a line that was cut out may have been the only one.
    fn insert(
        &self,
        path: &[String],
        value: &Value,
        comment: &str,
        endings: &str,
    ) -> Result<String, Problem> {
        let text = toml_text(value)?;
        let comment = if comment.is_empty() { String::new() } else { format!("{comment}\n") };
        let above = parent(path);
        if let Some(section) = self.owner(above)
            && matches!(find(&self.root, above), Found::Here(_))
        {
            let indent = &section.indent;
            let comment = if comment.is_empty() { comment } else { format!("{indent}{comment}") };
            let key = key_text(&path[section.path.len()..]);
            return Ok(self.insert_line(
                section,
                format!("{comment}{indent}{key} = {text}\n"),
                endings,
            ));
        }
        let gap =
            if self.text.is_empty() || self.text.ends_with("\n\n") || self.text.ends_with("\n\r\n")
            {
                ""
            } else if self.text.ends_with('\n') {
                "\n"
            } else {
                "\n\n"
            };
        let key = key_text(&path[above.len()..]);
        let table = format!("{gap}[{}]\n{comment}{key} = {text}\n", key_text(above));
        Ok(format!("{}{}", self.text, with_line_breaks_of(endings, table)))
    }

    fn insert_line(&self, section: &Section, mut line: String, endings: &str) -> String {
        let mut at = section.last_end;
        if section.path.is_empty() && section.entries == 0 {
            match self.sections.get(1) {
                Some(next) => {
                    at = comments_above(&self.text, next.start);
                    line.push('\n');
                }
                None => at = self.text.len(),
            }
        }
        if at > 0 && !self.text[..at].ends_with('\n') {
            line.insert(0, '\n');
        }
        splice(&self.text, at..at, &with_line_breaks_of(endings, line))
    }
}

fn parent(path: &[String]) -> &[String] {
    path.split_last().map_or(path, |(_, above)| above)
}

/// Finds or makes the object a header names, and says whether it is in an array of tables, whose
/// last element a header names.
fn open<'a>(root: &'a mut Value, path: &[String]) -> Option<(&'a mut Members, bool)> {
    let mut members = root.members_mut()?;
    let mut in_array = false;
    for key in path {
        let i = position(members, key).unwrap_or_else(|| {
            members.push((key.clone(), Value::Object(Members::new())));
            members.len() - 1
        });
        let mut child = &mut members[i].1;
        if let Value::Array(items) = child {
            in_array = true;
            child = items.last_mut()?;
        }
        members = child.members_mut()?;
    }
    Some((members, in_array))
}

fn through_leaf(text: &str, at: usize) -> ParseError {
    ParseError::at(Format::Toml, text, at, Problem::ThroughLeaf.to_string())
}

fn value_of(text: &str, value: &toml_edit::Value) -> Result<Value, ParseError> {
    let span = value.span().unwrap_or_default();
    let written = || text[span.clone()].to_string();
    let number = || Number { text: written(), offset: span.start };
    Ok(match value {
        toml_edit::Value::String(string) => Value::String(string.value().clone()),
        toml_edit::Value::Integer(_) => Value::Integer(number()),
        toml_edit::Value::Float(_) => Value::Float(number()),
        toml_edit::Value::Boolean(yes) => Value::Bool(*yes.value()),
        toml_edit::Value::Datetime(date) => {
            if date.value().time.and_then(|time| time.second).is_some_and(|second| second > 59) {
                let message = "seconds cannot be greater than 59";
                return Err(ParseError::at(Format::Toml, text, span.start, message));
            }
            Value::Datetime(written())
        }
        toml_edit::Value::Array(items) => {
            Value::Array(items.iter().map(|item| value_of(text, item)).collect::<Result<_, _>>()?)
        }
        toml_edit::Value::InlineTable(table) => Value::Object(
            table
                .iter()
                .map(|(key, value)| {
                    on_one_line(text, table.key(key), value)?;
                    Ok((key.into(), value_of(text, value)?))
                })
                .collect::<Result<_, _>>()?,
        ),
    })
}

/// toml_edit lets a line break or a comment stand around the = in an inline table. TOML does not.
fn on_one_line(
    text: &str,
    key: Option<&toml_edit::Key>,
    value: &toml_edit::Value,
) -> Result<(), ParseError> {
    let (Some(key), Some(value)) = (key.and_then(toml_edit::Key::span), value.span()) else {
        return Ok(());
    };
    match text.get(key.end..value.start) {
        Some(between) if between.contains('\n') => {
            let message = "a key, its = and its value are not on one line";
            Err(ParseError::at(Format::Toml, text, key.end, message))
        }
        Some(_) | None => Ok(()),
    }
}

/// Moves an offset at the start of a line up over the comment lines directly above it, which
/// belong to what follows.
fn comments_above(text: &str, mut at: usize) -> usize {
    while at > 0 {
        let start = line_start(text, at - 1);
        if !text[start..at].trim().starts_with('#') {
            return at;
        }
        at = start;
    }
    at
}

/// The start of the first line that is not blank, or the end. The lines from there on are comments
/// that stay when what is before them goes.
fn first_comment(text: &str, lines: Range<usize>) -> usize {
    let mut at = lines.start;
    while at < lines.end {
        let end = line_end(text, at);
        if !text[at..end].trim().is_empty() {
            return at;
        }
        at = end;
    }
    lines.end
}

fn line_start(text: &str, offset: usize) -> usize {
    text[..offset].rfind('\n').map_or(0, |i| i + 1)
}

/// The offset after the line break of the line that holds `offset`.
fn line_end(text: &str, offset: usize) -> usize {
    text[offset..].find('\n').map_or(text.len(), |i| offset + i + 1)
}

fn splice(text: &str, range: Range<usize>, new: &str) -> String {
    [&text[..range.start], new, &text[range.end..]].concat()
}

fn toml_text(value: &Value) -> Result<String, Problem> {
    Ok(match value {
        Value::String(text) => quote(text),
        Value::Integer(number) | Value::Float(number) => number.text.clone(),
        Value::Bool(yes) => yes.to_string(),
        Value::Datetime(text) => text.clone(),
        Value::Null => return Err(Problem::TomlNull),
        Value::Bytes(_) => return Err(Problem::NotUtf8),
        Value::Array(items) => {
            let items: Vec<_> = items.iter().map(toml_text).collect::<Result<_, _>>()?;
            format!("[{}]", items.join(", "))
        }
        Value::Object(members) if members.is_empty() => "{}".into(),
        Value::Object(members) => {
            let pair = |(key, value): &(String, Value)| {
                Ok(format!("{} = {}", key_text(std::slice::from_ref(key)), toml_text(value)?))
            };
            let members: Vec<_> = members.iter().map(pair).collect::<Result<_, _>>()?;
            format!("{{ {} }}", members.join(", "))
        }
    })
}

fn key_text(path: &[String]) -> String {
    let bare = |key: &str| {
        !key.is_empty() && key.chars().all(|c| c.is_ascii_alphanumeric() || c == '-' || c == '_')
    };
    let keys = path.iter().map(|key| if bare(key) { key.clone() } else { quote(key) });
    keys.collect::<Vec<_>>().join(".")
}

fn quote(text: &str) -> String {
    let mut out = String::from('"');
    for c in text.chars() {
        match c {
            '"' | '\\' => out.extend(['\\', c]),
            '\n' => out.push_str("\\n"),
            '\t' => out.push_str("\\t"),
            '\r' => out.push_str("\\r"),
            '\0'..='\u{1f}' | '\u{7f}' => out.push_str(&format!("\\u{:04X}", u32::from(c))),
            _ => out.push(c),
        }
    }
    out.push('"');
    out
}
