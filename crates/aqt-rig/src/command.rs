//! Reads the command line, runs its command and prints what that gives.

use std::ffi::{OsStr, OsString};
use std::path::PathBuf;

use clap::builder::{OsStringValueParser, Str, TypedValueParser};
use clap::error::{ContextKind, ContextValue, ErrorKind};
use clap::{Arg, ArgAction, ArgMatches, ValueHint};
use rig_apply::Level;
use serde_json::json;

use crate::commands::ROOT;
use crate::machine::Machine;
use crate::outcome::{Answer, ENVELOPE_VERSION, Envelope, ErrorCode, Exit, Failure, Json, Outcome};
use crate::screen::Screen;
use crate::session::{Flags, Session};

mod help;

/// One command. Its flags are the fields of the type, with the help text of each as `help` and
/// `string` as the name of a value.
pub trait Command: clap::Args {
    /// Its name and operands, such as `plan <profile>`.
    const USAGE: &'static str;
    /// One line for the list of commands.
    const ABOUT: &'static str;
    /// What its own help says in place of that line.
    const DETAILS: &'static str = "";
    const EXAMPLES: &'static str = "";
    const OPERANDS: Operands = Operands::None;
    /// What to say in place of what is wrong with a flag.
    const WRONG_FLAG: &'static str = "";

    fn run(self, operands: Vec<OsString>, session: &mut Session<'_>) -> Answer;
}

/// What a command takes beside its flags.
#[derive(Clone, Copy, Debug)]
pub enum Operands {
    None,
    Exactly(usize),
    AtMost(usize),
    Between(usize, usize),
    /// The command checks them itself, with [`Failure::operands`].
    Any,
    OneOf(&'static [&'static str]),
}

type Define = fn(clap::Command) -> clap::Command;
type Run = fn(&ArgMatches, Vec<OsString>, &mut Session<'_>) -> Answer;

/// A command in the table of commands, or a group of some.
pub struct Entry {
    usage: &'static str,
    about: &'static str,
    details: &'static str,
    examples: &'static str,
    operands: Operands,
    wrong_flag: &'static str,
    /// The heading that the help lists it under. Commands of one heading stand together in the table.
    section: &'static str,
    is_hidden: bool,
    define: Define,
    /// `None` shows the help.
    run: Option<Run>,
    children: &'static [Self],
}

impl Entry {
    pub const fn of<C: Command>() -> Self {
        Self {
            usage: C::USAGE,
            about: C::ABOUT,
            details: C::DETAILS,
            examples: C::EXAMPLES,
            operands: C::OPERANDS,
            wrong_flag: C::WRONG_FLAG,
            section: "",
            is_hidden: false,
            define: C::augment_args,
            run: Some(|matches, operands, session| match C::from_arg_matches(matches) {
                Ok(command) => command.run(operands, session),
                Err(error) => Err(Failure::usage(error)),
            }),
            children: &[],
        }
    }

    pub const fn group(
        usage: &'static str,
        about: &'static str,
        children: &'static [Self],
    ) -> Self {
        Self {
            usage,
            about,
            details: "",
            examples: "",
            operands: Operands::None,
            wrong_flag: "",
            section: "",
            is_hidden: false,
            define: |command| command,
            run: None,
            children,
        }
    }

    pub const fn hidden(self) -> Self {
        Self { is_hidden: true, ..self }
    }

    pub const fn under(self, section: &'static str) -> Self {
        Self { section, ..self }
    }

    pub const fn with_example(self, examples: &'static str) -> Self {
        Self { examples, ..self }
    }

    fn name(&self) -> &'static str {
        self.usage.split(' ').next().unwrap_or(self.usage)
    }

    fn child(&self, name: &str) -> Option<&'static Self> {
        self.children.iter().find(|child| child.name() == name)
    }

    fn define(&self) -> clap::Command {
        let mut command = (self.define)(clap::Command::new(self.name()))
            .disable_help_flag(true)
            .disable_help_subcommand(true)
            .disable_version_flag(true)
            .args_override_self(true)
            .mut_args(as_go_reads_it);
        if self.children.is_empty() {
            let operands = Arg::new(OPERANDS).num_args(0..).action(ArgAction::Append);
            command = command.arg(operands.value_parser(clap::value_parser!(OsString)));
        }
        command.subcommands(self.children.iter().map(Self::define))
    }
}

