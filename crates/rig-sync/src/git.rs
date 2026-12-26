use std::collections::{BTreeMap, HashMap};
use std::ffi::{OsStr, OsString};
use std::fmt;
use std::io;
use std::path::{Path, PathBuf};
use std::process::{Command, ExitStatus};
use std::time::Duration;

use rig_native::atomic::private_draft;
use rig_native::os_name;
use rig_native::process::{
    Containment, Failure, Input, Limits, RunError, Running, Streams, Terminal, on_path, start,
};

use crate::engine::Attendance;
use crate::login::without_logins;
use crate::path::RepoPath;
use crate::report::Code;
use crate::source::{
    Advanced, Checkout, Combined, Distance, History, Incoming, LocalChange, PlansSync, Published,
    Revision, ShareCommit, SyncSource, TreeFile,
};
use crate::trust::Admitted;

mod clone;
mod departures;
mod mode;
mod vouch;

pub use clone::{cloned_commit, start_clone, start_clone_files, start_clone_hook};
pub use departures::{
    AtHead, Contents, Departed, Departure, Flagged, IgnoreRule, is_unfiltered_blob,
};
use mode::Mode;
pub use mode::{Live, Plan};
pub use vouch::NotVouched;

const LOCAL: Duration = Duration::from_mins(1);
const NETWORK: Duration = Duration::from_mins(2);

#[derive(Debug, thiserror::Error)]
pub enum GitError {
    #[error("git: {0}")]
    NotRun(#[source] Failure),
    #[error("git {command}: exit status {code}: {message}")]
    Failed { command: String, code: i32, message: String },
    #[error("git {command}: stopped after {} s", limit.as_secs())]
    TimedOut { command: String, limit: Duration },
    /// Something ended git from outside, which says nothing about what git thinks.
    #[error("git {command}: {status}")]
    Killed { command: String, status: ExitStatus },
    #[error("{commit}; what it staged is still staged: {reset}")]
    LeftStaged { commit: Box<GitError>, reset: Box<GitError> },
    #[error("git {command} printed {output:?}")]
    Unreadable { command: String, output: String },
    #[error("{path}: {source}")]
    File { path: PathBuf, source: io::Error },
    #[error("{0} has no .git of its own; sync works only on a checkout of the config repo")]
    NotACheckout(PathBuf),
    #[error("another git command holds the index: {0}")]
    Busy(String),
}

impl GitError {
    /// What the status command shows for a Git refusal, keeping the operation name while omitting
    /// implementation details such as flags and the exit status.
    pub fn status_message(&self) -> String {
        match self {
            Self::Failed { command, message, .. } => {
                let operation = command.split_ascii_whitespace().next().unwrap_or(command);
                format!("git {operation}: {message}")
            }
            Self::NotRun(_)
            | Self::TimedOut { .. }
            | Self::Killed { .. }
            | Self::LeftStaged { .. }
            | Self::Unreadable { .. }
            | Self::File { .. }
            | Self::NotACheckout(_)
            | Self::Busy(_) => self.to_string(),
        }
    }

    /// What git said, for a git that ran and refused.
    fn refusal(&self) -> Option<&str> {
        match self {
            Self::Failed { message, .. } => Some(message),
            Self::NotRun(_)
            | Self::TimedOut { .. }
            | Self::Killed { .. }
            | Self::LeftStaged { .. }
            | Self::Unreadable { .. }
            | Self::File { .. }
            | Self::NotACheckout(_)
            | Self::Busy(_) => None,
        }
    }
}

type Result<T, E = GitError> = std::result::Result<T, E>;

/// Where a branch pulls from and pushes to.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Upstream {
    remote: String,
    /// The branch's ref on the remote.
    merge: String,
    /// The local ref that follows it.
    tracking: String,
}

impl fmt::Display for Upstream {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.write_str(if f.alternate() {
            &self.remote
        } else {
            self.tracking.strip_prefix("refs/remotes/").unwrap_or(&self.tracking)
        })
    }
}

/// A checkout that git works on. Git takes no optional lock and has a time limit. It waits for
/// someone only where a hook or a signature may ask, in a run at a terminal.
#[derive(Clone, Debug)]
pub struct Git<M = Live> {
    pub(crate) root: PathBuf,
    branch: String,
    ssh_keygen: Option<PathBuf>,
    mode: M,
}

