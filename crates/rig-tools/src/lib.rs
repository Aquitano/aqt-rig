//! The programs aqt-rig starts for a config: the steps of a profile, Varlock, which reads the values,
//! and tsc, with the downloads of the last two.
//!
//! Every program starts for a [`Place`], whose [`Interrupt`] ends it. What a repo names runs only when
//! the user chose that repo.

mod ask;
mod git;
mod http;
#[cfg(test)]
mod matches_go;
mod pins;
mod place;
mod steps;
mod tools;
mod typescript;
mod unpack;
mod values;
mod varlock;

pub use ask::{Answer, Post, Reply, SendError};
pub use git::{
    GuardError, Unguarded, find_unguarded, in_work_tree, is_local_ignored, may_have_local,
};
pub use http::{Expected, FetchError, Http};
pub use pins::{Asset, Packing, Tool, platform};
pub use place::{Environment, Interrupt, Place};
pub use steps::{
    CommandFailed, Env, Outcome, Runner, Step, StepError, StepLimits, Why, Writer, Writers, hash,
};
pub use tools::{InstallError, TSCONFIG, Tools, WhyNotInstalled};
pub use typescript::{Mapper, TypeCheck, TypeCheckError};
pub use unpack::UnpackError;
pub use values::{AskError, Audience, LoadError, Prompter, Values, declare_hint, names};
pub use varlock::{
    Cause, CodegenError, EnvFile, Item, ItemProblem, LOCAL, Loaded, SCHEMA, Unread, or_pin,
    profile_header,
};
