//! What aqt-rig remembers of its runs on a machine, typed, and which skill it links where.
//!
//! [`State`] is `state.json`, which the Go program reads and writes too. A part a run did not change
//! is saved as it was read, with whatever a later release put there. A part that uses words of a
//! later release is [`Remembered::Later`], so it neither stops a run nor gets lost.
//!
//! [`SkillPlan`] decides from the config, the records and the folders on disk which skill links
//! there should be. `rig_native::links` makes and removes them.

mod apply;
mod compiled;
mod hold;
mod linked;
mod moment;
mod runs;
mod skills;
mod state;
mod sync;

pub use apply::{
    ApplyResult, Changes, LinkAction, LinkChange, SkillAction, SkillChange, StepChange, StepOutcome,
};
pub use compiled::{Compiled, CompiledError, CompiledId, CompiledStore, NoCompiledId};
pub use hold::{Hold, HoldError, WriterError, lock_to_write};
pub use linked::{Replaced, ReplacedLink};
pub use moment::Moment;
pub use runs::{
    Ended, Journal, JournalError, KEPT_RUNS, NoRunId, Run, RunEnd, RunId, Runs, Start, Trust,
};
pub use skills::{
    AgentFolder, AgentSkills, Held, Skill, SkillPlan, SkillPlanError, SkillRecords,
    UnreadableFolder, Verdict, is_usable, skill_records,
};
pub use state::{
    Event, ExtensionFailure, Extensions, InstalledStep, ManagerUpgrade, RecordedAction, Remembered,
    ReportResult, SelfUpgradeFailure, SkillLayout, State, ToolChange, UpgradeOutcome,
    UpgradeResult, load, update,
};
pub use sync::{SyncRecord, SyncResult, WantedRelease};
