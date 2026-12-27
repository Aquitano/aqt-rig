//! Writes the files a profile declares into the home folder, and gives back what was there before
//! when a line goes, without losing what an app wrote.
//!
//! [`Files::decide`] reads a target and decides every key of it, or its whole text, by the rule of
//! `rig_domain`. The preview, the diff and the write all come from that one [`Decided`]. Only
//! [`Decided::apply`] writes, and it puts nothing over a file that no longer holds the bytes the
//! decision was made on.
//!
//! What a file with a secret in it did is told without the names of its keys: see [`Addresses`].

mod apply;
mod compare;
mod decide;
mod error;
mod facts;
mod held;
mod outcome;
mod preview;
mod question;
mod records;
mod render;
mod store;
mod target;

pub use apply::Point;
pub use compare::{Comparison, Difference, KeyDifference, Values};
pub use decide::{Decided, Files};
pub use error::{FileError, SettingsError, Unusable};
pub use held::{Held, HeldKeys};
pub use outcome::{
    Address, Addresses, AppChanged, Effect, FileAction, FileChange, FolderBack, InTheWay, Outcome,
    State, Why, Withheld,
};
pub use preview::AfterRelease;
pub use question::{About, Consent, Question};
pub use records::Released;
pub use target::TargetFile;
