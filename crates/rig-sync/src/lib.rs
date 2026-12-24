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
mod path;
mod report;
mod scope;
mod source;
mod steps;
mod survey;
mod trust;

pub use engine::{Attendance, Host, Options, Outgoing, SharedChange, Step, plan, run};
pub use git::{
    Departed, Departure, Git, GitError, IgnoreRule, may_have_history, points_elsewhere,
    start_clone, without_users,
};
pub use path::RepoPath;
pub use report::{
    Code, Committed, Held, Report, Setting, SettingState, State, Stopped, Update, Waiting, Why,
    list, one_line,
};
pub use scope::{MANIFEST, Pending, SKILL_FILE, Scope, ScopeError};
pub use source::{
    Advanced, Checkout, Combined, Distance, History, Incoming, LocalChange, PlansSync, Published,
    Revision, ShareCommit, SyncSource, TreeFile,
};
pub use survey::{Basis, Standing, Survey, SurveyError, Surveyed, Tracked, config_ahead, pending};
pub use trust::Admitted;
