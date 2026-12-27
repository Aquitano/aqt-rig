//! What the Argus worker may run, and when that ends.
//!
//! A [`Gate`] reads what the machine allows now. Its [`Grant`] is offered to the Hub, a job the Hub
//! assigns is admitted before its checkout is prepared, and launching it checks once more under the
//! lock that a withdrawal takes. So a job that was withdrawn never starts.

mod activation;
mod admission;
mod json;
mod policy;
pub mod protocol;

pub use activation::{ActivationError, Generation, Inactive, ManagedWorker, Withdrawn};
pub use admission::{
    Admitted, Assigned, Authority, Claim, Denied, Gate, Grant, Job, LaunchError, OfferSet, Refused,
    Standalone, Started,
};
pub use policy::{
    Agent, Digest, Policy, PolicyError, Project, Recipe, Settings, Token, TokenError,
};
