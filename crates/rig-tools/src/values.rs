use std::collections::BTreeMap;
use std::fs::{self, OpenOptions};
use std::io::{self, ErrorKind, Write};
use std::path::Path;

use rig_config::{Available, Call, Fact, Given, Known, Literal, Plan, Reference, Secret};

use crate::tools::Tools;
use crate::varlock::{Cause, Item, LOCAL, Loaded, SCHEMA, Unread, profile_header};

/// What this machine has for the values a plan names.
#[derive(Debug, Default)]
pub struct Values {
    /// What the references of the plan resolve with.
    pub known: Known,
    /// Why values the plan reads wait, one line each. None of them holds a secret.
    pub problems: Vec<String>,
    /// Why Varlock gave no values.
    pub unread: Option<Unread>,
    items: BTreeMap<String, Item>,
    has_schema: bool,
    /// The names `.env.local` has a line for, which are never asked for again.
    local: Vec<String>,
    /// The names the plan reads where only a public value may go.
    public_only: Vec<String>,
}

#[derive(Debug, thiserror::Error)]
pub enum LoadError {
    #[error("read {SCHEMA}: {0}")]
    Schema(#[source] io::Error),
    #[error("read {LOCAL}: {0}")]
    Local(#[source] io::Error),
}

/// Who watches a run. Questions go through the prompter, so a run that nobody watches has nothing to
/// ask with:
///
/// ```compile_fail
/// # use rig_tools::{Audience, Tools, Values};
/// fn in_a_scheduled_run(values: &Values, tools: &Tools<'_>, names: &[String]) {
///     let audience = Audience::Unattended;
///     let _ = values.ask(tools, names, audience, &mut std::io::sink());
/// }
/// ```
///
/// ```
/// # use rig_tools::{Audience, Tools, Values};
/// fn anywhere(values: &Values, tools: &Tools<'_>, names: &[String], audience: Audience<'_>) {
///     if let Audience::Attended(prompter) = audience {
///         let _ = values.ask(tools, names, prompter, &mut std::io::sink());
///     }
/// }
/// ```
pub enum Audience<'p> {
    /// Nobody can answer, or stop a program that hangs.
    Unattended,
    Attended(&'p mut dyn Prompter),
}

/// Reads answers at a terminal. An error is an answer the person cancelled.
pub trait Prompter {
    fn line(&mut self, prompt: &str) -> io::Result<String>;
    /// Does not show what is typed.
    fn secret(&mut self, prompt: &str) -> io::Result<Secret<String>>;
}

#[derive(Debug, thiserror::Error)]
pub enum AskError {
    #[error("cancelled, so nothing was saved: {0}")]
    Cancelled(#[source] io::Error),
    #[error(
        "cancelled, so nothing was saved: {0}: {LOCAL} cannot hold a value that ends in \\ or holds \\'"
    )]
    NotStorable(String),
    #[error("save {LOCAL}: {0}")]
    Save(#[source] io::Error),
}

/// The names of `.env.schema` that the plan reads.
pub fn names(plan: &Plan) -> Vec<String> {
    names_in(plan, Call::references)
}

fn names_in(plan: &Plan, references: impl Fn(&Call) -> Vec<&Reference>) -> Vec<String> {
    let mut names: Vec<String> = Vec::new();
    for call in &plan.calls {
        for name in references(call).into_iter().filter_map(Reference::env_name) {
            if !names.iter().any(|known| known == name) {
                names.push(name.into());
            }
        }
    }
    names
}

/// The command that declares a name, for apply and validate alike.
pub fn declare_hint(name: &str, public_only: bool) -> String {
    if !rig_config::is_variable_name(name) {
        format!("check the name in rig.ts and declare it in {SCHEMA}")
    } else if public_only {
        format!(
            "aqt-rig env add --public {name} if it may be shown, or use it only in a file's content"
        )
    } else {
        format!("aqt-rig env add {name}")
    }
}

impl Values {
    /// Runs Varlock once for the plan.
    pub fn load(
        tools: &Tools<'_>,
        plan: &Plan,
        facts: BTreeMap<Fact, Literal>,
    ) -> Result<Self, LoadError> {
        let used = names(plan);
        let repo = &tools.place.repo.path;
        let loaded = match profile_header(repo).map_err(LoadError::Schema)? {
            Some(line) => Some(Err(Unread::ProfileHeader { line })),
            None => tools.load(&used).map_err(LoadError::Schema)?,
        };
        let has_schema = loaded.is_some();
        let (Loaded { items, hidden }, unread) = match loaded {
            Some(Ok(loaded)) => (loaded, None),
            Some(Err(unread)) => (Loaded::default(), Some(unread)),
            None => (Loaded::default(), None),
        };
        let mut values: BTreeMap<_, _> =
            items.iter().map(|(name, item)| (name.clone(), item.value.clone())).collect();
        let mut problems = Vec::new();
        if let Some(unread) = &unread {
            problems.push(unread.to_string());
            let waiting =
                used.iter().map(|name| (name.clone(), Available::Public(Given::Unusable)));
            values.extend(waiting);
        }
        problems.extend(
            items
                .iter()
                .filter(|(name, _)| used.contains(name))
                .filter_map(|(name, item)| item.explain(name)),
        );
        Ok(Self {
            known: Known { values, facts, hidden },
            problems,
            unread,
            items,
            has_schema,
            local: local_names(&repo.join(LOCAL)).map_err(LoadError::Local)?,
            public_only: names_in(plan, Call::public_references),
        })
    }

    /// The values that output must never show.
    pub fn hidden(&self) -> &[Secret<String>] {
        &self.known.hidden
    }

    /// Says how to get the missing values a call waits for.
    pub fn hint(&self, missing: &[String]) -> String {
        if self.unread.is_some() {
            return "see the values warning".into();
        }
        let undeclared: Vec<_> = missing
            .iter()
            .filter(|name| !self.items.contains_key(*name))
            .map(|name| declare_hint(name, self.public_only.contains(name)))
            .collect();
        if !undeclared.is_empty() {
            let then = if self.has_schema { "" } else { ". Then run aqt-rig apply in a terminal" };
            return format!("{}{then}", undeclared.join(". "));
        }
        let causes: Vec<_> =
            missing.iter().filter_map(|name| self.items.get(name)?.cause()).collect();
        let is_invalid = |cause: &Cause| match cause {
            Cause::Misused | Cause::Dependency | Cause::Broken => true,
            Cause::Missing | Cause::Unresolved => false,
        };
        if causes.iter().any(is_invalid) {
            "see the values warning, then fix them where aqt-rig validate names the file and line that set them".into()
        } else if causes.contains(&Cause::Unresolved) {
            "see the values warning".into()
        } else if missing.iter().any(|name| self.local.contains(name)) {
            format!("see the values warning, then fix them in {LOCAL}")
        } else {
            format!("run aqt-rig apply in a terminal or add them to {LOCAL}")
        }
    }

    /// The values to ask for: each required one without a value, and each one that a call of the plan
    /// waits for. One that `.env.local` has a line for or that is invalid is never asked for, and
    /// neither is one the schema does not declare, since the answer would reach no call.
    pub fn missing(&self, plan: &Plan) -> Vec<String> {
        let required = self.items.iter().filter(|(_, item)| item.cause() == Some(Cause::Missing));
        let required = required.map(|(name, _)| name.clone());
        let mut names: Vec<String> = Vec::new();
        for name in required.chain(self.known.waited_for(plan)) {
            let is_empty = self.items.get(&name).is_some_and(|item| {
                !item.is_set && matches!(item.cause(), None | Some(Cause::Missing))
            });
            if is_empty && !self.local.contains(&name) && !names.contains(&name) {
                names.push(name);
            }
        }
        names
    }

    /// Asks for each value after its description, and appends the answers to `.env.local`. A value
    /// that is not declared counts as sensitive. A cancelled question saves nothing.
    pub fn ask(
        &self,
        tools: &Tools<'_>,
        names: &[String],
        prompter: &mut dyn Prompter,
        out: &mut dyn Write,
    ) -> Result<(), AskError> {
        let mut lines = String::new();
        for name in names {
            let item = self.items.get(name);
            if let Some(description) = item.and_then(|_| tools.describe(name)) {
                // A terminal that cannot be written to shows nothing of the question either.
                let _ = writeln!(out, "{description}");
            }
            let prompt = format!("{name}: ");
            let answer = if item.is_none_or(Item::is_sensitive) {
                prompter.secret(&prompt)
            } else {
                prompter.line(&prompt).map(|line| Secret::new(Vec::new(), line))
            };
            let answer = answer.map_err(AskError::Cancelled)?;
            let text = answer.expose();
            if text.ends_with('\\') || text.contains("\\'") {
                return Err(AskError::NotStorable(name.clone()));
            }
            // In single quotes Varlock reads everything as written except \'.
            lines.push_str(&format!("{name}='{}'\n", text.replace('\'', "\\'")));
        }
        append(&tools.place.repo.path.join(LOCAL), &lines).map_err(AskError::Save)
    }
}

/// The names an `.env` file has a line for.
fn local_names(path: &Path) -> io::Result<Vec<String>> {
    let data = match fs::read(path) {
        Ok(data) => data,
        Err(error) if error.kind() == ErrorKind::NotFound => return Ok(Vec::new()),
        Err(error) => return Err(error),
    };
    Ok(String::from_utf8_lossy(&data).lines().filter_map(assigned).map(String::from).collect())
}

/// The name a line sets, as Varlock reads it.
fn assigned(line: &str) -> Option<&str> {
    let name = |text: &str| -> Option<()> { rig_config::is_variable_name(text).then_some(()) };
    let before = line.split_once('=')?.0.trim();
    let exported =
        before.strip_prefix("export").filter(|rest| rest.starts_with(char::is_whitespace));
    let text = exported.map_or(before, str::trim_start);
    name(text).map(|()| text)
}

fn append(path: &Path, lines: &str) -> io::Result<()> {
    let has_open_line = match fs::read(path) {
        Ok(existing) => existing.last().is_some_and(|last| *last != b'\n'),
        Err(error) if error.kind() == ErrorKind::NotFound => false,
        Err(error) => return Err(error),
    };
    let mut options = OpenOptions::new();
    options.append(true).create(true);
    #[cfg(unix)]
    std::os::unix::fs::OpenOptionsExt::mode(&mut options, 0o600);
    let mut file = options.open(path)?;
    // Before a secret goes in.
    #[cfg(unix)]
    file.set_permissions(std::os::unix::fs::PermissionsExt::from_mode(0o600))?;
    let start = if has_open_line { "\n" } else { "" };
    file.write_all(format!("{start}{lines}").as_bytes())
}
