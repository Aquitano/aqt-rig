use std::collections::BTreeSet;
use std::ffi::OsString;

use rig_apply::Extent;
use rig_config::{Config, PinCheck, PlanComparison, PlannedKind, ProfilePlan, Rig, Tree};
use rig_native::links::resolve;
use rig_state::{Event, Hold, Journal, Run, RunEnd, RunId};
use rig_sync::{Git, SyncSource};
use rig_system::read_commit;
use serde::Serialize;

use crate::applying::{Applied, Applying, By};
use crate::checkout::{Checkout, build};
use crate::command::{Command, Operands};
use crate::commands::plan::described;
use crate::outcome::{Answer, Exit, Failure, Json, Outcome};
use crate::screen::Screen;
use crate::session::Session;

#[derive(clap::Args)]
pub struct Rollback {
    #[arg(long, help = "say what going back would change and what stands in its way")]
    dry_run: bool,
}

impl Command for Rollback {
    const USAGE: &'static str = "rollback <run-id>";
    const ABOUT: &'static str =
        "Show what going back to the revision of an earlier run would change";
    const EXAMPLES: &'static str = "aqt-rig rollback 20261223T231841Z --dry-run";
    const OPERANDS: Operands = Operands::Exactly(1);

    fn run(self, operands: Vec<OsString>, session: &mut Session<'_>) -> Answer {
        let named = operands.first().map(|name| name.to_string_lossy()).unwrap_or_default();
        let id = RunId::try_from(named.into_owned()).map_err(Failure::operands)?;
        let run = Journal::of(&session.state()).run(&id).map_err(Failure::new)?;
        let run = run.ok_or_else(|| {
            Failure::new(format!("no run {id} is written down; aqt-rig history lists them"))
        })?;
        let found = session.repo_to_use("rollback")?;
        if let Some(hold) = session.rollback_hold()? {
            return Err(Failure::new(format!(
                "this machine is already held at {}; run `aqt-rig resume` before another rollback",
                hold.target
            )));
        }
        let preview = Preview::of(run.clone(), &found, session)?;
        if self.dry_run || !preview.obstacles.is_empty() {
            return Ok(Box::new(preview));
        }
        let _held = session.lock_run()?;
        if let Some(hold) = session.rollback_hold()? {
            return Err(Failure::new(format!(
                "this machine is already held at {}; run `aqt-rig resume` before another rollback",
                hold.target
            )));
        }
        let preview = Preview::of(run.clone(), &found, session)?;
        if !preview.obstacles.is_empty() {
            return Ok(Box::new(preview));
        }
        let applied = apply_historical(run, found, session)?;
        Ok(Box::new(RolledBack { applied }))
    }
}

/// Applies the journaled revision while leaving the user's branch and checkout history untouched.
/// The run lock prevents sync from racing the temporary detached checkout. The hold written before
/// checkout keeps a later sync from bringing the current branch back until `resume` succeeds.
fn apply_historical(
    run: Run,
    found: Checkout,
    session: &mut Session<'_>,
) -> Result<Applied, Failure> {
    let revision = run
        .revision
        .as_ref()
        .ok_or_else(|| Failure::new("that run has no revision to roll back to"))?;
    let repo = found.repo.path.clone();
    let branch = Rig::load(&repo).0.sync.branch;
    let git = Git::new(repo.clone(), branch, None);
    let branch = git.branch().map_err(Failure::new)?;
    let profile = run
        .profile
        .clone()
        .ok_or_else(|| Failure::new("that run has no profile to roll back to"))?;
    session.save_rollback_hold(&Hold::new(
        repo.clone(),
        branch.clone(),
        revision.to_string(),
        profile.clone(),
    ))?;
    git.checkout_detached(revision).map_err(Failure::new)?;
    let attempt = (|| {
        let config = session.read_config(&repo)?;
        config.describe(&profile).map_err(Failure::new)?;
        let place = session.place(found.repo.clone());
        let source = Git::new(repo.clone(), Rig::load(&repo).0.sync.branch, None);
        let report = session.apply(Applying {
            place: &place,
            remembered: &found.remembered,
            profile: Some(profile.clone()),
            source: &source,
            config: Some(config),
            by: By::Hand {
                command: Event::Apply,
                replace_in_the_way: false,
                overwrite: Vec::new(),
            },
            extent: Extent::Everything,
            dry_run: false,
        });
        Ok(Applied::new(session, &place, report, false))
    })();
    let restored = git.checkout_branch(&branch).map_err(Failure::new);
    match (attempt, restored) {
        (Ok(applied), Ok(())) => Ok(applied),
        (Err(error), Ok(())) => Err(error),
        (Ok(_), Err(error)) | (Err(_), Err(error)) => Err(Failure::new(format!(
            "rollback applied work but could not restore branch {branch}: {}",
            error.message.as_deref().unwrap_or("unknown error")
        ))),
    }
}

struct RolledBack {
    applied: Applied,
}

impl Outcome for RolledBack {
    fn tell(&self, screen: &mut Screen) {
        self.applied.tell_end(screen);
        screen.info(
            "rollback",
            "applied the earlier revision locally; sync is held until `aqt-rig resume`",
        );
    }

    fn json(&self) -> serde_json::Result<Json> {
        Json::result(&self.applied.json()).map(|json| match json {
            Json::Result(mut value) => {
                if let Some(object) = value.as_object_mut() {
                    object.insert("rollback".into(), true.into());
                }
                Json::Result(value)
            }
            other @ (Json::Nothing | Json::Document(_) | Json::Printed) => other,
        })
    }

    fn end(&self) -> Result<Exit, Failure> {
        self.applied.end()
    }
}

