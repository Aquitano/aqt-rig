//! Installs the extensions of the commit a checkout is on and runs them after a run. An extension
//! observes: it reads the status on its standard input, and nothing it does changes the run.

use std::cmp::Ordering;
use std::collections::BTreeSet;
use std::ffi::OsStr;
use std::fs;
use std::io::{self, ErrorKind};
use std::path::{Path, PathBuf};
use std::sync::{Arc, Mutex, PoisonError};
use std::time::Duration;

use rig_config::{Problems, RIG_FILE, Rig};
use rig_native::atomic::make_private_folder;
use rig_native::atomic::private_draft;
use rig_native::process::{Stream, Watch};
use rig_native::records::{StateError, StateFolder};
use rig_native::{hex, if_there};
use rig_state::{Event, ExtensionFailure, Moment, Remembered};
use rig_sync::{RepoPath, is_unfiltered_blob};

use sha2::{Digest, Sha256};

use crate::commits::{CommitError, Commits, Entry, Kind, write_file};
use crate::programs::{Call, CallError, Programs, Why};

/// Holds the extensions of a repo, one folder each.
pub const EXTENSIONS_FOLDER: &str = "extensions";

/// Names the command an extension follows. An aqt-rig started with it runs inside an extension, and
/// installs and runs none itself.
pub const EVENT_VARIABLE: &str = "AQT_RIG_EVENT";

/// Ends an extension, and all it started, that runs longer.
const LIMIT: Duration = Duration::from_mins(2);
const ENTRY: &str = "index.ts";
const HELPER: &str = ".rig/aqt-rig.ts";
/// How much of the end of its error output is searched for why an extension failed.
const TAIL: usize = 64 << 10;