/// Git variables that would point a command at another repository, such as the one whose hook
/// started aqt-rig.
const LOCATION: [&str; 14] = [
    "GIT_ALTERNATE_OBJECT_DIRECTORIES",
    "GIT_CONFIG",
    "GIT_OBJECT_DIRECTORY",
    "GIT_DIR",
    "GIT_WORK_TREE",
    "GIT_IMPLICIT_WORK_TREE",
    "GIT_GRAFT_FILE",
    "GIT_INDEX_FILE",
    "GIT_NO_REPLACE_OBJECTS",
    "GIT_REPLACE_REF_BASE",
    "GIT_PREFIX",
    "GIT_INTERNAL_SUPER_PREFIX",
    "GIT_SHALLOW_FILE",
    "GIT_COMMON_DIR",
];

/// Keeps git from waiting for someone.
const UNASKED: [(&str, &str); 4] = [
    ("GIT_TERMINAL_PROMPT", "0"),
    // An empty one also skips core.askPass and SSH_ASKPASS.
    ("GIT_ASKPASS", ""),
    ("GCM_INTERACTIVE", "never"),
    ("GIT_OPTIONAL_LOCKS", "0"),
];

/// Lists what differs from the last commit.
pub(crate) const CHANGES: [&str; 5] = ["status", "--porcelain=v1", "-z", "-uall", "--no-renames"];

/// The files that mark a git command left half done, with its name.
const OPERATIONS: [(&str, &str); 5] = [
    ("MERGE_HEAD", "merge"),
    ("rebase-merge", "rebase"),
    ("rebase-apply", "rebase"),
    ("CHERRY_PICK_HEAD", "cherry-pick"),
    ("REVERT_HEAD", "revert"),
];

/// Whether git could find a repository from `folder` up, which costs no start of git. A worktree has a
/// file `.git`, and a folder with a `HEAD` of its own may be a bare repository.
pub fn may_have_history(folder: &Path) -> bool {
    std::fs::canonicalize(folder).map_or(true, |folder| {
        folder.ancestors().any(|above| {
            [".git/HEAD", "HEAD"].iter().any(|head| above.join(head).symlink_metadata().is_ok())
                || above.join(".git").is_file()
        })
    })
}

/// How one git command runs.
struct With<'a> {
    network: bool,
    env: Vec<(&'a str, OsString)>,
    input: Input,
    terminal: Terminal,
}

impl Default for With<'_> {
    /// Nothing that git starts can open the terminal, so it fails where it would wait for an
    /// answer. Ctrl-C there does not end a git that holds index.lock.
    fn default() -> Self {
        let terminal = Terminal::Detached(Containment::MayOutlive);
        Self { network: false, env: Vec::new(), input: Input::Nothing, terminal }
    }
}

impl With<'_> {
    /// For a command that runs the owner's hooks, which may ask someone who is there.
    fn asking(self, attendance: Attendance) -> Self {
        match attendance {
            Attendance::Terminal => Self { terminal: Terminal::Shared, input: Input::Own, ..self },
            Attendance::Scheduled | Attendance::Unattended => self,
        }
    }
}

struct Ran {
    /// The git command, for messages.
    command: String,
    code: i32,
    stdout: Vec<u8>,
    /// What git wrote for people, without the user part of any URL.
    said: String,
}

impl Git {
    /// `branch` is the one sync works on, and `ssh_keygen` the program that checks signatures.
    pub fn new(root: PathBuf, branch: String, ssh_keygen: Option<PathBuf>) -> Self {
        Self { root, branch, ssh_keygen, mode: Live }
    }
}

impl PlansSync for Git {
    type Plan = Git<Plan>;

    fn plan(&self) -> Result<Git<Plan>> {
        let store = ["rev-parse", "--path-format=absolute", "--git-path", "objects"];
        let store = self.run(store)?;
        let mode = Plan::beside(line(&store))?;
        let Self { root, branch, ssh_keygen, mode: Live } = self.clone();
        Ok(Git { root, branch, ssh_keygen, mode })
    }
}

impl Git {
    /// Asks git what sync itself has no question for. `variables` win over the environment.
    pub fn question(
        &self,
        args: &[&OsStr],
        variables: &[(&str, OsString)],
        input: Vec<u8>,
    ) -> Result<Vec<u8>> {
        let input = if input.is_empty() { Input::Nothing } else { Input::Bytes(input) };
        self.run_with(args, &With { env: variables.to_vec(), input, ..With::default() })
    }
}

impl<M: Mode> Git<M> {
    pub(crate) fn run<A: AsRef<OsStr>>(
        &self,
        args: impl IntoIterator<Item = A>,
    ) -> Result<Vec<u8>> {
        self.run_with(args, &With::default())
    }

