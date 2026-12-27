//! The table of commands. Each one is a type in a file of its own.

use crate::command::Entry;

mod apply;
mod diff;
mod env;
mod history;
mod hook;
mod init;
mod module;
mod new;
mod pin;
pub mod plan;
mod profiles;
mod resume;
mod revision;
mod rollback;
mod self_upgrade;
mod skill;
pub mod status;
mod sync;
mod timer;
mod tools;
mod upgrade;
mod validate;
mod why;

pub const ROOT: Entry =
    Entry::group("aqt-rig", "Make this machine match its config repository", COMMANDS)
        .with_example("aqt-rig status");

const COMMANDS: &[Entry] = &[
    Entry::of::<new::New>(),
    Entry::of::<init::Init>(),
    Entry::of::<plan::Plan>(),
    Entry::of::<apply::Apply>(),
    Entry::of::<diff::Diff>(),
    Entry::of::<why::Why>(),
    Entry::of::<sync::Sync>(),
    Entry::of::<status::Status>(),
    Entry::of::<upgrade::Upgrade>(),
    Entry::of::<self_upgrade::SelfUpgrade>(),
    Entry::of::<timer::Timer>(),
    Entry::of::<tools::Tools>(),
    Entry::of::<validate::Validate>(),
    Entry::of::<profiles::Profiles>(),
    Entry::of::<revision::Revision>(),
    Entry::of::<pin::Pin>(),
    Entry::group(
        "module",
        "List the modules of aqt-rig's library, copy one into the repo, update a copy, or say which copies are behind",
        &[
            Entry::of::<module::List>(),
            Entry::of::<module::Add>(),
            Entry::of::<module::Update>(),
            Entry::of::<module::Outdated>(),
        ],
    ),
    Entry::group(
        "env",
        "Declare the values rig.ts reads as env.NAME, which aqt-rig reads with Varlock",
        &[Entry::of::<env::Add>()],
    ),
    Entry::group(
        "skill",
        "Install or print the embedded aqt-rig agent skill",
        &[Entry::of::<skill::Install>(), Entry::of::<skill::Print>()],
    ),
    Entry::of::<history::History>(),
    Entry::of::<rollback::Rollback>(),
    Entry::of::<resume::Resume>(),
    Entry::group("hook", "Run a git hook aqt-rig installed", &[Entry::of::<hook::PrePush>()])
        .hidden(),
];
