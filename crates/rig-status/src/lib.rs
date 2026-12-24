//! What `aqt-rig status` and `aqt-rig validate` find out.
//!
//! [`collect`] reads the machine and gives [`Facts`]. [`judge`] and [`render`] work on those alone,
//! so `status --json`, the report and the text all come from one [`Status`]. Its JSON is a contract
//! with other programs, which `docs/report.schema.json` describes.
//!
//! [`validate`] lists every problem of a config at once.

mod collect;
mod document;
mod health;
mod record;
mod text;
pub mod validate;

pub use collect::{Request, Scheduler, SchedulerError, Sources, collect};
pub use document::{
    Agent, Apply, ApplyState, Commit, Difference, Extensions, Facts, FileDifference, Files, Logs,
    Machine, NotLinked, NotLinkedWhy, Reason, Repo, Rollback, SCHEMA_VERSION, Sender, Skills,
    Status, Sync, SyncState, Timer, TimerState, Uncollected, Upgrade, UpgradeState, WaitCounts,
    Waiting, WaitingFile, json,
};
pub use health::{Code, Finding, Health, Severity, Verdict, judge};
pub use record::{held_back, pin_check, sync_log};
pub use text::{Reader, held_text, linger_hint, render};
