use std::ffi::OsString;
use std::fs;
use std::io::ErrorKind;
use std::path::Path;

use rig_config::is_variable_name;
use rig_tools::{LOCAL, SCHEMA, Tool, Tools, is_local_ignored};

use crate::command::{Command, Operands};
use crate::downloads::Policy;
use crate::example::schema_header;
use crate::outcome::{Answer, Failure, Outcome};
use crate::repo_files::change;
use crate::screen::Screen;
use crate::session::Session;

#[derive(clap::Args)]
pub struct Add {
    #[arg(
        long,
        help = "a value output may show, such as an email; without it the value is sensitive and output never shows it"
    )]
    public: bool,
}

impl Command for Add {
    const USAGE: &'static str = "add <NAME>";
    const ABOUT: &'static str = "Declare one name in .env.schema, sensitive unless --public, and download Varlock if a repo you chose lacks it";
    const EXAMPLES: &'static str = "aqt-rig env add GIT_EMAIL --public\naqt-rig env add NPM_TOKEN";
    const WRONG_FLAG: &'static str =
        "invalid flag for aqt-rig env add. Pass one name, optionally with --public, and no value";
    const OPERANDS: Operands = Operands::Any;

    fn run(self, operands: Vec<OsString>, session: &mut Session<'_>) -> Answer {
        let name = one_name(&operands)?;
        let repo = session.repo_to_read()?.repo;
        let _held = session.lock_run()?;
        let declared = declare(&repo.path, &name, self.public)?;
        // Told before a download, which can take a while.
        declared.tell(&name, self.public, &mut session.screen);
        let keeps = format!(
            "aqt-rig apply asks for a value it needs at a terminal and keeps it in {LOCAL}"
        );
        if !repo.is_chosen() {
            // To ask Varlock or git can start a program that the config of the repo names.
            let hint = format!("{keeps}; make sure .gitignore holds {LOCAL}");
            return Ok(Box::new(Hint(declared.is_new.then_some(hint))));
        }
        let place = session.place(repo);
        let tools = Tools::new(&place);
        let (has_varlock, is_ignored) = std::thread::scope(|threads| {
            let has_varlock = threads.spawn(|| tools.has_varlock());
            let is_ignored = declared.is_new && is_local_ignored(&place).unwrap_or_default();
            (
                has_varlock.join().unwrap_or_else(|panic| std::panic::resume_unwind(panic)),
                is_ignored,
            )
        });
        session.go_on()?;
        if !has_varlock {
            let retry = "run aqt-rig tools to download it";
            session.install_tools(&tools, Policy::Auto, &[Tool::Varlock], retry)?;
        }
        let place = if is_ignored {
            "which git ignores".into()
        } else {
            format!("which git does not ignore here yet; add {LOCAL} to .gitignore first")
        };
        Ok(Box::new(Hint(declared.is_new.then(|| format!("{keeps}, {place}")))))
    }
}

/// Reads the operands. What is wrong with them is said without them, since one can be a value.
fn one_name(operands: &[OsString]) -> Result<String, Failure> {
    let name = match operands {
        [name] if !name.as_encoded_bytes().contains(&b'=') => name.to_str().unwrap_or_default(),
        _ => {
            return Err(Failure::operands(
                "aqt-rig env add takes one name and no value. Run aqt-rig apply at a terminal to set the value",
            ));
        }
    };
    if is_variable_name(name) {
        Ok(name.into())
    } else {
        Err(Failure::operands(
            "a name must use letters, digits and _ and cannot start with a digit",
        ))
    }
}

/// Where the value will be kept, once the name is declared.
struct Hint(Option<String>);

impl Outcome for Hint {
    fn tell(&self, screen: &mut Screen) {
        self.0.iter().for_each(|hint| screen.info("env", hint));
    }
}

struct Declared {
    /// Whether the repo had no schema.
    made_schema: bool,
    /// Whether the schema did not have the name.
    is_new: bool,
}

impl Declared {
    fn tell(&self, name: &str, public: bool, screen: &mut Screen) {
        if self.made_schema {
            screen.ok(
                "env",
                format!("{SCHEMA}: created, with a header that says how Varlock reads it"),
            );
        }
        if self.is_new {
            let how = if public { "public" } else { "sensitive" };
            screen.ok("env", format!("{name}: declared in {SCHEMA}, {how}"));
        } else {
            screen.info("env", format!("{name}: already in {SCHEMA}. To change its sensitivity, edit the declaration there"));
        }
    }
}