impl Entry {
    /// The command as a shell completes it, without what the help hides.
    fn completed(&self) -> clap::Command {
        let defined = (self.define)(clap::Command::new(self.name()));
        let flags = flags_of(&defined).into_iter().filter(|arg| !arg.is_hide_set()).cloned();
        let flags = flags.map(|arg| match arg.get_long().map_or(&[][..], words_of) {
            [] if arg.get_long().is_some_and(|flag| flag.ends_with("-file")) => {
                arg.value_hint(ValueHint::FilePath)
            }
            [] if arg.get_action().takes_values() => arg.value_hint(ValueHint::Other),
            [] => arg,
            words => arg.value_parser(words.to_vec()),
        });
        let command = clap::Command::new(self.name()).about(self.about).args(flags);
        let command = command.disable_help_subcommand(true);
        let operand = Arg::new(OPERANDS);
        let command = match self.operands {
            Operands::None => command,
            Operands::OneOf(words) => command.arg(operand.value_parser(words.to_vec())),
            Operands::Exactly(_) | Operands::AtMost(_) | Operands::Between(..) | Operands::Any => {
                let takes_paths = matches!(self.name(), "new" | "init" | "diff" | "why");
                let hint = if takes_paths { ValueHint::AnyPath } else { ValueHint::Other };
                command.arg(operand.num_args(0..).value_hint(hint))
            }
        };
        let shown = self.children.iter().filter(|child| !child.is_hidden);
        command.subcommands(shown.map(Self::completed))
    }
}

/// What a flag takes, where that is one of a few words.
fn words_of(flag: &str) -> &'static [&'static str] {
    match flag {
        "agents" => &crate::example::AGENTS,
        "skill" => &["local", "global", "none"],
        "upgrade" => &["none", "mise", "brew-formulae", "all"],
        "install-tools" => &["ask", "auto", "never"],
        _ => &[],
    }
}

/// The whole command line for a script that completes it.
pub fn completed() -> clap::Command {
    let global = |arg: Arg| arg.global(true);
    let version = Arg::new(VERSION).long(VERSION).short('v').action(ArgAction::SetTrue);
    <Flags as clap::Args>::augment_args(ROOT.completed()).mut_args(global).arg(version)
}

const OPERANDS: &str = "operands";
const VERSION: &str = "version";
const HELP: &str = "help";

/// The command an argument list names, from the root on.
struct Named(Vec<&'static Entry>);

impl Named {
    /// Reads the names as far as they are known, and passes over flags and their values.
    fn read(args: &[OsString]) -> Self {
        let mut named = Self(vec![&ROOT]);
        let mut args = args.iter();
        while let Some(arg) = args.next().and_then(|arg| arg.to_str()) {
            if arg == "--" {
                break;
            }
            if arg == "--repo" || arg == "--home" {
                args.next();
            } else if !arg.starts_with('-') {
                match named.entry().child(arg) {
                    Some(child) => named.0.push(child),
                    None => break,
                }
            }
        }
        named
    }

    fn entry(&self) -> &'static Entry {
        self.0.last().copied().unwrap_or(&ROOT)
    }

    /// Such as `aqt-rig module add`.
    fn path(&self) -> String {
        self.0.iter().map(|entry| entry.name()).collect::<Vec<_>>().join(" ")
    }

    /// What the envelope calls the command. An operand that is one of a few words is part of it.
    fn in_envelope(&self, operands: &[OsString]) -> String {
        let mut names: Vec<_> = self.0.iter().skip(1).map(|entry| entry.name()).collect();
        if let (Operands::OneOf(words), Some(first)) = (self.entry().operands, operands.first()) {
            names.extend(words.iter().filter(|word| first == **word));
        }
        names.join(" ")
    }

    fn usage(&self) -> String {
        let entry = self.entry();
        if self.0.len() == 1 {
            return format!("{} <command> [flags]", entry.name());
        }
        let parents = self.0.iter().rev().skip(1).rev().map(|entry| entry.name());
        parents.chain([entry.usage, "[flags]"]).collect::<Vec<_>>().join(" ")
    }

    fn usage_line(&self) -> String {
        match self.entry().examples {
            "" => self.usage(),
            examples => format!("{}, for example: {examples}", self.usage()),
        }
    }

    fn unknown(&self, name: &str) -> Failure {
        let mut text = format!("unknown command \"{name}\" for \"{}\"", self.path());
        let typed = name.to_lowercase();
        let is_close = |known: &&str| {
            !name.is_empty()
                && (known.starts_with(&typed) || strsim::levenshtein(known, &typed) <= 2)
        };
        let close: Vec<_> =
            self.listed().into_iter().map(|(name, _)| name).filter(is_close).collect();
        if !close.is_empty() {
            text += &format!("; did you mean {}?", close.join(", "));
        }
        Failure::operands(text)
    }

    /// The commands below this one that the help names, with what each does.
    fn listed(&self) -> Vec<(&'static str, &'static str)> {
        let shown = self.entry().children.iter().filter(|child| !child.is_hidden);
        let mut listed: Vec<_> = shown.map(|child| (child.name(), child.about)).collect();
        if self.0.len() == 1 {
            listed.push((HELP, "Help about any command"));
        }
        listed.sort_unstable();
        listed
    }

    fn check(&self, operands: &[OsString]) -> Result<(), Failure> {
        let n = operands.len();
        let first = operands.first().map(|first| first.to_string_lossy());
        let wrong =
            |takes: String| Failure::operands(format!("accepts {takes} arg(s), received {n}"));
        match (self.entry().operands, first) {
            (Operands::None, Some(first)) => Err(self.unknown(&first)),
            (Operands::Exactly(want), _) if n != want => Err(wrong(want.to_string())),
            (Operands::OneOf(_), _) if n != 1 => Err(wrong("1".into())),
            (Operands::AtMost(most), _) if n > most => Err(wrong(format!("at most {most}"))),
            (Operands::Between(least, most), _) if n < least || n > most => {
                Err(wrong(format!("between {least} and {most}")))
            }
            (Operands::OneOf(words), Some(first)) if !words.contains(&&*first) => {
                let path = self.path();
                Err(Failure::operands(format!("invalid argument \"{first}\" for \"{path}\"")))
            }
            (
                Operands::None
                | Operands::Exactly(_)
                | Operands::AtMost(_)
                | Operands::Between(..)
                | Operands::Any
                | Operands::OneOf(_),
                _,
            ) => Ok(()),
        }
    }
}

