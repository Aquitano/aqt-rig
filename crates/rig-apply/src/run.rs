//! The phases of a run: what holds it back, the calls, the skill links, and the result it saves.

use std::borrow::Cow;
use std::collections::BTreeSet;
use std::io::Write;
use std::path::{Path, PathBuf};
use std::thread;

use rig_config::{
    CallKind, Config, ConfigError, Decision, Known, MACHINES_FILE, Machine, Os, Plan, expand_home,
    facts, machine_file, user,
};
use rig_files::{AfterRelease, Consent, Files, SettingsError, TargetFile};
use rig_native::atomic::{ChangeError, Whose, sweep_except};
use rig_native::joined;
use rig_native::links::{self, Input, LinkError};
use rig_native::lock::{Lock, LockError};
use rig_native::process::Stream;
use rig_native::records::{StateError, StateFolder};
use rig_state::{ApplyResult, Moment, Remembered, State, load, skill_records, update};
use rig_sync::{Contents, Departed, Git, RepoPath, Revision, Scope, SyncSource, TreeFile, list};
use rig_tools::{
    AskError, Audience, GuardError, Http, LoadError, Place, Runner, SCHEMA, StepLimits, Tools,
    Unguarded, Values, Writers, find_unguarded, is_local_ignored, may_have_local,
};

use crate::item::Kind;
use crate::links::Links;
use crate::policy::WorkerPolicies;
use crate::question::Questions;
use crate::report::{Gap, Ledger, Level, Printer, Report};
use crate::skills::{Skills, skill_plan};
use crate::steps::Steps;

/// The machine a run works on, and everything it reaches outside its home folder and its repo.
pub struct Env<'a> {
    pub place: &'a Place,
    pub http: &'a Http,
    pub os: Os,
    /// Chooses the profile when `profile` does not.
    pub machine: &'a Machine,
    pub profile: Option<String>,
    /// Where the output of the steps goes.
    pub writers: Writers,
    pub source: &'a dyn Source,
    /// The commit the checkout is on as the run starts, or `None` when there is none, when it cannot be
    /// told, and for a repo the user did not choose.
    pub head: Option<Revision>,
    /// Whether the checkout held just that commit as the run started. When it did not, nobody asks whether
    /// a draft was read, so an attended run does not ask git.
    pub is_exact: bool,
    /// Reads the config. An unattended run may find the checkout moved since the program started, so
    /// it wants `rig.ts` run again.
    pub config: &'a mut dyn FnMut() -> Config,
    pub now: &'a dyn Fn() -> Moment,
    pub print: &'a mut Printer<'a>,
    /// Learns of each point where the run may be cut off.
    pub passed: &'a mut dyn FnMut(Point),
}

/// What a run asks the history of the checkout. It never asks for a repo the user did not choose,
/// unless the run is unattended.
pub trait Source {
    /// The commit the checkout is on, or `None` when there is none or it cannot be told.
    fn head(&self) -> Option<Revision>;
    /// The files at or under `paths` that are not what the commit `at` holds, or the current one, on disk
    /// or when they were `read`.
    fn departures(
        &self,
        at: Option<&Revision>,
        paths: &[RepoPath],
        read: &Contents,
    ) -> Result<Vec<Departed>, SourceError>;
    /// Every path that differs from that commit.
    fn changed(&self) -> Result<Vec<RepoPath>, SourceError>;
    fn files(&self, at: &Revision, folders: &[RepoPath]) -> Result<Vec<TreeFile>, SourceError>;
}

pub type SourceError = Box<dyn std::error::Error + Send + Sync>;

impl Source for Git {
    fn head(&self) -> Option<Revision> {
        Git::head(self).ok().flatten()
    }

    fn departures(
        &self,
        at: Option<&Revision>,
        paths: &[RepoPath],
        read: &Contents,
    ) -> Result<Vec<Departed>, SourceError> {
        Ok(Git::departures(self, at, paths, read)?)
    }

    fn changed(&self) -> Result<Vec<RepoPath>, SourceError> {
        Ok(self.local_changes()?.into_iter().map(|change| change.path).collect())
    }

    fn files(&self, at: &Revision, folders: &[RepoPath]) -> Result<Vec<TreeFile>, SourceError> {
        Ok(SyncSource::files(self, at, folders)?)
    }
}

