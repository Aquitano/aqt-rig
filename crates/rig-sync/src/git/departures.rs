//! Which files on disk are not what the last commit holds. Ignore rules, index flags and a
//! repository nested in the checkout do not change the answer, since git compares the content.

use std::collections::{BTreeMap, BTreeSet, HashMap};
use std::ffi::{OsStr, OsString};
use std::fmt;
use std::fs;
use std::io;
use std::path::{Path, PathBuf};

use rig_native::process::Input;
use rig_native::{hex, is_missing, os_bytes};
use sha1::Sha1;
use sha2::{Digest, Sha256};

use super::mode::Mode;
use super::{Git, GitError, Result, With, fields, line, literal, os_name};
use crate::path::RepoPath;
use crate::source::{Revision, SyncSource};

/// Whether `id` is the blob that holds these bytes as they are, without a filter.
pub fn is_unfiltered_blob(bytes: &[u8], id: &str) -> bool {
    let header = format!("blob {}\0", bytes.len());
    let hash = if id.len() == 64 {
        hex(&Sha256::new().chain_update(header).chain_update(bytes).finalize())
    } else {
        hex(&Sha1::new().chain_update(header).chain_update(bytes).finalize())
    };
    hash == id
}

/// What the last commit has at a path.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum AtHead {
    Nothing,
    /// A file or a link.
    File,
    Submodule,
}

impl AtHead {
    fn of(mode: &[u8]) -> Self {
        match mode {
            b"000000" => Self::Nothing,
            b"160000" => Self::Submodule,
            _ => Self::File,
        }
    }
}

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

/// How the index marks a file that `git status` then says nothing about.
#[derive(Clone, Copy, Debug)]
pub struct Flagged {
    /// By `git update-index --skip-worktree`, or in a sparse checkout.
    pub is_skipped: bool,
    /// By `git update-index --assume-unchanged`.
    pub is_assumed: bool,
    /// Whether the disk holds something else than the last commit.
    pub is_changed: bool,
}

/// What the ref of a branch starts with.
const HEADS: &str = "refs/heads/";

/// Keep every read. A file imported by rig.ts can also select a profile or supply a preference.
pub type Contents = Vec<(RepoPath, Option<Vec<u8>>)>;

#[derive(Default)]
struct OnDisk {
    regular: Vec<RepoPath>,
    other: Vec<RepoPath>,
}

impl Git {
    /// Temporarily checks out a revision without changing any branch ref. Callers must first make
    /// sure the worktree is clean and restore the branch when they are done. A file that git ignores and
    /// the revision holds is this machine's own, so git then refuses and changes nothing. It writes what
    /// the revision holds, and not what `git replace` shows for it.
    pub fn checkout_detached(&self, revision: &Revision) -> Result<()> {
        let args = ["checkout", "--quiet", "--no-overwrite-ignore", "--detach", revision.as_str()];
        self.run_as_stored(args).map(|_| ())
    }

    /// Restores a branch after a temporary detached checkout, also as it is stored. The caller makes sure
    /// that there is one, since git would take a tag of this name.
    pub fn checkout_branch(&self, branch: &str) -> Result<()> {
        // Nor a file of this name, or a new branch from the one of a remote.
        let args = ["checkout", "--quiet", "--no-overwrite-ignore", branch, "--no-guess", "--"];
        self.run_as_stored(args).map(|_| ())
    }
}

impl<M: Mode> Git<M> {
    /// The commit the checkout is on, or `None` before the first one.
    pub fn head(&self) -> Result<Option<Revision>> {
        Ok(self.ask(["rev-parse", "-q", "--verify", "HEAD^{commit}"])?.map(Revision::new))
    }

    /// The branch that is checked out, or `None` for a detached HEAD. Git would shorten one that has the
    /// name of a tag to `heads/<name>`, which it checks out as a commit.
    pub fn branch(&self) -> Result<Option<String>> {
        let name = self.ask(["symbolic-ref", "--quiet", "HEAD"])?;
        Ok(name.map(|name| name.strip_prefix(HEADS).map(Into::into).unwrap_or(name)))
    }