/// Lets a switch take `=false`, and a flag with a value take one that starts with a dash.
fn as_go_reads_it(arg: Arg) -> Arg {
    let name = arg.get_long().unwrap_or_default().to_owned();
    if matches!(arg.get_action(), ArgAction::SetTrue) {
        arg.action(ArgAction::Set)
            .num_args(0..=1)
            .require_equals(true)
            .default_value("false")
            .default_missing_value("true")
            .value_parser(move |text: &str| {
                read_switch(text).ok_or_else(|| {
                    format!("invalid argument \"{text}\" for \"--{name}\" flag: strconv.ParseBool: parsing \"{text}\": invalid syntax")
                })
            })
    } else {
        arg.allow_hyphen_values(true)
    }
}

/// The words Go reads as yes and no.
fn read_switch(text: &str) -> Option<bool> {
    match text {
        "1" | "t" | "T" | "true" | "TRUE" | "True" => Some(true),
        "0" | "f" | "F" | "false" | "FALSE" | "False" => Some(false),
        _ => None,
    }
}

fn define() -> clap::Command {
    let help = Arg::new(HELP).long(HELP).short('h').global(true).action(ArgAction::SetTrue);
    let version = Arg::new(VERSION).long(VERSION).short('v').action(ArgAction::SetTrue);
    let root = ROOT.define().args([help, version].map(as_go_reads_it));
    <Flags as clap::Args>::augment_args(root).mut_args(as_go_reads_it)
}

/// What clap says about a command line, in the words of the Go program.
fn wrong_usage(error: &clap::Error, named: &Named) -> Failure {
    let context = |kind| match error.get(kind) {
        Some(ContextValue::String(text)) => text.as_str(),
        Some(ContextValue::Strings(texts)) => texts.first().map_or("", String::as_str),
        _ => "",
    };
    let flag = context(ContextKind::InvalidArg);
    let flag = flag.split([' ', '=', '[', '<']).next().unwrap_or_default();
    let kind = error.kind();
    if !named.entry().wrong_flag.is_empty() {
        Failure::usage(named.entry().wrong_flag)
    } else if kind == ErrorKind::InvalidSubcommand {
        named.unknown(context(ContextKind::InvalidSubcommand))
    } else if kind == ErrorKind::InvalidValue {
        Failure::usage(format!("flag needs an argument: {flag}"))
    } else if kind == ErrorKind::UnknownArgument {
        if flag.starts_with("--") {
            Failure::usage(format!("unknown flag: {flag}"))
        } else if let Some(letter) = flag.strip_prefix('-') {
            Failure::usage(format!("unknown shorthand flag: '{letter}' in {flag}"))
        } else {
            named.unknown(context(ContextKind::InvalidArg))
        }
    } else if let Some(why) = std::error::Error::source(error) {
        Failure::usage(why)
    } else {
        Failure::usage(error.to_string().trim())
    }
}

