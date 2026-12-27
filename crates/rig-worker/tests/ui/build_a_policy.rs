use rig_worker::{Digest, Policy, Settings};

fn build(settings: Settings, digest: Digest) -> Policy {
    Policy { settings, digest }
}

fn main() {}