#[derive(Debug, thiserror::Error)]
pub enum ExtensionError {
    #[error("read the commit {} is on: {source}", repo.display())]
    Read { repo: PathBuf, source: CommitError },
    #[error("{RIG_FILE} at {commit}: {problems}")]
    Config { commit: String, problems: Problems },
    #[error("install the extensions of {commit}: {source}")]
    Install { commit: String, source: InstallError },
    #[error("{} has no commit to install extensions from", .0.display())]
    NoCommit(PathBuf),
    #[error("commit {0} has no {RIG_FILE}")]
    NoConfig(String),
    /// An older install, or what is left of one, stayed beside the current one, which is the commit's.
    #[error("{}: {source}", path.display())]
    NotRemoved { path: PathBuf, source: io::Error },
    #[error(transparent)]
    State(#[from] StateError),
    #[error("{}: {source}", path.display())]
    Io { path: PathBuf, source: io::Error },
}

#[derive(Debug, thiserror::Error)]
pub enum InstallError {
    #[error(transparent)]
    Commit(#[from] CommitError),
    #[error("write {HELPER}: {0}")]
    Helper(String),
    #[error(transparent)]
    Io(#[from] io::Error),
}

type Result<T, E = ExtensionError> = std::result::Result<T, E>;

/// Holds one folder for each install, laid out as the repo is, with `extensions/` and
/// `.rig/aqt-rig.ts`, so a relative import resolves as it does in an editor.
fn installs(folder: &StateFolder) -> PathBuf {
    folder.path().join("extensions")
}

/// The lock of a run that installs and runs extensions, so no other run removes an install that one
/// still runs from.
pub fn extensions_lock(folder: &StateFolder) -> PathBuf {
    folder.path().join("extensions.lock")
}

/// Another folder under `extensions/`, or one without `index.ts`, holds helpers that extensions
/// import.
fn is_name(name: &str) -> bool {
    let plain = |b: u8| b.is_ascii_lowercase() || b.is_ascii_digit();
    name.bytes().next().is_some_and(plain) && name.bytes().all(|b| plain(b) || b == b'-')
}

/// Whether the commit that `repo` is on has an extension.
pub fn has_extension(repo: &Path) -> Result<bool> {
    let failed = |source| ExtensionError::Read { repo: repo.into(), source };
    let Some((commits, head)) = Commits::checked_out(repo).map_err(failed)? else {
        return Ok(false);
    };
    let entries = commits.entries(&head, Some(EXTENSIONS_FOLDER)).map_err(failed)?;
    Ok(entries.iter().filter(|entry| entry.kind.is_file()).any(|entry| {
        let path = std::str::from_utf8(entry.path.as_bytes()).unwrap_or_default();
        matches!(path.split('/').collect::<Vec<_>>()[..], [_, name, ENTRY] if is_name(name))
    }))
}

/// Makes the install match the commit that `repo` is on, and records the commit. The files come from
/// git and never from the working tree, and are written again only when the folder of extensions
/// changed, the helper did, or an installed file is no longer what the commit has. A commit without
/// extensions removes the install. The previous install stays as it is when there is no commit, when its
/// `rig.yaml` is missing or wrong, and when this fails. Then the error says why, and nothing may run from
/// it, since nobody compared it with the commit. Only [`ExtensionError::NotRemoved`] comes with an install
/// that is the commit's. A wrong `rig.yaml` is no error when the install already has the files of the
/// commit, so an extension can still tell the owner that sync stopped.
///
/// `helper` gives the text of `.rig/aqt-rig.ts` for a folder with extensions.
pub fn install_extensions(
    folder: &StateFolder,
    repo: &Path,
    helper: &dyn Fn(&Path) -> Result<String, String>,
) -> Result<()> {
    let failed = |source| ExtensionError::Read { repo: repo.into(), source };
    let checked_out = Commits::checked_out(repo).map_err(failed)?;
    let installed = rig_state::load(folder)?.extensions;
    // A machine without an install has none to keep from running.
    let has_none = installed.is_none();
    let unless_none = |why| if has_none { Ok(()) } else { Err(why) };
    let Some((commits, head)) = checked_out else {
        return unless_none(ExtensionError::NoCommit(repo.into()));
    };
    let at = installs(folder);
    let entries = commits.entries(&head, Some(EXTENSIONS_FOLDER)).map_err(failed)?;
    let files = sum_of(&entries);
    let whole = installed.filter(|installed| {
        let install = at.join(&installed.folder);
        (installed.commit == head || installed.files == files)
            && read_installed(&install, &RepoPath::new(HELPER.as_bytes()))
                .is_ok_and(|(text, _)| helper(&install).is_ok_and(|now| now.as_bytes() == text))
            && holds(&install, &entries)
    });
    if let Some(installed) = whole.as_ref().filter(|installed| installed.commit == head) {
        return remove_others(&at, &installed.folder);
    }
    let rig = commits.entries(&head, Some(RIG_FILE)).map_err(failed)?;
    let Some(rig) = rig.first() else { return unless_none(ExtensionError::NoConfig(head)) };
    let data = commits.contents([rig]).map_err(failed)?.remove(&rig.object);
    let data = data.ok_or_else(|| failed(CommitError::NoContent(RIG_FILE.into())))?;
    let (_, problems) = Rig::parse(&data);
    if !problems.is_empty() {
        return match whole {
            Some(_) => Ok(()),
            None => Err(ExtensionError::Config { commit: head, problems }),
        };
    }
    if entries.is_empty() {
        return remove(folder);
    }
    let install = match whole {
        Some(installed) => installed.folder,
        None => unpack(&commits, &head, &entries, &at, helper)
            .map_err(|source| ExtensionError::Install { commit: head.clone(), source })?,
    };
    rig_state::update(folder, |state| {
        let installed = state.extensions.get_or_insert_default();
        (installed.commit, installed.files) = (head, files);
        installed.folder.clone_from(&install);
    })?;
    remove_others(&at, &install)
}

/// The editor helper can summarize a whole folder, hiding extra entry points.
fn only_installed_files(install: &Path, entries: &[Entry]) -> io::Result<bool> {
    let mut want: BTreeSet<_> = entries.iter().map(|e| e.path.local(install)).collect();
    want.insert(install.join(HELPER));
    let mut folders = vec![install.to_owned()];
    while let Some(folder) = folders.pop() {
        for item in fs::read_dir(folder)? {
            let item = item?;
            if item.file_type()?.is_dir() {
                folders.push(item.path());
            } else if !want.remove(&item.path()) {
                return Ok(false);
            }
        }
    }
    Ok(want.is_empty())
}

/// Whether an install still has exactly the entries of the commit and the helper.
fn holds(install: &Path, entries: &[Entry]) -> bool {
    entries.iter().all(|Entry { kind, object, path }| {
        read_installed(install, path).is_ok_and(|(data, is_script)| {
            is_unfiltered_blob(&data, object)
                && (cfg!(windows) || is_script == (*kind == Kind::Script))
        })
    }) && only_installed_files(install, entries).unwrap_or(false)
}

/// Reads a file of an install, and whether it is executable. An install has no links, so one on the way is
/// an error.
fn read_installed(install: &Path, file: &RepoPath) -> io::Result<(Vec<u8>, bool)> {
    let path = file.local(install);
    let folders = path.ancestors().skip(1).take_while(|folder| folder.starts_with(install));
    for folder in folders {
        if !fs::symlink_metadata(folder)?.is_dir() {
            return Err(ErrorKind::NotADirectory.into());
        }
    }
    let info = fs::symlink_metadata(&path)?;
    if !info.is_file() {
        return Err(ErrorKind::InvalidInput.into());
    }
    #[cfg(unix)]
    let is_script = std::os::unix::fs::PermissionsExt::mode(&info.permissions()) & 0o100 != 0;
    #[cfg(not(unix))]
    let is_script = false;
    Ok((fs::read(&path)?, is_script))
}

/// A hash of the mode, object and path of each entry, as the Go program makes it.
fn sum_of(entries: &[Entry]) -> String {
    let mut sum = Sha256::new();
    for Entry { kind, object, path } in entries {
        sum.update(format!("{} {object} ", kind.mode()));
        sum.update(path.as_bytes());
        sum.update([0]);
    }
    hex(&sum.finalize())
}

/// Writes an install beside the live one and returns the name of its folder. The live one stays whole
/// whatever goes wrong here.
fn unpack(
    commits: &Commits,
    head: &str,
    entries: &[Entry],
    at: &Path,
    helper: &dyn Fn(&Path) -> Result<String, String>,
) -> Result<String, InstallError> {
    const PREFIX: &str = ".install-";
    make_private_folder(at)?;
    let draft = private_draft(PREFIX, at)?;
    commits.write_files(entries, draft.path())?;
    let text = helper(draft.path()).map_err(InstallError::Helper)?;
    write_file(&draft.path().join(HELPER), text.as_bytes(), false)?;
    let name = draft.path().file_name().unwrap_or_default().to_string_lossy();
    let name = format!("{head}-{}", name.trim_start_matches(PREFIX));
    fs::rename(draft.path(), at.join(&name))?;
    // It has another name now.
    let _ = draft.keep();
    Ok(name)
}

fn remove(folder: &StateFolder) -> Result<()> {
    if rig_state::load(folder)?.extensions.is_some() {
        rig_state::update(folder, |state| state.extensions = None)?;
    }
    let path = installs(folder);
    let removed = if_there(fs::remove_dir_all(&path)).map(drop);
    removed.map_err(|source| ExtensionError::Io { path, source })
}

/// Removes every other install, and what a run that was cut off left behind.
fn remove_others(at: &Path, install: &str) -> Result<()> {
    let failed = |source| ExtensionError::NotRemoved { path: at.into(), source };
    let mut result = Ok(());
    for entry in fs::read_dir(at).map_err(failed)? {
        let entry = entry.map_err(failed)?;
        if entry.file_name() != install {
            let path = entry.path();
            let is_folder = entry.file_type().is_ok_and(|kind| kind.is_dir());
            let removed =
                if is_folder { fs::remove_dir_all(&path) } else { fs::remove_file(&path) };
            result =
                result.and(removed.map_err(|source| ExtensionError::NotRemoved { path, source }));
        }
    }
    result
}

/// Where the node is looked for that extensions run with.
pub struct NodeSearch<'a> {
    pub programs: &'a dyn Programs,
    pub folder: &'a StateFolder,
    pub home: &'a Path,
    pub repo: &'a Path,
    /// aqt-rig's own Node, for a tool path without one that runs TypeScript. A system that aqt-rig
    /// downloads no Node for has none.
    pub own: Option<&'a Path>,
}

#[derive(Debug, thiserror::Error)]
pub enum NodeError {
    #[error(
        "extensions need node 22.18 or later (23.6 or later on node 23) on the tool path{why}{}",
        if *.can_download { "; aqt-rig tools downloads one for this checkout" } else { "" }
    )]
    None { why: NoNode, can_download: bool },
    #[error("interrupted before it started")]
    Interrupted,
    #[error("{}: {source}", path.display())]
    Io { path: PathBuf, source: io::Error },
}

