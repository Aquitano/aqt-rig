use std::ffi::OsStr;
use std::path::Path;
use std::process::Command;

use rig_native::process::{
    Containment, Input, Limits, RunError, Running, Streams, Terminal, Watch, start,
};

use super::{Git, GitError, NETWORK, UNASKED, leave_out_location};
use crate::engine::Attendance;

/// Starts to clone a repository into a folder that does not exist yet. At a terminal git may ask for a
/// passphrase, a host key or a login and takes as long as it needs. `watch` gets what it prints. The
/// hook that a clone ends with does not run: see [`start_clone_hook`].
pub fn start_clone(
    url: &OsStr,
    folder: &Path,
    attendance: Attendance,
    watch: Watch,
) -> Result<Running, RunError> {
    let mut git = Command::new("git");
    git.args(["-c", "core.hooksPath=/dev/null", "clone", "--end-of-options"]).arg(url).arg(folder);
    begin(git, attendance, watch)
}

/// Starts the post-checkout hook of a finished clone in the folder that it stays in, as git does at
/// the end of a clone. A clone without a commit has none.
pub fn start_clone_hook(
    folder: &Path,
    attendance: Attendance,
    watch: Watch,
) -> Result<Option<Running>, GitError> {
    let clone = Git::new(folder.into(), String::new(), None);
    let Some(head) = clone.ask(["rev-parse", "-q", "--verify", "HEAD"])? else { return Ok(None) };
    let mut git = Command::new("git");
    git.arg("-C").arg(folder);
    match clone.run(["hook", "-h"]) {
        Err(GitError::Failed { code: 129, .. }) => {
            git.args(["hook", "run", "--ignore-missing", "post-checkout", "--"]);
            git.args([&*"0".repeat(head.len()), &head, "1"]);
        }
        // Git before 2.36 has no command for a hook, and runs this one after every checkout.
        Ok(_) | Err(_) => {
            git.args(["checkout", "--quiet"]);
        }
    }
    begin(git, attendance, watch).map(Some).map_err(|error| GitError::NotRun(error.failure))
}

fn begin(mut git: Command, attendance: Attendance, watch: Watch) -> Result<Running, RunError> {
    leave_out_location(&mut git);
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
