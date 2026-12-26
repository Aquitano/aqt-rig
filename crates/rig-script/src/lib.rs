//! Runs `rig.ts` and returns the plan it builds. It runs in a JavaScript engine inside this program,
//! where only the files of the repo can be imported and nothing reads the clock, the environment or
//! the network.

mod data;
mod date;
mod engine;
mod imports;
mod location;
mod mistakes;
mod nesting;
mod specifiers;
mod typescript;

use std::cell::Cell;
use std::collections::BTreeMap;
use std::fmt;
use std::path::Path;
use std::sync::Arc;
use std::sync::atomic::AtomicBool;
use std::sync::mpsc::{self, RecvTimeoutError};
use std::time::{Duration, Instant};

use serde_json::value::RawValue;

pub use data::{Refused, supported as is_data_file, to_json};
use engine::Evaluated;
use location::{absent, canonical, folder_url, real_path};
pub use specifiers::{Specifier, specifiers};
pub use typescript::importing_line;

/// How long past its time a run may take to stop. The engine cannot stop inside one of its own
/// functions, such as an indexOf over a length rig.ts made up.
const GRACE: Duration = Duration::from_secs(1);

/// What one run of `rig.ts` may use.
#[derive(Clone, Debug)]
pub struct Limits {
    /// Bytes the engine holds, a hundred times what a config needs.
    pub memory: usize,
    pub time: Duration,
    /// Calls inside each other, at most 10,000. The engine counts their stack and not the calls, and a
    /// call takes more of it on Windows, where fewer fit.
    pub calls: u32,
    /// Bytes `rig.ts` may print. The rest is dropped, and one more line says how much that was.
    pub printed: usize,
    /// Bytes of the plan.
    pub result: usize,
    /// Ends the run once someone sets it, as if its time were up.
    pub stop: Arc<AtomicBool>,
}

impl Default for Limits {
    fn default() -> Self {
        Self {
            memory: 512 << 20,
            time: Duration::from_secs(180),
            calls: 10_000,
            printed: 1 << 20,
            result: 16 << 20,
            stop: Arc::default(),
        }
    }
}

/// What `rig.ts` built.
#[derive(Debug)]
pub struct Built {
    /// The plan of every profile, as JSON.
    pub plan: Box<RawValue>,
    /// The files of the repo it was built from with the bytes that ran, and `None` for each that an
    /// import tried and did not find.
    pub files: BTreeMap<String, Option<Vec<u8>>>,
}

/// A line of the repo that is wrong.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Problem {
    pub file: String,
    /// From 1, or 0 when it is not known.
    pub line: u32,
    /// Empty when only the whole text of the error says it.
    pub message: String,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Reason {
    /// `rig.ts`, or a file it imports, is wrong.
    Config,
    /// It took more memory than `Limits::memory`.
    Memory,
    /// It ran longer than `Limits::time`.
    Time,
    /// Its calls went deeper than `Limits::calls`.
    Calls,
    /// Its plan is larger than `Limits::result`.
    Result,
    /// Its plan holds a path of this machine.
    MachinePath,
    /// A file changed while it ran, so another run may give another plan.
    Changed,
    /// The engine or this machine failed.
    Engine,
}

/// Why there is no plan. Its text names no folder of this machine.
#[derive(Clone, Debug, thiserror::Error)]
#[error("{text}")]
pub struct BuildError {
    pub reason: Reason,
    pub problem: Option<Problem>,
    text: String,
}

impl BuildError {
    fn new(reason: Reason, text: impl Into<String>) -> Self {
        Self { reason, problem: None, text: text.into() }
    }

    fn config(text: impl Into<String>) -> Self {
        Self::new(Reason::Config, text)
    }

    fn engine(error: impl fmt::Display) -> Self {
        Self::new(Reason::Engine, format!("the JavaScript engine failed: {error}"))
    }

    fn late(limits: &Limits) -> Self {
        Self::new(
            Reason::Time,
            format!("could not run rig.ts: stopped after {}", duration(limits.time)),
        )
    }

    /// An error whose text says all there is about a line.
    fn located(text: String, file: &str, line: u32) -> Self {
        Self {
            problem: Some(Problem { file: file.into(), line, message: String::new() }),
            ..Self::config(text)
        }
    }

    fn at_line(problem: Problem) -> Self {
        let Problem { file, line, message } = &problem;
        let text = if *line == 0 {
            format!("{file}: {message}")
        } else {
            format!("{file}:{line}: {message}")
        };
        Self { problem: Some(problem), ..Self::config(text) }
    }
}

fn duration(time: Duration) -> String {
    let seconds = time.as_secs();
    if seconds >= 60 {
        format!("{}m{}s", seconds / 60, seconds % 60)
    } else {
        format!("{:?}", Duration::from_millis(time.as_millis() as u64 / 100 * 100))
    }
}

