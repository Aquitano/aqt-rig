use std::ffi::OsString;
use std::path::{Path, PathBuf};

use rig_config::{FindRepoError, Machine as Remembered, ProfileChanges, compare_plans, shell_path};
use rig_native::lock::{FolderLock, Lock};
use rig_script::BuildError;
use serde::Serialize;

use crate::command::{Command, Operands};
use crate::commands::plan::described;
use crate::library::{self, Copy, MANIFEST, Shipped, Standing, standing};
use crate::outcome::{Answer, ErrorCode, Exit, Failure, Json, Outcome};
use crate::screen::Screen;
use crate::session::Session;

#[derive(clap::Args)]
pub struct List {}

impl Command for List {
    const USAGE: &'static str = "list";
    const ABOUT: &'static str =
        "Say what each module of aqt-rig's library does, and how the repo's copy of it stands";
    const EXAMPLES: &'static str = "aqt-rig module list";

    fn run(self, _: Vec<OsString>, session: &mut Session<'_>) -> Answer {
        let repo = session.repo_if_any()?;
        let copies = match &repo {
            Some(repo) => standing(repo, session.release_name()).map_err(Failure::new)?,
            None => Vec::new(),
        };
        let mut modules: Vec<_> =
            library::library().into_iter().map(|module| Listed { module, copy: None }).collect();
        for copy in copies {
            match modules.iter_mut().find(|listed| listed.module.name == copy.name) {
                Some(listed) => listed.copy = Some(copy),
                None => {
                    let module = Shipped { name: copy.name.clone(), ..Shipped::default() };
                    modules.push(Listed { module, copy: Some(copy) });
                }
            }
        }
        let flags = repo.as_ref().map(|repo| {
            format!(" --repo {}{}", shell_path(&repo.to_string_lossy()), session.home_flag())
        });
        Ok(Box::new(Library { repo, modules, flags }))
    }
}

#[derive(Serialize)]
struct Library {
    /// `None` outside of a repo.
    #[serde(skip_serializing_if = "Option::is_none")]
    repo: Option<PathBuf>,
    modules: Vec<Listed>,
    /// Name the repo in a command to copy.
    #[serde(skip)]
    flags: Option<String>,
}

#[derive(Serialize)]
struct Listed {
    #[serde(flatten)]
    module: Shipped,
    copy: Option<Copy>,
}

impl Outcome for Library {
    fn tell(&self, screen: &mut Screen) {
        for Listed { module: Shipped { name, purpose, .. }, copy } in &self.modules {
            let text = match (copy, &self.flags) {
                (Some(copy), _) if purpose.is_empty() => copy.to_string(),
                (Some(copy), _) => format!("{purpose}\n{copy}"),
                (None, Some(flags)) => format!(
                    "{purpose}\nno recorded copy; aqt-rig{flags} module add {name} copies it"
                ),
                (None, None) => purpose.clone(),
            };
            screen.info(name, text);
        }
    }

    fn json(&self) -> serde_json::Result<Json> {
        Json::result(self)
    }
}

#[derive(clap::Args)]
pub struct Add {}

impl Command for Add {
    const USAGE: &'static str = "add <module>";
    const ABOUT: &'static str =
        "Copy a TypeScript module into the repo and update any imports from aqt-rig/<module>";
    const DETAILS: &'static str = "aqt-rig module list says what each module does. Each copy belongs to the repo and can be edited there. It works only in a repo you chose with --repo or machine.yaml.";
    const EXAMPLES: &'static str =
        "aqt-rig module add agents\naqt-rig module add argus\naqt-rig module add git";
    const OPERANDS: Operands = Operands::Exactly(1);

    fn run(self, operands: Vec<OsString>, session: &mut Session<'_>) -> Answer {
        let repo = session.repo_to_use("module add")?.repo.path;
        let _held = take_copies(session, &repo)?;
        let module = operands.first().map(|name| name.to_string_lossy()).unwrap_or_default();
        let added = library::add(&repo, &module, session.release_name()).map_err(Failure::new)?;
        let library::Added { files, untouched } = added;
        Ok(Box::new(Added { module: module.into(), files, untouched }))
    }
}

#[derive(Serialize)]
struct Added {
    module: String,
    files: Vec<String>,
    /// Places a person has to look at.
    #[serde(skip_serializing_if = "Vec::is_empty")]
    untouched: Vec<String>,
}

impl Outcome for Added {
    fn tell(&self, screen: &mut Screen) {
        let Self { module, files, untouched } = self;
        files.iter().for_each(|file| screen.ok("add", file));
        for place in untouched {
            screen.warn("add", format!("{place} still names aqt-rig/{module} outside an import with a plain string; change it by hand if it imports the module"));
        }
        if untouched.is_empty() {
            let path = format!("./{}/{module}/index.ts", library::FOLDER);
            screen.info("add", format!("the import path from rig.ts is {path}. Commit the copy and {MANIFEST} with any changed imports"));
        }
    }