/// Who watches a run. A run that nobody watches holds nothing to ask with and nothing that lets it
/// replace what is in the way:
///
/// ```compile_fail
/// # use rig_apply::Attendance;
/// let scheduled = Attendance::Unattended { replace_in_the_way: true };
/// ```
///
/// ```
/// # use rig_apply::{Attendance, Attended};
/// let init = Attendance::Attended(Attended { replace_in_the_way: true, ..Attended::default() });
/// ```
pub enum Attendance<'a> {
    /// It holds back while a file it reads is not what HEAD holds, and undoes no step.
    Unattended,
    Attended(Attended<'a>),
}

impl Attendance<'_> {
    /// Lets a terminal live longer than what else a run borrows.
    fn shorter(&mut self) -> Attendance<'_> {
        match self {
            Self::Unattended => Attendance::Unattended,
            Self::Attended(Attended { terminal, replace_in_the_way, overwrite }) => {
                Attendance::Attended(Attended {
                    terminal: match terminal {
                        Some(terminal) => Some(&mut **terminal),
                        None => None,
                    },
                    replace_in_the_way: *replace_in_the_way,
                    overwrite: std::mem::take(overwrite),
                })
            }
        }
    }
}

#[derive(Default)]
pub struct Attended<'a> {
    /// `None` when nobody is at a terminal.
    pub terminal: Option<&'a mut dyn Questions>,
    /// Replaces everything in the way without a question.
    pub replace_in_the_way: bool,
    /// Files, by target or by path, that take what the profile wants.
    pub overwrite: Vec<String>,
}

/// How much of the profile a run applies.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Extent {
    Everything,
    /// Runs no step and undoes none. Their records stay as they are, and so does the policy of an Argus
    /// worker: a run that would change it stops before its first change.
    WithoutSteps,
    /// Only the files edited key by key, so a key an app changed is put back. It saves no result.
    Settings,
}

pub struct Options<'a> {
    pub attendance: Attendance<'a>,
    pub extent: Extent,
    /// Says what a run would do and writes nothing.
    pub dry_run: bool,
}

/// A place where a run may be cut off. The next run goes on from each.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Point {
    File(rig_files::Point),
    /// The records of links that are about to be made are saved.
    LinksClaimed,
    /// A link took the place of a file or folder, or the skill links are made.
    LinksMade,
    /// The records of the steps are saved.
    StepsSaved,
    /// The records of the skill links are saved.
    SkillsSaved,
    /// The result is saved.
    Saved,
}