/// What a rollback to one run would meet. Finding out changes nothing.
#[derive(Serialize)]
struct Preview {
    dry_run: bool,
    run: Run,
    /// What would refuse this run even with a hold.
    obstacles: Vec<String>,
    /// `None` when the revision cannot be read.
    comparison: Option<PlanComparison>,
    /// The steps that differ. A rollback neither runs nor undoes one.
    steps: BTreeSet<String>,
    is_supported: bool,
}

impl Preview {
    fn of(run: Run, found: &Checkout, session: &mut Session<'_>) -> Result<Self, Failure> {
        let repo = &found.repo.path;
        let mut obstacles = Vec::new();
        match run.ended.map(|ended| ended.end) {
            Some(RunEnd::Complete | RunEnd::Partial) => {}
            Some(RunEnd::Failed) => obstacles.push("that run failed".into()),
            None => obstacles.push("that run was cut off, or is still at work".into()),
        }
        if !run.is_exact {
            let text = "the checkout had local changes during that run, so its revision is not all that was applied";
            obstacles.push(text.into());
        }
        if run.repo.is_none() || run.repo != resolve(repo).ok() {
            let other =
                run.repo.as_ref().map_or("an unknown folder".into(), |at| session.shown(at));
            obstacles.push(format!("that run applied another checkout, {other}"));
        }
        let git = Git::new(repo.clone(), Rig::load(repo).0.sync.branch, None);
        let changes = git.local_changes().map_err(Failure::new)?;
        if !changes.is_empty() {
            obstacles.push(format!("the checkout has {} local change(s)", changes.len()));
        }
        if found.remembered.signers.is_some() {
            let text = "machine.yaml names signers, and whether one of them still vouches for that revision is not checked yet";
            obstacles.push(text.into());
        }
        let (comparison, steps) = match Self::target(&run, session, repo, &mut obstacles)? {
            Some(target) => {
                let plan = session.read_config(repo)?;
                let choice = plan.choose_profile(&found.remembered, session.os())?;
                let choice = choice.ok_or_else(|| plan.no_default(session.os()))?;
                let now = plan.describe(&choice.profile)?;
                (Some(target.compare(&now)), different_steps(&now, &target))
            }
            None => (None, BTreeSet::new()),
        };
        if !steps.is_empty() {
            obstacles.push(
                "the target changes install steps, so rollback refuses to run or undo them".into(),
            );
        }
        let is_supported = obstacles.is_empty();
        Ok(Self { dry_run: true, run, obstacles, comparison, steps, is_supported })
    }

    /// What the revision of the run declares for its profile.
    fn target(
        run: &Run,
        session: &Session<'_>,
        repo: &std::path::Path,
        obstacles: &mut Vec<String>,
    ) -> Result<Option<ProfilePlan>, Failure> {
        let (Some(revision), Some(profile)) = (&run.revision, &run.profile) else {
            obstacles.push("that run has no revision or no profile to go back to".into());
            return Ok(None);
        };
        let read = read_commit(repo, &revision.to_string(), |folder, files| {
            let pin = PinCheck::new(Rig::load(folder).0.pin, session.release());
            let built = || {
                let machine = &session.machine;
                build(&machine.streams.err, folder, &session.home, &machine.interrupt)
            };
            (pin, Config::read(Tree::of_commit(folder, files), built).describe(profile))
        });
        session.go_on()?;
        let (pin, plan) = match read {
            Ok(read) => read,
            Err(error) => {
                obstacles.push(error.to_string());
                return Ok(None);
            }
        };
        if let Some(why) = pin.why_held().filter(|_| pin.holds()) {
            obstacles.push(format!("the revision pins another aqt-rig: {why}"));
        }
        Ok(plan
            .map_err(|_| {
                obstacles.push(format!("{} does not build profile {profile}", revision.short()))
            })
            .ok())
    }
}

/// The names of the steps that only one plan has or that differ.
fn different_steps(now: &ProfilePlan, target: &ProfilePlan) -> BTreeSet<String> {
    let steps = |plan: &ProfilePlan| -> BTreeSet<(String, String)> {
        let steps = plan.calls.iter().filter(|call| call.kind == PlannedKind::Step);
        steps.filter_map(|step| Some((step.name.clone()?, step.call.clone()))).collect()
    };
    steps(now).symmetric_difference(&steps(target)).map(|(name, _)| name.clone()).collect()
}

impl Outcome for Preview {
    fn tell(&self, screen: &mut Screen) {
        let revision = self.run.revision.as_ref().map(|at| at.short()).unwrap_or_default();
        let profile = self.run.profile.as_deref().unwrap_or("no profile");
        screen.info("rollback", format!("to {revision} with profile {profile}"));
        match &self.comparison {
            None => {}
            Some(comparison) if comparison.changes.is_empty() => {
                screen.ok("plan", "it declares what this checkout declares now");
            }
            Some(comparison) => {
                for change in &comparison.changes {
                    screen.info("plan", described(change));
                }
            }
        }
        for step in &self.steps {
            screen.warn(
                "step",
                format!(
                    "{step}: differs, and a rollback neither runs nor undoes a step or a package"
                ),
            );
        }
        screen.info(
            "values",
            "it would use the values this machine has today; an older secret is gone",
        );
        for obstacle in &self.obstacles {
            screen.fail("refused", obstacle);
        }
        screen.warn("done", "dry run, nothing changed; a real rollback saves a local hold and sync resumes only after `aqt-rig resume`");
    }

    fn json(&self) -> serde_json::Result<Json> {
        Json::result(self)
    }

    fn end(&self) -> Result<Exit, Failure> {
        Ok(if self.obstacles.is_empty() { Exit::Done } else { Exit::NeedsYou })
    }
}
