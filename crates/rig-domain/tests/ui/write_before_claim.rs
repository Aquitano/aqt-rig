use rig_domain::{Plan, Store};

fn write<S: Store>(plan: Plan<S>) {
    let _ = plan.write();
}

fn main() {}
