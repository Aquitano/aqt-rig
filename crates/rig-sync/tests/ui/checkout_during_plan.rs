use rig_sync::{Git, GitError, PlansSync, Revision};

fn change_checkout(git: &Git, old: &Revision) -> Result<(), GitError> {
    let dry = git.plan()?;
    dry.checkout_detached(old)?;
    dry.checkout_branch("main")
}

fn main() {}