    fn json(&self) -> serde_json::Result<Json> {
        Json::result(self)
    }

    fn end(&self) -> Result<Exit, Failure> {
        Ok(if self.untouched.is_empty() { Exit::Done } else { Exit::NeedsYou })
    }
}

/// Takes the run lock and the lock of the repo, which runs for other home folders may share, so no two
/// runs change the copies at once. Then it finishes an add or update that was cut off.
fn take_copies(session: &Session<'_>, repo: &Path) -> Result<(FolderLock, Lock), Failure> {
    let run = session.lock_run()?;
    let held = (FolderLock::take(repo)?, run);
    library::finish_cut_off(repo).map_err(Failure::new)?;
    Ok(held)
}

#[derive(clap::Args)]
pub struct Update {}

impl Command for Update {
    const USAGE: &'static str = "update [<module>...]";
    const ABOUT: &'static str = "Update the named copies, or every copy lib/modules.json lists, to the modules this aqt-rig ships";
    const EXAMPLES: &'static str = "aqt-rig module update\naqt-rig module update agents";
    const OPERANDS: Operands = Operands::Any;

    fn run(self, operands: Vec<OsString>, session: &mut Session<'_>) -> Answer {
        let repo = session.repo_to_read()?.repo.path;
        let _held = take_copies(session, &repo)?;
        let mut copies = standing(&repo, session.release_name()).map_err(Failure::new)?;
        let names: Vec<_> = operands.iter().map(|name| name.to_string_lossy()).collect();
        if let Some(name) = names.iter().find(|name| copies.iter().all(|c| c.name != **name)) {
            return Err(Failure::new(format!(
                "{MANIFEST} lists no module {name}; aqt-rig module add {name} copies it"
            )));
        }
        copies.retain(|copy| names.is_empty() || names.iter().any(|name| *name == copy.name));
        let mut modules = Vec::new();
        for copy in copies {
            let diff = match copy.state {
                Standing::Edited | Standing::EditedAndBehind => {
                    library::difference(&repo, &copy).map_err(Failure::new)?
                }
                Standing::Current | Standing::Behind | Standing::Unknown => String::new(),
            };
            modules.push(Looked { copy, files: Vec::new(), diff });
        }
        let mut updated = Updated { modules, plan: Plan::NotAsked, stop: None };
        if updated.modules.iter().any(|module| module.copy.state == Standing::Behind) {
            updated.stop = update_behind(session, &repo, &mut updated).err();
        }
        Ok(Box::new(updated))
    }
}

/// Updates the copies that are as they were copied, and compares what `rig.ts` asks for before and
/// after. It runs no step.
fn update_behind(session: &Session<'_>, repo: &Path, updated: &mut Updated) -> Result<(), Failure> {
    let build = || session.build_plan(repo);
    let is_interrupted = || session.machine.interrupt.is_raised();
    let interrupted = |text: &str| Failure::new(text).coded(ErrorCode::Interrupted);
    let before = build();
    if is_interrupted() {
        return Err(interrupted(
            "interrupted before the update, which changed nothing: interrupted",
        ));
    }
    let behind = |module: &&mut Looked| module.copy.state == Standing::Behind;
    let paths: Vec<_> =
        updated.modules.iter_mut().filter(behind).map(|module| module.copy.path.clone()).collect();
    for module in updated.modules.iter_mut().filter(behind) {
        module.files =
            library::update(repo, &module.copy.name, session.release_name()).map_err(|error| {
                let back = go_back(repo, &paths);
                Failure::new(format!("the update stopped partway; {back}: {error}"))
            })?;
    }
    let after = build();
    if is_interrupted() {
        return Err(Failure::interrupted());
    }
    updated.plan = match (before, after) {
        (Err(_), Err(error)) => {
            return Err(unbuilt(
                "rig.ts did not build before the update and does not build with it, which stays on disk",
                &error,
            ));
        }
        (Ok(_), Err(error)) => {
            let back = go_back(repo, &paths);
            return Err(unbuilt(
                &format!("rig.ts does not build with the update, which stays on disk; {back}"),
                &error,
            ));
        }
        (Err(error), Ok(_)) => Plan::NothingBefore(error.to_string()),
        (Ok(before), Ok(after)) => {
            Plan::Changes(compare_plans(&before.plan, &after.plan).map_err(Failure::new)?)
        }
    };
    Ok(())
}

fn unbuilt(text: &str, error: &BuildError) -> Failure {
    let failure = Failure::new(format!("{text}: {error}"));
    if error.problem.is_some() { failure.coded(ErrorCode::InvalidConfig) } else { failure }
}

/// The commands that bring the copies and the manifest back to what git has.
fn go_back(repo: &Path, copies: &[String]) -> String {
    let git = format!("git -C {}", shell_path(&repo.to_string_lossy()));
    let paths = copies.iter().map(|path| shell_path(path)).collect::<Vec<_>>().join(" ");
    format!(
        "{git} restore -- {MANIFEST} {paths} and {git} clean -f -- {paths} go back to the copies before it"
    )
}