    /// The commit a branch of this repository is on, or `None` when no branch has just this name.
    pub fn resolve_branch(&self, branch: &str) -> Result<Option<Revision>> {
        // rev-parse would also take `main~1`.
        let name = format!("{HEADS}{branch}");
        let listed = self.text(["for-each-ref", "--format=%(objectname) %(refname)", &name])?;
        let found = listed.lines().filter_map(|line| line.split_once(' '));
        Ok(found.filter(|(_, found)| *found == name).map(|(id, _)| Revision::new(id)).next())
    }

    /// Whether this is the whole id of a commit that the repository has.
    pub fn has_commit(&self, revision: &Revision) -> Result<bool> {
        let commit = format!("{revision}^{{commit}}");
        let found = self.ask(["rev-parse", "-q", "--verify", "--end-of-options", &commit])?;
        Ok(found.is_some_and(|found| found == revision.as_str()))
    }

    /// The files that a checkout from the last commit to `other`, or back, writes or removes, and what
    /// the last commit has there. It leaves the folder of a submodule as it is.
    pub fn files_between(&self, other: &Revision) -> Result<BTreeMap<RepoPath, AtHead>> {
        let args = ["diff-tree", "-r", "-z", "--no-renames", "--no-commit-id"];
        let ends = ["--end-of-options", "HEAD", other.as_str()];
        let listed = self.run(args.into_iter().chain(ends))?;
        // Each change has two fields, such as `:100644 160000 <blob> <commit> T` and the path.
        let changes: Vec<_> = fields(&listed).collect();
        let (changes, _) = changes.as_chunks::<2>();
        let files = changes.iter().filter_map(|[info, path]| {
            let mut modes = info.strip_prefix(b":")?.split(|b| *b == b' ').map(AtHead::of);
            let (here, there) = (modes.next()?, modes.next()?);
            let has_file = [here, there].contains(&AtHead::File);
            has_file.then(|| (RepoPath::new(*path), here))
        });
        Ok(files.collect())
    }

    /// The files of `among` whose entry in the index has a flag that lets git pass over what the disk
    /// holds.
    pub fn flagged(
        &self,
        among: &BTreeMap<RepoPath, AtHead>,
    ) -> Result<BTreeMap<RepoPath, Flagged>> {
        let listed = self.run(["ls-files", "-z", "-v", "--full-name"])?;
        let mut flagged: BTreeMap<_, _> = fields(&listed)
            .filter_map(|entry| {
                let (tag, path) = (entry.first()?, RepoPath::new(entry.get(2..)?));
                let is_skipped = tag.eq_ignore_ascii_case(&b'S');
                let is_assumed = tag.is_ascii_lowercase();
                ((is_skipped || is_assumed) && among.contains_key(&path))
                    .then_some((path, Flagged { is_skipped, is_assumed, is_changed: false }))
            })
            .collect();
        if flagged.is_empty() {
            return Ok(flagged);
        }
        // A sparse checkout has no file for an entry that it skips.
        let is_sparse = ["config", "--type=bool", "--get", "core.sparseCheckout"];
        let is_sparse = self.ask(is_sparse)?.is_some_and(|value| value == "true");
        let paths: Vec<_> = flagged.keys().map(literal).collect();
        let changes = self.with_index_of("HEAD", |run| {
            let status = ["status", "--porcelain=v1", "-z", "-uno", "--no-renames", "--"];
            let args = status.iter().map(OsStr::new).chain(paths.iter().map(OsString::as_os_str));
            run(&args.collect::<Vec<_>>())
        })?;
        for change in fields(&changes).filter(|entry| entry.len() > 3) {
            if let Some(found) = flagged.get_mut(&RepoPath::new(&change[3..])) {
                found.is_changed = !(is_sparse && found.is_skipped && change[1] == b'D');
            }
        }
        Ok(flagged)
    }

    /// The lock that a git command holds on the index, or one that was killed left there.
    pub fn index_lock(&self) -> Result<Option<PathBuf>> {
        let lock = self.run(["rev-parse", "--path-format=absolute", "--git-path", "index.lock"])?;
        let lock = PathBuf::from(os_name(line(&lock)));
        Ok(lock.symlink_metadata().is_ok().then_some(lock))
    }