    /// Runs with every object as it is stored, and not as `git replace` shows it.
    pub(crate) fn run_as_stored<A: AsRef<OsStr>>(
        &self,
        args: impl IntoIterator<Item = A>,
    ) -> Result<Vec<u8>> {
        let env = vec![("GIT_NO_REPLACE_OBJECTS", "1".into())];
        self.run_with(args, &With { env, ..With::default() })
    }

    fn run_with<A: AsRef<OsStr>>(
        &self,
        args: impl IntoIterator<Item = A>,
        with: &With<'_>,
    ) -> Result<Vec<u8>> {
        let ran = self.finish(args, with)?;
        if ran.code == 0 {
            return Ok(ran.stdout);
        }
        let message =
            if ran.said.is_empty() { format!("exit code {}", ran.code) } else { ran.said };
        Err(GitError::Failed { command: ran.command, code: ran.code, message })
    }

    /// Runs git to its end, whatever its exit code says.
    fn finish<A: AsRef<OsStr>>(
        &self,
        args: impl IntoIterator<Item = A>,
        with: &With<'_>,
    ) -> Result<Ran> {
        let mut git = Command::new(on_path("git"));
        git.arg("-C").arg(&self.root).arg("--no-optional-locks").args(args);
        leave_out_location(&mut git);
        git.envs(UNASKED);
        git.envs([
            // Git reads an empty value as unset, so the pathspecs below keep their meaning.
            ("GIT_LITERAL_PATHSPECS", ""),
            ("GIT_GLOB_PATHSPECS", ""),
            ("GIT_NOGLOB_PATHSPECS", ""),
            ("GIT_ICASE_PATHSPECS", ""),
        ]);
        // A fetch belongs into the clone, whose refs need what it brings.
        if !with.network {
            git.envs(self.mode.objects());
        }
        git.envs(with.env.iter().map(|(name, value)| (name, value)));
        run_git(git, with)
    }

    pub(crate) fn text<A: AsRef<OsStr>>(
        &self,
        args: impl IntoIterator<Item = A>,
    ) -> Result<String> {
        Ok(trimmed(&self.run(args)?))
    }

    /// The output of a question git answers with exit code 1 for no.
    pub(crate) fn ask<A: AsRef<OsStr>>(
        &self,
        args: impl IntoIterator<Item = A>,
    ) -> Result<Option<String>> {
        match self.text(args) {
            Ok(text) => Ok(Some(text)),
            Err(GitError::Failed { code: 1, .. }) => Ok(None),
            Err(error) => Err(error),
        }
    }

    pub(crate) fn resolve(&self, name: &str) -> Result<Revision> {
        let commit = format!("{name}^{{commit}}");
        self.text(["rev-parse", "-q", "--verify", "--end-of-options", &commit]).map(Revision::new)
    }

    fn upstream(&self) -> Result<Option<Upstream>> {
        let pattern = r"^branch\..*\.(remote|merge)$";
        let config = self.ask(["config", "--null", "--get-regexp", pattern])?.unwrap_or_default();
        let value = |name: &str| {
            let key = format!("branch.{}.{name}\n", self.branch);
            config.split('\0').filter_map(|entry| entry.strip_prefix(&key)).next_back()
        };
        let (Some(remote), Some(merge)) = (value("remote"), value("merge")) else {
            return Ok(None);
        };
        let (remote, merge) = (remote.trim(), merge.trim());
        if remote.is_empty() || remote == "." || merge.is_empty() {
            return Ok(None);
        }
        let tracking = self.tracking(&format!("{}@{{upstream}}", self.branch))?;
        Ok(tracking.map(|tracking| Upstream {
            remote: remote.into(),
            merge: merge.into(),
            tracking,
        }))
    }

    /// The ref of a remote that `upstream` names, such as `main@{upstream}`.
    pub(crate) fn tracking(&self, upstream: &str) -> Result<Option<String>> {
        match self.text(["rev-parse", "--symbolic-full-name", upstream]) {
            Ok(tracking) => Ok(Some(tracking).filter(|name| name.starts_with("refs/remotes/"))),
            Err(GitError::Failed { code: 128, .. }) => Ok(None),
            Err(error) => Err(error),
        }
    }

