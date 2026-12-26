use std::collections::{BTreeMap, BTreeSet};
use std::ffi::OsString;
use std::fmt::Display;
use std::path::Path;

use rig_apply::{Extent, Stopped, WorkerPolicies, departures, skill_plan};
use rig_config::{
    Config, ConfigError, Known, PinCheck, Plan, PlanComparison, PlannedKind, ProfilePlan, RepoLink,
    Rig, Tree, expand_home, facts, shell_path, user,
};
use rig_native::links::{LinkError, located, resolve, same_path, target};
use rig_state::{CompiledStore, Event, Hold, Journal, Run, RunEnd, RunId, SkillPlan};
use rig_sync::{Git, RepoPath, SyncSource, list};
use rig_system::read_commit;
use rig_tools::{Tools, Values, names};
use serde::Serialize;

use crate::applying::{Applied, ApplyJson, Applying};
use crate::checkout::{Checkout, build, git_of};
use crate::command::{Command, Operands};
use crate::commands::plan::described;
use crate::commands::resume::leftovers::own_files;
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
    const ABOUT: &'static str = "Apply the revision of an earlier run on this machine, and hold it there until aqt-rig resume";
    const EXAMPLES: &'static str =
        "aqt-rig rollback 20261223T231841Z --dry-run\naqt-rig rollback 20261223T231841Z";
    const OPERANDS: Operands = Operands::Exactly(1);

    fn run(self, operands: Vec<OsString>, session: &mut Session<'_>) -> Answer {
        let named = operands.first().map(|name| name.to_string_lossy()).unwrap_or_default();
        let id = RunId::try_from(named.into_owned()).map_err(Failure::operands)?;
        let _held = if self.dry_run {
            Hold::refuse(&session.state())?;
            None
        } else {
            Some(session.lock_all()?)
        };
        // Found again under the lock, as another run may have changed machine.yaml or the journal.
        let found = session.repo_to_use("rollback")?;
        let run = Journal::of(&session.state()).run(&id).map_err(Failure::new)?;
        let run = run.ok_or_else(|| {
            Failure::new(format!("no run {id} is written down; aqt-rig history lists them"))
        })?;
        let mut preview = Preview::of(run.clone(), &found, session)?;
        preview.dry_run = self.dry_run;
        if self.dry_run || !preview.obstacles.is_empty() {
            return Ok(Box::new(preview));
        }
        let warnings = preview.warnings;
        warnings.tell(&mut session.screen);
        let repo = found.repo.path.clone();
        let applied = apply_historical(run, found, session)?;
        let linked = preview.linked.into_iter();
        let linked = linked.filter_map(|linked| linked.present(&session.home, &repo)).collect();
        Ok(Box::new(RolledBack { applied, linked, warnings }))
    }
}