/// Why the node of the tool path runs no extension.
#[derive(Debug, thiserror::Error)]
pub enum NoNode {
    #[error("; found none")]
    Missing,
    #[error("; found {version} at {}", path.display())]
    Unfit { version: String, path: PathBuf },
    #[error(": {0}")]
    Broken(CallError),
}

impl NodeSearch<'_> {
    /// The first node on the tool path when it runs TypeScript, else aqt-rig's own when that does. Each
    /// is asked where the installs are, so the shim of a version manager answers as it does there.
    pub fn find(&self) -> Result<PathBuf, NodeError> {
        let at = installs(self.folder);
        make_private_folder(&at).map_err(|source| NodeError::Io { path: at.clone(), source })?;
        let why = match self.programs.find("node") {
            Some(node) => match self.refusal(&at, &node)? {
                None => return Ok(node),
                Some(why) => why,
            },
            None => NoNode::Missing,
        };
        match self.own {
            Some(own) if self.refusal(&at, own)?.is_none() => Ok(own.into()),
            own => Err(NodeError::None { why, can_download: own.is_some() }),
        }
    }

    /// Why a node cannot run TypeScript. No version manager installs one to answer.
    fn refusal(&self, at: &Path, node: &Path) -> Result<Option<NoNode>, NodeError> {
        let mut call = Call::new(node, ["--version"]).within(Some(LIMIT));
        call.folder = Some(at);
        call.variables = self.variables();
        call.variables.push(("MISE_AUTO_INSTALL", "false".as_ref()));
        call.variables.push(("MISE_NOT_FOUND_AUTO_INSTALL", "false".as_ref()));
        match self.programs.run(&call) {
            Ok(version) => {
                let version = String::from_utf8_lossy(&version).trim().to_owned();
                let fits = runs_typescript(&version);
                Ok((!fits).then(|| NoNode::Unfit { version, path: node.into() }))
            }
            Err(CallError { why: Why::Interrupted | Why::NotStarted, .. }) => {
                Err(NodeError::Interrupted)
            }
            Err(error) => Ok(Some(NoNode::Broken(error))),
        }
    }

    fn variables(&self) -> Vec<(&'static str, &OsStr)> {
        vec![("HOME", self.home.as_os_str()), ("DOTFILES", self.repo.as_os_str())]
    }
}

