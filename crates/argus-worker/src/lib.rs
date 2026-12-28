//! The Argus machine service. It sends the state of this machine to a Hub, claims jobs there and runs
//! the ones the owner's config allows.
//!
//! `rig-worker` decides what may run and speaks the protocol. This crate does the rest: requests, the
//! checkout of a job, readings of the machine, and the registration as a service.

mod checkout;
mod host;
mod hub;
mod inventory;
mod job;
mod output;
mod power;
mod service;
mod telemetry;
mod work;

use std::collections::BTreeSet;
use std::sync::Arc;

pub use host::Host;
pub use service::{Manager, Registration, Service, ServiceError};
pub use work::{Setup, StartError, Stop, Timing, Worker};

/// Takes each line for whoever looks after the worker. No line holds the token or what a job wrote.
pub type Log = Arc<dyn Fn(&str) + Send + Sync>;

/// What was wrong the last time. A trouble that lasts is logged once.
#[derive(Default)]
struct Lasting(BTreeSet<String>);

impl Lasting {
    fn now(&mut self, troubles: impl IntoIterator<Item = String>, log: &Log) {
        let troubles = BTreeSet::from_iter(troubles);
        troubles.difference(&self.0).for_each(|trouble| log(trouble));
        self.0 = troubles;
    }
}
