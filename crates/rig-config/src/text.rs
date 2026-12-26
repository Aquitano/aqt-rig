//! Names, paths and quoted text as problems and output spell them.

use std::fmt::Write;
use std::path::Path;
use std::{fs, io};

use icu_casemap::CaseMapper;
use icu_properties::CodePointMapData;
use icu_properties::props::{GeneralCategory, GeneralCategoryGroup};

/// Gives "; did you mean <known>?" for the known name closest to `name`, when at most a quarter of
/// its letters differ, or one letter of a short name. Else it gives nothing.
pub fn suggest<'a>(name: &str, known: impl IntoIterator<Item = &'a str>) -> String {
    let limit = (name.chars().count() / 4).max(1);
    known
        .into_iter()
        .filter(|candidate| !candidate.is_empty())
        .map(|candidate| (distance(name, candidate), candidate))
        .filter(|(distance, _)| (1..=limit).contains(distance))
        .min()
        .map_or_else(String::new, |(_, best)| format!("; did you mean {best}?"))
}

/// Counts the insertions, deletions, substitutions and swaps of two neighbours between two names.
fn distance(a: &str, b: &str) -> usize {
    let (a, b): (Vec<char>, Vec<char>) = (a.chars().collect(), b.chars().collect());
    let mut two_up: Vec<usize> = Vec::new();
    let mut up: Vec<usize> = (0..=b.len()).collect();
    for (i, x) in a.iter().enumerate() {
        let mut row = vec![i + 1];
        for (j, y) in b.iter().enumerate() {
            let mut best = (up[j + 1] + 1).min(row[j] + 1).min(up[j] + usize::from(x != y));
            if i > 0 && j > 0 && *x == b[j - 1] && a[i - 1] == *y {
                best = best.min(two_up[j - 1] + 1);
            }
            row.push(best);
        }
        two_up = std::mem::replace(&mut up, row);
    }
    up.last().copied().unwrap_or_default()
}

/// A slash path without `.`, doubled slashes and the names a `..` takes back.
pub fn clean(path: &str) -> String {
    let root = if path.starts_with('/') { "/" } else { "" };
    let mut names: Vec<&str> = Vec::new();
    for name in path.split('/') {
        match name {
            "" | "." => {}
            ".." if names.last().is_some_and(|last| *last != "..") => {
                names.pop();
            }
            ".." if !root.is_empty() => {}
            _ => names.push(name),
        }
    }
    let path = format!("{root}{}", names.join("/"));
    if path.is_empty() { ".".into() } else { path }
}

/// Whether a slash path is `folder` or inside it.
pub fn is_or_is_in(path: &str, folder: &str) -> bool {
    path == folder || inside(path, folder)
}

pub fn inside(path: &str, folder: &str) -> bool {
    path.strip_prefix(folder).is_some_and(|rest| rest.starts_with('/'))
}

/// Folds each letter as a file system that ignores case does, so the Greek sigmas are one letter.
pub fn fold_case(text: &str) -> String {
    let fold = CaseMapper::new();
    text.chars().map(|c| fold.simple_fold(c)).collect()
}

/// Whether a terminal shows the character as written.
fn printable(c: char) -> bool {
    const SHOWN: [GeneralCategoryGroup; 5] = [
        GeneralCategoryGroup::Letter,
        GeneralCategoryGroup::Mark,
        GeneralCategoryGroup::Number,
        GeneralCategoryGroup::Punctuation,
        GeneralCategoryGroup::Symbol,
    ];
    let category = CodePointMapData::<GeneralCategory>::new().get(c);
    c == ' ' || SHOWN.iter().any(|group| group.contains(category))
}

/// Quotes text on one line, with what a terminal would not show as escapes.
pub fn quote(text: &str) -> String {
    let mut out = String::from("\"");
    for c in text.chars() {
        let escaped = match c {
            '"' => "\\\"",
            '\\' => "\\\\",
            '\x07' => "\\a",
            '\x08' => "\\b",
            '\x0c' => "\\f",
            '\n' => "\\n",
            '\r' => "\\r",
            '\t' => "\\t",
            '\x0b' => "\\v",
            _ => {
                // Writing to a string cannot fail.
                let _ = match u32::from(c) {
                    _ if printable(c) => out.write_char(c),
                    code @ ..0x80 => write!(out, "\\x{code:02x}"),
                    code @ ..0x1_0000 => write!(out, "\\u{code:04x}"),
                    code => write!(out, "\\U{code:08x}"),
                };
                continue;
            }
        };
        out.push_str(escaped);
    }
    out.push('"');
    out
}

/// A path as a command to copy shows it. One that `shell_word` cannot write is a placeholder.
pub fn shell_path(path: &str) -> String {
    shell_word(path).unwrap_or_else(|| "<path>".into())
}