/// Whether an argument asks for `--json`. After wrong usage no parser can say what it would have read.
fn asks_for_json(args: &[OsString]) -> bool {
    let args = args.iter().map(|arg| arg.to_string_lossy()).take_while(|arg| arg != "--");
    args.into_iter().any(|arg| {
        arg == "--json" || arg.strip_prefix("--json=").and_then(read_switch) == Some(true)
    })
}

/// Text that a command prints as it is, such as that of `--help`.
pub struct Text(pub String);

impl Outcome for Text {
    fn tell(&self, screen: &mut Screen) {
        screen.text(&self.0);
    }

    fn json(&self) -> serde_json::Result<Json> {
        Ok(Json::Result(json!({ "text": self.0 })))
    }
}

/// A command line that was read.
struct Line {
    named: Named,
    flags: Flags,
    matches: ArgMatches,
    operands: Vec<OsString>,
    wants_help: bool,
    /// Asked before the name of a command, which then does not run.
    wants_version: bool,
}

impl Line {
    fn read(args: &[OsString]) -> Result<Self, Failure> {
        use clap::FromArgMatches;
        let parsed = define().no_binary_name(true).try_get_matches_from(args);
        let matches = parsed.map_err(|error| Self::refusal(args, &error))?;
        let mut named = Named(vec![&ROOT]);
        let mut leaf = &matches;
        while let Some((name, below)) = leaf.subcommand() {
            named.0.extend(named.entry().child(name));
            leaf = below;
        }
        let flags = Flags::from_arg_matches(leaf).map_err(Failure::usage)?;
        let operands = leaf.try_get_many::<OsString>(OPERANDS).ok().flatten();
        Ok(Self {
            operands: operands.into_iter().flatten().cloned().collect(),
            wants_help: leaf.get_flag(HELP),
            wants_version: matches.get_flag(VERSION),
            matches: leaf.clone(),
            named,
            flags,
        })
    }

    /// What is wrong with a flag comes before an unknown command, wherever it is.
    fn refusal(args: &[OsString], error: &clap::Error) -> Failure {
        let refusal = wrong_usage(error, &Named::read(args));
        if error.kind() != ErrorKind::InvalidSubcommand {
            return refusal;
        }
        let Some(ContextValue::String(name)) = error.get(ContextKind::InvalidSubcommand) else {
            return refusal;
        };
        let Some(at) = args.iter().position(|arg| arg == name.as_str()) else { return refusal };
        let mut others = args.to_vec();
        others.remove(at);
        match Self::read(&others) {
            Err(other) if !other.shows_usage => other,
            Ok(_) | Err(_) => refusal,
        }
    }

    fn run(self, session: &mut Session<'_>) -> Answer {
        let entry = self.named.entry();
        if self.wants_version && !self.wants_help {
            let text = format!("aqt-rig version {}\n", session.machine.version);
            return Ok(Box::new(Text(text)));
        }
        if !self.wants_help {
            self.named.check(&self.operands)?;
        }
        match entry.run.filter(|_| !self.wants_help) {
            Some(run) => run(&self.matches, self.operands, session),
            None => Ok(Box::new(Text(help::of(&self.named)))),
        }
    }
}