    /// An ssh that fails instead of asking for a passphrase or about a host key. The owner's own
    /// ssh command is kept. A program that is not OpenSSH stays as it is.
    fn network(&self) -> Result<With<'static>> {
        let mut command = std::env::var("GIT_SSH_COMMAND").unwrap_or_default();
        if command.is_empty() {
            command = self.ask(["config", "--get", "core.sshCommand"])?.unwrap_or_default();
        }
        if command.is_empty()
            && let Ok(program) = std::env::var("GIT_SSH")
            && !program.is_empty()
        {
            command = format!("'{}'", program.replace('\'', r"'\''"));
        }
        if command.is_empty() {
            command = "ssh".into();
        }
        let env = if is_openssh(&command) {
            vec![("GIT_SSH_COMMAND", format!("{command} -o BatchMode=yes").into())]
        } else {
            Vec::new()
        };
        Ok(With { network: true, env, ..With::default() })
    }

    /// Turns a refusal into a value, unless git refused only because another git command is at
    /// work, which the next run gets past.
    fn refused<T>(&self, error: GitError, refusal: impl FnOnce(&str) -> T) -> Result<T> {
        let Some(message) = error.refusal() else { return Err(error) };
        if self.index_lock()?.is_some() {
            return Err(GitError::Busy(message.into()));
        }
        Ok(refusal(message))
    }

    /// How git signs commits here: `None` when it does not, or the format.
    fn signing_format(&self) -> Result<Option<String>> {
        let sign = self.ask(["config", "--type=bool", "--get", "commit.gpgSign"])?;
        if sign.as_deref() != Some("true") {
            return Ok(None);
        }
        Ok(Some(self.ask(["config", "--get", "gpg.format"])?.unwrap_or_else(|| "openpgp".into())))
    }

    /// Whether git signs with no program that could ask for a passphrase: its own ssh-keygen, in a
    /// session without a terminal, which Windows does not have.
    fn signs_quietly(&self, format: &str) -> Result<bool> {
        if format != "ssh" || !cfg!(unix) {
            return Ok(false);
        }
        for key in ["gpg.ssh.program", "gpg.ssh.defaultKeyCommand"] {
            if self.ask(["config", "--get", key])?.is_some() {
                return Ok(false);
            }
        }
        Ok(true)
    }

    /// Writes the tree of `onto` as `change` leaves it, on an index of its own and without the
    /// owner's hooks.
    fn tree_from(
        &self,
        onto: &str,
        change: impl FnOnce(&dyn Fn(&[&OsStr]) -> Result<Vec<u8>>) -> Result<()>,
    ) -> Result<String> {
        self.with_index_of(onto, |run| {
            change(run)?;
            Ok(trimmed(&run(&["write-tree".as_ref()])?))
        })
    }

    /// Runs git on an index of its own that holds `onto` and none of the owner's flags.
    fn with_index_of<T>(
        &self,
        onto: &str,
        work: impl FnOnce(&dyn Fn(&[&OsStr]) -> Result<Vec<u8>>) -> Result<T>,
    ) -> Result<T> {
        let at = std::env::temp_dir();
        let scratch = private_draft("aqt-rig-index-", &at)
            .map_err(|source| GitError::File { path: at, source })?;
        let hooks = OsString::from_iter([
            OsStr::new("core.hooksPath="),
            scratch.path().join("no-hooks").as_os_str(),
        ]);
        let index = || With {
            env: vec![("GIT_INDEX_FILE", scratch.path().join("index").into())],
            ..With::default()
        };
        let run = |args: &[&OsStr]| {
            let config =
                [OsStr::new("-c"), "core.splitIndex=false".as_ref(), "-c".as_ref(), &hooks];
            self.run_with(config.iter().chain(args), &index())
        };
        run(&["read-tree".as_ref(), onto.as_ref()])?;
        work(&run)
    }

    /// Makes an unsigned commit that no branch holds.
    fn commit_tree(&self, tree: &str, message: &str, parents: &[&Revision]) -> Result<Revision> {
        let parents = parents.iter().flat_map(|parent| ["-p", parent.as_str()]);
        let args = ["commit-tree", "--no-gpg-sign", "-m", message];
        self.text(args.into_iter().chain(parents).chain([tree])).map(Revision::new)
    }

    /// The commits that these revisions name, with whether a key in the signers file signed each.
    fn signed(&self, revisions: &[&str], signers: &Path) -> Result<History> {
        if let Err(error) = std::fs::read(signers) {
            return Ok(History::CannotCheck(format!(
                "the allowed signers file machine.yaml names cannot be read: {error}"
            )));
        }
        let version = self.text(["version"])?;
        if !checks_ssh_signatures(&version) {
            return Ok(History::CannotCheck(format!(
                "{version} cannot check SSH signatures, which needs git 2.34 or later"
            )));
        }
        let Some(keygen) = &self.ssh_keygen else {
            return Ok(History::CannotCheck("ssh-keygen is not on the tool path".into()));
        };
        // Set on the command line, these win over every config file, so the user's own config
        // neither adds a key nor revokes one.
        let setting = |name: &str, value: &Path| {
            OsString::from_iter([OsStr::new(name), OsStr::new("="), value.as_os_str()])
        };
        let flag = || OsString::from("-c");
        let mut args = vec![
            flag(),
            setting("gpg.ssh.allowedSignersFile", signers),
            flag(),
            setting("gpg.ssh.program", keygen),
            flag(),
            "gpg.ssh.revocationFile=".into(),
        ];
        let format = "--format=%H%x00%P%x00%G?%x00%s";
        let list = ["rev-list", "--topo-order", "--no-commit-header", format, "--end-of-options"];
        args.extend(list.iter().chain(revisions).map(OsString::from));
        let output = self.run(args)?;
        let mut incoming = Vec::new();
        for line in output.split(|b| *b == b'\n').filter(|line| !line.is_empty()) {
            let line = String::from_utf8_lossy(line);
            let [revision, parents, signature, subject] =
                line.splitn(4, '\0').collect::<Vec<_>>()[..]
            else {
                return Err(GitError::Unreadable {
                    command: "rev-list".into(),
                    output: line.into_owned(),
                });
            };
            incoming.push(Incoming {
                revision: Revision::new(revision),
                parents: parents.split_whitespace().map(Revision::new).collect(),
                subject: subject.into(),
                // G is a good signature by a key in the file, U a good one by another key.
                trusted: signature == "G",
            });
        }
        let good: Vec<_> =
            incoming.iter().filter(|i| i.trusted).map(|i| i.revision.as_str()).collect();
        let ssh = self.ssh_signed(&good)?;
        for each in &mut incoming {
            each.trusted &= ssh.get(each.revision.as_str()).copied().unwrap_or_default();
        }
        Ok(History::Checked(incoming))
    }

    /// Which of these commits hold an SSH signature. One that git checks with gpg never counts.
    fn ssh_signed(&self, commits: &[&str]) -> Result<HashMap<String, bool>> {
        let mut signed = HashMap::new();
        if commits.is_empty() {
            return Ok(signed);
        }
        let input = commits.iter().flat_map(|c| [c.as_bytes(), b"\n"]).collect::<Vec<_>>().concat();
        let with = With { input: Input::Bytes(input), ..With::default() };
        let output = self.run_with(["cat-file", "--batch"], &with)?;
        let unreadable = || GitError::Unreadable {
            command: "cat-file --batch".into(),
            output: String::from_utf8_lossy(&output[..output.len().min(200)]).into(),
        };
        let mut rest = output.as_slice();
        for commit in commits {
            let end = rest.iter().position(|b| *b == b'\n').ok_or_else(unreadable)?;
            let header = String::from_utf8_lossy(&rest[..end]);
            let size: usize = header
                .rsplit(' ')
                .next()
                .and_then(|size| size.parse().ok())
                .ok_or_else(unreadable)?;
            let object = rest.get(end + 1..end + 1 + size).ok_or_else(unreadable)?;
            rest = rest.get(end + 2 + size..).unwrap_or_default();
            signed.insert((*commit).to_owned(), holds_ssh_signature(object));
        }
        Ok(signed)
    }
}

