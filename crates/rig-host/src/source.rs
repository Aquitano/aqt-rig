//! Takes the config from a Git repository. Who can push there does not matter: the machine follows only
//! commits that a key in its own signers file signed.

use std::collections::{BTreeSet, HashSet};
use std::fs;
use std::path::{Path, PathBuf};
use std::process::Command;
use std::time::Duration;

use rig_native::if_there;
use rig_native::process::{Containment, Limits, Terminal, run};
use rig_sync::{Git, GitError, History, Incoming};

use crate::store::Origin;

const TIP: &str = "refs/aqt-rig/tip";
const NETWORK: Duration = Duration::from_mins(10);

#[derive(Debug, thiserror::Error)]
pub enum SourceError {
    /// The remote did not answer, which the next run may get past.
    #[error("fetch {branch}: {why}")]
    Fetch { branch: String, why: String },
    #[error(transparent)]
    Git(#[from] GitError),
    #[error("{0}")]
    CannotCheck(String),
    #[error(
        "the branch no longer holds {}, the commit this machine follows, so nothing newer counts; someone rewrote the history, or the remote is another repository",
        short(.0)
    )]
    Rewritten(String),
    #[error("{path}: {source}")]
    File { path: PathBuf, source: std::io::Error },
}

/// A change to the machine's files that no trusted key signed.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Unsigned {
    pub commit: String,
    pub subject: String,
    pub files: Vec<String>,
}

/// The commit to follow.
#[derive(Clone, Debug)]
pub struct Chosen {
    pub commit: Option<String>,
    /// Whether the machine does not follow it yet.
    pub is_new: bool,
}

pub struct Source<'a> {
    pub checkout: PathBuf,
    pub origin: &'a Origin,
    /// SSH keys, as ssh-keygen reads them.
    pub signers: &'a Path,
}