/// Applies the revision of a run while the checkout is on it, and brings the checkout back to its branch.
/// The locks keep every other run out meanwhile, and the hold keeps the next one from undoing it. The hold
/// is on disk first, so `resume` can finish from wherever this is cut off.
fn apply_historical(
    run: Run,
    found: Checkout,
    session: &mut Session<'_>,
) -> Result<Applied, Failure> {
    let Checkout { repo, remembered } = found;
    let (Some(revision), Some(profile)) = (run.revision, run.profile) else {
        return Err(Failure::new("that run has no revision or no profile to go back to"));
    };
    let git = git_of(&repo.path);
    let branch = git.branch().map_err(Failure::new)?;
    let branch = branch.ok_or_else(|| Failure::new("the checkout is on no branch to return to"))?;
    let target = revision.to_string();
    let mut hold = Hold::new(repo.path.clone(), branch, target, profile.clone());
    session.save_rollback_hold(&hold)?;
    if let Err(error) = git.checkout_detached(&revision) {
        if is_whole_on(&git, &hold.branch) {
            session.clear_rollback_hold()?;
            return Err(Failure::new(error));
        }
        if let Whereabouts::Elsewhere(at) = Whereabouts::of(&git, &hold)? {
            return Err(moved(&at, &hold, NOTHING));
        }
        return Err(Failure::new(format!(
            "the checkout may have moved before this failed; run aqt-rig resume to bring it back to {}: {error}",
            hold.branch
        )));
    }
    // A hook of the owner's, or the owner, can move the checkout at any time.
    let on_target = || match Whereabouts::of(&git, &hold)? {
        Whereabouts::Target => git
            .replaces_nothing()
            .map_err(|why| Failure::new(format!("{NOTHING}, since {why}")).ending(Exit::NeedsYou)),
        Whereabouts::Branch => {
            let text = format!(
                "something put the checkout back on {} at once, maybe a post-checkout hook, so {NOTHING}",
                hold.branch
            );
            Err(Failure::new(text).ending(Exit::NeedsYou))
        }
        Whereabouts::Elsewhere(at) => Err(moved(&at, &hold, NOTHING)),
    };
    let applied = on_target().and_then(|()| session.read_config(&repo.path)).and_then(|config| {
        let place = session.place(repo.clone());
        let source = git_of(&repo.path);
        // A checkout keeps an edit that git was told to skip, and it is no part of the revision.
        let drafts = departures(&source, Some(&revision), &config.plan(&profile, session.os()));
        let drafts = drafts.map_err(Failure::new)?;
        if !drafts.is_empty() {
            let text = format!(
                "the checkout does not hold what that revision does, so nothing was applied: {}",
                list(&drafts)
            );
            return Err(Failure::new(text).ending(Exit::NeedsYou));
        }
        on_target()?;
        let report = session.apply(Applying {
            profile: Some(profile),
            config: Some(config),
            extent: Extent::WithoutSteps,
            ..Applying::by_hand(Event::Apply, &place, &remembered, &source)
        });
        // It stopped before it changed anything, so there is nothing to hold.
        if let Some(stopped @ Stopped::WorkerPolicy(_)) = &report.stopped {
            return Err(Failure::from(stopped).ending(Exit::NeedsYou));
        }
        Ok(Applied::new(session, &place, report, false))
    });
    let done = match &applied {
        Ok(Applied { report, .. })
            if report.stopped.is_none() && report.result.failed.is_empty() =>
        {
            "the earlier revision was applied"
        }
        Ok(_) => "the earlier revision was applied only in part",
        Err(_) => NOTHING,
    };
    back_to(&git, &hold, done)?;
    if applied.is_err() {
        session.clear_rollback_hold()?;
        return applied;
    }
    hold.is_switching = false;
    session.save_rollback_hold(&hold)?;
    applied
}

/// What the rollback did to this machine before it stopped.
pub const NOTHING: &str = "nothing was applied";

/// Where the checkout of a rollback is.
pub enum Whereabouts {
    Branch,
    /// Detached at the target.
    Target,
    /// Where no rollback puts it.
    Elsewhere(String),
}

impl Whereabouts {
    pub fn of(git: &Git, hold: &Hold) -> Result<Self, Failure> {
        let (branch, head) = (git.branch(), git.head());
        Ok(match (branch.map_err(Failure::new)?, head.map_err(Failure::new)?) {
            (Some(branch), _) if branch == hold.branch => Self::Branch,
            (Some(branch), _) => Self::Elsewhere(branch),
            (None, Some(head)) if head.as_str() == hold.target => Self::Target,
            (None, Some(head)) => Self::Elsewhere(format!("a detached HEAD at {}", head.short())),
            (None, None) => Self::Elsewhere("a detached HEAD without a commit".into()),
        })
    }
}

/// Someone moved the checkout, which stays where they put it, as the hold does.
pub fn moved(at: &str, hold: &Hold, done: &str) -> Failure {
    let folder = shell_path(&hold.repo.to_string_lossy());
    let branch = shell_path(&hold.branch);
    let text = format!(
        "{done}, and the checkout is on {at}, where a post-checkout hook or someone else moved it; look at git status there, bring it back with `git -C {folder} switch {branch}` and run aqt-rig resume"
    );
    Failure::new(text).ending(Exit::NeedsYou)
}