impl<M: Mode> SyncSource for Git<M> {
    type Error = GitError;
    type Remote = Upstream;

    fn checkout(&self) -> Result<Checkout<Upstream>> {
        let not_ready = |code, message| Ok(Checkout::NotReady { code, message });
        // Ask the same batch of questions as the Go implementation. `--path-format=absolute`
        // makes the marker paths usable without another Git process, and the final HEAD query is
        // allowed to return 1 before the first commit.
        let query = [
            "rev-parse",
            "--path-format=absolute",
            "--is-inside-work-tree",
            "--show-prefix",
            "--git-path",
            "MERGE_HEAD",
            "--git-path",
            "rebase-merge",
            "--git-path",
            "rebase-apply",
            "--git-path",
            "CHERRY_PICK_HEAD",
            "--git-path",
            "REVERT_HEAD",
            "--verify",
            "-q",
            "HEAD^{commit}",
        ];
        let found = match self.run(query) {
            Ok(found) => found,
            Err(GitError::Failed { code: 1, .. }) => {
                // `--verify -q HEAD^{commit}` is the expected answer for an empty checkout.
                self.run([
                    "rev-parse",
                    "--path-format=absolute",
                    "--is-inside-work-tree",
                    "--show-prefix",
                    "--git-path",
                    "MERGE_HEAD",
                    "--git-path",
                    "rebase-merge",
                    "--git-path",
                    "rebase-apply",
                    "--git-path",
                    "CHERRY_PICK_HEAD",
                    "--git-path",
                    "REVERT_HEAD",
                ])?
            }
            Err(error) => return Err(error),
        };
        let mut lines: Vec<_> = found
            .split(|byte| *byte == b'\n')
            .map(|line| line.strip_suffix(b"\r").unwrap_or(line))
            .collect();
        if lines.last().is_some_and(|line| line.is_empty()) {
            lines.pop();
        }
        let expected = 7..=8;
        let (paths, head) = if expected.contains(&lines.len()) {
            let paths = lines[..7].iter().map(|line| line.to_vec()).collect();
            let head = lines
                .get(7)
                .filter(|line| !line.is_empty())
                .map(|line| Revision::new(String::from_utf8_lossy(line)));
            (paths, head)
        } else {
            // A checkout path may contain a newline, which makes the batch output ambiguous. Ask
            // each value on its own, just as the Go implementation does in that case.
            let queries: [&[&str]; 7] = [
                &["--is-inside-work-tree"],
                &["--show-prefix"],
                &["--git-path", "MERGE_HEAD"],
                &["--git-path", "rebase-merge"],
                &["--git-path", "rebase-apply"],
                &["--git-path", "CHERRY_PICK_HEAD"],
                &["--git-path", "REVERT_HEAD"],
            ];
            let mut paths = Vec::with_capacity(queries.len());
            for query in queries {
                paths.push(
                    self.text(
                        ["rev-parse", "--path-format=absolute"]
                            .into_iter()
                            .chain(query.iter().copied()),
                    )?
                    .into_bytes(),
                );
            }
            let head = self.resolve("HEAD").ok();
            (paths, head)
        };
        if paths.len() != 7 || paths[0] != b"true" || !paths[1].is_empty() {
            return Err(GitError::NotACheckout(self.root.clone()));
        }
        for ((_, operation), marker) in OPERATIONS.iter().zip(&paths[2..]) {
            if PathBuf::from(os_name(marker)).symlink_metadata().is_ok() {
                let message = format!("a {operation} is in progress; finish or abort it");
                return not_ready(Code::OperationInProgress, message);
            }
        }
        let want = &self.branch;
        let branch = self.ask(["symbolic-ref", "-q", "--short", "HEAD"])?;
        match branch {
            None => {
                let message = format!("HEAD is detached; sync works only on {want}");
                return not_ready(Code::DetachedHead, message);
            }
            Some(branch) if branch != *want => {
                let message = format!("the checkout is on {branch}; sync works only on {want}");
                return not_ready(Code::NotOnBranch, message);
            }
            Some(_) => {}
        }
        let remote = self.upstream()?;
        if remote.is_none() && !self.text(["remote"])?.is_empty() {
            let message = format!("{want} has no upstream on a remote");
            return not_ready(Code::NoUpstream, message);
        }
        Ok(Checkout::Ready { head, remote })
    }

