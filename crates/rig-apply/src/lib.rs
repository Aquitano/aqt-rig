//! Makes a machine match the checkout as it is: the calls of the profile in the order `rig.ts` made
//! them, then the skill links. The apply command, init and sync share [`run`].
//!
//! Every target is decided once, as a value of `rig_files`, `rig_native::links` or `rig_tools`. A dry
//! run describes that value, and a run carries it out. Who can be asked is part of the type of a
//! run: see [`Attendance`].

mod files;
mod item;
mod links;
mod policy;
mod question;
mod report;
mod run;
mod skills;
mod steps;
mod take_back;
mod text;
mod worker;

pub use item::{Action, Item, Key, KeyOutcome, Kind, Reason};
pub use policy::WorkerPolicies;
pub use question::Questions;
pub use report::{Gap, Level, Printer, Report, is_held_by_pin};
pub use run::{
    Attendance, Attended, Env, Extent, Options, Point, Source, SourceError, Stopped, departures,
    run,
};
pub use skills::skill_plan;
pub use take_back::{SafeCopy, TakeBack, TakenBack};