/// Why a run stopped before its end.
#[derive(Debug, thiserror::Error)]
pub enum Stopped {
    #[error("interrupted")]
    Interrupted,
    #[error("another aqt-rig run is in progress; run this again when it ends")]
    Busy,
    #[error("read the state: {0}")]
    State(#[source] StateError),
    #[error(transparent)]
    Config(#[from] ConfigError),
    #[error("{0}")]
    Source(#[source] SourceError),
    #[error(
        "--overwrite {0}: no generated file is at this path; name the file by its target, as ~/.gitconfig, or by its absolute path with no .. in it"
    )]
    UnknownFile(String),
    #[error(transparent)]
    Settings(#[from] SettingsError),
    #[error(transparent)]
    Values(#[from] LoadError),
    #[error(transparent)]
    Ask(#[from] AskError),
    #[error(transparent)]
    Link(#[from] LinkError),
    #[error("suspend the Argus worker: {0}")]
    Worker(#[from] rig_worker::ActivationError),
    #[error("going back would change the Argus worker policy in {}, which a rollback never does", .0.join(" and "))]
    WorkerPolicy(Vec<&'static str>),
    #[error("{}save the state: {error}", .stopped.as_ref().map(|why| format!("{why}\n")).unwrap_or_default())]
    Save { stopped: Option<Box<Stopped>>, error: StateError },
}

/// What the calls of one run are decided with. It does not change once the calls start.
pub struct Calls<'c> {
    pub plan: &'c Plan,
    pub config: &'c Config,
    pub values: &'c Values,
    /// How the conditions of each call came out, by its place in the plan.
    pub verdicts: Vec<Decision<'c>>,
    pub files: Vec<TargetFile<'c>>,
    pub overwrite: BTreeSet<String>,
}

pub struct Run<'a> {
    pub place: &'a Place,
    pub state: &'a StateFolder,
    pub runner: Runner<'a>,
    pub source: &'a dyn Source,
    pub is_preview: bool,
    pub attendance: Attendance<'a>,
    pub extent: Extent,
    pub before: State,
    pub out: Ledger<'a>,
    pub passed: &'a mut dyn FnMut(Point),
    /// What someone agreed to replace with a file.
    pub consent: Consent,
    pub after: AfterRelease,
    pub links: Links,
    pub steps: Steps,
    pub skills: Skills,
    skills_lock: Option<Lock>,
    pub is_exact: bool,
    /// The worker policies that this run may not touch.
    pub policies: Option<WorkerPolicies>,
}

/// Applies the checkout to the machine.
pub fn run(env: Env<'_>, options: Options<'_>) -> Report {
    let Env {
        place,
        http,
        os,
        machine,
        profile,
        writers,
        source,
        head,
        is_exact,
        config,
        now,
        print,
        passed,
    } = env;
    let Options { mut attendance, extent, dry_run } = options;
    let is_unattended = matches!(attendance, Attendance::Unattended);
    let state = StateFolder::of(&place.home);
    let result = ApplyResult {
        started_at: Some(now()),
        unattended: is_unattended,
        // A checkout whose real path is unknown is saved as none, so no status shows the changes.
        repo: links::resolve(&place.repo.path).ok(),
        head,
        ..ApplyResult::default()
    };
    let mut report = Report { result, ..Report::default() };
    let before = match load(&state) {
        Ok(before) => before,
        Err(error) => {
            report.result.at = now();
            report.incomplete.push(Gap::Stopped);
            report.stopped = Some(Stopped::State(error));
            return report;
        }
    };
    let last = before.apply.as_ref().and_then(Remembered::read);
    let undo_waiting = last.map(|last| last.undo_waiting.clone()).unwrap_or_default();
    let limits = if is_unattended { StepLimits::from(&Audience::Unattended) } else { NO_LIMITS };
    let mut run = Run {
        place,
        state: &state,
        runner: Runner { place, http, limits, writers },
        source,
        is_preview: dry_run,
        attendance: attendance.shorter(),
        extent,
        steps: Steps::new(&before, undo_waiting),
        before,
        out: Ledger { print, report },
        passed,
        consent: Consent::default(),
        after: AfterRelease::default(),
        links: Links::default(),
        skills: Skills::default(),
        skills_lock: None,
        is_exact,
        policies: (extent == Extent::WithoutSteps).then(|| WorkerPolicies::of(&place.home)),
    };
    // Rollback already owns this lock for the entire historical apply.
    if !dry_run && extent != Extent::WithoutSteps {
        match Lock::take(&state.skills_lock()) {
            Ok(held) => run.skills_lock = Some(held),
            Err(LockError::Held(_)) => return run.finish(Some(Stopped::Busy), now()),
            Err(error) => return run.finish(Some(Stopped::State(error.into())), now()),
        }
    }
    if !dry_run {
        run.sweep(now());
    }
    let stopped = run.phases(os, machine, profile, config).err();
    run.finish(stopped, now())
}

/// Someone is there to stop a program that hangs.
const NO_LIMITS: StepLimits = StepLimits { check: None, command: None };

impl Run<'_> {
    // A step can run skill install --global. Keep the run lock and let the child
    // take the skills lock until it has finished both folders.
    pub fn run_step<T>(&mut self, step: impl FnOnce(&mut Self) -> T) -> Result<T, Stopped> {
        if self.skills_lock.take().is_none() {
            return Ok(step(self));
        }
        let result = step(self);
        let held = Lock::wait_until(&self.state.skills_lock(), || self.place.interrupt.is_raised())
            .map_err(|e| Stopped::State(e.into()))?
            .ok_or(Stopped::Interrupted)?;
        self.skills_lock = Some(held);
        Ok(result)
    }

    /// Whether this run leaves what is at `path` alone. It found before that nothing changes there, and
    /// someone may have removed a policy since, as while a question was open.
    pub fn leaves(&self, path: &Path) -> bool {
        self.policies.as_ref().is_some_and(|policies| policies.includes(path))
    }

    /// Stops the run between two changes once someone interrupted it.
    pub fn go_on(&self) -> Result<(), Stopped> {
        if self.place.interrupt.is_raised() { Err(Stopped::Interrupted) } else { Ok(()) }
    }

    pub fn is_unattended(&self) -> bool {
        matches!(self.attendance, Attendance::Unattended)
    }

    /// Removes what a run that was cut off left half written.
    fn sweep(&mut self, now: Moment) {
        let Place { home, repo, .. } = self.place;
        let reached = |target: &str| {
            let path = expand_home(Path::new(target), home);
            let is_kept_out = matches!(links::in_home(&path, home), Ok(false))
                || matches!(
                    links::reach(&path, home, home, &repo.path),
                    Err(LinkError::InRepo | LinkError::OnTheWay(_))
                );
            // What cannot be looked at cannot be swept either, and that says why.
            (!is_kept_out).then_some(path)
        };
        let leaves = |path: &Path| self.leaves(path);
        let mut told = self.state.sweep(now.time(), reached, leaves);
        // A token can be half written there.
        if let Some(folder) = machine_file(home).parent() {
            told.extend(sweep_except(folder, Whose::Owners, now.time(), leaves));
        }
        for error in told {
            let text = match error {
                ChangeError::Stranded { .. } => error.to_string(),
                ChangeError::Raced(_) | ChangeError::Failed { .. } => {
                    format!("a temporary file of a run that was cut off stays: {error}")
                }
            };
            self.out.say(Level::Warn, "cleanup", text);
        }
        let (links, skill_links) = (self.before.links.clone(), self.before.skill_links.clone());
        for (mut recorded, skills) in [(links, false), (skill_links, true)] {
            // Records of another home folder say nothing about this one.
            recorded.retain(|record| !matches!(links::in_home(&record.path, home), Ok(false)));
            let (repo, recorded) = (&repo.path, &recorded[..]);
            self.settle_leftovers(&Input { home, repo, want: &[], clean: &[], recorded, skills });
        }
    }

    /// What a dry run would do, or what a run did.
    pub fn would<'t>(&self, planned: &'t str, done: &'t str) -> &'t str {
        if self.is_preview { planned } else { done }
    }

    fn phases(
        &mut self,
        os: Os,
        machine: &Machine,
        profile: Option<String>,
        config: &mut dyn FnMut() -> Config,
    ) -> Result<(), Stopped> {
        let config = config();
        if self.is_unattended() {
            self.go_on()?;
        }
        let profile = match profile {
            Some(profile) => Ok(profile),
            None => match config.choose_profile(machine, os) {
                Ok(Some(choice)) => Ok(choice.profile),
                Ok(None) => Err(config.no_default(os)),
                Err(error) => Err(error),
            },
        };
        self.out.report.profile = profile.as_ref().ok().cloned();
        let plan = profile.and_then(|profile| config.plan(&profile, os));
        // The history says that this commit was applied, and HEAD may have moved since.
        let head = self.out.report.result.head.clone();
        if self.is_unattended() {
            let held = departures(self.source, head.as_ref(), &plan).map_err(Stopped::Source)?;
            if !held.is_empty() {
                return self.hold_back(&held);
            }
        }
        let has_drafts = |plan| {
            !departures(self.source, head.as_ref(), plan).is_ok_and(|drafts| drafts.is_empty())
        };
        let is_kept = self.extent != Extent::Settings && !self.is_preview;
        // An unattended run is here only without one.
        let has_drafts = is_kept && self.is_exact && !self.is_unattended() && has_drafts(&plan);
        let plan = plan?;
        if is_kept {
            self.out.report.plan = Some(config.describe(&plan.profile)?);
            self.out.report.has_drafts = has_drafts;
        }
        match self.extent {
            Extent::Everything | Extent::WithoutSteps => {
                self.everything(&config, &plan)?;
                self.go_on()?;
                self.skill_links(&config, &plan.profile)?;
                self.go_on()?;
                self.remind_of_own_skills(&config);
            }
            Extent::Settings => self.settings(&config, plan)?,
        }
        self.go_on()
    }

    /// Makes only the skill links the last apply made, and in a run of settings nothing.
    fn hold_back(&mut self, held: &[Departed]) -> Result<(), Stopped> {
        self.out.gap(Gap::HeldBack);
        self.out.report.result.held_back = held.iter().map(|d| d.path.to_string()).collect();
        let why = held.iter().map(ToString::to_string).collect::<Vec<_>>().join(", ");
        match self.extent {
            Extent::Settings => {
                let what = "settings unchanged until each file matches HEAD";
                self.out.say(Level::Warn, "held", format!("{why}; {what}"));
            }
            Extent::Everything | Extent::WithoutSteps => {
                let what = "skills only until each file matches HEAD";
                self.out.say(Level::Warn, "held", format!("{why}; {what}"));
                self.go_on()?;
                self.recorded_skill_links()?;
            }
        }
        self.go_on()
    }

    fn everything(&mut self, config: &Config, plan: &Plan) -> Result<(), Stopped> {
        let files = TargetFile::of_plan(plan);
        let mut overwrite = BTreeSet::new();
        if let Attendance::Attended(attended) = &self.attendance {
            for name in &attended.overwrite {
                let file = TargetFile::named(&files, name, &self.place.home);
                let file = file.ok_or_else(|| Stopped::UnknownFile(name.clone()))?;
                overwrite.insert(file.target.clone());
            }
        }
        self.out.say(Level::Info, "profile", format!("{} on {}", plan.profile, plan.os));
        self.go_on()?;
        self.links.planned = !self.is_preview;
        self.recorded_links()?;
        let mut used = Cow::Borrowed(plan);
        if self.extent == Extent::WithoutSteps {
            used.to_mut().calls.retain(|call| !matches!(call.kind, CallKind::Step(_)));
        }
        let values = match self.values(&used) {
            Ok(values) => values,
            Err(error) => {
                self.prepare_worker(None)?;
                return Err(error);
            }
        };
        let verdicts = plan.calls.iter().map(|call| values.known.decide(&call.when)).collect();
        let calls = Calls { plan, config, values: &values, verdicts, files, overwrite };
        self.prepare_worker(Some(&calls))?;
        if let Some(policies) = &self.policies {
            let skills = skill_plan(self.place, config, &plan.profile).ok();
            let known = &calls.values.known;
            let touched = policies.touched_by(plan, skills.as_ref(), known, self.place, self.state);
            let touched = touched.map_err(Stopped::State)?;
            if !touched.is_empty() {
                return Err(Stopped::WorkerPolicy(touched));
            }
        }
        if self.extent != Extent::WithoutSteps {
            self.undo_released(&calls)?;
        }
        self.settle_kind_changes(&calls)?;
        self.plan_and_ask(&calls)?;
        self.make_calls(&calls)?;
        self.released_files(&calls)?;
        let in_place = self.links.in_place;
        self.out.say(Level::Ok, "links", format!("{in_place} in place"));
        Ok(())
    }

    /// Makes each call at its place in the plan, and each file once, at its first part.
    fn make_calls(&mut self, calls: &Calls<'_>) -> Result<(), Stopped> {
        let mut written = BTreeSet::new();
        for (call, verdict) in calls.plan.calls.iter().zip(&calls.verdicts) {
            self.go_on()?;
            match &call.kind {
                CallKind::Link(link) => self.link_call(calls, call, link, verdict)?,
                CallKind::File(file) => {
                    if written.insert(&file.target) {
                        self.file_call(calls, call, &file.target);
                    }
                }
                CallKind::Step(step) if self.extent == Extent::WithoutSteps => {
                    self.out.say(Level::Info, "step", format!("{}: not looked at", step.name));
                }
                CallKind::Step(step) => {
                    self.run_step(|run| run.step_call(calls, call, step, verdict))?
                }
                CallKind::Clean(clean) => self.clean_call(calls, call, clean, verdict)?,
            }
        }
        Ok(())
    }

    /// Writes the files that are edited key by key.
    fn settings(&mut self, config: &Config, mut plan: Plan) -> Result<(), Stopped> {
        plan.calls.retain(|call| match &call.kind {
            CallKind::File(file) => file.format.is_edited_by_key(),
            CallKind::Link(_) | CallKind::Step(_) | CallKind::Clean(_) => false,
        });
        let nothing = Known::default();
        let unread = files_of(self.place, self.state, &plan.profile, &nothing);
        let files = unread.settings(&plan, &self.before.links)?;
        self.go_on()?;
        let values = self.values(&plan)?;
        let overwrite = BTreeSet::new();
        let calls =
            Calls { plan: &plan, config, values: &values, verdicts: Vec::new(), files, overwrite };
        for file in &calls.files {
            self.go_on()?;
            let mut parts = calls.plan.calls.iter();
            if let Some(first) = parts.find(|call| call.target() == Some(&file.target)) {
                self.file_call(&calls, first, &file.target);
            }
        }
        Ok(())
    }

    /// Reads the values once, before the first call, when a call uses one. At a terminal it asks for
    /// the missing ones. What a step writes or installs serves the next run.
    fn values(&mut self, plan: &Plan) -> Result<Values, Stopped> {
        let place = self.place;
        let variable = |name: &str| place.environment.get(name)?.into_string().ok();
        let facts = facts(&place.home, user(variable), plan.os);
        let tools = Tools::new(place);
        let (unguarded, loaded) = thread::scope(|threads| {
            let is_asked = place.repo.is_chosen() && may_have_local(&place.repo.path);
            let unguarded = is_asked.then(|| threads.spawn(|| find_unguarded(place)));
            let is_used = !plan.values().is_empty();
            let loaded = is_used.then(|| Values::load(&tools, plan, facts.clone()));
            (unguarded.map(joined), loaded)
        });
        self.warn_of_unguarded_values(unguarded);
        let Some(loaded) = loaded else {
            let mut values = Values::default();
            values.known.facts = facts;
            return Ok(values);
        };
        let mut values = loaded?;
        let missing = values.missing(plan);
        if !missing.is_empty() && self.may_ask_for(&missing) {
            self.out.say(Level::Info, "values", format!("this machine needs {}", list(&missing)));
            if let Attendance::Attended(Attended { terminal: Some(terminal), .. }) =
                &mut self.attendance
            {
                let out = &mut Output(&self.runner.writers);
                values.ask(&tools, &missing, *terminal, out)?;
            }
            values = Values::load(&tools, plan, facts)?;
        }
        if values.unread.is_some() {
            self.out.gap(Gap::ValuesUnread);
        }
        for problem in &values.problems {
            self.out.say(Level::Warn, "values", problem);
        }
        Ok(values)
    }

    /// Whether someone can answer, and the answers stay out of the next commit.
    fn may_ask_for(&mut self, missing: &[String]) -> bool {
        let is_at_terminal = match &self.attendance {
            Attendance::Attended(attended) => attended.terminal.is_some(),
            Attendance::Unattended => false,
        };
        if self.is_preview || !is_at_terminal {
            return false;
        }
        let local = rig_tools::LOCAL;
        let why = match is_local_ignored(self.place) {
            Ok(true) => return true,
            Ok(false) => format!(
                "git does not ignore {local}, where apply keeps them; add {local} to .gitignore, then apply again"
            ),
            Err(error) => {
                format!("apply keeps them only in a file that git ignores, and could not {error}")
            }
        };
        let text = format!("this machine needs {}, but {why}", list(missing));
        self.out.say(Level::Warn, "values", text);
        false
    }

    fn warn_of_unguarded_values(&mut self, found: Option<Result<Vec<Unguarded>, GuardError>>) {
        match found {
            None => {}
            Some(Ok(files)) => {
                for file in files {
                    self.out.say(Level::Warn, "values", file.to_string());
                }
            }
            Some(Err(error)) => self.out.say(Level::Warn, "values", error.to_string()),
        }
    }

    /// Reminds the owner of changed skills of their own, which sync commits. Whatever keeps this from
    /// being told leaves nothing to remind of.
    fn remind_of_own_skills(&mut self, config: &Config) {
        let own = if self.place.repo.is_chosen() { self.changed_skills(config) } else { None };
        if let Some(own) = own.filter(|own| *own > 0) {
            let text = format!("{own} own skills not committed; aqt-rig sync commits them");
            self.out.say(Level::Info, "skills", text);
        }
    }

    fn changed_skills(&self, config: &Config) -> Option<usize> {
        let shared = config.shared().ok()?;
        let root = &self.place.repo.path;
        if shared.skill_folders.is_empty() && shared.marks.is_empty() {
            return None;
        }
        let mut scope = Scope::read(root, shared.skill_folders, shared.marks).ok()?;
        let changed = self.source.changed().ok().filter(|changed| !changed.is_empty())?;
        if let Some(head) = self.source.head() {
            scope.add_skills_of(&self.source.files(&head, &scope.folders).ok()?);
        }
        let own = changed.iter().filter(|path| scope.owns(path));
        Some(own.map(|path| scope.skill_of(path)).collect::<BTreeSet<_>>().len())
    }

    fn recorded_links(&mut self) -> Result<(), Stopped> {
        let links = std::mem::take(&mut self.before.links);
        self.links.recorded = self.in_home(Kind::Link, links);
        let mut skills = skill_records(&self.before, &self.place.home);
        skills.records = self.in_home(Kind::Skill, skills.records);
        self.skills.recorded = skills;
        Ok(())
    }

    /// Saves what the run leaves. A record that a run did not get to decide stays as it was.
    fn finish(mut self, stopped: Option<Stopped>, at: Moment) -> Report {
        if stopped.is_some() {
            self.out.gap(Gap::Stopped);
        }
        let result = &mut self.out.report.result;
        result.at = at;
        result.error = stopped.as_ref().map(ToString::to_string);
        self.out.report.stopped = stopped;
        // It refused before its first change, so the last apply still says how the machine stands.
        let has_refused = matches!(
            self.out.report.stopped,
            Some(Stopped::UnknownFile(_) | Stopped::WorkerPolicy(_))
        );
        if self.extent == Extent::Settings || self.is_preview || has_refused {
            return self.out.report;
        }
        self.out.report.result.undo_waiting = std::mem::take(&mut self.steps.undo_waiting);
        let result = &mut self.out.report.result;
        let links = self.links.planned.then(|| self.links.records());
        let saved = update(self.state, |state| {
            state.save_apply(result.clone());
            if let Some(saved) = state.apply.as_ref().and_then(Remembered::read) {
                result.clone_from(saved);
            }
            if let Some(links) = links {
                state.links = links;
                self.steps.put(state);
            }
            self.skills.put(state);
        });
        match saved {
            Ok(()) => {
                self.out.report.saved = true;
                (self.passed)(Point::Saved);
            }
            Err(error) => {
                let stopped = self.out.report.stopped.take().map(Box::new);
                self.out.report.stopped = Some(Stopped::Save { stopped, error });
            }
        }
        self.out.report
    }
}

/// The files a plan is read from that are not what the commit `at` holds, or HEAD, on disk or when they
/// were read. The config file that did not load is among them.
pub fn departures(
    source: &dyn Source,
    at: Option<&Revision>,
    plan: &Result<Plan, ConfigError>,
) -> Result<Vec<Departed>, SourceError> {
    let mut inputs: Vec<RepoPath> = match plan {
        Ok(plan) => plan.inputs.iter().map(|input| input.as_str().into()).collect(),
        Err(ConfigError::Problems(problems)) => {
            problems.0.first().map(|problem| problem.path.as_str().into()).into_iter().collect()
        }
        Err(ConfigError::UnknownProfile(problem)) => vec![problem.path.as_str().into()],
        Err(
            ConfigError::NoRigFile(_)
            | ConfigError::NoProfileForSkills
            | ConfigError::UnknownProfileForSkills(_),
        ) => Vec::new(),
    };
    inputs.extend([SCHEMA, MACHINES_FILE].map(RepoPath::from));
    let nothing = Contents::new();
    let read = plan.as_ref().map_or(&nothing, |plan| &plan.read);
    let mut held: Vec<Departed> = Vec::new();
    for departed in source.departures(at, &inputs, read)? {
        if held.iter().all(|other| other.path != departed.path) {
            held.push(departed);
        }
    }
    Ok(held)
}

/// The home folder as `rig_files` decides on it. A file has to give up no link of aqt-rig's here,
/// since [`Run::settle_kind_changes`] did that.
pub fn files_of<'f>(
    place: &'f Place,
    state: &'f StateFolder,
    profile: &'f str,
    known: &'f Known,
) -> Files<'f> {
    Files {
        home: &place.home,
        repo: &place.repo.path,
        state,
        profile,
        known,
        links: BTreeSet::new(),
        overwrite: BTreeSet::new(),
        consent: Consent::default(),
    }
}

impl Calls<'_> {
    /// The paths that are the targets of files.
    pub fn file_paths(&self, home: &Path) -> BTreeSet<PathBuf> {
        self.files.iter().map(|file| file.path(home)).collect()
    }
}

/// Where the descriptions of missing values go: where the output of the steps does.
struct Output<'w>(&'w Writers);

impl Write for Output<'_> {
    fn write(&mut self, bytes: &[u8]) -> std::io::Result<usize> {
        self.0.with(Stream::Stdout, |out| out.write(bytes))
    }

    fn flush(&mut self) -> std::io::Result<()> {
        self.0.with(Stream::Stdout, |out| out.flush())
    }
}