/// A path as one word of PowerShell on Windows and of POSIX sh elsewhere, or `None` when it has a
/// character that a person cannot see or copy.
pub fn shell_word(path: &str) -> Option<String> {
    if !path.chars().all(printable) || path.contains(char::REPLACEMENT_CHARACTER) {
        return None;
    }
    let safe = if cfg!(windows) { "-_./:\\" } else { "-_./:" };
    if !path.is_empty() && path.chars().all(|c| c.is_ascii_alphanumeric() || safe.contains(c)) {
        return Some(path.into());
    }
    if !cfg!(windows) {
        return Some(format!("'{}'", path.replace('\'', r"'\''")));
    }
    // PowerShell ends a single-quoted text at any of these, and reads two in a row as one.
    let doubled = |c: char| match c {
        '\'' | '\u{2018}'..='\u{201b}' => [Some(c), Some(c)],
        _ => [Some(c), None],
    };
    Some(format!("'{}'", path.chars().flat_map(doubled).flatten().collect::<String>()))
}

/// JSON as the Go release writes it, which escapes what HTML and JavaScript read.
pub fn escape_html(json: &str) -> String {
    json.replace('<', "\\u003c")
        .replace('>', "\\u003e")
        .replace('&', "\\u0026")
        .replace('\u{2028}', "\\u2028")
        .replace('\u{2029}', "\\u2029")
}

/// Reads a file. Windows says of a folder that access is denied, which sends people to its permissions.
pub fn read_file(path: &Path) -> io::Result<Vec<u8>> {
    fs::read(path).map_err(
        |error| {
            if path.is_dir() { io::ErrorKind::IsADirectory.into() } else { error }
        },
    )
}

/// What the operating system says, without the number of the error.
pub fn reason(error: &std::io::Error) -> String {
    let text = error.to_string();
    let text = text.split(" (os error").next().unwrap_or(&text);
    let mut letters = text.chars();
    match letters.next() {
        Some(first) if cfg!(unix) => first.to_lowercase().chain(letters).collect(),
        Some(_) | None => text.into(),
    }
}

#[derive(Clone, Copy, Debug, PartialEq, Eq, thiserror::Error)]
#[error("syntax error in pattern")]
pub struct BadPattern;

/// A glob pattern of skill names: `*` and `?` stop at a slash, `[a-z]` and `[^a-z]` are one
/// character, and a backslash takes the next one as written.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Pattern {
    text: String,
    parts: Vec<Part>,
}

#[derive(Clone, Debug, PartialEq, Eq)]
enum Part {
    Many,
    One,
    Class { negated: bool, ranges: Vec<(char, char)> },
    Char(char),
}

impl Pattern {
    pub fn new(text: &str) -> Result<Self, BadPattern> {
        let mut parts = Vec::new();
        let mut chars = text.chars().peekable();
        while let Some(c) = chars.next() {
            parts.push(match c {
                '*' => Part::Many,
                '?' => Part::One,
                '\\' => Part::Char(chars.next().ok_or(BadPattern)?),
                '[' => {
                    let negated = chars.next_if_eq(&'^').is_some();
                    let mut ranges = Vec::new();
                    while ranges.is_empty() || chars.next_if_eq(&']').is_none() {
                        let low = class_char(&mut chars)?;
                        let high = match chars.next_if_eq(&'-') {
                            Some(_) => class_char(&mut chars)?,
                            None => low,
                        };
                        ranges.push((low, high));
                    }
                    Part::Class { negated, ranges }
                }
                _ => Part::Char(c),
            });
        }
        Ok(Self { text: text.into(), parts })
    }

    pub fn as_str(&self) -> &str {
        &self.text
    }

    /// Whether it is written as a pattern, and not as the name of one skill.
    pub fn is_glob(&self) -> bool {
        self.text.contains(['*', '?', '['])
    }

    pub fn matches(&self, name: &str) -> bool {
        // Holds which ends of the parts read so far the name can have reached.
        let mut reached = vec![false; self.parts.len() + 1];
        reached[0] = true;
        self.skip_many(&mut reached);
        for c in name.chars() {
            let mut next = vec![false; reached.len()];
            for (at, part) in self.parts.iter().enumerate().filter(|(at, _)| reached[*at]) {
                match part {
                    Part::Many => next[at] |= c != '/',
                    Part::One => next[at + 1] |= c != '/',
                    Part::Char(expected) => next[at + 1] |= c == *expected,
                    Part::Class { negated, ranges } => {
                        let holds = ranges.iter().any(|(low, high)| (*low..=*high).contains(&c));
                        next[at + 1] |= holds != *negated;
                    }
                }
            }
            self.skip_many(&mut next);
            reached = next;
        }
        reached.last().copied().unwrap_or_default()
    }

    /// A `*` may stand for nothing.
    fn skip_many(&self, reached: &mut [bool]) {
        for (at, part) in self.parts.iter().enumerate() {
            reached[at + 1] |= reached[at] && *part == Part::Many;
        }
    }
}

fn class_char(chars: &mut std::iter::Peekable<std::str::Chars<'_>>) -> Result<char, BadPattern> {
    let c = match chars.next() {
        None | Some('-' | ']') => return Err(BadPattern),
        Some('\\') => chars.next().ok_or(BadPattern)?,
        Some(c) => c,
    };
    if chars.peek().is_none() { Err(BadPattern) } else { Ok(c) }
}