/// Checks out the branch from the target. Git fails for a hook of the owner's too, which runs once the
/// files are there.
pub fn back_to(git: &Git, hold: &Hold, done: &str) -> Result<(), Failure> {
    let failed = |why: &dyn Display| {
        Failure::new(format!(
            "{done}, and the checkout is not back on {}, which aqt-rig resume brings it to: {why}",
            hold.branch
        ))
    };
    let returned = match Whereabouts::of(git, hold)? {
        Whereabouts::Branch => return Ok(()),
        Whereabouts::Target
            if git.resolve_branch(&hold.branch).map_err(Failure::new)?.is_none() =>
        {
            return Err(failed(&"that branch is gone, so make it again first"));
        }
        Whereabouts::Target => git.checkout_branch(&hold.branch),
        Whereabouts::Elsewhere(at) => return Err(moved(&at, hold, done)),
    };
    match (Whereabouts::of(git, hold)?, returned) {
        (Whereabouts::Elsewhere(at), _) => Err(moved(&at, hold, done)),
        (Whereabouts::Branch, Ok(())) => Ok(()),
        (Whereabouts::Branch, Err(_)) if is_whole_on(git, &hold.branch) => Ok(()),
        (Whereabouts::Branch | Whereabouts::Target, Err(error)) => Err(failed(&error)),
        (Whereabouts::Target, Ok(())) => Err(failed(&"something put it back on the target")),
    }
}

fn is_whole_on(git: &Git, branch: &str) -> bool {
    git.branch().is_ok_and(|on| on.as_deref() == Some(branch))
        && git.local_changes().is_ok_and(|changes| changes.is_empty())
}

/// Links to one place of the checkout that differs between the target revision and the branch. The
/// checkout returns to its branch, so a rollback does not reach what they show.
#[derive(Serialize)]
struct Linked {
    source: String,
    links: Vec<RepoLink>,
    /// Whether the branch has the source. Without it the links lead nowhere until `resume`.
    is_on_branch: bool,
}

impl Linked {
    fn all(links: &[RepoLink], repo: &Path, changed: &[RepoPath]) -> Vec<Self> {
        let mut sources: BTreeMap<String, Vec<RepoLink>> = BTreeMap::new();
        for link in links.iter().filter(|link| changed.iter().any(|path| link.shows(path))) {
            sources.entry(link.source.clone()).or_default().push(link.clone());
        }
        let linked = sources.into_iter().map(|(source, links)| {
            let is_on_branch = repo.join(&source).exists();
            Self { source, links, is_on_branch }
        });
        linked.collect()
    }

    /// Leaves out what the home folder does not link here, since its condition does not hold on this
    /// machine or something else has its place. One that cannot be read stays named.
    fn present(self, home: &Path, repo: &Path) -> Option<Self> {
        let leads_here = |link: &RepoLink| -> Result<bool, LinkError> {
            let Some(shown) = target(&expand_home(Path::new(&link.target), home))? else {
                return Ok(false);
            };
            Ok(same_path(&shown, &located(&repo.join(&link.source))?))
        };
        let links: Vec<_> =
            self.links.into_iter().filter(|link| leads_here(link).unwrap_or(true)).collect();
        (!links.is_empty()).then_some(Self { links, ..self })
    }

    fn tell(&self, screen: &mut Screen) {
        let Self { source, links, is_on_branch } = self;
        let there = if *is_on_branch {
            format!("{source} keeps the content of the current branch")
        } else {
            format!("the current branch has no {source}")
        };
        let why = "a rollback does not reach this, since links lead into the checkout, where";
        screen.warn(
            "link",
            format!(
                "{}: {why} {there}",
                links.iter().map(ToString::to_string).collect::<Vec<_>>().join(", ")
            ),
        );
    }
}

struct RolledBack {
    applied: Applied,
    linked: Vec<Linked>,
    warnings: Warnings,
}

impl Outcome for RolledBack {
    fn tell(&self, screen: &mut Screen) {
        self.linked.iter().for_each(|linked| linked.tell(screen));
        let links: Vec<_> = self.linked.iter().flat_map(|linked| &linked.links).collect();
        let but = (!links.is_empty()).then(|| format!("what links show: {}", list(&links)));
        self.applied.tell_match(screen, "the earlier revision", but);
        screen.info(
            "rollback",
            "applied the earlier revision locally; sync is held until `aqt-rig resume`",
        );
    }

