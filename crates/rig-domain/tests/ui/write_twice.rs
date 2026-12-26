use rig_domain::{Claimed, Journal, Store};

fn write<S: Store, J: Journal<S::Key, S::Value>>(claimed: Claimed<S, J>) {
    let _ = claimed.write();
    let _ = claimed.write();
}

fn main() {}
