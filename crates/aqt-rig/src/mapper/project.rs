//! What one checkout tells TypeScript. TypeScript opens the project again when a watched file changes.

use std::ffi::OsStr;
use std::fs;
use std::io;
use std::path::{Path, PathBuf};
use std::time::{Duration, SystemTime};

use rig_config::{MACHINES_FILE, NamedBy, Repo};
use rig_native::atomic::private_draft;
use rig_status::validate::uses_mapper;
use rig_sync::{Git, SKILL_FILE};
use rig_tools::{CodegenError, Interrupt, Place, SCHEMA};

use super::names::Names;
use super::schemas::AgentSchemas;
use super::slashed;
use crate::editor::{
    FOLDER, MAPPER_INDEX, TYPES_FILE, files, generate_in, has_mapper, repository_types,
};
use crate::machine::Machine;

/// Tells the mapper that tsc runs once, so nothing has to be watched.
const ONCE: &str = "AQT_RIG_MAPPER_ONCE";
const NO_VALUES: &str =
    "export type CoercedEnvSchema = {}; export type PublicCoercedEnvSchema = {};\n";
const SCRATCH: &str = "types-";
/// Varlock writes types in less time, so an older folder is what a mapper left that was stopped then.
const LEFT_AFTER: Duration = Duration::from_mins(4);

#[derive(Debug, thiserror::Error)]
pub enum OpenError {
    #[error("run aqt-rig --repo . validate to set up the TypeScript mapper")]
    NotSetUp,
    #[error("list the files of the repo: {0}")]
    List(#[source] io::Error),
    #[error(transparent)]
    Values(#[from] CodegenError),
}

pub struct Project {
    /// The TypeScript that `.rig/mapper/repo.aqt` stands for.
    pub types: Result<String, OpenError>,
    /// machines.yaml, when its profiles are checked against `rig.ts`.
    pub machines: Option<String>,
    pub watched: Vec<String>,
    _names: Option<Names>,
    _schemas: Option<AgentSchemas>,
}

impl Project {
    pub fn open(machine: &Machine, config_file: &Path) -> Self {
        let repo = config_file.parent().filter(|repo| repo.is_absolute());
        let Some(repo) = repo.filter(|repo| has_mapper(repo, &machine.mapper)) else {
            return Self::without_types(OpenError::NotSetUp, Vec::new());
        };
        let runs_once = machine.variable(ONCE).is_some_and(|value| value == "1");
        let index = git_index(repo);
        // Before the files are listed, so no change between the two is missed.
        let watcher = if runs_once { None } else { Names::watcher(repo) };
        let files = match files(repo) {
            Ok(files) => files,
            Err(error) => {
                return Self::without_types(
                    OpenError::List(error),
                    watched(repo, index, &[], false),
                );
            }
        };
        let mut project = Self {
            types: Ok(String::new()),
            machines: None,
            watched: watched(repo, index, &files, watcher.is_some()),
            _names: watcher.map(|watcher| {
                Names::follow(watcher, repo.into(), machine.mapper.clone(), files.clone())
            }),
            _schemas: None,
        };
        project.types = project.read_types(machine, repo, &files, runs_once);
        project
    }

    fn without_types(why: OpenError, watched: Vec<String>) -> Self {
        Self { types: Err(why), machines: None, watched, _names: None, _schemas: None }
    }

    fn read_types(
        &mut self,
        machine: &Machine,
        repo: &Path,
        files: &[String],
        runs_once: bool,
    ) -> Result<String, OpenError> {
        let home = machine.variable("AQT_RIG_HOME").map(PathBuf::from);
        let home = home.unwrap_or_else(|| machine.home.clone());
        let mut types = types_of_values(machine, repo, &home)?;
        types += &repository_types(repo, files).map_err(OpenError::List)?;
        let schemas = AgentSchemas::of_repo(machine, &home, files);
        for (file, text) in schemas.installed() {
            self.watched.push(file);
            types += &text;
        }
        let machines = repo.join(MACHINES_FILE);
        if !runs_once {
            self._schemas = schemas.keep_fresh(machine);
            // `validate` checks the assignments itself, even where there is no tsc.
            if uses_mapper(repo, &[".yaml"])
                && machines.symlink_metadata().is_ok_and(|found| found.is_file())
            {
                self.machines = Some(slashed(&machines.to_string_lossy()));
                types += "import type {} from \"../../machines.yaml\";\n";
            }
        }
        Ok(types)
    }
}

/// Has Varlock write the types into a folder of this run's own, two below the repo as the import in its
/// schema expects.
fn types_of_values(machine: &Machine, repo: &Path, home: &Path) -> Result<String, CodegenError> {
    if !repo.join(SCHEMA).exists() {
        return Ok(NO_VALUES.into());
    }
    let parent = repo.join(FOLDER);
    remove_left(&parent);
    let scratch = private_draft(SCRATCH, &parent)?;
    let name = scratch.path().file_name().unwrap_or_default().to_string_lossy().into_owned();
    let place = Place {
        home: home.into(),
        repo: Repo { path: repo.into(), named_by: NamedBy::Flag, skipped: None },
        environment: machine.environment.clone(),
        interrupt: Interrupt::default(),
    };
    generate_in(&place, &format!("{FOLDER}/{name}"), TYPES_FILE)
}

fn remove_left(parent: &Path) {
    let now = SystemTime::now();
    for entry in fs::read_dir(parent).into_iter().flatten().flatten() {
        let is_left = entry.file_name().to_string_lossy().starts_with(SCRATCH)
            && entry.metadata().is_ok_and(|found| {
                let age = found.modified().ok().and_then(|then| now.duration_since(then).ok());
                found.is_dir() && age.is_some_and(|age| age > LEFT_AFTER)
            });
        if is_left {
            // What cannot go now goes with a later project.
            let _ = fs::remove_dir_all(entry.path());
        }
    }
}

/// Git's index, which a git worktree keeps outside the repo's folder.
fn git_index(repo: &Path) -> Option<String> {
    let args = ["rev-parse", "--path-format=absolute", "--git-path", "index"].map(OsStr::new);
    let path = Git::new(repo.into(), String::new(), None).question(&args, &[], Vec::new()).ok()?;
    Some(slashed(str::from_utf8(&path).ok()?.trim_end_matches(['\r', '\n'])))
}

/// The files whose change makes TypeScript open the project again. A watcher tells of files that come
/// and go, so only what these hold matters then.
fn watched(repo: &Path, index: Option<String>, files: &[String], has_watcher: bool) -> Vec<String> {
    let mut names = vec![MAPPER_INDEX, SCHEMA, ".gitignore"];
    if !has_watcher {
        names.push(MACHINES_FILE);
    }
    let matters = |file: &&str| {
        let name = file.rsplit('/').next().unwrap_or(file);
        !has_watcher
            || [SKILL_FILE, ".gitignore", ".env"].contains(&name)
            || name.starts_with(".env.")
    };
    names.extend(files.iter().map(String::as_str).filter(matters));
    names.sort_unstable();
    names.dedup();
    let names = names.into_iter().map(|name| slashed(&repo.join(name).to_string_lossy()));
    names.chain(index).collect()
}
