//! Reads YAML into the events of its documents. What Go's YAML library accepts has the same values here.

use std::borrow::Cow;
use std::char::decode_utf16;

use granit_parser::{
    Event as Parsed, Marker, Parser, ScalarStyle as Written, Span, StructureStyle, options,
};

/// As deep as Go's readers go.
const DEEPEST: usize = 10_000;

/// Text that is no YAML.
#[derive(Clone, Debug, PartialEq, Eq, thiserror::Error)]
#[error("line {line}: {message}")]
pub struct SyntaxError {
    pub line: u32,
    pub message: String,
}

#[derive(Clone, Debug)]
pub struct Document {
    pub line: u32,
    pub events: Vec<Event>,
}

/// One value, or the start or the end of one that holds others. The events of a document are the ones
/// of a single value, with every start closed by its end.
#[derive(Clone, Debug)]
pub struct Event {
    /// From 1. The tag and the anchor of a value belong to it.
    pub line: u32,
    /// From 0. A value that is left out stands at the colon before it.
    pub column: usize,
    /// The column after the value.
    pub end: usize,
    pub anchor: Option<String>,
    /// The whole name, such as `tag:yaml.org,2002:str` for `!!str`.
    pub tag: Option<String>,
    pub data: EventData,
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub enum EventData {
    Alias(String),
    Scalar { text: String, style: ScalarStyle },
    ListStart { flow: bool },
    ListEnd,
    MappingStart { flow: bool },
    MappingEnd,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum ScalarStyle {
    Plain,
    SingleQuoted,
    DoubleQuoted,
    Literal,
    Folded,
}

/// Every document of a file. One that does not parse is the last.
pub fn documents(data: &[u8]) -> Vec<Result<Document, SyntaxError>> {
    let mut documents = Vec::new();
    if let Err(error) = text_of(data).and_then(|text| read(&text, &mut documents)) {
        documents.push(Err(error));
    }
    documents
}

fn read(text: &str, documents: &mut Vec<Result<Document, SyntaxError>>) -> Result<(), SyntaxError> {
    let options = options! {
        emit_anchor_events: true,
        emit_unresolved_aliases: true,
        bom_inside_document_as_content: true,
        block_scalar_eof_without_line_feed: true,
        flow_nesting_limit: DEEPEST,
        block_nesting_limit: DEEPEST,
    };
    let (mut line, mut events) = (1, Vec::<Event>::new());
    for parsed in Parser::new_from_str_with_options(text, options) {
        let (parsed, span) = parsed.map_err(|error| SyntaxError {
            line: line_of(error.marker()),
            message: error.kind().to_string(),
        })?;
        let refused = |message: &str| {
            Err(SyntaxError { line: line_of(&span.start), message: message.into() })
        };
        let from = span.tag_start().unwrap_or(span.start);
        let mut place = (line_of(&from), from.col());
        let (tag, data) = match parsed {
            Parsed::StreamStart { .. } | Parsed::StreamEnd { .. } => continue,
            Parsed::DocumentStart { version, .. } => {
                if version.is_some_and(|version| (version.major, version.minor) != (1, 1)) {
                    let above = text.lines().zip(1..).take(span.start.line());
                    let directive = above.filter(|(line, _)| line.starts_with("%YAML")).last();
                    let line = directive.map_or(line_of(&span.start), |(_, line)| line);
                    return Err(SyntaxError {
                        line,
                        message: "found incompatible YAML document".into(),
                    });
                }
                line = line_of(&span.start);
                continue;
            }
            Parsed::DocumentEnd { .. } => {
                documents.push(Ok(Document { line, events: std::mem::take(&mut events) }));
                continue;
            }
            Parsed::Anchor { name, .. } => {
                if let Some(event) = events.last_mut() {
                    event.anchor = Some(name.into_owned());
                    (event.line, event.column) = place.min((event.line, event.column));
                }
                continue;
            }
            Parsed::Alias { .. } => {
                let name = span.slice(text).and_then(|alias| alias.strip_prefix('*'));
                (None, EventData::Alias(name.unwrap_or_default().into()))
            }
            Parsed::UnresolvedAlias { name, .. } => {
                return refused(&format!("unknown anchor '{name}' referenced"));
            }
            Parsed::Scalar { value, style, tag, .. } => {
                let omitted = style.is_omitted();
                let (style, header) = match style {
                    Written::Plain { .. } => (ScalarStyle::Plain, None),
                    Written::SingleQuoted { .. } => (ScalarStyle::SingleQuoted, None),
                    Written::DoubleQuoted { .. } => (ScalarStyle::DoubleQuoted, None),
                    Written::Literal { syntax, .. } => (ScalarStyle::Literal, syntax),
                    Written::Folded { syntax, .. } => (ScalarStyle::Folded, syntax),
                    _ => return refused("unknown kind of text"),
                };
                if let Some(header) = header.filter(|_| tag.is_none()) {
                    place = header_place(text, &span, header.header_bytes_before_span as usize);
                }
                let text = if omitted { String::new() } else { value.into_owned() };
                (tag, EventData::Scalar { text, style })
            }
            Parsed::SequenceStart { style, tag, .. } => {
                (tag, EventData::ListStart { flow: style == StructureStyle::Flow })
            }
            Parsed::MappingStart { style, tag, .. } => {
                (tag, EventData::MappingStart { flow: style == StructureStyle::Flow })
            }
            Parsed::SequenceEnd { .. } => (None, EventData::ListEnd),
            Parsed::MappingEnd { .. } => (None, EventData::MappingEnd),
            _ => return refused("unknown kind of value"),
        };
        events.push(Event {
            line: place.0,
            column: place.1,
            end: span.end.col(),
            anchor: None,
            tag: tag.map(|tag| [tag.handle(), tag.suffix()].concat()),
            data,
        });
    }
    Ok(())
}

fn line_of(place: &Marker) -> u32 {
    u32::try_from(place.line()).unwrap_or(u32::MAX)
}

/// How many lines end in `text`. A carriage return ends one also without a line feed.
fn line_ends(text: &str) -> u32 {
    let ends = text.replace("\r\n", "\n").matches(['\r', '\n']).count();
    u32::try_from(ends).unwrap_or(u32::MAX)
}

/// Where the `|` or `>` of a block text is, whose span starts at its first line.
fn header_place(text: &str, span: &Span, bytes_before: usize) -> (u32, usize) {
    let start = span.start.byte_offset().unwrap_or_default();
    let to_start = text.get(..start).unwrap_or_default();
    let (before, between) =
        to_start.split_at_checked(start.saturating_sub(bytes_before)).unwrap_or_default();
    let column = before.rsplit(['\r', '\n']).next().unwrap_or_default().chars().count();
    (line_of(&span.start).saturating_sub(line_ends(between)), column)
}

/// The text of a file in UTF-8, or in UTF-16 as Windows writes it, without its byte order mark.
fn text_of(data: &[u8]) -> Result<Cow<'_, str>, SyntaxError> {
    let refused = |before: &str, message: &str| SyntaxError {
        line: line_ends(before).saturating_add(1),
        message: message.into(),
    };
    let data = data.strip_prefix(b"\xef\xbb\xbf").unwrap_or(data);
    let mut text = match data {
        [0xff, 0xfe, rest @ ..] => utf_16(rest, u16::from_le_bytes),
        [0xfe, 0xff, rest @ ..] => utf_16(rest, u16::from_be_bytes),
        _ => str::from_utf8(data)
            .map(Cow::Borrowed)
            .map_err(|error| String::from_utf8_lossy(&data[..error.valid_up_to()]).into_owned()),
    }
    .map_err(|before| refused(&before, "expected UTF-8 data"))?;
    // The parser takes the first NUL for the end of the file.
    let control = |c: char| c.is_control() && !"\t\n\r\u{7f}\u{85}".contains(c);
    if let Some(at) = text.find(control) {
        return Err(refused(&text[..at], "control characters are not allowed"));
    }
    // Go ends a last line of blanks, which counts in a block text, and no other last line.
    if text.ends_with([' ', '\t'])
        && text.rsplit('\n').next().is_some_and(|it| it.trim().is_empty())
    {
        text.to_mut().push('\n');
    }
    Ok(text)
}

/// The text, or what comes before the first wrong character.
fn utf_16(data: &[u8], unit: fn([u8; 2]) -> u16) -> Result<Cow<'_, str>, String> {
    let (pairs, rest) = data.as_chunks::<2>();
    let mut text = String::with_capacity(pairs.len());
    for letter in decode_utf16(pairs.iter().map(|pair| unit(*pair))) {
        match letter {
            Ok(letter) => text.push(letter),
            Err(_) => return Err(text),
        }
    }
    if rest.is_empty() { Ok(text.into()) } else { Err(text) }
}
