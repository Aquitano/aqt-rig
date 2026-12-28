use std::collections::BTreeSet;
use std::path::{Path, PathBuf};
use std::thread;

use rig_config::{Call, CallKind, Choice, Config, Os, Plan, Reference, Rig, facts, user};
use rig_files::{Files as Generated, TargetFile};
use rig_native::joined;
use rig_native::links::{self, Action, own_paths};
use rig_native::records::{StateError, StateFolder};
use rig_state::{
    AgentSkills, Hold, Moment, Replaced, SkillPlan, SkillRecords, State, Verdict, load,
    skill_records,
};
use rig_sync::{Pending, Scope, Survey, SurveyError, Surveyed, Why, config_ahead, pending};
use rig_tools::{LOCAL, LoadError, Place, Tools, Values, profile_header};

use crate::document::{
    Agent, Apply, Difference, Extensions, Facts, FileDifference, Files, Logs, Machine, NotLinked,
    NotLinkedWhy, Repo, Rollback, Skills, Sync, Timer, TimerState, Upgrade, WaitCounts, Waiting,
    WaitingFile,
};
use crate::record::{pin_check, sync_log};

/// The machine a status describes.
#[derive(Clone, Copy)]
pub struct Request<'a> {
    pub place: &'a Place,
    pub machine: &'a rig_config::Machine,
    pub os: Os,
    pub hostname: &'a str,
    /// What `aqt-rig --version` prints.
    pub version: &'a str,
    pub now: Moment,
}

/// Where a status looks beside the home folder and the repo's files.
pub struct Sources<'a, S> {
    /// Asked only about a repo the user chose, since the git config of a repo can start programs.
    pub checkout: &'a S,
    /// `None` where there is nothing to ask.
    pub scheduler: Option<&'a (dyn Scheduler + std::marker::Sync)>,
}

/// What a status asks of the scheduler that runs sync.
pub trait Scheduler {
    fn state(&self) -> Result<TimerState, SchedulerError>;
    /// On Linux, whether the job starts at boot instead of at login.
    fn linger(&self) -> Option<bool>;
}

#[derive(Clone, Debug, PartialEq, Eq, thiserror::Error)]
pub enum SchedulerError {
    /// Its program is not on the tool path, such as systemctl in a container.
    #[error("there is no scheduler")]
    Absent,
    #[error("{0}")]
    Failed(String),
}

const UNCHOSEN: &str = "unchecked, since aqt-rig runs no git in a repo you did not choose, whose git config can start programs";