/// Whether the version that `node --version` prints runs `.ts` files.
fn runs_typescript(version: &str) -> bool {
    let parts = version.strip_prefix('v').unwrap_or(version).split('.').map(str::parse::<u32>);
    let Ok(parts) = parts.collect::<Result<Vec<_>, _>>() else { return false };
    match parts[..] {
        [23, minor, _] => minor >= 6,
        [major, minor, _] => (major, minor).cmp(&(22, 18)) != Ordering::Less,
        _ => false,
    }
}

/// What the installed extensions run with.
pub struct ExtensionRun<'a> {
    pub node: NodeSearch<'a>,
    /// The commands the run was, in order. A sync that also upgraded was two.
    pub events: &'a [Event],
    /// What `status --json` prints.
    pub status: &'a [u8],
    pub now: &'a dyn Fn() -> Moment,
    /// Gets what the extensions print.
    pub output: Watch,
}

impl ExtensionRun<'_> {
    /// Runs each installed extension in the order of their names, once for each event, and saves and
    /// returns the ones that failed. After an interrupt none starts. An error is a state or an install
    /// that cannot be read.
    pub fn run(&self) -> Result<Vec<ExtensionFailure>> {
        let folder = self.node.folder;
        let Some(installed) = rig_state::load(folder)?.extensions else { return Ok(Vec::new()) };
        let at = installs(folder).join(&installed.folder).join(EXTENSIONS_FOLDER);
        let names = names_in(&at)?;
        let mut failures = Vec::new();
        if !names.is_empty() {
            let node = self.node.find().map_err(|error| error.to_string());
            for event in self.events {
                for name in &names {
                    let ran = node
                        .as_ref()
                        .map_err(String::clone)
                        .and_then(|node| self.start(node, *event, &at.join(name)));
                    if let Err(error) = ran {
                        let error = error.split_whitespace().collect::<Vec<_>>().join(" ");
                        let (name, event, at) = (name.clone(), *event, (self.now)());
                        failures.push(ExtensionFailure { name, event, error, at });
                    }
                }
            }
        }
        let failed = failures.iter().cloned().map(Remembered::Read).collect();
        rig_state::update(folder, |state| {
            let same = state.extensions.as_mut().filter(|now| now.commit == installed.commit);
            if let Some(now) = same {
                now.failed = failed;
            }
        })?;
        Ok(failures)
    }

    fn start(&self, node: &Path, event: Event, at: &Path) -> Result<(), String> {
        let tail = Arc::new(Mutex::new(Vec::new()));
        let (kept, output) = (Arc::clone(&tail), Arc::clone(&self.output));
        let args = ["--disable-warning=ExperimentalWarning", ENTRY];
        let mut call = Call::new(node, args).within(Some(LIMIT));
        call.folder = Some(at);
        call.variables = self.node.variables();
        call.variables.push((EVENT_VARIABLE, event.name().as_ref()));
        call.input = self.status;
        call.watch = Some(Arc::new(move |stream, bytes| {
            output(stream, bytes);
            if stream == Stream::Stderr {
                let mut kept = kept.lock().unwrap_or_else(PoisonError::into_inner);
                kept.extend_from_slice(bytes);
                let over = kept.len().saturating_sub(TAIL);
                kept.drain(..over);
            }
        }));
        let Err(CallError { why, .. }) = self.node.programs.run(&call) else { return Ok(()) };
        let tail = tail.lock().unwrap_or_else(PoisonError::into_inner);
        Err(match (&why, last_message(&String::from_utf8_lossy(&tail))) {
            (Why::Exit(_) | Why::Other(_), Some(message)) => format!("{why}: {message}"),
            (
                Why::Exit(_)
                | Why::Other(_)
                | Why::Deadline(_)
                | Why::Interrupted
                | Why::NotStarted
                | Why::NotFound(_),
                _,
            ) => why.to_string(),
        })
    }
}

