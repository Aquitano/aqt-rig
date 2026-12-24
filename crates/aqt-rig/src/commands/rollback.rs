use std::collections::BTreeSet;
use std::ffi::OsString;

use rig_apply::Extent;
use rig_config::{Config, PinCheck, PlanComparison, PlannedKind, ProfilePlan, Rig, Tree};
use rig_native::links::resolve;
use rig_state::{Event, Hold, Journal, Run, RunEnd, RunId};
use rig_sync::{Git, GitError, SyncSource};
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
        let _held = if self.dry_run { None } else { Some(session.lock_run()?) };
        session.refuse_while_held("another rollback")?;
        let preview = Preview::of(run.clone(), &found, session)?;
        if self.dry_run || !preview.obstacles.is_empty() {
            return Ok(Box::new(preview));
        }
        let applied = apply_historical(run, found, session)?;
        Ok(Box::new(RolledBack { applied }))
    }
}

/// Applies the revision of a run while the checkout is on it, and brings the checkout back to its branch.
/// The run lock keeps sync out meanwhile, and the hold keeps the next one from undoing it. The hold is
/// on disk first, so `resume` can finish from wherever this is cut off.
fn apply_historical(
    run: Run,
    found: Checkout,
    session: &mut Session<'_>,
) -> Result<Applied, Failure> {
    let Checkout { repo, remembered } = found;
    let (Some(revision), Some(profile)) = (run.revision, run.profile) else {
        return Err(Failure::new("that run has no revision or no profile to go back to"));
    };
    let git = Git::new(repo.path.clone(), Rig::load(&repo.path).0.sync.branch, None);
    let branch = git.branch().map_err(Failure::new)?;
    let branch = branch.ok_or_else(|| Failure::new("the checkout is on no branch to return to"))?;
    let target = revision.to_string();
    let mut hold = Hold::new(repo.path.clone(), branch.clone(), target, profile.clone());
    session.save_rollback_hold(&hold)?;
    if let Err(error) = git.checkout_detached(&revision) {
        if is_whole_on(&git, &branch) {
            session.clear_rollback_hold()?;
            return Err(Failure::new(error));
        }
        return Err(Failure::new(format!(
            "the checkout may have moved before this failed; run aqt-rig resume to bring it back to {branch}: {error}"
        )));
    }
    let applied = session.read_config(&repo.path).map(|config| {
        let place = session.place(repo.clone());
        let source = Git::new(repo.path.clone(), Rig::load(&repo.path).0.sync.branch, None);
        let report = session.apply(Applying {
            place: &place,
            remembered: &remembered,
            profile: Some(profile),
            source: &source,
            config: Some(config),
            by: By::Hand {
                command: Event::Apply,
                replace_in_the_way: false,
                overwrite: Vec::new(),
            },
            extent: Extent::WithoutSteps,
            dry_run: false,
        });
        Applied::new(session, &place, report, false)
    });
    back_to(&git, &branch).map_err(|error| {
        Failure::new(format!(
            "the checkout is not back on {branch}, which aqt-rig resume brings it to: {error}"
        ))
    })?;
    if applied.is_err() {
        session.clear_rollback_hold()?;
        return applied;
    }
    hold.is_switching = false;
    session.save_rollback_hold(&hold)?;
    applied
}

/// Checks out the branch. Git fails for a hook of the owner's too, which runs once the files are there.
pub fn back_to(git: &Git, branch: &str) -> Result<(), GitError> {
    match git.checkout_branch(branch) {
        Err(_) if is_whole_on(git, branch) => Ok(()),
        done => done,
    }
}

fn is_whole_on(git: &Git, branch: &str) -> bool {
    git.branch().is_ok_and(|on| on.as_deref() == Some(branch))
        && git.local_changes().is_ok_and(|changes| changes.is_empty())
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
    /// `None` when the revision or the current config cannot be read.
    comparison: Option<PlanComparison>,
    /// Why the current config says nothing. Going back is the way out of one that does not build.
    unread: Option<String>,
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
        let mut unread = None;
        let (comparison, steps) = match Self::target(&run, session, repo, &mut obstacles)? {
            Some(target) => match Self::now(found, session) {
                Ok(now) => (Some(target.compare(&now)), different_steps(&now, &target)),
                Err(failure) => {
                    session.go_on()?;
                    unread = failure.message;
                    (None, BTreeSet::new())
                }
            },
            None => (None, BTreeSet::new()),
        };
        if !steps.is_empty() {
            obstacles.push(
                "the target changes install steps, so rollback refuses to run or undo them".into(),
            );
        }
        let is_supported = obstacles.is_empty();
        Ok(Self { dry_run: true, run, obstacles, comparison, unread, steps, is_supported })
    }

    /// What the checkout declares now for the profile of this machine.
    fn now(found: &Checkout, session: &Session<'_>) -> Result<ProfilePlan, Failure> {
        let config = session.read_config(&found.repo.path)?;
        let choice = config.choose_profile(&found.remembered, session.os())?;
        let choice = choice.ok_or_else(|| config.no_default(session.os()))?;
        Ok(config.describe(&choice.profile)?)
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
        if let Some(why) = &self.unread {
            let text = "what would change, and which install steps differ, is not known, since the current config cannot be read";
            screen.warn("plan", format!("{text}: {why}"));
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