    fn local_changes(&self) -> Result<Vec<LocalChange>> {
        let output = self.run(CHANGES)?;
        Ok(fields(&output)
            .filter(|entry| entry.len() > 3)
            .map(|entry| LocalChange {
                path: RepoPath::new(&entry[3..]),
                staged: entry[0] != b' ' && entry[0] != b'?',
            })
            .collect())
    }

    fn receive(&self, remote: &Upstream) -> Result<Result<Revision, String>> {
        let args = ["fetch", "-q", "--no-recurse-submodules", "--end-of-options", &remote.remote];
        match self.run_with(args, &self.network()?) {
            Ok(_) => self.resolve(&remote.tracking).map(Ok),
            Err(GitError::Failed { message, .. }) => Ok(Err(message)),
            Err(error @ (GitError::TimedOut { .. } | GitError::Killed { .. })) => {
                Ok(Err(error.to_string()))
            }
            Err(error) => Err(error),
        }
    }

    fn distance(&self, local: &Revision, remote: &Revision) -> Result<Distance> {
        if local == remote {
            return Ok(Distance { ahead: 0, behind: 0 });
        }
        let range = format!("{local}...{remote}");
        let output =
            self.text(["rev-list", "--left-right", "--count", "--end-of-options", &range])?;
        let count = |part: Option<&str>| part.and_then(|n| n.parse().ok());
        let mut counts = output.split('\t');
        match (count(counts.next()), count(counts.next())) {
            (Some(ahead), Some(behind)) => Ok(Distance { ahead, behind }),
            _ => Err(GitError::Unreadable { command: "rev-list --count".into(), output }),
        }
    }