/// Finds out what a status says, without a fetch and without a change. `read_config` runs `rig.ts`.
/// Git and the scheduler are asked meanwhile, and Varlock runs only for a file that reads a value.
///
/// The error is a state that cannot be read. Any other failure is in the part it concerns.
pub fn collect<S>(
    request: &Request<'_>,
    sources: &Sources<'_, S>,
    read_config: impl FnOnce() -> Config,
) -> Result<Facts, StateError>
where
    S: Surveyed + std::marker::Sync,
    S::Error: Send,
{
    let Request { place, machine, os, .. } = *request;
    let (home, repo) = (&place.home, &place.repo.path);
    let folder = StateFolder::of(home);
    let state = load(&folder)?;
    let (rig, problems) = Rig::load(repo);
    let pin = pin_check(state.sync.as_ref(), repo, rig.pin.as_ref(), request.version);
    let every = if problems.is_empty() { rig.sync.every } else { Rig::default().sync.every };
    let managers = rig.upgrade.managers.unwrap_or_default();

    let (config, timer, mut checkout, waiting) = thread::scope(|threads| {
        let timer = threads.spawn(|| Timer::new(sources.scheduler));
        let survey = place.repo.is_chosen().then(|| threads.spawn(|| sources.checkout.survey()));
        let config = read_config();
        let checkout = survey.map(|survey| {
            let scope = scope(&config, repo);
            threads.spawn(|| look(request, sources.checkout, joined(survey), scope))
        });
        // What the config decides comes from this thread, which holds the config.
        let decided = Decided::new(request, &config, &state, &folder);
        let (checkout, waiting) = checkout.map_or_else(
            || (Repo { error: Some(UNCHOSEN.into()), ..Repo::default() }, Err(UNCHOSEN.into())),
            joined,
        );
        (decided, joined(timer), checkout, Waiting(waiting))
    });
    checkout.path.clone_from(repo);
    if !problems.is_empty() {
        checkout.error = Some(problems.to_string());
    }

    let mut sync = Sync::new(state.sync.as_ref(), every, repo);
    if sync.held_for_pin() && pin.is_met() {
        sync.hint = Some(
            "this is the release sync held for, so the next sync takes in what it held back; run sync to do it now",
        );
    }
    let newer = pin.newer().map(ToString::to_string);
    let scheduled = !problems.is_empty() || !managers.is_empty();
    let Decided { choice, files, skills, replaced } = config;
    let mut apply = Apply::new(state.apply.as_ref(), repo, home);
    // What is there now counts, and not what the last apply met.
    let in_place = own_paths(&state.links);
    apply.in_the_way.retain(|path| {
        !in_place.contains(path) && !replaced.iter().any(|(replaced, _)| replaced == path)
    });
    let needs_a_person = replaced.into_iter().filter(|(_, needs_a_person)| *needs_a_person);
    apply.in_the_way.extend(needs_a_person.map(|(path, _)| path));
    Ok(Facts {
        machine: Machine {
            name: request.hostname.into(),
            id: machine.id.clone(),
            profile: match &choice {
                Ok(choice) => choice.as_ref().map(|choice| choice.profile.clone()),
                Err(_) => machine.profile.clone(),
            },
            chosen_by: choice.ok().flatten().map(|choice| choice.by),
            os,
            version: request.version.into(),
            pin,
        },
        repo: checkout,
        sync,
        waiting,
        rollback: match Hold::read(&folder) {
            Ok(hold) => hold.map(|Hold { target, profile, branch, .. }| Rollback::Held {
                target,
                profile,
                branch,
            }),
            Err(error) => Some(Rollback::Unreadable { error: error.to_string() }),
        },
        apply,
        files: Files(files),
        skills: Skills(skills),
        upgrade: Upgrade::new(state.upgrade.as_ref(), scheduled),
        self_upgrade: state.self_upgrade.filter(|failed| newer.as_ref() == Some(&failed.release)),
        timer,
        report: state.report,
        extensions: Extensions::new(state.extensions.as_ref(), machine.extensions_off),
        logs: Logs { sync: sync_log(&folder) },
    })
}

impl Timer {
    pub fn new(scheduler: Option<&(dyn Scheduler + std::marker::Sync)>) -> Self {
        let unknown = |error| Self { state: TimerState::Unknown, linger: None, error };
        let Some(scheduler) = scheduler else { return unknown(None) };
        match scheduler.state() {
            Ok(state) => Self { state, linger: scheduler.linger(), error: None },
            Err(SchedulerError::Absent) => unknown(None),
            Err(SchedulerError::Failed(error)) => {
                Self { linger: scheduler.linger(), ..unknown(Some(error)) }
            }
        }
    }
}

/// What sync may commit by itself, or why that is not known.
fn scope(config: &Config, repo: &Path) -> Result<Scope, String> {
    let shared = config.shared().map_err(|error| error.to_string())?;
    Scope::read(repo, shared.skill_folders, shared.marks).map_err(|error| error.to_string())
}

/// Judges the changes and the unpushed commits by what sync may take.
fn look<S: Surveyed>(
    request: &Request<'_>,
    source: &S,
    survey: Survey<S::Error>,
    scope: Result<Scope, String>,
) -> (Repo, Result<WaitCounts, String>) {
    let Survey { standing, failed, changes } = survey;
    let mut repo = Repo {
        head: standing.head,
        branch: standing.branch,
        local_only: standing.local_only,
        error: failed.map(|error| source.error_text(&error)),
        ..Repo::default()
    };
    if let Some(upstream) = standing.upstream {
        repo.distance = upstream.distance;
        if let Some(head) = repo.head.as_ref().filter(|_| upstream.distance.ahead > 0) {
            let tip = rig_sync::Revision::new(&*upstream.name);
            let config = scope.as_ref().map_err(String::clone).and_then(|scope| {
                config_ahead(source, scope, &tip, head).map_err(|error| survey_error(source, error))
            });
            match config {
                Ok(config) => repo.unpushed_own_skills_only = config.is_empty(),
                Err(error) => repo.error = Some(error),
            }
        }
        repo.upstream = Some(upstream.name);
    }
    let root = &request.place.repo.path;
    let waiting = changes.map_err(|error| source.error_text(&error)).and_then(|changes| {
        let (scope, now) = (scope?, request.now.time());
        let pending = pending(source, root, &scope, repo.head.as_ref(), &changes, now)
            .map_err(|error| survey_error(source, error))?;
        Ok(WaitCounts::new(pending, &scope, root))
    });
    (repo, waiting)
}

