//! The machine below the home folder: packages, files of the system and services, as `hosts.ts`
//! declares them.
//!
//! [`Hosts`] reads the declaration, on any system. On Linux, [`Run`] brings the machine in step with
//! it and [`Source`] takes the declaration from a commit that a trusted key signed.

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
pub use source::{Chosen, Source, SourceError, Unsigned};
#[cfg(target_os = "linux")]
pub use store::{Origin, Store, StoreError};
