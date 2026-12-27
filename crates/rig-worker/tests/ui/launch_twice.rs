use std::process::Command;

use rig_native::process::{Limits, Streams};
use rig_worker::Admitted;

fn start(job: Admitted, one: Command, two: Command, limits: Limits) {
    let _ = job.launch(one, limits, Streams::default());
    let _ = job.launch(two, limits, Streams::default());
}

fn main() {}