    /// The files at or under `paths` that differ between the disk and the commit `at`, or the last one.
    /// A path that neither holds is not among them. A file of `read`, each one of `paths`, also differs
    /// when the commit does not hold what was read, since the disk may have changed since.
    pub fn departures(
        &self,
        at: Option<&Revision>,
        paths: &[RepoPath],
        read: &Contents,
    ) -> Result<Vec<Departed>> {
        let mut disk = OnDisk::default();
        for path in paths {
            self.walk(path, true, &mut disk)?;
        }
        let committed = self.committed(at.map_or("HEAD", Revision::as_str), paths)?;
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
        let mut known: BTreeSet<_> = found.iter().map(|departed| departed.path.clone()).collect();
        for (path, bytes) in read {
            if known.contains(path) {
                continue;
            }
            let how = match (bytes, committed.get(path)) {
                (Some(bytes), Some(Some(blob))) if self.is_blob(path, bytes, blob)? => continue,
                (Some(_), None) => Departure::NotInHead { ignored_by: None },
                (None, _) if !committed.keys().any(|held| held.is_or_is_in(path)) => continue,
                (Some(_), Some(_)) | (None, _) => Departure::Differs,
            };
            known.insert(path.clone());
            found.push(departed(path, how));
        }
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
                self.walk(&path.join(&os_bytes(&name)), false, disk)?;
            }
        } else {
            disk.other.push(path.clone());
        }
        Ok(())
    }

    /// The blob of each file a commit holds at or under `paths`, or `None` for a link or a repository
    /// there. What `git replace` shows in its place does not count.
    fn committed(
        &self,
        commit: &str,
        paths: &[RepoPath],
    ) -> Result<BTreeMap<RepoPath, Option<String>>> {
        if paths.is_empty() {
            return Ok(BTreeMap::new());
        }
        let args = ["ls-tree", "-z", "-r", "--end-of-options", commit, "--"].map(OsString::from);
        let output = match self.run_as_stored(args.into_iter().chain(paths.iter().map(literal))) {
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

    /// Whether git stores these bytes of a file as `blob`, as they are or by its filters.
    fn is_blob(&self, path: &RepoPath, bytes: &[u8], blob: &str) -> Result<bool> {
        if is_unfiltered_blob(bytes, blob) {
            return Ok(true);
        }
        let mut named = OsString::from("--path=");
        named.push(os_name(path.as_bytes()));
        let with = With { input: Input::Bytes(bytes.into()), ..With::default() };
        let stored = self.run_with(["hash-object".into(), "--stdin".into(), named], &with)?;
        Ok(line(&stored) == blob.as_bytes())
    }

    /// Whether the file that a commit holds at `path` is what git would store for `bytes`.
    pub fn stores(&self, at: &Revision, path: &RepoPath, bytes: &[u8]) -> Result<bool> {
        let blob = self.committed(at.as_str(), std::slice::from_ref(path))?.remove(path).flatten();
        blob.map_or(Ok(false), |blob| self.is_blob(path, bytes, &blob))
    }

    /// Whether `bytes` differ from the file of a commit in a way that a filter keeps from git. No commit
    /// can hold them then, and an update replaces them.
    pub fn hides(&self, at: &Revision, path: &RepoPath, bytes: &[u8]) -> Result<bool> {
        if !self.stores(at, path, bytes)? || self.read(at, path)?.is_some_and(|raw| raw == bytes) {
            return Ok(false);
        }
        let object = os_name(&[at.as_str().as_bytes(), b":", path.as_bytes()].concat());
        let written = self.run([OsString::from("cat-file"), "--filters".into(), object])?;
        Ok(written != bytes)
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

/// A line for git's standard input. Bare, a path that starts with a quote is read as a quoted one,
/// and one that ends in a carriage return loses it.
fn quoted(path: &Path) -> Vec<u8> {
    let bytes = os_bytes(path.as_os_str());
    let mut line = vec![b'"'];
    for &byte in &*bytes {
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