    fn combine(&self, local: &Revision, remote: &Revision) -> Result<Combined> {
        let options = [
            "merge-tree",
            "--write-tree",
            "--name-only",
            "-z",
            "--no-messages",
            "--end-of-options",
        ];
        let revisions = [local.as_str(), remote.as_str()];
        let ran = self.finish(options.iter().chain(&revisions), &With::default())?;
        let mut printed = fields(&ran.stdout);
        match (ran.code, printed.next()) {
            (0, Some(tree)) => Ok(Combined::Clean(Revision::new(String::from_utf8_lossy(tree)))),
            // The tree with the conflict markers comes first.
            (1, Some(_)) => Ok(Combined::Conflict(printed.map(RepoPath::new).collect())),
            (code, _) => {
                let error = GitError::Failed { command: ran.command, code, message: ran.said };
                self.refused(error, |why| {
                    Combined::Refused(format!("git refused to test the merge: {why}"))
                })
            }
        }
    }

    fn merge(
        &self,
        content: &Admitted,
        parents: [&Revision; 2],
        message: &str,
    ) -> Result<Revision> {
        self.commit_tree(content.revision().as_str(), message, &parents)
    }

    fn record(
        &self,
        onto: &Revision,
        path: &RepoPath,
        message: &str,
        attendance: Attendance,
    ) -> Result<Revision> {
        M::record(self, onto, path, message, attendance)
    }

    fn advance(&self, from: &Revision, to: &Admitted) -> Result<Advanced> {
        M::advance(self, from, to.revision())
    }

    fn publish(
        &self,
        remote: &Upstream,
        revision: &Revision,
        attendance: Attendance,
    ) -> Result<Published> {
        M::publish(self, remote, revision, attendance)
    }

    fn share(
        &self,
        onto: &Revision,
        files: &BTreeMap<RepoPath, Vec<u8>>,
        message: &str,
        attendance: Attendance,
    ) -> Result<ShareCommit> {
        M::share(self, onto, files, message, attendance)
    }

    fn changed(&self, from: &Revision, to: &Revision) -> Result<Vec<RepoPath>> {
        let args = ["diff-tree", "-r", "-z", "--no-renames", "--name-only", "--no-commit-id"];
        let revisions = ["--end-of-options", from.as_str(), to.as_str()];
        Ok(fields(&self.run(args.iter().chain(&revisions))?).map(RepoPath::new).collect())
    }

    fn touched(&self, from: &Revision, to: &Revision) -> Result<Vec<RepoPath>> {
        let without = format!("^{from}");
        // Merge diffs leave out what a merge only took over from one side.
        let output = self.run([
            "log",
            "--no-show-signature",
            "--format=",
            "--name-only",
            "--no-renames",
            "-z",
            "--diff-merges=combined",
            "--end-of-options",
            to.as_str(),
            &without,
        ])?;
        // A merge that keeps one side's version can undo the other's without showing up there.
        let mut paths = self.changed(from, to)?;
        paths.extend(fields(&output).map(RepoPath::new));
        paths.sort_unstable();
        paths.dedup();
        Ok(paths)
    }

    fn read(&self, at: &Revision, path: &RepoPath) -> Result<Option<Vec<u8>>> {
        let object = os_name(&[at.as_str().as_bytes(), b":", path.as_bytes()].concat());
        let args = |list: &[&str]| {
            list.iter().map(OsString::from).chain([object.clone()]).collect::<Vec<_>>()
        };
        match self.run(args(&["cat-file", "blob"])) {
            Ok(data) => Ok(Some(data)),
            Err(error) => {
                let exists = args(&["rev-parse", "-q", "--verify", "--end-of-options"]);
                if self.ask(exists)?.is_none() { Ok(None) } else { Err(error) }
            }
        }
    }

    fn files(&self, at: &Revision, folders: &[RepoPath]) -> Result<Vec<TreeFile>> {
        if folders.is_empty() {
            return Ok(Vec::new());
        }
        let args = ["ls-tree", "-z", "-r", "--full-tree", "--end-of-options", at.as_str(), "--"];
        let folders = folders.iter().map(|folder| os_name(folder.as_bytes()));
        let output = self.run(args.iter().map(OsString::from).chain(folders))?;
        Ok(fields(&output)
            .filter_map(|entry| {
                let tab = entry.iter().position(|b| *b == b'\t')?;
                let regular = entry.starts_with(b"100644 ") || entry.starts_with(b"100755 ");
                Some(TreeFile { path: RepoPath::new(&entry[tab + 1..]), regular })
            })
            .collect())
    }

    fn history(&self, from: &Revision, to: &Revision, signers: &Path) -> Result<History> {
        Ok(match self.signed(&[to.as_str(), &format!("^{from}")], signers)? {
            History::CannotCheck(why) => History::CannotCheck(format!(
                "{why}; sync takes in no commits until it can check their signatures"
            )),
            checked @ History::Checked(_) => checked,
        })
    }
}