/// Runs the `rig.ts` of the folder `repo`. `print` gets each line it prints. `home` is the home folder,
/// whose path no plan and no message may hold.
///
/// A run that hits its memory, time or calls keeps that memory until the process ends, so this is for a
/// program that reads a config and exits, and not for a server.
pub fn evaluate(
    repo: &Path,
    home: Option<&Path>,
    limits: &Limits,
    print: &mut dyn FnMut(&str),
) -> Result<Built, BuildError> {
    let machine = Machine::new(repo, home)?;
    let evaluated = on_own_thread(&machine.repo, limits, &mut |line| print(&machine.shorten(line)))
        .map_err(|error| machine.explain(error))?;
    let Evaluated { plan, graph } = evaluated;
    if let Some(leak) = machine.path_in(&plan) {
        return Err(BuildError::new(
            Reason::MachinePath,
            format!(
                "rig.ts put {}, a path of this machine, into its result; write paths relative to the module, or under ~/",
                location::quoted(&leak)
            ),
        ));
    }
    for (file, ran) in graph.files() {
        let disk = std::fs::read(machine.repo.join(file)).map_err(|error| {
            BuildError::new(Reason::Changed, format!("read {file} again after rig.ts ran: {error}"))
        })?;
        if !without_cr(ran).eq(without_cr(&disk)) {
            return Err(changed(file));
        }
    }
    if let Some(file) = graph
        .missing
        .iter()
        .find(|file| !real_path(&machine.repo.join(file)).is_err_and(|error| absent(&error)))
    {
        return Err(changed(file));
    }
    let mut files: BTreeMap<_, _> = graph.missing.iter().map(|file| (file.clone(), None)).collect();
    files.extend(graph.files().iter().map(|(file, ran)| (file.clone(), Some(ran.clone()))));
    let plan = RawValue::from_string(plan).map_err(BuildError::engine)?;
    Ok(Built { plan, files })
}

fn changed(file: &str) -> BuildError {
    BuildError::new(Reason::Changed, format!("{file} changed while rig.ts ran; build again"))
}

/// The bytes with each CRLF as LF.
fn without_cr(data: &[u8]) -> impl Iterator<Item = u8> {
    data.iter()
        .enumerate()
        .filter(|&(at, &byte)| byte != b'\r' || data.get(at + 1) != Some(&b'\n'))
        .map(|(_, &byte)| byte)
}

enum Message {
    Line(String),
    Done(Result<Evaluated, BuildError>),
}

/// The engine needs a stack of a known size. A run that does not stop in time keeps its thread, which
/// ends with the process.
fn on_own_thread(
    repo: &Path,
    limits: &Limits,
    print: &mut dyn FnMut(&str),
) -> Result<Evaluated, BuildError> {
    let started = Instant::now();
    let deadline = started.checked_add(limits.time).unwrap_or(started + Limits::default().time);
    let (send, received) = mpsc::channel();
    let (repo, own_limits) = (repo.to_owned(), limits.clone());
    std::thread::Builder::new()
        .name("rig.ts".into())
        .stack_size(engine::stack_size(limits))
        .spawn(move || {
            let lines = send.clone();
            let printer = std::rc::Rc::new(Printer {
                left: Cell::new(own_limits.printed),
                dropped: Cell::new(0),
            });
            let kept = std::rc::Rc::clone(&printer);
            let print = move |line| {
                if let Some(line) = kept.keep(line) {
                    let _ = lines.send(Message::Line(line));
                }
            };
            engine::run(&repo, &own_limits, deadline, print, |result| {
                if printer.dropped.get() > 0 {
                    let note = format!(
                        "aqt-rig: rig.ts printed {} bytes more than the {} KiB shown",
                        printer.dropped.get(),
                        own_limits.printed >> 10
                    );
                    let _ = send.send(Message::Line(note));
                }
                let _ = send.send(Message::Done(result));
            });
        })
        .map_err(BuildError::engine)?;
    loop {
        match received.recv_timeout((deadline + GRACE).saturating_duration_since(Instant::now())) {
            Ok(Message::Line(line)) => print(&line),
            Ok(Message::Done(result)) => return result,
            Err(RecvTimeoutError::Timeout) => return Err(BuildError::late(limits)),
            Err(RecvTimeoutError::Disconnected) => {
                return Err(BuildError::engine("its thread ended"));
            }
        }
    }
}

struct Printer {
    left: Cell<usize>,
    dropped: Cell<usize>,
}

impl Printer {
    /// The part of a line that still fits, where its line break counts too.
    fn keep(&self, mut line: String) -> Option<String> {
        let left = self.left.get();
        let mut end = line.len().min(left);
        while !line.is_char_boundary(end) {
            end -= 1;
        }
        let whole = line.len() + 1;
        self.dropped.set(self.dropped.get() + whole - whole.min(end + 1).min(left));
        self.left.set(left.saturating_sub(end + 1));
        line.truncate(end);
        (left > 0).then_some(line)
    }
}