struct Updated {
    modules: Vec<Looked>,
    plan: Plan,
    /// Why it ended early.
    stop: Option<Failure>,
}

#[derive(Serialize)]
struct Looked {
    #[serde(flatten)]
    copy: Copy,
    /// The files it wrote or removed.
    #[serde(skip_serializing_if = "Vec::is_empty")]
    files: Vec<String>,
    /// How an edited copy differs from the module that ships.
    #[serde(skip_serializing_if = "String::is_empty")]
    diff: String,
}

/// What an update changed in the plan of each profile.
enum Plan {
    NotAsked,
    /// Why `rig.ts` did not build before the update.
    NothingBefore(String),
    Changes(Vec<ProfileChanges>),
}

impl Outcome for Updated {
    fn tell(&self, screen: &mut Screen) {
        for Looked { copy: Copy { name, path, state, .. }, diff, .. } in &self.modules {
            match state {
                Standing::Current => {
                    screen.ok("update", format!("{path} is the module this aqt-rig ships"));
                }
                Standing::Behind => {}
                Standing::Edited | Standing::EditedAndBehind => {
                    screen.warn("update", format!("{path} is edited, so it stays as it is; this is how it differs from the module this aqt-rig ships:"));
                    screen.text(diff);
                }
                Standing::Unknown => {
                    screen.warn(
                        "update",
                        format!("this aqt-rig ships no module {name}, so {path} stays as it is"),
                    );
                }
            }
        }
        for file in self.modules.iter().flat_map(|module| &module.files) {
            screen.ok("update", file);
        }
        match &self.plan {
            Plan::NotAsked => {}
            Plan::NothingBefore(why) => {
                screen.warn("plan", format!("rig.ts did not build before the update, so there is no plan to compare: {why}"));
            }
            Plan::Changes(changes) => {
                for ProfileChanges { profile, calls } in changes {
                    for call in calls {
                        screen.info("plan", format!("profile {profile}: {}", described(call)));
                    }
                }
                if changes.is_empty() {
                    screen.info("plan", "no profile makes another call with the update");
                }
                let next =
                    "nothing ran; review the plan above, then commit the files and aqt-rig apply";
                screen.info("update", next);
            }
        }
    }

    fn json(&self) -> serde_json::Result<Json> {
        #[derive(Serialize)]
        struct Result<'a> {
            modules: &'a [Looked],
            #[serde(skip_serializing_if = "<[_]>::is_empty")]
            plan: &'a [ProfileChanges],
        }
        let plan = match &self.plan {
            Plan::NotAsked | Plan::NothingBefore(_) => &[],
            Plan::Changes(changes) => changes.as_slice(),
        };
        Json::result(&Result { modules: &self.modules, plan })
    }

    fn end(&self) -> Result<Exit, Failure> {
        if let Some(stop) = &self.stop {
            return Err(stop.clone());
        }
        let needs_you = self.modules.iter().any(|module| match module.copy.state {
            Standing::Edited | Standing::EditedAndBehind | Standing::Unknown => true,
            Standing::Current | Standing::Behind => false,
        });
        Ok(if needs_you { Exit::NeedsYou } else { Exit::Done })
    }
}

#[derive(clap::Args)]
pub struct Outdated {}

impl Command for Outdated {
    const USAGE: &'static str = "outdated";
    const ABOUT: &'static str =
        "Say how each module the repo copied stands to the one this aqt-rig ships";
    const EXAMPLES: &'static str = "aqt-rig module outdated";

    fn run(self, _: Vec<OsString>, session: &mut Session<'_>) -> Answer {
        let repo = session.repo_to_read()?.repo.path;
        let modules = standing(&repo, session.release_name()).map_err(Failure::new)?;
        Ok(Box::new(Copies { modules }))
    }
}

#[derive(Serialize)]
struct Copies {
    modules: Vec<Copy>,
}

impl Outcome for Copies {
    fn tell(&self, screen: &mut Screen) {
        self.modules.iter().for_each(|copy| screen.info(&copy.name, copy.to_string()));
        if self.modules.is_empty() {
            screen.info(
                "outdated",
                format!("{MANIFEST} lists no module; aqt-rig module add <module> copies one"),
            );
        }
    }

    fn json(&self) -> serde_json::Result<Json> {
        Json::result(self)
    }
}

impl Session<'_> {
    /// The repo a command would work on, or `None` where nobody named one and none was found.
    fn repo_if_any(&self) -> Result<Option<PathBuf>, Failure> {
        let remembered = Remembered::load(&self.home)?;
        let (flag, environment) = self.named_repo();
        match self.search(&remembered, flag.as_deref(), environment.as_deref()) {
            Err(FindRepoError::None { .. }) => Ok(None),
            Ok(_) | Err(FindRepoError::NoRigFile { .. } | FindRepoError::NotOwned { .. }) => {
                self.find_repo().map(|found| Some(found.repo.path))
            }
        }
    }
}
