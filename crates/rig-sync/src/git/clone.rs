use std::ffi::OsStr;
use std::path::Path;
use std::process::Command;

use rig_native::process::{
    Containment, Input, Limits, RunError, Running, Streams, Terminal, Watch, start,
};

use super::{Git, GitError, NETWORK, UNASKED, leave_out_location};
use crate::engine::Attendance;

/// Starts to clone a repository into a folder that does not exist yet, without its files. At a terminal
/// git may ask for a passphrase, a host key or a login and takes as long as it needs. `watch` gets what
/// it prints.
pub fn start_clone(
    url: &OsStr,
    folder: &Path,
    attendance: Attendance,
    watch: Watch,
) -> Result<Running, RunError> {
    let mut git = Command::new("git");
    git.args(["clone", "--no-checkout", "--end-of-options"]).arg(url).arg(folder);
    begin(git, attendance, watch)
}

/// The commit of a new clone, or `None` when the repository has none.
pub fn cloned_commit(folder: &Path) -> Result<Option<String>, GitError> {
    Git::new(folder.into(), String::new(), None).ask(["rev-parse", "-q", "--verify", "HEAD"])
}

/// Starts to write the files of a new clone, and no ref. The checkout hook does not run, since the clone
/// is not where it stays yet.
pub fn start_clone_files(
    folder: &Path,
    attendance: Attendance,
    watch: Watch,
) -> Result<Running, RunError> {
    let mut git = Command::new("git");
    git.arg("-C").arg(folder).args(["read-tree", "-m", "-u", "HEAD"]);
    begin(git, attendance, watch)
}

const RUN_HOOK: &str = r#"alias.run-hook=!f() { hook="$(git rev-parse --git-path hooks)/post-checkout"; [ ! -x "$hook" ] || "$hook" "$@"; }; f"#;

/// Starts the post-checkout hook of a clone that is where it stays, as git does at the end of a clone.
pub fn start_clone_hook(
    folder: &Path,
    commit: &str,
    attendance: Attendance,
    watch: Watch,
) -> Result<Running, RunError> {
    let clone = Git::new(folder.into(), String::new(), None);
    let mut git = Command::new("git");
    git.arg("-C").arg(folder);
    if clone.ask(["hook", "-h"]).is_ok_and(|help| help.is_none()) {
        // Git before 2.36 has no command for a hook. Its shell knows how to start one on Windows too.
        git.args(["-c", RUN_HOOK, "run-hook"]);
    } else {
        git.args(["hook", "run", "--ignore-missing", "post-checkout", "--"]);
    }
    git.args([&*"0".repeat(commit.len()), commit, "1"]);
    leave_out_location(&mut git);
    git.env("GIT_DIR", folder.join(".git"));
    start_shown(git, attendance, watch)
}

fn begin(mut git: Command, attendance: Attendance, watch: Watch) -> Result<Running, RunError> {
    leave_out_location(&mut git);
    start_shown(git, attendance, watch)
}

fn start_shown(
    mut git: Command,
    attendance: Attendance,
    watch: Watch,
) -> Result<Running, RunError> {
    let (deadline, terminal, input) = match attendance {
        Attendance::Terminal => (None, Terminal::Shared, Input::Own),
        Attendance::Scheduled | Attendance::Unattended => {
            git.envs(UNASKED);
            (Some(NETWORK), Terminal::Detached(Containment::MayOutlive), Input::Nothing)
        }
    };
    let limits = Limits { deadline, terminal, output: usize::MAX };
    start(git, limits, Streams { input, watch: Some(watch), ..Streams::default() })
}
