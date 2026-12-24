use std::fs::File;
use std::io::Write;
use std::sync::{Arc, PoisonError};

use rig_apply::Level;
use rig_tools::Writer;
use serde::Serialize;

use crate::machine::{Clock, Streams};

/// How far the text of a line is from its start.
const INDENT: usize = 9;

/// A printed line, as the envelope of `--json` holds it.
#[derive(Debug, Serialize)]
pub struct Line {
    level: &'static str,
    label: String,
    text: String,
}

/// Prints for a person, one line for each thing: a short label, then the text. With `--json` it keeps
/// the lines for the document and prints no other text.
pub struct Screen {
    streams: Streams,
    has_color: bool,
    lines: Option<Vec<Line>>,
    log: Option<Log>,
}

/// Gets every line too, with the time.
pub struct Log {
    pub file: File,
    pub now: Arc<Clock>,
}

impl Screen {
    pub(crate) fn new(streams: Streams, is_json: bool, has_color: bool) -> Self {
        Self { streams, has_color, lines: is_json.then(Vec::new), log: None }
    }

    pub fn is_json(&self) -> bool {
        self.lines.is_some()
    }

    /// Answers in a document from now on, where another flag took `--json` as its value.
    pub(crate) fn answer_in_json(&mut self) {
        self.lines.get_or_insert_default();
    }

    pub fn info(&mut self, label: &str, text: impl AsRef<str>) {
        self.line(Level::Info, label, text);
    }

    pub fn ok(&mut self, label: &str, text: impl AsRef<str>) {
        self.line(Level::Ok, label, text);
    }

    pub fn warn(&mut self, label: &str, text: impl AsRef<str>) {
        self.line(Level::Warn, label, text);
    }

    pub fn fail(&mut self, label: &str, text: impl AsRef<str>) {
        self.line(Level::Fail, label, text);
    }

    pub fn line(&mut self, level: Level, label: &str, text: impl AsRef<str>) {
        let text = text.as_ref();
        match &mut self.lines {
            Some(lines) => {
                lines.push(Line { level: name(level), label: label.into(), text: text.into() });
            }
            None => print(&self.streams.out, &shown(level, label, text, self.has_color)),
        }
        if let Some(Log { file, now }) = &mut self.log {
            // A log that cannot be written stops no sync.
            let _ = writeln!(file, "{} {label:<8} {text}", now().in_utc().to_the_second());
        }
    }

    /// Prints a line on standard error, which leaves the output and the document as they are.
    pub fn note(&self, level: Level, label: &str, text: impl AsRef<str>) {
        print(&self.streams.err, &shown(level, label, text.as_ref(), false));
    }

    /// Prints a text on standard error as it is.
    pub fn complain(&self, text: &str) {
        print(&self.streams.err, text);
    }

    /// Prints a text that is no line of a label, which a document has in other words.
    pub fn text(&self, text: impl AsRef<str>) {
        if !self.is_json() {
            print(&self.streams.out, text.as_ref());
        }
    }

    pub(crate) fn document(&self, text: &str) -> std::io::Result<()> {
        let mut out = self.streams.out.lock().unwrap_or_else(PoisonError::into_inner);
        writeln!(out, "{text}")?;
        out.flush()
    }

    /// Lets go of the log, which another process may move.
    pub(crate) fn close_log(&mut self) {
        self.log = None;
    }

    pub(crate) fn log_to(&mut self, log: Log) {
        self.log = Some(log);
    }

    pub(crate) fn take_lines(&mut self) -> Vec<Line> {
        self.lines.take().unwrap_or_default()
    }
}

fn name(level: Level) -> &'static str {
    match level {
        Level::Info => "info",
        Level::Ok => "ok",
        Level::Warn => "warn",
        Level::Fail => "fail",
    }
}

fn shown(level: Level, label: &str, text: &str, has_color: bool) -> String {
    let text = text.replace('\n', &format!("\n{:INDENT$}", ""));
    if !has_color {
        return format!("{label:<8} {text}\n");
    }
    let color = match level {
        Level::Info => 36,
        Level::Ok => 32,
        Level::Warn => 33,
        Level::Fail => 31,
    };
    format!("\x1b[{color}m{label:<8}\x1b[0m {text}\n")
}

/// A reader that is gone stops no command.
fn print(to: &Writer, text: &str) {
    let mut to = to.lock().unwrap_or_else(PoisonError::into_inner);
    let _ = to.write_all(text.as_bytes()).and_then(|()| to.flush());
}

/// The level of a line that `rig_system` gives.
pub fn level_of(level: rig_system::Level) -> Level {
    match level {
        rig_system::Level::Ok => Level::Ok,
        rig_system::Level::Info => Level::Info,
        rig_system::Level::Warn => Level::Warn,
        rig_system::Level::Fail => Level::Fail,
    }
}