fn declare(repo: &Path, name: &str, public: bool) -> Result<Declared, Failure> {
    let path = repo.join(SCHEMA);
    if path.symlink_metadata().is_ok_and(|found| !found.is_file()) {
        return Err(Failure::new(format!(
            "{SCHEMA} is a link or not a file; env add edits only a file of the repo"
        )));
    }
    let was = match fs::read(&path) {
        Ok(data) => Some(data),
        Err(error) if error.kind() == ErrorKind::NotFound => None,
        Err(error) => return Err(Failure::new(format!("read {SCHEMA}: {error}"))),
    };
    let made_schema = was.is_none();
    let mut text = was.clone().unwrap_or_else(|| schema_header().into());
    if declares(&String::from_utf8_lossy(&text), name) {
        return Ok(Declared { made_schema: false, is_new: false });
    }
    let newline = if text.windows(2).any(|pair| pair == b"\r\n") { "\r\n" } else { "\n" };
    if !text.is_empty() && !text.ends_with(b"\n") {
        text.extend(newline.bytes());
    }
    // Written out, since a schema can make every value public unless it says otherwise.
    let sensitivity = if public { "# @sensitive=false" } else { "# @sensitive" };
    text.extend(format!("{newline}{sensitivity}{newline}{name}={newline}").bytes());
    change(&path, was.as_deref(), &text)
        .map_err(|error| Failure::new(format!("write {SCHEMA}: {error}")))?;
    Ok(Declared { made_schema, is_new: true })
}

/// Whether a schema declares a name. A line inside a value that takes several is part of that value.
fn declares(schema: &str, name: &str) -> bool {
    let lines: Vec<_> = schema.lines().collect();
    let mut at = 0;
    while let Some(line) = lines.get(at) {
        at += 1;
        if let Some((declared, value)) = entry(line) {
            if declared == name {
                return true;
            }
            at += lines_after(value, lines.get(at..).unwrap_or_default());
        }
    }
    false
}

/// The name and the value that start on a line.
fn entry(line: &str) -> Option<(&str, &str)> {
    let blank = [' ', '\t'];
    let line = line.trim_start_matches(blank);
    let exported = line.strip_prefix("export").filter(|rest| rest.starts_with(blank));
    let (name, value) = exported.unwrap_or(line).split_once('=')?;
    let name = name.trim_matches(blank);
    let is_first = |c: char| c.is_ascii_alphabetic() || c == '_';
    let is_name = name.starts_with(is_first)
        && name.chars().all(|c| is_first(c) || c.is_ascii_digit() || ".-".contains(c));
    is_name.then(|| (name, value.trim_start_matches(blank)))
}

/// How many of the lines behind an entry its value takes too. A quote or a bracket that nothing closes
/// takes none.
fn lines_after(value: &str, after: &[&str]) -> usize {
    for quote in ["\"\"\"", "```", "\"", "'"] {
        if let Some(rest) = value.strip_prefix(quote) {
            return if closing(rest, quote).is_some() {
                0
            } else {
                after.iter().position(|line| closing(line, quote).is_some()).map_or(0, |at| at + 1)
            };
        }
    }
    let is_call = value.split_once('(').is_some_and(|(function, _)| {
        function.starts_with(|c: char| c.is_ascii_alphabetic())
            && function.chars().all(|c| c.is_ascii_alphanumeric() || c == '_')
    });
    if !value.starts_with(['{', '[']) && !is_call {
        return 0;
    }
    let mut depth = 0;
    let mut lines = [value].into_iter().chain(after.iter().copied());
    lines
        .position(|line| {
            depth += brackets(line);
            depth <= 0
        })
        .unwrap_or_default()
}

/// Where a quote ends a text. A backslash escapes only a quote right behind it, so `\\"` still ends
/// one.
fn closing(text: &str, quote: &str) -> Option<usize> {
    let mut at = 0;
    while let Some(rest) = text.get(at..).filter(|rest| !rest.is_empty()) {
        if rest.strip_prefix('\\').is_some_and(|rest| rest.starts_with(quote)) {
            at += 1 + quote.len();
        } else if rest.starts_with(quote) {
            return Some(at);
        } else {
            at += rest.chars().next().map_or(1, char::len_utf8);
        }
    }
    None
}

/// How many more brackets a line opens than it closes, outside of quotes and a comment.
fn brackets(line: &str) -> i32 {
    let mut depth = 0;
    let mut rest = line;
    while let Some(c) = rest.chars().next() {
        rest = rest.get(c.len_utf8()..).unwrap_or_default();
        match c {
            '"' | '\'' | '`' => match closing(rest, c.encode_utf8(&mut [0; 4])) {
                Some(end) => rest = rest.get(end + 1..).unwrap_or_default(),
                None => return depth,
            },
            '#' => return depth,
            '(' | '[' | '{' => depth += 1,
            ')' | ']' | '}' => depth -= 1,
            _ => {}
        }
    }
    depth
}