/// Runs a command line and returns the exit code. Only the caller ends the process.
pub fn run(args: Vec<OsString>, machine: &mut Machine) -> u8 {
    // `help <command>` shows what `<command> --help` does, or the help of the last name it knows.
    if Named::read(&args).0.len() == 1 && first_operand(&args) == Some(OsStr::new(HELP)) {
        let named =
            Named::read(&args.iter().filter(|arg| *arg != HELP).cloned().collect::<Vec<_>>());
        let is_json = asks_for_json(&args);
        let mut screen = Screen::new(machine.streams.clone(), is_json, false);
        let answer: Answer = Ok(Box::new(Text(help::of(&named))));
        tell(&answer, &mut screen);
        return finish(answer, screen, &named, HELP.into());
    }
    let line = match Line::read(&args) {
        Ok(line) => line,
        Err(failure) => {
            let screen = Screen::new(machine.streams.clone(), asks_for_json(&args), false);
            let named = Named::read(&args);
            let name = named.in_envelope(&[]);
            return finish(Err(failure), screen, &named, name);
        }
    };
    let named = Named(line.named.0.clone());
    let name = named.in_envelope(&line.operands);
    let mut session = Session::new(machine, line.flags.clone(), args);
    let answer = line.run(&mut session);
    let is_wrong_usage = answer.as_ref().is_err_and(|failure| failure.exit == Exit::WrongUsage);
    if is_wrong_usage && asks_for_json(&session.args) {
        session.screen.answer_in_json();
    }
    tell(&answer, &mut session.screen);
    session.follow_up();
    finish(answer, session.screen, &named, name)
}

fn tell(answer: &Answer, screen: &mut Screen) {
    if let Ok(outcome) = answer {
        outcome.tell(screen);
    }
}

fn first_operand(args: &[OsString]) -> Option<&OsStr> {
    args.iter().map(OsString::as_os_str).find(|arg| !arg.as_encoded_bytes().starts_with(b"-"))
}

/// Prints why a command failed on standard error, and the document.
fn finish(answer: Answer, mut screen: Screen, named: &Named, command: String) -> u8 {
    let (end, json) = match answer {
        Ok(outcome) => {
            let json = if screen.is_json() { outcome.json() } else { Ok(Json::Nothing) };
            match json {
                Ok(json) => (outcome.end(), json),
                Err(error) => (Err(Failure::new(error)), Json::Nothing),
            }
        }
        Err(failure) => (Err(failure), Json::Nothing),
    };
    let failure = end.as_ref().err();
    let code = end.as_ref().map_or_else(|failure| failure.exit.code(), |exit| exit.code());
    if let Some(message) = failure.and_then(|failure| failure.message.as_ref()) {
        screen.note(Level::Fail, "error", message);
    }
    if failure.is_some_and(|failure| failure.shows_usage) {
        screen.note(Level::Info, "usage", named.usage_line());
    }
    if !screen.is_json() {
        return code;
    }
    let document = match json {
        Json::Printed => return code,
        Json::Document(document) => rig_status::json(&document),
        Json::Result(result) => {
            rig_status::json(&envelope(&mut screen, command, code, Some(result), failure))
        }
        Json::Nothing => rig_status::json(&envelope(&mut screen, command, code, None, failure)),
    };
    let printed = document.map_err(std::io::Error::other).and_then(|text| screen.document(&text));
    if let Err(error) = printed {
        screen.note(Level::Fail, "error", error.to_string());
        return if code == 0 { Exit::Failed.code() } else { code };
    }
    code
}

fn envelope(
    screen: &mut Screen,
    command: String,
    exit_code: u8,
    result: Option<serde_json::Value>,
    failure: Option<&Failure>,
) -> Envelope {
    Envelope {
        schema_version: ENVELOPE_VERSION,
        command,
        exit_code,
        lines: screen.take_lines(),
        result,
        error: failure.and_then(|failure| failure.message.clone()),
        error_code: failure.and_then(|failure| {
            let usage = failure.exit == Exit::WrongUsage && failure.message.is_some();
            failure.code.or(usage.then_some(ErrorCode::Usage))
        }),
    }
}

/// Reads a folder that a flag names. `--home --dry-run` would take the other flag for one.
pub(crate) fn folder(flag: &'static str) -> impl TypedValueParser<Value = PathBuf> {
    OsStringValueParser::new().try_map(move |folder| {
        let text = folder.to_string_lossy();
        if text.is_empty() {
            Err(format!("--{flag} needs a folder"))
        } else if text.starts_with('-') {
            Err(format!("--{flag} needs a folder, and got {text}, which reads as a flag; write ./{text} for a folder of that name"))
        } else {
            Ok(PathBuf::from(folder))
        }
    })
}

/// The flags of a definition as the help lists them.
fn flags_of(command: &clap::Command) -> Vec<&Arg> {
    command.get_arguments().filter(|arg| arg.get_id() != OPERANDS).collect()
}

fn text_of(value: Option<&Str>) -> &str {
    value.map_or("", |value| value.as_str())
}
