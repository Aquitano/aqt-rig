//! The table of commands. Each one is a type in a file of its own.

use crate::command::Entry;

mod apply;
mod completion;
mod diff;
mod env;
mod history;
mod hook;
pub mod host;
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

const DAILY: &str = "Everyday";
const START: &str = "Set up";
const WRITE: &str = "Write the config";
const MACHINE: &str = "Whole machines";
const BACK: &str = "Look back and undo";
const UPGRADE: &str = "Upgrade";

const COMMANDS: &[Entry] = &[
    Entry::of::<status::Status>().under(DAILY),
    Entry::of::<sync::Sync>().under(DAILY),
    Entry::of::<apply::Apply>().under(DAILY),
    Entry::of::<diff::Diff>().under(DAILY),
    Entry::of::<new::New>().under(START),
    Entry::of::<init::Init>().under(START),
    Entry::of::<timer::Timer>().under(START),
    Entry::of::<tools::Tools>().under(START),
    Entry::group(
        "skill",
        "Install or print the embedded aqt-rig agent skill",
        &[Entry::of::<skill::Install>(), Entry::of::<skill::Print>()],
    )
    .under(START),
    Entry::of::<completion::Completion>().under(START),
    Entry::of::<validate::Validate>().under(WRITE),
    Entry::of::<plan::Plan>().under(WRITE),
    Entry::of::<why::Why>().under(WRITE),
    Entry::of::<profiles::Profiles>().under(WRITE),
    Entry::group(
        "module",
        "List the modules of aqt-rig's library, copy one into the repo, or update a copy",
        &[
            Entry::of::<module::List>(),
            Entry::of::<module::Add>(),
            Entry::of::<module::Update>(),
            Entry::of::<module::Outdated>(),
        ],
    )
    .under(WRITE),
    Entry::group(
        "env",
        "Declare the values rig.ts reads as env.NAME, which aqt-rig reads with Varlock",
        &[Entry::of::<env::Add>()],
    )
    .under(WRITE),
    Entry::group(
        "host",
        "Set up and run a whole Linux machine from hosts.ts",
        &[
            Entry::of::<host::List>(),
            Entry::of::<host::Setup>(),
            Entry::of::<host::Plan>(),
            Entry::of::<host::Apply>(),
            Entry::of::<host::Sync>(),
            Entry::of::<host::Status>(),
        ],
    )
    .under(MACHINE),
    Entry::of::<history::History>().under(BACK),
    Entry::of::<rollback::Rollback>().under(BACK),
    Entry::of::<resume::Resume>().under(BACK),
    Entry::of::<revision::Revision>().under(BACK),
    Entry::of::<upgrade::Upgrade>().under(UPGRADE),
    Entry::of::<self_upgrade::SelfUpgrade>().under(UPGRADE),
    Entry::of::<pin::Pin>().under(UPGRADE),
    Entry::group("hook", "Run a git hook aqt-rig installed", &[Entry::of::<hook::PrePush>()])
        .hidden(),
];
