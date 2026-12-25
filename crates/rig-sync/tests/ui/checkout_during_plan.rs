use rig_sync::{GitError, PlansSync, Revision};

fn change_checkout(git: &rig_sync::Git, old: &Revision) -> Result<(), GitError> {
    let dry = git.plan()?;
    dry.checkout_detached(old)?;
    dry.checkout_branch("main")
}

fn main() {}