/// The folders whose paths differ from machine to machine.
struct Machine {
    repo: std::path::PathBuf,
    /// Each folder as text and as a URL, and what stands for it in a message.
    spellings: Vec<(String, &'static str)>,
    /// Each folder in lower case with slashes, as a path and as in a URL.
    paths: Vec<String>,
}

impl Machine {
    fn new(repo: &Path, home: Option<&Path>) -> Result<Self, BuildError> {
        let failed = |error| {
            BuildError::new(Reason::Engine, format!("resolve the folder of the repo: {error}"))
        };
        // An import through a link is one whose real path differs, so the repo is named by its own.
        let repo = match canonical(repo) {
            Err(error) if absent(&error) => std::path::absolute(repo).map_err(failed)?,
            other => other.map_err(failed)?,
        };
        // The resolved home goes first, since it can hold the other: /private/var/x holds /var/x on
        // macOS, where /var is a link.
        let resolved = home
            .and_then(|home| canonical(home).ok())
            .filter(|resolved| Some(resolved.as_path()) != home);
        let folders = std::iter::once((repo.as_path(), ""))
            .chain(resolved.as_deref().into_iter().chain(home).map(|home| (home, "~/")));
        let spellings = folders.flat_map(|(folder, short)| {
            [
                (folder_url(folder), short),
                (format!("{}{}", folder.display(), std::path::MAIN_SEPARATOR), short),
            ]
        });
        let paths = [Some(repo.as_path()), home].into_iter().flatten().flat_map(|folder| {
            let url = folder_url(folder);
            [
                folder.to_string_lossy().replace('\\', "/"),
                url.strip_prefix("file://").unwrap_or(&url).to_owned(),
            ]
        });
        Ok(Self {
            spellings: spellings.collect(),
            // A folder at the root, such as a home folder of /, spells as nothing and holds no path.
            paths: paths
                .map(|path| path.trim_end_matches('/').to_lowercase())
                .filter(|path| !path.is_empty())
                .collect(),
            repo,
        })
    }

    fn shorten(&self, text: &str) -> String {
        self.spellings
            .iter()
            .fold(text.to_owned(), |text, (folder, short)| text.replace(folder, short))
    }

    fn explain(&self, mut error: BuildError) -> BuildError {
        error.text = match error.reason {
            Reason::Time | Reason::Result => error.text,
            Reason::Config
            | Reason::Memory
            | Reason::Calls
            | Reason::MachinePath
            | Reason::Changed
            | Reason::Engine => {
                format!("could not run rig.ts:\n{}", self.shorten(&error.text))
            }
        };
        if let Some(problem) = &mut error.problem {
            problem.message = self.shorten(&problem.message);
        }
        error
    }

    /// The first text in the JSON `plan` that holds the path of a folder, as import.meta.dirname gives
    /// it, or as import.meta.url spells it, with a space as %20.
    fn path_in(&self, plan: &str) -> Option<String> {
        let mut rest = plan;
        while let Some(start) = rest.find('"') {
            let end = start + data::string_length(&rest[start..]);
            let literal = &rest[start..end];
            let text = serde_json::from_str(literal).unwrap_or_else(|_| literal.to_owned());
            let lower = text.replace('\\', "/").to_lowercase();
            if self.paths.iter().any(|path| holds_path(&lower, path)) {
                return Some(text);
            }
            rest = &rest[end..];
        }
        None
    }
}

/// Whether text holds path whole or as the start of a longer one, so /tmp/rig holds /tmp/rig/base but
/// not /tmp/rig-cache.
fn holds_path(text: &str, path: &str) -> bool {
    // A search prepares itself for every text, and hardly one is long enough for a path.
    text.len() >= path.len()
        && text.match_indices(path).any(|(at, _)| {
            let next = text[at + path.len()..].chars().next();
            next.is_none_or(|next| {
                !next.is_alphabetic() && !next.is_numeric() && !"-_.".contains(next)
            })
        })
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn a_path_of_this_machine_ends_at_a_path_boundary() {
        let machine = |home: &str| Machine {
            repo: "/tmp/rig".into(),
            spellings: Vec::new(),
            paths: ["/tmp/rig", home]
                .iter()
                .filter(|path| !path.is_empty())
                .map(|path| path.to_string())
                .collect(),
        };
        for (text, leaks) in [
            ("/tmp/rig", true),
            ("/tmp/rig/base", true),
            (r"\TMP\Rig\base", true),
            ("cd /tmp/rig && make", true),
            ("/tmp/rig-cache and /tmp/rig", true),
            ("/tmp/rig-cache", false),
            ("/tmp/rig.bak/x", false),
            ("/tmp/rigs", false),
            ("a \" quote and /tmp/rig", true),
        ] {
            let plan = serde_json::json!({ "a": [1, "b"], "LEAK": text }).to_string();
            assert_eq!(machine("").path_in(&plan).as_deref(), leaks.then_some(text), "{text}");
        }
    }

    #[test]
    fn a_home_folder_at_the_root_is_no_path_of_this_machine() {
        let folder = tempfile::tempdir().expect("make a folder");
        let machine =
            Machine::new(folder.path(), Some(Path::new("/"))).expect("resolve the folder");
        assert_eq!(machine.path_in(r#"{"URL":"https://example.com/"}"#), None);
    }
}
