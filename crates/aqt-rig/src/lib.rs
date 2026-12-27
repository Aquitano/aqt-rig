//! The commands of aqt-rig and what they print.
//!
//! [`run`] runs one command line on a [`Machine`], which holds everything a command reaches outside
//! the folders it works on. A command gives one value, an [`Outcome`], and the lines for a person and
//! the JSON document are two renderings of it.
//!
//! To add a command, write a type that implements [`Command`] in a file of its own under `commands`
//! and name it in the table there.

mod after;
mod agent_skill;
mod applying;
mod checkout;
mod cloning;
mod command;
mod commands;
mod downloads;
mod editor;
mod example;
mod library;
mod machine;
mod mapper;
mod outcome;
mod releases;
mod repo_files;
mod screen;
mod session;
mod syncing;
mod terminal;
mod timer;
mod upgrades;

pub use command::{Command, Operands, run};
pub use machine::{Clock, HandOver, Machine, MakePrograms, Streams};
pub use mapper::answer_typescript;
pub use outcome::{Answer, Exit, Failure, Json, Outcome};
pub use screen::Screen;
pub use session::Session;
pub use terminal::Person;
