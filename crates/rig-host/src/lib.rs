//! The machine below the home folder: packages, files of the system and services, as the `hosts` of
//! `rig.ts` declare them.
//!
//! [`Hosts`] reads the declaration, on any system. On Linux, [`Run`] brings the machine in step with
//! it and [`Source`] takes the declaration from the config repo.

mod declared;
#[cfg(target_os = "linux")]
mod run;
#[cfg(target_os = "linux")]
mod shell;
#[cfg(target_os = "linux")]
mod source;
#[cfg(target_os = "linux")]
mod store;

pub use declared::{Changes, File, Host, Hosts, HostsError, Module, Resource, Step};
#[cfg(target_os = "linux")]
pub use run::{Done, Event, Failed, How, Run, RunError, Waiting};
#[cfg(target_os = "linux")]
pub use shell::{Shell, ShellError};
#[cfg(target_os = "linux")]
pub use source::{Source, SourceError, Unsigned};
#[cfg(target_os = "linux")]
pub use store::{Made, Origin, Store, StoreError};