    fn json(&self) -> serde_json::Result<Json> {
        #[derive(Serialize)]
        struct Done<'a> {
            #[serde(flatten)]
            applied: ApplyJson<'a>,
            rollback: bool,
            linked: &'a [Linked],
            #[serde(flatten)]
            warnings: &'a Warnings,
        }
        Json::result(&Done {
            applied: self.applied.json(),
            rollback: true,
            linked: &self.linked,
            warnings: &self.warnings,
        })
    }

    fn end(&self) -> Result<Exit, Failure> {
        self.applied.end()
    }
}

/// What Rig could not verify, even when it can proceed with the rollback.
#[derive(Serialize)]
struct Warnings {
    /// Why the current config says nothing. Going back is the way out of one that does not build.
    unread: Option<String>,
    /// Why going back may not give just what that run applied.
    drift: Option<String>,
}

impl Warnings {
    fn tell(&self, screen: &mut Screen) {
        if let Some(why) = &self.unread {
            let text = "what would change, and which install steps differ, is not known, since the current config cannot be read";
            screen.warn("plan", format!("{text}: {why}"));
        }
        if let Some(why) = &self.drift {
            screen.warn("revision", why);
        }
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
    #[serde(flatten)]
    warnings: Warnings,
    /// The steps that differ. A rollback neither runs nor undoes one.
    steps: BTreeSet<String>,
    /// What links show that stays as the branch has it.
    linked: Vec<Linked>,
    is_supported: bool,
}

impl Preview {
    fn of(run: Run, found: &Checkout, session: &mut Session<'_>) -> Result<Self, Failure> {
        let repo = &found.repo.path;
        let mut obstacles = Vec::new();
        obstacles.extend(session.rollback_timer_obstacle(repo)?);
        match run.ended.map(|ended| ended.end) {
            Some(RunEnd::Partial) if run.compiled.is_none() => {
                obstacles.push("that run was partial and has no saved plan, so it may have held back the whole configuration".into());
            }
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
        let git = git_of(repo);
        let changes = git.local_changes().map_err(Failure::new)?;
        if !changes.is_empty() {
            obstacles.push(format!("the checkout has {} local change(s)", changes.len()));
        }
        if let (Some(signers), Some(revision)) = (&found.remembered.signers, &run.revision) {
            let checking = Git::new(repo.clone(), String::new(), session.ssh_keygen());
            if let Err(why) = checking.vouch(revision, signers) {
                obstacles.push(format!("machine.yaml names signers, and {why}"));
            }
        } else if let Err(why) = git.replaces_nothing() {
            obstacles.push(why.to_string());
        }
        let mut unread = None;
        let target = Self::target(&run, found, session, &mut obstacles)?;
        if let (Some(_), Some(revision)) = (&target, &run.revision) {
            let own = own_files(&git, revision, repo).map_err(Failure::new)?;
            if !own.is_empty() {
                obstacles.push(format!(
                    "the checkout has files that git ignores and that revision would write over: {}",
                    list(&own)
                ));
            }
        }
        let drift = match &target {
            Some(target) => Self::drift(&run, &target.declared.plan, session, &mut obstacles),
            None => None,
        };
        let policies = WorkerPolicies::of(&session.home);
        let linked = match (&target, &run.revision) {
            (Some(target), Some(revision)) => {
                let changed = match git.head().map_err(Failure::new)? {
                    Some(head) => git.changed(&head, revision).map_err(Failure::new)?,
                    None => Vec::new(),
                };
                // A link made by the owner can show a different policy as soon as Git switches.
                if policies.includes(repo)
                    && changed.iter().any(|path| policies.includes(&path.local(repo)))
                {
                    obstacles.push("an Argus worker reads its policy from this checkout, and that revision has another one there".into());
                }
                Linked::all(&target.declared.links, repo, &changed)
            }
            (None, _) | (_, None) => Vec::new(),
        };
        let (comparison, steps) = match &target {
            Some(Target { declared: target, .. }) => match Self::now(found, session) {
                Ok(now) => {
                    if target.has_other_policy(&now, &policies, &session.home, &linked) {
                        obstacles.push("that revision has another Argus worker policy than this checkout, and a rollback never brings one back".into());
                    }
                    (Some(target.plan.compare(&now.plan)), different_steps(&now.plan, &target.plan))
                }
                Err(failure) => {
                    session.go_on()?;
                    if policies.may_exist() || target.has_policy(&policies, &session.home) {
                        obstacles.push("this machine or that revision may have an Argus worker policy, and the current config cannot be read to compare it, so jobs revoked since could run again".into());
                    }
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
        if let Some(target) = &target {
            let is_blocked = !obstacles.is_empty();
            let touched = touched_policies(&policies, target, found, session, is_blocked)?;
            if !touched.is_empty() {
                obstacles.push(Stopped::WorkerPolicy(touched).to_string());
            }
        }
        let is_supported = obstacles.is_empty();
        Ok(Self {
            dry_run: true,
            run,
            obstacles,
            comparison,
            warnings: Warnings { unread, drift },
            steps,
            linked,
            is_supported,
        })
    }

    /// Whether the revision still declares what the run wrote down. Each release brings its own
    /// `aqt-rig` module, so a later one can read the same commit in another way.
    fn drift(
        run: &Run,
        plan: &ProfilePlan,
        session: &Session<'_>,
        obstacles: &mut Vec<String>,
    ) -> Option<String> {
        let Some(id) = &run.compiled else {
            return Some("that run has no saved plan to compare with this revision".into());
        };
        let kept = CompiledStore::of(&session.state()).read(id);
        if let Ok(Some(kept)) = &kept
            && !kept.matches_run(run)
        {
            obstacles.push("the saved plan disagrees with the run about the commit, local edits or profile, so the rollback target is uncertain".into());
            return None;
        }
        match kept.and_then(|kept| kept.map(|kept| kept.declares(plan)).transpose()) {
            Ok(Some(true)) => None,
            // One release reads one commit in one way.
            Ok(Some(false)) if run.aqt_rig == session.release_name() => {
                obstacles.push("that revision does not declare what that run applied, so git showed other files for it then or does now".into());
                None
            }
            Ok(Some(false)) => Some(format!(
                "this aqt-rig reads that revision in another way than {} did then, so going back may not give just what that run applied",
                run.aqt_rig
            )),
            Ok(None) => Some("what that run applied is no longer written down, so it is not compared with that revision".into()),
            Err(error) => Some(format!("what that run applied cannot be compared with that revision: {error}")),
        }
    }

    /// What the checkout declares now for the profile of this machine.
    fn now(found: &Checkout, session: &Session<'_>) -> Result<Declared, Failure> {
        let config = session.read_config(&found.repo.path)?;
        let choice = config.choose_profile(&found.remembered, session.os())?;
        let choice = choice.ok_or_else(|| config.no_default(session.os()))?;
        Ok(Declared::of(&config, &choice.profile)?)
    }

    /// What the revision of the run asks of this machine for its profile.
    fn target(
        run: &Run,
        found: &Checkout,
        session: &Session<'_>,
        obstacles: &mut Vec<String>,
    ) -> Result<Option<Target>, Failure> {
        let (Some(revision), Some(profile)) = (&run.revision, &run.profile) else {
            obstacles.push("that run has no revision or no profile to go back to".into());
            return Ok(None);
        };
        let place = session.place(found.repo.clone());
        let read = read_commit(&found.repo.path, &revision.to_string(), |folder, files| {
            let pin = PinCheck::new(Rig::load(folder).0.pin, session.release());
            let built = || {
                let machine = &session.machine;
                build(&machine.streams.err, folder, &session.home, &machine.interrupt)
            };
            let config = Config::read(Tree::of_commit(folder, files), built);
            let plan = Declared::of(&config, profile).and_then(|declared| {
                let plan = config.plan(profile, session.os())?;
                Ok(Target { declared, plan, skills: skill_plan(&place, &config, profile).ok() })
            });
            (pin, plan)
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

/// What a revision declares for a profile.
struct Declared {
    plan: ProfilePlan,
    /// Its links, those of skills among them.
    links: Vec<RepoLink>,
}

/// The revision a rollback goes to.
struct Target {
    declared: Declared,
    plan: Plan,
    /// `None` when apply would link no skill, since it cannot tell which.
    skills: Option<SkillPlan>,
}

impl Declared {
    fn of(config: &Config, profile: &str) -> Result<Self, ConfigError> {
        Ok(Self { plan: config.describe(profile)?, links: config.repo_links(profile)? })
    }

    fn has_policy(&self, policies: &WorkerPolicies, home: &Path) -> bool {
        let is_meant = |target: &str| policies.includes(&expand_home(Path::new(target), home));
        self.plan.declares(is_meant) || self.links.iter().any(|link| is_meant(&link.target))
    }

    /// Whether this has another policy for an Argus worker than `now`. A link shows the target revision
    /// while the rollback applies it.
    fn has_other_policy(
        &self,
        now: &Self,
        policies: &WorkerPolicies,
        home: &Path,
        linked: &[Linked],
    ) -> bool {
        let is_meant = |target: &str| policies.includes(&expand_home(Path::new(target), home));
        let links = |declared: &Self| -> BTreeSet<(String, String)> {
            let links = declared.links.iter().filter(|link| is_meant(&link.target));
            links.map(|link| (link.target.clone(), link.source.clone())).collect()
        };
        let mut changed = linked.iter().flat_map(|linked| &linked.links);
        !self.plan.is_same_at(&now.plan, is_meant)
            || links(self) != links(now)
            || changed.any(|link| is_meant(&link.target))
    }
}

/// The worker policies on this machine that applying the plan would change, whatever the checkout
/// declares now. The run asks again with the values that revision gets. A rollback that is blocked anyway
/// starts no program for a value.
fn touched_policies(
    policies: &WorkerPolicies,
    target: &Target,
    found: &Checkout,
    session: &Session<'_>,
    is_blocked: bool,
) -> Result<Vec<&'static str>, Failure> {
    let Target { plan, skills, .. } = target;
    let place = session.place(found.repo.clone());
    let mut own = plan.clone();
    own.calls.retain(|call| {
        let path = |target| expand_home(Path::new(target), &session.home);
        call.target().is_some_and(|target| policies.includes(&path(target)))
    });
    let facts = facts(&session.home, user(|name| session.machine.variable(name)), plan.os);
    let known = if names(&own).is_empty() {
        Known { facts, ..Known::default() }
    } else if is_blocked {
        return Ok(Vec::new());
    } else {
        Values::load(&Tools::new(&place), &own, facts).map_err(Failure::new)?.known
    };
    session.go_on()?;
    let touched = policies.touched_by(plan, skills.as_ref(), &known, &place, &session.state());
    touched.map_err(Failure::new)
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
            Some(comparison) if !comparison.changes.is_empty() => {
                for change in &comparison.changes {
                    screen.info("plan", described(change));
                }
            }
            Some(_) if self.linked.is_empty() => {
                screen.ok("plan", "it declares what this checkout declares now");
            }
            Some(_) => screen.info(
                "plan",
                "it declares what this checkout declares now, but the content behind links differs",
            ),
        }
        self.linked.iter().for_each(|linked| linked.tell(screen));
        self.warnings.tell(screen);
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
        if self.dry_run {
            screen.warn("done", "dry run, nothing changed; a real rollback saves a local hold and sync resumes only after `aqt-rig resume`");
        } else {
            screen.fail(
                "stopped",
                "the rollback did not start, so nothing changed and nothing is held",
            );
        }
    }

    fn json(&self) -> serde_json::Result<Json> {
        Json::result(self)
    }

    fn end(&self) -> Result<Exit, Failure> {
        Ok(if self.obstacles.is_empty() { Exit::Done } else { Exit::NeedsYou })
    }
}
