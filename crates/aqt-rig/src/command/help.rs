//! The help of a command, laid out as the Go program does.

use clap::Arg;

use super::{HELP, Named, ROOT};
use crate::session::Flags;

/// The narrowest column of command names.
const NAMES: usize = 11;

pub fn of(named: &Named) -> String {
    let entry = named.entry();
    let about = if entry.details.is_empty() { entry.about } else { entry.details };
    let path = named.path();
    let is_root = named.0.len() == 1;
    let usage = if is_root { format!("{path} [flags]") } else { named.usage() };
    let mut text = format!("{about}\n\nUsage:\n  {usage}\n");
    if !entry.children.is_empty() {
        text += &format!("  {path} [command]\n");
    }
    if !entry.examples.is_empty() {
        text += &format!("\nExamples:\n{}\n", entry.examples);
    }
    if !entry.children.is_empty() {
        let listed = named.listed();
        let width = listed.iter().map(|(name, _)| name.len()).max().unwrap_or_default().max(NAMES);
        text += "\nAvailable Commands:\n";
        for (name, about) in listed {
            text += &format!("  {name:width$} {about}\n");
        }
    }
    let mut own = vec![Flag::new(HELP, Some('h'), "", format!("help for {}", entry.name()))];
    let defined = (entry.define)(clap::Command::new(entry.name()));
    own.extend(defined.get_arguments().filter(|arg| !arg.is_hide_set()).map(Flag::of));
    let shared = <Flags as clap::Args>::augment_args(clap::Command::new(ROOT.name()));
    let shared = shared.get_arguments().map(Flag::of);
    if is_root {
        own.push(Flag::new("version", Some('v'), "", format!("version for {}", entry.name())));
        own.extend(shared);
        text += &format!("\nFlags:\n{}", table(own));
    } else {
        text += &format!("\nFlags:\n{}\nGlobal Flags:\n{}", table(own), table(shared.collect()));
    }
    if !entry.children.is_empty() {
        text +=
            &format!("\nUse \"{path} [command] --help\" for more information about a command.\n");
    }
    text
}

struct Flag {
    name: String,
    spelled: String,
    help: String,
}

impl Flag {
    fn new(name: &str, short: Option<char>, value: &str, help: String) -> Self {
        let short = short.map_or("    ".into(), |short| format!("-{short}, "));
        let value = if value.is_empty() { String::new() } else { format!(" {value}") };
        Self { name: name.into(), spelled: format!("  {short}--{name}{value}"), help }
    }

    fn of(arg: &Arg) -> Self {
        let value = arg.get_value_names().filter(|_| arg.get_action().takes_values());
        let default = arg.get_default_values().first().filter(|_| value.is_some());
        let mut help = arg.get_help().map(ToString::to_string).unwrap_or_default();
        if let Some(default) = default {
            help += &format!(" (default \"{}\")", default.to_string_lossy());
        }
        let name = arg.get_long().unwrap_or_default();
        let value = value.and_then(|names| names.first()).map_or("", |name| name.as_str());
        Self::new(name, arg.get_short(), value, help)
    }
}

fn table(mut flags: Vec<Flag>) -> String {
    flags.sort_by(|a, b| a.name.cmp(&b.name));
    let width = flags.iter().map(|flag| flag.spelled.len()).max().unwrap_or_default();
    flags.iter().map(|flag| format!("{:width$}   {}\n", flag.spelled, flag.help)).collect()
}
