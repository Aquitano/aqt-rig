//! Reads a whole config repo and lists every problem in it.
//!
//! [`run`] starts Varlock, git and tsc, and those only in a repo the user chose, since the config of a
//! repo can make each of them start other programs. [`check`] starts nothing.

mod modules;
mod types;
mod values;

use std::fmt;
use std::io;
use std::panic::resume_unwind;
use std::thread;

use rig_config::{Config, MACHINES_FILE, RIG_FILE, SkillNames};
use rig_sync::{Contents, Departed, Departure, Git, GitError, IgnoreRule, RepoPath};
use rig_tools::{
    CodegenError, GuardError, SCHEMA, Tools, Unguarded, Unread, find_unguarded, in_work_tree,
};
use serde::Serialize;

use types::Types;
pub use types::{MAPPER_MANIFEST, is_own_mapper, uses_mapper};
use values::Checked;

/// One thing that is wrong in the config.
#[derive(Clone, Debug, PartialEq, Eq, PartialOrd, Ord, Serialize)]
pub struct Problem {
    /// A slash path in the repo.
    pub file: String,
    /// From 1, or 0 for a problem of the whole file.
    pub line: u32,
    pub message: String,
}

impl fmt::Display for Problem {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        let Self { file, line, message } = self;
        if *line == 0 {
            write!(f, "{file}: {message}")
        } else {
            write!(f, "{file}:{line}: {message}")
        }
    }
}

impl Problem {
    fn new(file: impl Into<String>, line: u32, message: impl Into<String>) -> Self {
        Self { file: file.into(), line, message: message.into() }
    }
}

impl From<rig_config::Problem> for Problem {
    fn from(problem: rig_config::Problem) -> Self {
        Self::new(problem.path, problem.line, problem.message)
    }
}

/// What a check found.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct Report {
    /// Each once, by file and line.
    pub problems: Vec<Problem>,
    /// Why the values went unchecked, or were typed as text.
    pub values_unchecked: Option<String>,
    pub types_unchecked: Option<String>,
}

