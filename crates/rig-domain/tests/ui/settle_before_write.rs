use rig_domain::{Claimed, Journal, Store};

fn settle<S: Store, J: Journal<S::Key, S::Value>>(claimed: Claimed<S, J>) {
    let _ = claimed.settle();
}

fn main() {}