impl Source<'_> {
    fn git(&self) -> Git {
        Git::new(self.checkout.clone(), String::new(), Some("/usr/bin/ssh-keygen".into()))
    }

    fn ask(&self, args: &[&str]) -> Result<String, GitError> {
        let args: Vec<_> = args.iter().map(AsRef::as_ref).collect();
        let output = self.git().question(&args, &[], Vec::new())?;
        Ok(String::from_utf8_lossy(&output).into_owned())
    }

    /// Brings in what the branch holds now, and changes nothing the machine follows. A checkout that a
    /// power cut damaged is fetched afresh, since it holds nothing of its own.
    pub fn fetch(&self) -> Result<(), SourceError> {
        let fetched = self.fetch_into();
        if !self.is_damaged() {
            return fetched;
        }
        fs::remove_dir_all(&self.checkout)
            .map_err(|source| SourceError::File { path: self.checkout.clone(), source })?;
        self.fetch_into()
    }

    /// Whether git cannot read what it has. An empty file is all that is left of an object that never
    /// reached the disk.
    fn is_damaged(&self) -> bool {
        self.checkout.join(".git/HEAD").exists()
            && self.ask(&["fsck", "--connectivity-only", "--no-dangling", "--no-progress"]).is_err()
    }

    /// The lock of the run keeps every other git away, so only one that was killed leaves these.
    fn clear_locks(&self) -> Result<(), SourceError> {
        for name in ["index", "HEAD", "config", "packed-refs", "shallow", "refs/aqt-rig/tip"] {
            let path = self.checkout.join(".git").join(format!("{name}.lock"));
            if_there(fs::remove_file(&path))
                .map_err(|source| SourceError::File { path, source })?;
        }
        Ok(())
    }

    fn fetch_into(&self) -> Result<(), SourceError> {
        self.clear_locks()?;
        let Origin { url, branch } = self.origin;
        let fail = |source| SourceError::File { path: self.checkout.clone(), source };
        if !self.checkout.join(".git/HEAD").exists() {
            fs::create_dir_all(&self.checkout).map_err(fail)?;
            self.ask(&["init", "-q", "--template="])?;
        }
        let mut git = Command::new("git");
        git.arg("-C").arg(&self.checkout).args(["-c", "core.fsync=all"]);
        git.args(["fetch", "-q", "--no-tags", "--no-recurse-submodules", "--end-of-options", url]);
        git.arg(format!("+refs/heads/{branch}:{TIP}"));
        git.env("GIT_TERMINAL_PROMPT", "0");
        if std::env::var_os("GIT_SSH_COMMAND").is_none() {
            git.env("GIT_SSH_COMMAND", "ssh -o BatchMode=yes -o ConnectTimeout=20");
        }
        let terminal = Terminal::Detached(Containment::EndsWithProgram);
        let limits = Limits { deadline: Some(NETWORK), terminal, output: 1 << 16 };
        run(git, limits).map(drop).map_err(|error| {
            let said = String::from_utf8_lossy(&error.output.stderr.kept).trim().to_owned();
            let why = if said.is_empty() { error.failure.to_string() } else { said };
            SourceError::Fetch { branch: branch.clone(), why }
        })
    }

    /// The newest commit of the branch that a trusted key signed and that descends from `followed`, or
    /// `followed` itself. A signature vouches for everything its commit holds.
    pub fn choose(&self, followed: Option<&str>) -> Result<Chosen, SourceError> {
        if let Some(followed) = followed {
            let is_there = self.git().question(
                &["merge-base", "--is-ancestor", followed, TIP].map(AsRef::as_ref),
                &[],
                Vec::new(),
            );
            match is_there {
                Ok(_) => {}
                Err(GitError::Failed { .. }) => {
                    return Err(SourceError::Rewritten(followed.into()));
                }
                Err(error) => return Err(error.into()),
            }
        }
        let without = followed.map(|followed| format!("^{followed}"));
        let revisions: Vec<_> = std::iter::once(TIP).chain(without.as_deref()).collect();
        let incoming = match self.git().signatures(&revisions, self.signers)? {
            History::Checked(incoming) => incoming,
            History::CannotCheck(why) => return Err(SourceError::CannotCheck(why)),
        };
        let newest = newest_trusted(&incoming, followed);
        Ok(Chosen {
            is_new: newest.is_some(),
            commit: newest.or_else(|| followed.map(str::to_owned)),
        })
    }

    /// Puts the files of a commit into the checkout. One that cannot give them goes, so the next run
    /// fetches it afresh.
    pub fn check_out(&self, commit: &str) -> Result<(), SourceError> {
        self.files_of(commit).inspect_err(|_| {
            let _ = fs::remove_dir_all(&self.checkout);
        })
    }

    fn files_of(&self, commit: &str) -> Result<(), SourceError> {
        self.clear_locks()?;
        let quiet = ["-c", "core.hooksPath=/dev/null", "-c", "advice.detachedHead=false"];
        self.ask(&[&quiet[..], &["checkout", "-q", "--force", "--detach", commit]].concat())?;
        self.ask(&["clean", "-ffdxq"])?;
        Ok(())
    }

    /// What the branch changes at `files` since `commit`.
    pub fn unsigned(
        &self,
        commit: &str,
        files: &BTreeSet<String>,
    ) -> Result<Option<Unsigned>, SourceError> {
        let paths = files.iter().map(String::as_str);
        let list = ["diff", "--name-only", "--no-renames", "-z", commit, TIP, "--"];
        let changed = self.ask(&list.into_iter().chain(paths).collect::<Vec<_>>())?;
        let changed: Vec<_> =
            changed.split('\0').filter(|file| !file.is_empty()).map(str::to_owned).collect();
        if changed.is_empty() {
            return Ok(None);
        }
        let range = format!("{commit}..{TIP}");
        let log = ["log", "-1", "--format=%H%x00%s", &range, "--"];
        let paths = changed.iter().map(String::as_str);
        let found = self.ask(&log.into_iter().chain(paths).collect::<Vec<_>>())?;
        let (commit, subject) = found.trim_end().split_once('\0').unwrap_or_default();
        Ok(Some(Unsigned { commit: commit.into(), subject: subject.into(), files: changed }))
    }

    /// The subject of a commit, for people.
    pub fn subject(&self, commit: &str) -> Result<String, SourceError> {
        Ok(self.ask(&["log", "-1", "--format=%s", commit])?.trim_end().into())
    }
}

/// `incoming` has each commit before its parents. The key may sign in other repositories too, so a commit
/// counts only when it builds on the one the machine follows.
fn newest_trusted(incoming: &[Incoming], followed: Option<&str>) -> Option<String> {
    let mut builds_on: HashSet<&str> = followed.into_iter().collect();
    for each in incoming.iter().rev() {
        if followed.is_none()
            || each.parents.iter().any(|parent| builds_on.contains(parent.as_str()))
        {
            builds_on.insert(each.revision.as_str());
        }
    }
    let newest =
        incoming.iter().find(|each| each.trusted && builds_on.contains(each.revision.as_str()));
    newest.map(|each| each.revision.as_str().to_owned())
}

pub(crate) fn short(commit: &str) -> &str {
    commit.get(..8).unwrap_or(commit)
}
