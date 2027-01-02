//! Reads what a config repo and a machine declare, and says everything that is wrong with it.
//!
//! [`Config::read`] takes `rig.yaml` and what `rig.ts` built. It never stops at a problem: the
//! problems are a list, and [`Config::check`] finds every one. A command that needs one profile asks
//! for its [`Plan`], which is an error while anything in it is wrong. [`Known`] then fills in what
//! only the machine knows. A [`Secret`] stays one until something writes it to a file.

mod call;
mod check;
mod config;
mod describe;
mod known;
mod machine;
mod pin;
mod preference;
mod problem;
mod repo;
mod rig_file;
mod skills;
mod text;
mod tree;
mod url;
mod value;
mod yaml;

pub use call::{
    Action, Call, CallKind, Clean, Command, Condition, Download, File, FileFormat, Link, Os, Shell,
    Site, Step, Undo,
};
pub use check::is_variable_name;
pub use config::{
    Checked, Choice, ChosenBy, Config, DeclaredHost, ENTRY_FILE, Plan, RepoLink, Shared, SkillNames,
};
pub use describe::{
    CallChange, CompareError, PlanComparison, PlannedCall, PlannedKind, ProfileChanges,
    ProfilePlan, compare_plans,
};
pub use known::{
    Available, Decision, Exposed, Filled, Given, Known, Secret, Waits, Withheld, add_new,
    check_distro, facts, short_hostname, user,
};
pub use machine::{
    BadId, MACHINES_FILE, Machine, assigned_profiles, check_id, machine_file, report_token_file,
    save_report_token,
};
pub use pin::{Pin, PinCheck, PinError, PinVerdict, RELEASES, Release, SetPinError, with_pin};
pub use preference::{PREFERENCES_FOLDER, Preference, TooLong, preference_file};
pub use problem::{ConfigError, Problem, Problems};
pub use repo::{FindRepoError, NamedBy, Repo, Search, expand_home};
pub use rig_file::{Manager, Period, RIG_FILE, Rig, SyncSettings, UpgradeSettings, has_rig_file};
pub use skills::{SkillFolder, clashing_skills, skill_folder_of};
pub use text::{Pattern, escape_html, ps_literal, quote, shell_path, shell_word, suggest};
pub use tree::{CommitFile, EntryKind, Tree};
pub use url::{ReportUrlError, check_report_url};
pub use value::{Choices, Data, Fact, Leaf, Literal, Mode, Reference, Value, ValueError};
pub use yaml::SyntaxError;