fn survey_error<S: Surveyed>(source: &S, error: SurveyError<S::Error>) -> String {
    match error {
        SurveyError::Source(error) => source.error_text(&error),
        SurveyError::Scope(error) => error.to_string(),
    }
}

impl WaitCounts {
    fn new(pending: Pending, scope: &Scope, root: &Path) -> Self {
        let mut counts = Self::default();
        let names = pending.skills.iter().map(|skill| String::from_utf8_lossy(skill.name()).into());
        let marks = pending.marks.iter().map(ToString::to_string);
        counts.own_skills_ready = names.chain(marks).collect();
        for file in pending.waiting {
            let is_mark = scope.mark_of(&file.path).is_some();
            *match file.why {
                Why::CopiedSkill => &mut counts.copied_skills,
                Why::OutsideSkills => &mut counts.outside_skills,
                Why::Quiet if is_mark => &mut counts.marked_files_quiet,
                Why::Quiet => &mut counts.own_skills_quiet,
                Why::Staged if is_mark => &mut counts.marked_files_staged,
                Why::Staged => &mut counts.own_skills_staged,
                Why::NestedRepo if is_mark => &mut counts.marked_files_nested_repo,
                Why::NestedRepo => &mut counts.own_skills_nested_repo,
            } += 1;
            // Git ends the name of a folder that is a repository of its own with a slash.
            let path = links::clean(&file.path.local(root));
            counts.files.push(WaitingFile { path, why: file.why });
        }
        let by_hand = counts.copied_skills
            + counts.outside_skills
            + counts.own_skills_staged
            + counts.marked_files_staged;
        counts.hint = (by_hand > 0).then_some("sync never commits files in copied skills, outside skills, or own skills and marked files with staged changes; commit them yourself");
        counts
    }
}

/// What depends on the profile.
struct Decided {
    choice: Result<Option<Choice>, String>,
    files: Result<Vec<FileDifference>, String>,
    skills: Result<Vec<Agent>, String>,
    /// The links that something real took the place of, and whether a person has to look: sync takes back
    /// the others.
    replaced: Vec<(PathBuf, bool)>,
}

impl Decided {
    fn new(request: &Request<'_>, config: &Config, state: &State, folder: &StateFolder) -> Self {
        let choice =
            config.choose_profile(request.machine, request.os).map_err(|error| error.to_string());
        let (files, skills) = match &choice {
            // The files say why, and the skills of no profile are nobody's.
            Err(error) => (Err(error.clone()), Ok(Vec::new())),
            Ok(choice) => {
                let profile = choice.as_ref().map(|choice| choice.profile.as_str());
                (
                    files(request, config, profile, state, folder),
                    skills(request, config, profile, state),
                )
            }
        };
        let Place { home, repo, .. } = request.place;
        let chosen = choice.as_ref().ok().and_then(Option::as_ref);
        let plan = chosen.and_then(|choice| config.plan(&choice.profile, request.os).ok());
        let links = state.replaced_links(&repo.path);
        let scope = if links.is_empty() { None } else { scope(config, &repo.path).ok() };
        let shares = plan.zip(scope);
        let replaced = links.into_iter().map(|link| {
            let is_file = matches!(link.how, Replaced::Same | Replaced::Newer);
            let is_shared = shares
                .as_ref()
                .is_some_and(|(plan, scope)| link.is_shared(plan, scope, home, &repo.path));
            (links::clean(&link.record.path), !(is_file && is_shared))
        });
        let replaced = replaced.collect();
        Self { choice, files, skills, replaced }
    }
}

