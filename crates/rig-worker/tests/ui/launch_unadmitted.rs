use std::process::Command;

use rig_native::process::{Limits, Streams};
use rig_worker::Assigned;

fn start(job: Assigned, command: Command, limits: Limits) {
    let _ = job.launch(command, limits, Streams::default());
}

fn main() {}
