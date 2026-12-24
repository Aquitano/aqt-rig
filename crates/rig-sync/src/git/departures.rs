//! Which files on disk are not what the last commit holds. Ignore rules, index flags and a
//! repository nested in the checkout do not change the answer, since git compares the content.

use std::collections::{BTreeMap, BTreeSet, HashMap};
use std::ffi::OsString;
use std::fmt;
use std::fs;
use std::io;
use std::path::Path;

use rig_native::process::Input;

use super::mode::Mode;
use super::{Git, GitError, Result, With, fields, literal};
use crate::path::RepoPath;
use crate::source::Revision;

/// A file that is not what the last commit holds at its path.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Departed {
    pub path: RepoPath,
    pub how: Departure,
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub enum Departure {
    NotInHead {
        /// The rule that hides the file from `git add`.
        ignored_by: Option<IgnoreRule>,
    },
    Differs,
    /// A link, or something else that is neither a file nor a folder.
    NotRegular,
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub struct IgnoreRule {
    /// The file that holds the rule, as git names it.
    pub source: String,
    pub line: u32,
    pub pattern: String,
}

impl fmt::Display for Departed {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        let Self { path, how } = self;
        match how {
            Departure::NotInHead { ignored_by: None } => write!(f, "{path} is not in HEAD"),
            Departure::NotInHead { ignored_by: Some(IgnoreRule { source, line, pattern }) } => {
                write!(f, "{path} is not in HEAD and ignored by {source}:{line} ({pattern})")
            }
            Departure::Differs => write!(f, "{path} differs from HEAD"),
            Departure::NotRegular => write!(f, "{path} is not a regular file"),
        }
    }
}

#[derive(Default)]
struct OnDisk {
    regular: Vec<RepoPath>,
    other: Vec<RepoPath>,
}

impl<M: Mode> Git<M> {
    /// The commit the checkout is on, or `None` before the first one.
    pub fn head(&self) -> Result<Option<Revision>> {
        Ok(self.ask(["rev-parse", "-q", "--verify", "HEAD^{commit}"])?.map(Revision::new))
    }

    /// The branch that is checked out, or `None` for a detached HEAD.
    pub fn branch(&self) -> Result<Option<String>> {
        self.ask(["symbolic-ref", "--quiet", "--short", "HEAD"])
    }

    /// The commit a branch of this repository is on.
    pub fn resolve_branch(&self, branch: &str) -> Result<Revision> {
        self.resolve(&format!("refs/heads/{branch}"))
    }

    /// Temporarily checks out a revision without changing any branch ref. Callers must first make
    /// sure the worktree is clean and restore the branch when they are done. A file that git ignores and
    /// the revision holds is this machine's own, so git then refuses and changes nothing.
    pub fn checkout_detached(&self, revision: &Revision) -> Result<()> {
        self.run(["checkout", "--quiet", "--no-overwrite-ignore", "--detach", revision.as_str()])
            .map(|_| ())
    }

    /// Restores a branch after a temporary detached checkout.
    pub fn checkout_branch(&self, branch: &str) -> Result<()> {
        self.run(["checkout", "--quiet", "--no-overwrite-ignore", branch]).map(|_| ())
    }

