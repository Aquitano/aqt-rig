use rig_sync::{Admitted, Revision};

fn admit(revision: Revision) -> Admitted {
    Admitted::own(revision)
}

fn main() {}
