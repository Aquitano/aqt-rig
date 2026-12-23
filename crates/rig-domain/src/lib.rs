//! Who owns what is at an address, and what a run may do there.
//!
//! [`Plan::new`] decides, and the same decisions serve a preview and a run. A run then goes
//! through [`Plan::claim`], [`Claimed::write`] and [`Written::settle`]. Each step takes the one
//! before it by value, so a write without a saved claim, and a second write from one claim, do not
//! compile.
//!
//! The crate reads and writes nothing. A [`Store`] is what a caller has already read, so a file that
//! could not be read never reaches a decision and never counts as absent.

mod decision;
mod transaction;

pub use decision::{
    Authority, Content, Decision, Intent, Kept, Mode, Observation, Record, Release,
};
pub use transaction::{
    Address, Claimed, Decided, Failure, Journal, Plan, Records, RunResult, Store, WriteError,
    Written,
};
