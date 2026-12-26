//! What aqt-rig does with the rest of the machine: the timer that runs sync, the upgrades of tools
//! and of aqt-rig itself, the extensions of a repo, the pre-push hook and the report.
//!
//! Every program of the machine runs through [`Programs`], so a caller sees and replaces each one.
//! Only git is asked directly, about the repo alone. Nothing here prints: what a person should read
//! is a value with a level.

mod commits;
mod extensions;
mod hook;
mod programs;
mod report;
mod self_upgrade;
mod timer;
mod upgrade;

pub use commits::CommitError;
pub use extensions::{
    EVENT_VARIABLE, EXTENSIONS_FOLDER, ExtensionError, ExtensionRun, InstallError, NoNode,
    NodeError, NodeSearch, extensions_lock, has_extension, install_extensions,
};
pub use hook::{
    HOOK_LINE, HOOK_SCRIPT, Hook, HookError, HookPlace, PushError, PushedCommit, Refusal,
    check_push, ensure_hook, read_commit,
};
pub use programs::{Call, CallError, Level, Programs, SystemPrograms, Why};
pub use report::{
    COLLECT_LIMIT, REPORT_LIMIT, Report, ReportError, Sender, Source, TokenError, read_token,
    report_body,
};
pub use self_upgrade::{
    Installed, SELF_LIMIT, SELF_RETRY, SelfUpgrade, SelfUpgradeError, latest_release, release_of,
};
pub use timer::{
    DEFAULT_TIMER_NAME, Host, Job, JobError, SCHEDULED_FLAG, Timer, TimerError, TimerState,
    escape_xml,
};
pub use upgrade::{
    UNATTENDED_LIMIT, Upgrade, UpgradeError, UpgradeNote, UpgradeStep, is_due, upgrade_lock,
};