/// A file that could not be read for a reason that is not the config's, or a git that failed.
#[derive(Debug, thiserror::Error)]
pub enum CheckError {
    #[error("read {SCHEMA}: {0}")]
    Schema(#[source] io::Error),
    #[error("list the values files of the repo: {0}")]
    ValuesFiles(#[source] io::Error),
    #[error("read the extensions: {0}")]
    Extensions(#[source] io::Error),
    #[error(transparent)]
    Guard(#[from] GuardError),
    #[error("compare the inputs with HEAD: {0}")]
    Inputs(#[source] GitError),
}

/// Every problem that shows without starting a program.
pub fn check(config: &Config, skill_names: SkillNames) -> Vec<Problem> {
    let problems = config.check(skill_names).problems;
    sorted(problems.0.into_iter().map(Problem::from).collect())
}

/// What aqt-rig wrote into `.rig` for editors and tsc before the check.
#[derive(Clone, Copy, Debug, Default)]
pub struct EditorTypes<'a> {
    /// Why the types take every value for text.
    pub untyped: Option<&'a CodegenError>,
    /// The package.json of the content mapper, exactly as this aqt-rig writes it. tsc starts no mapper
    /// without it.
    pub mapper: Option<&'a [u8]>,
}

/// Every problem of the repo of `tools`, which `checkout` is of.
pub fn run(
    config: &Config,
    tools: &Tools<'_>,
    checkout: &Git,
    editor: &EditorTypes<'_>,
) -> Result<Report, CheckError> {
    let place = tools.place();
    let repo = &place.repo.path;
    let rig_config::Checked { plans, problems } = config.check(SkillNames::Check);
    let mut problems: Vec<_> = problems.0.into_iter().map(Problem::from).collect();
    problems.append(&mut values::of_profiles(repo, plans.keys())?);
    problems.append(&mut modules::copies(repo, config.rig.pin.as_ref()));
    problems.append(&mut modules::extensions(repo).map_err(CheckError::Extensions)?);

    let mut inputs: Vec<_> = plans.values().flat_map(|plan| plan.inputs.iter().cloned()).collect();
    inputs.extend([SCHEMA.into(), MACHINES_FILE.into()]);
    inputs.sort();
    inputs.dedup();
    let inputs: Vec<_> = inputs.into_iter().map(RepoPath::new).collect();
    let (values, unshared) = thread::scope(|threads| {
        let unshared = place.repo.is_chosen().then(|| {
            let ignored =
                threads.spawn(|| match checkout.departures(None, &inputs, &Contents::new()) {
                    Err(_) if !in_work_tree(place) => Ok(Vec::new()),
                    departed => departed.map_err(CheckError::Inputs),
                });
            let unguarded = threads.spawn(|| find_unguarded(place));
            (ignored, unguarded)
        });
        let values = values::check(tools, &plans);
        let unshared = unshared.map(|(ignored, unguarded)| (joined(ignored), joined(unguarded)));
        (values, unshared)
    });
    let Checked { problems: mut of_values, unread } = values.map_err(CheckError::Schema)?;
    problems.append(&mut of_values);
    let mut report = Report::default();
    if let Some((ignored, unguarded)) = unshared {
        problems.extend(ignored?.into_iter().filter_map(ignored_input));
        problems.extend(unguarded?.into_iter().map(|unguarded: Unguarded| {
            let message = unguarded.to_string();
            Problem::new(unguarded.file, 0, message)
        }));
        let was_unread = unread.is_some();
        report.values_unchecked = noted(unread, editor.untyped);
        // Without a rig.yaml that loads, nothing wrote the helper that tsc reads.
        if !config.problems().0.iter().any(|problem| problem.path == RIG_FILE) {
            match types::check(tools, editor, was_unread) {
                Types::Checked(mut found) => problems.append(&mut found),
                Types::Unchecked(why) => report.types_unchecked = Some(why),
            }
        }
    } else {
        report.values_unchecked = unread;
    }
    report.problems = sorted(problems);
    Ok(report)
}

/// An input on disk that git ignores. An unattended run holds back while it is there, and no commit
/// takes it to another machine.
fn ignored_input(Departed { path, how }: Departed) -> Option<Problem> {
    let rule = match how {
        Departure::NotInHead { ignored_by } => ignored_by?,
        Departure::Differs | Departure::NotRegular => return None,
    };
    let IgnoreRule { source, line, pattern } = rule;
    let message = format!(
        "ignored by {source}:{line} ({pattern}) and not in HEAD, so no other machine gets it, and an unattended run here holds back until it is committed or removed"
    );
    Some(Problem::new(path.to_string(), 0, message))
}

fn joined<T>(thread: thread::ScopedJoinHandle<'_, T>) -> T {
    thread.join().unwrap_or_else(|panic| resume_unwind(panic))
}

fn sorted(mut problems: Vec<Problem>) -> Vec<Problem> {
    problems.sort();
    problems.dedup();
    problems
}

/// Adds that the editor types take every value for text to what else went unchecked.
fn noted(unread: Option<String>, untyped: Option<&CodegenError>) -> Option<String> {
    const NOTE: &str = "the value types in .rig/aqt-rig.ts fell back to text";
    let Some(why) = untyped else { return unread };
    let is_absent = match why {
        CodegenError::Unread(Unread::NotFound { .. } | Unread::NoMiseVersion { .. })
        | CodegenError::NoMiseVersion { .. } => true,
        CodegenError::Unread(
            Unread::NotChosen
            | Unread::File(_)
            | Unread::Schema
            | Unread::NotRun(_)
            | Unread::NoJson { .. }
            | Unread::ProfileHeader { .. },
        )
        | CodegenError::Failed { .. }
        | CodegenError::Files(_) => false,
    };
    Some(match unread {
        None => format!("{NOTE}, since {why}"),
        Some(unread) if is_absent => format!("{unread}, and {NOTE}"),
        Some(unread) => format!("{unread}; {NOTE}, since {why}"),
    })
}
