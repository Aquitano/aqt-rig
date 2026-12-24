//! Reads what commits of a config repo hold, never its working tree.

use std::collections::HashMap;
use std::ffi::{OsStr, OsString};
use std::fs;
use std::io::{self, ErrorKind};
use std::panic::resume_unwind;
use std::path::{Component, Path, PathBuf};
use std::thread;

use rig_native::atomic::make_private_folder;
use rig_sync::{Git, GitError, RepoPath};

#[derive(Debug, thiserror::Error)]
pub enum CommitError {
    #[error(transparent)]
    Git(#[from] GitError),
    #[error("git {command} printed something else than expected")]
    Unreadable { command: &'static str },
    #[error("git cannot read {0}")]
    BrokenRef(String),
    #[error("commit {0} is not in the repo")]
    NoCommit(String),
    #[error("{path} is {kind}, not a file")]
    NotAFile { path: RepoPath, kind: &'static str },
    #[error("{0:?} is not a path inside the repo")]
    Outside(RepoPath),
    #[error("git has no content for {0}")]
    NoContent(RepoPath),
    #[error("{}: {source}", path.display())]
    Io { path: PathBuf, source: io::Error },
}

pub(crate) type Result<T, E = CommitError> = std::result::Result<T, E>;

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(crate) enum Kind {
    File,
    /// A file that git records as executable.
    Script,
    Link,
    Submodule,
    /// Nothing, as in the new state of a deleted path.
    Absent,
}

impl Kind {
    fn of_mode(mode: &str) -> Option<Self> {
        Some(match mode {
            "100644" => Self::File,
            "100755" => Self::Script,
            "120000" => Self::Link,
            "160000" => Self::Submodule,
            "000000" => Self::Absent,
            _ => return None,
        })
    }

    pub fn is_file(self) -> bool {
        match self {
            Self::File | Self::Script => true,
            Self::Link | Self::Submodule | Self::Absent => false,
        }
    }

    pub fn name(self) -> &'static str {
        match self {
            Self::File | Self::Script => "a file",
            Self::Link => "a link",
            Self::Submodule => "a submodule",
            Self::Absent => "nothing",
        }
    }
}

/// A path in a commit. Folders are not listed.
#[derive(Clone, Debug)]
pub(crate) struct Entry {
    pub kind: Kind,
    pub object: String,
    pub path: RepoPath,
}

/// A path that differs between two commits. A rename is two of them.
pub(crate) struct Change {
    pub path: RepoPath,
    pub before: Kind,
    pub after: Kind,
}

pub(crate) struct Commits {
    git: Git,
    variables: Vec<(&'static str, OsString)>,
}

impl Commits {
    /// The repo that git finds from `folder`.
    pub fn around(folder: &Path) -> Self {
        // Only sync uses the branch and ssh-keygen.
        Self { git: Git::new(folder.into(), String::new(), None), variables: Vec::new() }
    }

    /// The checkout in `folder` itself and the commit it is on, or `None` when `folder` has no .git of
    /// its own or its branch no commit yet. Reading fetches no object a partial clone left out.
    pub fn checked_out(folder: &Path) -> Result<Option<(Self, String)>> {
        let dot = folder.join(".git");
        match fs::symlink_metadata(&dot) {
            Ok(_) => {}
            Err(error) if error.kind() == ErrorKind::NotFound => return Ok(None),
            Err(source) => return Err(CommitError::Io { path: dot, source }),
        }
        let variables = vec![
            ("GIT_DIR", dot.into()),
            ("GIT_CEILING_DIRECTORIES", folder.parent().unwrap_or(folder).into()),
            ("GIT_NO_LAZY_FETCH", "1".into()),
        ];
        let commits = Self { variables, ..Self::around(folder) };
        if let Some(head) = commits.branch_head() {
            return Ok(Some((commits, head)));
        }
        let Some(head) = commits.head()? else { return Ok(None) };
        let [commit] = &commits.look(&[format!("{head}^{{commit}}")])?[..] else {
            return Err(CommitError::Unreadable { command: "cat-file" });
        };
        if commit.is_none() {
            return Err(CommitError::NoCommit(head));
        }
        Ok(Some((commits, head)))
    }

    fn ask<A: AsRef<OsStr>>(&self, args: &[A]) -> Result<Vec<u8>, GitError> {
        self.ask_with(args, Vec::new())
    }

    fn ask_with<A: AsRef<OsStr>>(&self, args: &[A], input: Vec<u8>) -> Result<Vec<u8>, GitError> {
        let args: Vec<_> = args.iter().map(AsRef::as_ref).collect();
        self.git.question(&args, &self.variables, input)
    }

    fn text(&self, args: &[&str]) -> Result<String, GitError> {
        Ok(String::from_utf8_lossy(&self.ask(args)?).trim().to_owned())
    }

    /// The commit of the branch that is checked out, in the one question that answers most runs.
    fn branch_head(&self) -> Option<String> {
        let format = "--format=%(HEAD) %(objecttype) %(objectname)";
        let listed = self.text(&["for-each-ref", format, "refs/heads"]).ok()?;
        listed.lines().find_map(|line| line.strip_prefix("* commit ").map(str::to_owned))
    }

    /// The commit HEAD names. Its branch is looked up by its exact name, so no tag stands in for one
    /// without a commit, and a branch that git cannot read is an error rather than a new one.
    fn head(&self) -> Result<Option<String>> {
        let branch = match self.text(&["symbolic-ref", "-q", "HEAD"]) {
            Ok(branch) => branch,
            Err(GitError::Failed { code: 1, .. }) => {
                let shown = self.text(&["show-ref", "--verify", "HEAD"])?;
                return Ok(shown.split(' ').next().map(str::to_owned));
            }
            Err(error) => return Err(error.into()),
        };
        let format = "--format=%(refname) %(objectname)";
        let listed = self.text(&["for-each-ref", format, &branch])?;
        let mut commits = listed.lines().filter_map(|line| line.split_once(' '));
        if let Some((_, commit)) = commits.find(|(name, _)| *name == branch) {
            return Ok(Some(commit.trim().into()));
        }
        // for-each-ref passes over a broken ref.
        let exists = match self.ask(&["show-ref", "--exists", &branch]) {
            Ok(_) => true,
            Err(GitError::Failed { code: 2, .. }) => false,
            // Git before 2.43 has no --exists.
            Err(GitError::Failed { code: 129, .. }) => {
                let args = ["rev-parse", "--path-format=absolute", "--git-path", &branch];
                fs::symlink_metadata(self.text(&args)?).is_ok_and(|info| !info.is_dir())
            }
            Err(error) => return Err(error.into()),
        };
        if exists { Err(CommitError::BrokenRef(branch)) } else { Ok(None) }
    }

    /// The object a commit has at each path, also one that is not in the repo's store. A path the
    /// commit does not have has none.
    pub fn listed(&self, commit: &str, paths: &[&str]) -> Result<Vec<Option<String>>> {
        let specs: Vec<_> = paths.iter().map(|path| format!(":(literal){path}")).collect();
        let mut args = vec!["ls-tree", "-z", "--full-tree", "--end-of-options", commit, "--"];
        args.extend(specs.iter().map(String::as_str));
        let listed = self.ask(&args)?;
        let mut objects = HashMap::new();
        for line in fields(&listed) {
            let line = String::from_utf8_lossy(line);
            let entry = line.split_once('\t');
            let object = entry.and_then(|(about, _)| about.split(' ').nth(2));
            let (Some((_, path)), Some(object)) = (entry, object) else {
                return Err(CommitError::Unreadable { command: "ls-tree" });
            };
            objects.insert(path.to_owned(), object.to_owned());
        }
        Ok(paths.iter().map(|path| objects.remove(*path)).collect())
    }

    /// The object each name stands for, such as `<commit>:<path>`. One that git cannot read has none,
    /// as has one that does not exist.
    pub fn look(&self, names: &[String]) -> Result<Vec<Option<String>>> {
        let input = names.iter().flat_map(|name| [name, "\n"]).collect::<String>();
        let answer = self.ask_with(&["cat-file", "--batch-check"], input.into())?;
        let answer = String::from_utf8_lossy(&answer);
        let mut found = Vec::new();
        for line in answer.lines() {
            found.push(match line.split(' ').collect::<Vec<_>>()[..] {
                [object, _, size] if size.parse::<u64>().is_ok() => Some(object.to_owned()),
                _ => None,
            });
        }
        if found.len() == names.len() {
            Ok(found)
        } else {
            Err(CommitError::Unreadable { command: "cat-file --batch-check" })
        }
    }

    pub fn has(&self, commit: &str) -> Result<bool> {
        self.resolve(commit).map(|found| found.is_some())
    }

    fn resolve(&self, name: &str) -> Result<Option<String>> {
        let name = format!("{name}^{{commit}}");
        match self.text(&["rev-parse", "-q", "--verify", "--end-of-options", &name]) {
            Ok(commit) => Ok(Some(commit)),
            Err(GitError::Failed { .. }) => Ok(None),
            Err(error) => Err(error.into()),
        }
    }

    /// Everything a commit holds, or what it holds in one folder.
    pub fn entries(&self, commit: &str, folder: Option<&str>) -> Result<Vec<Entry>> {
        let spec = format!(":(literal){}", folder.unwrap_or_default());
        let args = ["ls-tree", "-z", "-r", "--full-tree", "--end-of-options", commit, "--", &spec];
        let listed = self.ask(&args)?;
        let entry = |line: &[u8]| {
            let tab = line.iter().position(|b| *b == b'\t')?;
            let about = String::from_utf8_lossy(line.get(..tab)?);
            let [mode, _, object] = about.split(' ').collect::<Vec<_>>()[..] else { return None };
            let path = RepoPath::new(line.get(tab + 1..)?);
            Some(Entry { kind: Kind::of_mode(mode)?, object: object.into(), path })
        };
        let entries: Option<Vec<_>> = fields(&listed).map(entry).collect();
        entries.ok_or(CommitError::Unreadable { command: "ls-tree" })
    }

    pub fn changes(&self, from: &str, to: &str) -> Result<Vec<Change>> {
        let args = ["diff-tree", "-r", "-z", "--no-renames", "--raw", "--no-commit-id"];
        let listed = self.ask(&[&args[..], &["--end-of-options", from, to]].concat())?;
        let mut fields = fields(&listed);
        let mut changes = Vec::new();
        while let (Some(about), Some(path)) = (fields.next(), fields.next()) {
            // :<old mode> <new mode> <old object> <new object> <status>
            let about = String::from_utf8_lossy(about);
            let mut modes = about.trim_start_matches(':').split(' ').map(Kind::of_mode);
            let (Some(Some(before)), Some(Some(after))) = (modes.next(), modes.next()) else {
                return Err(CommitError::Unreadable { command: "diff-tree" });
            };
            changes.push(Change { path: RepoPath::new(path), before, after });
        }
        Ok(changes)
    }

    /// The best common ancestor, or `None` when the two share none or one does not exist.
    pub fn merge_base(&self, one: &str, other: &str) -> Result<Option<String>> {
        if !self.has(one)? || !self.has(other)? {
            return Ok(None);
        }
        match self.text(&["merge-base", "--end-of-options", one, other]) {
            Ok(base) => Ok(Some(base)),
            Err(GitError::Failed { code: 1, .. }) => Ok(None),
            Err(error) => Err(error.into()),
        }
    }

    /// The content of these objects. One that git does not have is missing.
    pub fn contents<'e>(
        &self,
        entries: impl IntoIterator<Item = &'e Entry>,
    ) -> Result<HashMap<String, Vec<u8>>> {
        let objects: Vec<_> = entries.into_iter().map(|entry| entry.object.as_str()).collect();
        self.objects(&objects)
    }

    pub fn objects(&self, names: &[&str]) -> Result<HashMap<String, Vec<u8>>> {
        let mut contents = HashMap::new();
        if names.is_empty() {
            return Ok(contents);
        }
        let input = names.iter().flat_map(|name| [name, "\n"]).collect::<String>();
        let output = self.ask_with(&["cat-file", "--batch"], input.into())?;
        let unreadable = || CommitError::Unreadable { command: "cat-file --batch" };
        let mut rest = output.as_slice();
        for name in names {
            let end = rest.iter().position(|b| *b == b'\n').ok_or_else(unreadable)?;
            let (header, after) = rest.split_at(end);
            rest = after.get(1..).unwrap_or_default();
            let header = String::from_utf8_lossy(header);
            let [_, _, size] = header.split(' ').collect::<Vec<_>>()[..] else { continue };
            let size: usize = size.parse().map_err(|_| unreadable())?;
            let content = rest.get(..size).ok_or_else(unreadable)?;
            contents.insert((*name).to_owned(), content.to_vec());
            rest = rest.get(size + 1..).ok_or_else(unreadable)?;
        }
        Ok(contents)
    }

    /// Writes files into `folder` for this user alone. It fails, having written only some, on an entry
    /// that is no file or whose path leaves the folder.
    pub fn write_files(&self, entries: &[Entry], folder: &Path) -> Result<()> {
        for Entry { kind, path, .. } in entries {
            if !kind.is_file() {
                return Err(CommitError::NotAFile { path: path.clone(), kind: kind.name() });
            }
            if !stays_inside(path) {
                return Err(CommitError::Outside(path.clone()));
            }
        }
        let contents = self.contents(entries)?;
        for Entry { kind, object, path } in entries {
            let data = contents.get(object).ok_or_else(|| CommitError::NoContent(path.clone()))?;
            let file = path.local(folder);
            write_file(&file, data, *kind == Kind::Script)
                .map_err(|source| CommitError::Io { path: file, source })?;
        }
        Ok(())
    }

    /// The folder git takes hooks from, which core.hooksPath moves, and the git folder that worktrees
    /// share.
    pub fn hooks_folder(&self) -> Result<(PathBuf, PathBuf)> {
        let path = |query: &[&str]| -> Result<PathBuf> {
            let mut path = self.ask(&[&["rev-parse", "--path-format=absolute"], query].concat())?;
            while path.last().is_some_and(|b| b"\r\n".contains(b)) {
                path.pop();
            }
            // Git for Windows writes slashes.
            Ok(RepoPath::new(path).local(Path::new("")).components().collect())
        };
        let (hooks, shared) = thread::scope(|threads| {
            let hooks = threads.spawn(|| path(&["--git-path", "hooks"]));
            let shared = path(&["--git-common-dir"]);
            (hooks.join().unwrap_or_else(|panic| resume_unwind(panic)), shared)
        });
        Ok((hooks?, shared?))
    }
}

fn fields(output: &[u8]) -> impl Iterator<Item = &[u8]> {
    output.split(|b| *b == 0).filter(|field| !field.is_empty())
}

/// Windows reads a backslash and a colon in a name of git as parts of a path.
fn stays_inside(path: &RepoPath) -> bool {
    let special = cfg!(windows) && path.as_bytes().iter().any(|b| b"\\:".contains(b));
    let local = path.local(Path::new(""));
    !special && local.components().all(|part| matches!(part, Component::Normal(_)))
}

/// Makes temporary folders for this user alone, also where others may read the folder around them.
pub(crate) fn private_draft(prefix: &str) -> tempfile::Builder<'_, 'static> {
    let mut draft = tempfile::Builder::new();
    draft.prefix(prefix);
    #[cfg(unix)]
    draft.permissions(std::os::unix::fs::PermissionsExt::from_mode(0o700));
    draft
}

pub(crate) fn write_file(file: &Path, data: &[u8], executable: bool) -> io::Result<()> {
    if let Some(folder) = file.parent() {
        make_private_folder(folder)?;
    }
    let mut options = fs::OpenOptions::new();
    options.write(true).create(true).truncate(true);
    #[cfg(unix)]
    std::os::unix::fs::OpenOptionsExt::mode(&mut options, if executable { 0o700 } else { 0o600 });
    #[cfg(not(unix))]
    let _ = executable;
    io::Write::write_all(&mut options.open(file)?, data)
}