    /// Takes back what a checkout from the last commit to `other` wrote before it was cut off: every file
    /// that is as `other` has it and not as the last commit does. Git may have written its index too, so
    /// that forgets those files first. It returns the files the checkout may have written and that still
    /// differ from the last commit. Any other change is not of the checkout.
    pub fn undo_partial_checkout(&self, other: &Revision) -> Result<Vec<RepoPath>> {
        let args = ["diff-tree", "-r", "-z", "--no-renames", "--no-commit-id"];
        let ends = ["--end-of-options", "HEAD", other.as_str()];
        let listed = self.run(args.into_iter().chain(ends))?;
        // Each change has two fields, such as `:100644 160000 <blob> <commit> T` and the path. A checkout
        // leaves the folder of a submodule as it is.
        let changes: Vec<_> = fields(&listed).collect();
        let (changes, _) = changes.as_chunks::<2>();
        let is_file =
            |modes: &[u8]| !modes.split(|b| b" :".contains(b)).any(|mode| mode == b"160000");
        let paths: Vec<_> = changes
            .iter()
            .filter(|[modes, _]| is_file(modes))
            .map(|[_, path]| RepoPath::new(*path))
            .collect();
        if paths.is_empty() {
            return Ok(Vec::new());
        }
        let mut disk = OnDisk::default();
        for path in &paths {
            self.walk(path, true, &mut disk)?;
        }
        let blobs = self.blobs(&disk.regular)?;
        let on_disk: HashMap<_, _> = disk.regular.iter().zip(blobs).collect();
        let theirs = self.committed(other.as_str(), &paths)?;
        let ours = self.committed("HEAD", &paths)?;
        let is_written = |path: &&RepoPath| {
            let holds = on_disk.get(path);
            !disk.other.contains(path)
                && holds == theirs.get(path).and_then(Option::as_ref)
                && holds != ours.get(path).and_then(Option::as_ref)
        };
        let (back, new): (Vec<_>, Vec<_>) =
            paths.iter().filter(is_written).partition(|path| ours.contains_key(path));
        let at_head = |command: &'static str, paths: &[&RepoPath]| {
            if paths.is_empty() {
                return Ok(());
            }
            let input = paths.iter().flat_map(|path| [path.as_bytes(), b"\0"]).collect::<Vec<_>>();
            let with = With { input: Input::Bytes(input.concat()), ..With::default() };
            let args = ["--literal-pathspecs", command, "--quiet", "HEAD"];
            let from = ["--pathspec-from-file=-", "--pathspec-file-nul"];
            self.run_with(args.into_iter().chain(from), &with).map(drop)
        };
        at_head("reset", &new)?;
        for path in new {
            let path = path.local(&self.root);
            fs::remove_file(&path).map_err(|source| GitError::File { path, source })?;
        }
        at_head("checkout", &back)?;
        let written: BTreeSet<_> = paths.iter().collect();
        let mut left = self.changes()?;
        left.retain(|change| written.contains(&change.path));
        Ok(left.into_iter().map(|change| change.path).collect())
    }

    /// The files at or under `paths` that differ between the disk and the last commit. A path that
    /// neither holds is not among them.
    pub fn departures(&self, paths: &[RepoPath]) -> Result<Vec<Departed>> {
        let mut disk = OnDisk::default();
        for path in paths {
            self.walk(path, true, &mut disk)?;
        }
        let committed = self.committed("HEAD", paths)?;
        let blobs = self.blobs(&disk.regular)?;
        let departed = |path: &RepoPath, how| Departed { path: path.clone(), how };
        let mut found: Vec<_> =
            disk.other.iter().map(|path| departed(path, Departure::NotRegular)).collect();
        for (path, blob) in disk.regular.iter().zip(&blobs) {
            match committed.get(path) {
                None => found.push(departed(path, Departure::NotInHead { ignored_by: None })),
                Some(held) if held.as_ref() != Some(blob) => {
                    found.push(departed(path, Departure::Differs));
                }
                Some(_) => {}
            }
        }
        let on_disk: BTreeSet<_> = disk.regular.iter().chain(&disk.other).collect();
        let gone = committed.keys().filter(|path| !on_disk.contains(path));
        found.extend(gone.map(|path| departed(path, Departure::Differs)));
        self.name_rules(paths, &mut found);
        Ok(found)
    }

    fn walk(&self, path: &RepoPath, is_named: bool, disk: &mut OnDisk) -> Result<()> {
        let local = path.local(&self.root);
        let failed = |source| GitError::File { path: local.clone(), source };
        let info = match fs::symlink_metadata(&local) {
            Ok(info) => info,
            Err(error) if is_named && is_missing(&error) => return Ok(()),
            Err(error) => return Err(failed(error)),
        };
        if info.is_file() {
            disk.regular.push(path.clone());
        } else if info.is_dir() {
            let entries = fs::read_dir(&local).and_then(Iterator::collect::<io::Result<Vec<_>>>);
            let mut names: Vec<_> =
                entries.map_err(failed)?.iter().map(fs::DirEntry::file_name).collect();
            names.sort();
            for name in names {
                self.walk(&path.join(&name_bytes(name)), false, disk)?;
            }
        } else {
            disk.other.push(path.clone());
        }
        Ok(())
    }

    /// The blob of each file a commit holds at or under `paths`, or `None` for a link or a repository
    /// there.
    fn committed(
        &self,
        commit: &str,
        paths: &[RepoPath],
    ) -> Result<BTreeMap<RepoPath, Option<String>>> {
        if paths.is_empty() {
            return Ok(BTreeMap::new());
        }
        let args = ["ls-tree", "-z", "-r", "--end-of-options", commit, "--"].map(OsString::from);
        let output = match self.run(args.into_iter().chain(paths.iter().map(literal))) {
            Ok(output) => output,
            Err(_) if self.head().is_ok_and(|head| head.is_none()) => return Ok(BTreeMap::new()),
            Err(error) => return Err(error),
        };
        Ok(fields(&output)
            .filter_map(|entry| {
                let tab = entry.iter().position(|byte| *byte == b'\t')?;
                let (info, path) = entry.split_at(tab);
                let info = String::from_utf8_lossy(info);
                let mut info = info.split(' ');
                let is_file = matches!(info.next(), Some("100644" | "100755"));
                let blob = info.nth(1).filter(|_| is_file).map(String::from);
                Some((RepoPath::new(path.get(1..)?), blob))
            })
            .collect())
    }

    /// The blobs git would make of files on disk, filters included.
    fn blobs(&self, files: &[RepoPath]) -> Result<Vec<String>> {
        if files.is_empty() {
            return Ok(Vec::new());
        }
        // Git reads these paths from the root of the worktree, whatever folder -C names.
        let failed = |source| GitError::File { path: self.root.clone(), source };
        let root = std::path::absolute(&self.root).map_err(failed)?;
        let input = files.iter().flat_map(|file| quoted(&file.local(&root))).collect();
        let with = With { input: Input::Bytes(input), ..With::default() };
        let output = self.run_with(["hash-object", "--stdin-paths"], &with)?;
        let output = String::from_utf8_lossy(&output);
        let blobs: Vec<_> = output.split_whitespace().map(String::from).collect();
        if blobs.len() == files.len() {
            Ok(blobs)
        } else {
            Err(GitError::Unreadable { command: "hash-object".into(), output: output.into() })
        }
    }

    /// Names the rule that ignores each file that is not in HEAD. The rules only word a message, so
    /// a git that fails here names none.
    fn name_rules(&self, paths: &[RepoPath], found: &mut [Departed]) {
        if !found.iter().any(|departed| matches!(departed.how, Departure::NotInHead { .. })) {
            return;
        }
        let rules = self.rules(paths).unwrap_or_default();
        for Departed { path, how } in found {
            match how {
                Departure::NotInHead { ignored_by } => *ignored_by = rules.get(path).cloned(),
                Departure::Differs | Departure::NotRegular => {}
            }
        }
    }

    fn rules(&self, paths: &[RepoPath]) -> Result<HashMap<RepoPath, IgnoreRule>> {
        let list = ["ls-files", "-z", "--others", "--ignored", "--exclude-standard", "--"];
        let list = list.map(OsString::from).into_iter().chain(paths.iter().map(literal));
        let ignored = self.run(list)?;
        if ignored.is_empty() {
            return Ok(HashMap::new());
        }
        let with = With { input: Input::Bytes(ignored), ..With::default() };
        let output = self.run_with(["check-ignore", "--verbose", "-z", "--stdin"], &with)?;
        let fields: Vec<_> = fields(&output).collect();
        let text = |bytes: &[u8]| String::from_utf8_lossy(bytes).into_owned();
        Ok(fields
            .as_chunks::<4>()
            .0
            .iter()
            .filter_map(|[source, line, pattern, path]| {
                let line = text(line).parse().ok()?;
                let rule = IgnoreRule { source: text(source), line, pattern: text(pattern) };
                (!pattern.starts_with(b"!")).then(|| (RepoPath::new(*path), rule))
            })
            .collect())
    }
}

fn is_missing(error: &io::Error) -> bool {
    matches!(error.kind(), io::ErrorKind::NotFound | io::ErrorKind::NotADirectory)
}

#[cfg(unix)]
fn name_bytes(name: OsString) -> Vec<u8> {
    std::os::unix::ffi::OsStringExt::into_vec(name)
}

#[cfg(not(unix))]
fn name_bytes(name: OsString) -> Vec<u8> {
    name.to_string_lossy().into_owned().into_bytes()
}

/// A line for git's standard input. Bare, a path that starts with a quote is read as a quoted one,
/// and one that ends in a carriage return loses it.
fn quoted(path: &Path) -> Vec<u8> {
    let bytes = name_bytes(path.as_os_str().to_owned());
    let mut line = vec![b'"'];
    for byte in bytes {
        match byte {
            b'\\' if cfg!(windows) => line.push(b'/'),
            b'"' | b'\\' => line.extend([b'\\', byte]),
            0x20..0x7f => line.push(byte),
            _ => line.extend(format!("\\{byte:03o}").bytes()),
        }
    }
    line.extend(b"\"\n");
    line
}
