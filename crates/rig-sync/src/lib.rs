//! How a machine shares its own skills and preferences and takes in what others changed.
//!
//! [`run`] holds the rules. It reaches the shared history through a [`SyncSource`], which [`Git`]
//! implements, and the rest of aqt-rig through a [`Host`]. Neither knows the other, so another
//! transport replaces Git without touching a rule.
//!
//! A source moves the checkout only to an [`Admitted`] revision, and only this crate makes one.
//!
//! [`plan`] is the dry run. It runs the same rules over a source that has no step that writes to
//! the checkout, the index, the branch or the remote.

mod engine;
mod git;
mod login;
mod path;
mod report;
mod scope;
mod secrets;
mod source;
mod steps;
mod survey;
mod trust;

pub use engine::{
    Attendance, Host, Options, Outgoing, RevisionView, SharedChange, Step, plan, run,
};
pub use git::{
    AtHead, Contents, Departed, Departure, Flagged, Git, GitError, IgnoreRule, NotVouched,
    cloned_commit, is_unfiltered_blob, may_have_history, points_elsewhere, start_clone,
    start_clone_files, start_clone_hook,
};
pub use login::{may_go_on_as_url, shown_url, without_logins};
pub use path::RepoPath;
pub use report::{
    Code, Committed, Held, Report, Setting, SettingState, State, Stopped, Update, Waiting, Why,
    list, one_line,
};
pub use scope::{MANIFEST, Pending, SKILL_FILE, Scope, ScopeError};
pub use secrets::Secret;
pub use source::{
    Advanced, Checkout, Combined, Distance, History, Incoming, LocalChange, PlansSync, Published,
    Revision, ShareCommit, SyncSource, TreeFile,
};
pub use survey::{Basis, Standing, Survey, SurveyError, Surveyed, Tracked, config_ahead, pending};
pub use trust::Admitted;