/// The extensions of an install, sorted by name.
fn names_in(at: &Path) -> Result<Vec<String>> {
    let failed = |source| ExtensionError::Io { path: at.into(), source };
    let mut names = BTreeSet::new();
    for entry in fs::read_dir(at).map_err(failed)? {
        let entry = entry.map_err(failed)?;
        let is_folder = entry.file_type().map_err(failed)?.is_dir();
        let has_entry = || {
            let entry = fs::symlink_metadata(entry.path().join(ENTRY));
            entry.is_ok_and(|entry| entry.is_file())
        };
        if let Ok(name) = entry.file_name().into_string()
            && is_name(&name)
            && is_folder
            && has_entry()
        {
            names.insert(name);
        }
    }
    Ok(names.into_iter().collect())
}

/// Why Node stopped. It prints the message of an error, its stack, properties and cause indented below
/// that, a `}` that closes the properties, and its own version. So the last line that is none of these
/// is the message of an error, or else what the extension printed last.
fn last_message(stderr: &str) -> Option<&str> {
    let mut lines = stderr.split('\n').rev().map(|line| line.trim_end_matches([' ', '\t', '\r']));
    lines.find(|line| {
        !line.is_empty()
            && *line != "}"
            && !line.starts_with([' ', '\t'])
            && !line.starts_with("Node.js v")
    })
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn node_runs_typescript_from_22_18_and_on_23_from_23_6() {
        for (version, runs) in [
            ("v22.17.1", false),
            ("v22.18.0", true),
            ("v23.5.0", false),
            ("v23.6.0", true),
            ("24.0.0", true),
            ("v24.0", false),
            ("v24.0.0-nightly", false),
            ("", false),
        ] {
            assert_eq!(runs_typescript(version), runs, "{version}");
        }
    }

    #[test]
    fn the_message_of_an_error_is_why_node_stopped() {
        let crash = "    at first (x.ts:1)\nfile:///x.ts:3\n    throw 1\n\nError: no hub\n    at x.ts:3 {\n  code: 'E'\n}\n\nNode.js v24.1.0\n";
        assert_eq!(last_message(crash), Some("Error: no hub"));
        assert_eq!(last_message("said this\r\n\n"), Some("said this"));
        assert_eq!(last_message("  only a stack\n"), None);
    }
}