/// The one line of an output, which can end in a space of a path.
fn line(output: &[u8]) -> &[u8] {
    output.strip_suffix(b"\n").unwrap_or(output)
}

fn trimmed(output: &[u8]) -> String {
    String::from_utf8_lossy(output).trim().to_owned()
}

/// The fields of output that ends each with a NUL.
fn fields(output: &[u8]) -> impl Iterator<Item = &[u8]> {
    output.split(|b| *b == 0).filter(|field| !field.is_empty())
}

/// A pathspec that matches this path alone, never as a pattern.
fn literal(path: &RepoPath) -> OsString {
    os_name(&[b":(literal)", path.as_bytes()].concat())
}

fn not_signed(scheduled: bool, error: &GitError) -> ShareCommit {
    if scheduled { ShareCommit::SignByHand } else { ShareCommit::SignFailed(error.to_string()) }
}

/// Whether a shell command starts with a program called ssh.
fn is_openssh(command: &str) -> bool {
    let command = command.trim_start();
    let program = match command.chars().next() {
        Some(quote @ ('"' | '\'')) => command[1..].split(quote).next(),
        _ => command.split(' ').next(),
    };
    let name = program.unwrap_or_default().rsplit(['/', '\\']).next().unwrap_or_default();
    name.eq_ignore_ascii_case("ssh") || name.eq_ignore_ascii_case("ssh.exe")
}

/// Git checks SSH signatures from 2.34 on.
fn checks_ssh_signatures(version: &str) -> bool {
    let mut numbers = version
        .strip_prefix("git version ")
        .unwrap_or_default()
        .split('.')
        .map_while(|number| number.parse::<u32>().ok());
    (numbers.next(), numbers.next()) >= (Some(2), Some(34))
}

/// Git checks the signature of only one of the two headers and says nothing about the other, so
/// each one must be an SSH signature.
fn holds_ssh_signature(commit: &[u8]) -> bool {
    let mut signatures = commit
        .split(|b| *b == b'\n')
        .take_while(|line| !line.is_empty())
        .filter_map(|line| line.strip_prefix(b"gpgsig"))
        .map(|rest| rest.strip_prefix(b"-sha256").unwrap_or(rest))
        .peekable();
    signatures.peek().is_some()
        && signatures.all(|value| value.starts_with(b" -----BEGIN SSH SIGNATURE-----"))
}

/// Whether an environment variable would point git at another repository than the one it runs in.
pub fn points_elsewhere(variable: &str) -> bool {
    LOCATION.contains(&variable.to_ascii_uppercase().as_str())
}

/// Takes from git what would point it at another repository, and the service tokens of 1Password.
fn leave_out_location(git: &mut Command) {
    for (name, _) in std::env::vars_os() {
        let upper = name.to_string_lossy().to_ascii_uppercase();
        if points_elsewhere(&upper)
            || ["OP_SERVICE_ACCOUNT_TOKEN", "OP_TOKEN"].contains(&upper.as_str())
        {
            git.env_remove(name);
        }
    }
}

/// Runs git to its end and collects what it prints, or stops it at its limit.
fn run_git(git: Command, with: &With<'_>) -> Result<Ran> {
    let command = git
        .get_args()
        .skip(3)
        .map(|arg| arg.to_string_lossy().into_owned())
        .collect::<Vec<_>>()
        .join(" ");
    let limits = Limits {
        deadline: Some(if with.network { NETWORK } else { LOCAL }),
        terminal: with.terminal,
        output: usize::MAX,
    };
    let streams = Streams { input: with.input.clone(), ..Streams::default() };
    let (code, output) = match start(git, limits, streams).and_then(Running::wait) {
        Ok(output) => (0, output),
        Err(RunError { failure, output, .. }) => match failure {
            Failure::Exit(status) => match status.code() {
                Some(code) => (code, *output),
                None => return Err(GitError::Killed { command, status }),
            },
            // Git is done. An ssh that stays for the next connection may hold its output.
            Failure::OutputHeld => (0, *output),
            Failure::Deadline(limit) => return Err(GitError::TimedOut { command, limit }),
            failure @ (Failure::Start(_)
            | Failure::Contain(_)
            | Failure::Cancelled
            | Failure::Wait(_)) => return Err(GitError::NotRun(failure)),
        },
    };
    let said = without_logins(String::from_utf8_lossy(&output.stderr.kept).trim());
    Ok(Ran { command, code, stdout: output.stdout.kept, said })
}
