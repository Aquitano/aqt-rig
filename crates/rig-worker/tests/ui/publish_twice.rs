use rig_worker::{Digest, Policy, Withdrawn};

fn publish(withdrawn: Withdrawn, policy: &Policy, binary: &Digest) {
    let _ = withdrawn.publish(policy, binary);
    let _ = withdrawn.publish(policy, binary);
}

fn main() {}
