use std::ffi::OsStr;
use std::path::Path;
use std::process::Command;

use rig_native::process::{
    Containment, Input, Limits, RunError, Running, Streams, Terminal, Watch, start,
};

use super::{NETWORK, UNASKED, leave_out_location};
use crate::engine::Attendance;

/// Starts to clone a repository into a folder that does not exist yet. At a terminal git may ask for a
/// passphrase, a host key or a login and takes as long as it needs. `watch` gets what it prints.
pub fn start_clone(
    url: &OsStr,
    folder: &Path,
    attendance: Attendance,
    watch: Watch,
) -> Result<Running, RunError> {
    let mut git = Command::new("git");
    git.args(["clone", "--end-of-options"]).arg(url).arg(folder);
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