fn files(
    request: &Request<'_>,
    config: &Config,
    profile: Option<&str>,
    state: &State,
    folder: &StateFolder,
) -> Result<Vec<FileDifference>, String> {
    let Place { home, repo, .. } = request.place;
    let plan = match profile {
        Some(profile) => config.plan(profile, request.os),
        None => Err(config.no_default(request.os)),
    };
    let plan = plan.map_err(|error| error.to_string())?;
    let known = known(request, &plan).map_err(|error| error.to_string())?;
    let generated = Generated {
        home,
        repo: &repo.path,
        state: folder,
        profile: &plan.profile,
        known: &known,
        links: own_paths(&state.links),
        overwrite: BTreeSet::new(),
        consent: rig_files::Consent::default(),
    };
    let mut targets = TargetFile::of_plan(&plan);
    let unread = |error: StateError| format!("read the records: {error}");
    let released = generated.released(&targets).map_err(unread)?;
    if let Some(error) = released.unread.into_iter().next() {
        return Err(unread(error));
    }
    targets.extend(released.files);
    let differences = targets.iter().filter_map(|file| {
        let compared = generated.compare(file);
        let difference = Difference::of(&compared.difference)?;
        Some(FileDifference { path: file.path(home), name: compared.target, difference })
    });
    Ok(differences.collect())
}

/// The values the files of a plan are made of. Varlock takes longer than all the rest of a status,
/// so a plan whose files read none does not start it. Its other files are read all the same, since
/// apply stops on one that it cannot read.
fn known(request: &Request<'_>, plan: &Plan) -> Result<rig_config::Known, LoadError> {
    let place = request.place;
    let environment = |name: &str| place.environment.get(name)?.into_string().ok();
    let facts = facts(&place.home, user(environment), request.os);
    let reads_value = |call: &Call| match call.kind {
        CallKind::File(_) => {
            call.references().into_iter().any(|r| Reference::env_name(r).is_some())
        }
        CallKind::Link(_) | CallKind::Step(_) | CallKind::Clean(_) => false,
    };
    if plan.calls.iter().any(reads_value) {
        return Values::load(&Tools::new(place), plan, facts).map(|values| values.known);
    }
    profile_header(&place.repo.path).map_err(LoadError::Schema)?;
    match std::fs::read(place.repo.path.join(LOCAL)) {
        Err(error) if error.kind() != std::io::ErrorKind::NotFound => Err(LoadError::Local(error)),
        Ok(_) | Err(_) => Ok(rig_config::Known { facts, ..Default::default() }),
    }
}

fn skills(
    request: &Request<'_>,
    config: &Config,
    profile: Option<&str>,
    state: &State,
) -> Result<Vec<Agent>, String> {
    let Place { home, repo, .. } = request.place;
    let folders = config.skills(profile).map_err(|error| error.to_string())?;
    let plan = SkillPlan::new(home, config.tree(), folders, |name| request.place.has_command(name))
        .map_err(|error| error.to_string())?;
    let want = plan.wants(home);
    let SkillRecords { records: recorded, unreadable } = skill_records(state, home);
    if let Some(folder) = unreadable.first() {
        return Err(folder.error.to_string());
    }
    let input = links::Input {
        home,
        repo: &repo.path,
        want: &want,
        clean: &[],
        recorded: &recorded,
        skills: true,
    };
    let entries = links::plan(&input).map_err(|error| error.to_string())?.entries;
    let agents = plan.agents.into_iter().map(|agent| {
        let (skills, blocked) = match agent.skills {
            AgentSkills::Blocked(_) => (Vec::new(), true),
            AgentSkills::Unreadable(error) => return Err(error.to_string()),
            AgentSkills::Decided(skills) => (skills, false),
        };
        let mut linked = 0;
        let mut not_linked = Vec::new();
        for skill in skills {
            let why = match skill.verdict {
                Verdict::Excluded => continue,
                Verdict::CommandMissing(command) => NotLinkedWhy::CommandMissing(command),
                Verdict::Link => {
                    let path = links::clean(&skill.path);
                    match entries.iter().find(|e| e.path == path).map(|entry| &entry.action) {
                        Some(Action::InPlace) => {
                            linked += 1;
                            continue;
                        }
                        Some(Action::InTheWay(_) | Action::Unreadable(_)) => NotLinkedWhy::InTheWay,
                        Some(
                            Action::Create
                            | Action::Relink
                            | Action::SourceMissing
                            | Action::RemoveDead
                            | Action::RemoveStale
                            | Action::Forget
                            | Action::MoveBack,
                        )
                        | None => NotLinkedWhy::NotLinkedYet,
                    }
                }
            };
            not_linked.push(NotLinked { skill: skill.name, why });
        }
        Ok(Agent { name: agent.name, dir: agent.path, linked, not_linked, blocked })
    });
    agents.collect()
}
