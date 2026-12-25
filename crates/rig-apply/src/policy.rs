//! The policy files of an Argus worker, which a rollback leaves as they are. A worker takes a change at
//! once, so writing an earlier policy could let a job run again that was withdrawn since.

use std::fs;
use std::path::{Path, PathBuf};

use rig_config::{CallKind, Decision, Known, Plan};
use rig_files::{AfterRelease, Files, State, TargetFile};
use rig_native::links::{self, Found, clean, located, same_path, target};
use rig_native::records::{LinkRecord, StateError, StateFolder};
use rig_tools::Place;

use crate::links::path_of;
use crate::run::files_of;

const POLICIES: [&str; 2] = ["~/.config/argus/worker.json", "~/.config/argus/rig-worker.json"];
/// More links than this on the way to a file are a loop.
const MOST_LINKS: usize = 40;

/// The policy files of a home folder, with the paths that lead to each.
pub struct WorkerPolicies(Vec<(&'static str, Vec<PathBuf>)>);

impl WorkerPolicies {
    pub fn of(home: &Path) -> Self {
        Self(POLICIES.map(|name| (name, ways_to(path_of(name, home)))).into())
    }

    /// An unreadable folder cannot tell us that a policy is absent.
    pub fn may_exist(&self) -> bool {
        self.0.iter().any(|(_, ways)| {
            ways.iter()
                .any(|way| !way.symlink_metadata().is_err_and(|e| rig_native::is_missing(&e)))
        })
    }

    /// The policies that are at `path`, in it, or behind a link at it.
    pub fn at(&self, path: &Path) -> impl Iterator<Item = &'static str> {
        let path = clean(path);
        let real = located(&path).map_or_else(|_| any_case(&path), |real| any_case(&real));
        let path = any_case(&path);
        self.0.iter().filter_map(move |(name, ways)| {
            let leads = |way: &PathBuf| {
                let way = any_case(way);
                way.starts_with(&path) || way.starts_with(&real)
            };
            ways.iter().any(leads).then_some(*name)
        })
    }

    pub fn includes(&self, path: &Path) -> bool {
        self.at(path).next().is_some()
    }

    /// The policies that applying a plan would write, remove or ask to replace, and those of which nobody
    /// can tell, such as while a value is missing.
    pub fn touched_by(
        &self,
        plan: &Plan,
        known: &Known,
        place: &Place,
        state: &StateFolder,
        recorded: &[LinkRecord],
    ) -> Result<Vec<&'static str>, StateError> {
        let home = &place.home;
        let files = files_of(place, state, &plan.profile, known);
        // Nothing else is read, since it says nothing about a policy.
        let is_policy = |file: &TargetFile<'_>| self.includes(&file.path(home));
        let mut targets = TargetFile::of_plan(plan);
        targets.retain(is_policy);
        // A record that cannot be read gives nothing back.
        targets.extend(files.released(&targets)?.files.into_iter().filter(is_policy));
        targets.retain(|file| !stays(&files, file));
        let mut touched: Vec<_> = targets.iter().map(|file| file.path(home)).collect();

        let mut kept = Vec::new();
        for call in &plan.calls {
            let CallKind::Link(link) = &call.kind else { continue };
            let path = path_of(&link.target, home);
            if !self.includes(&path) {
                continue;
            }
            match known.decide(&call.when) {
                Decision::DoesNotHold(_) => {}
                Decision::Holds if !shows(&path, &place.repo.path.join(&link.source)) => {
                    touched.push(path);
                }
                Decision::Holds | Decision::Undecided(_) | Decision::Exposes(_) => kept.push(path),
            }
        }
        let recorded = recorded.iter().map(|record| clean(&record.path));
        touched.extend(recorded.filter(|path| !kept.contains(path)));
        let is_touched =
            |name: &&str| touched.iter().any(|path| self.at(path).any(|at| at == *name));
        Ok(POLICIES.into_iter().filter(is_touched).collect())
    }
}

/// A volume of any system can ignore case, and a missing file does not tell. So another spelling counts
/// everywhere, which at worst refuses too much.
fn any_case(path: &Path) -> PathBuf {
    path.to_string_lossy().to_lowercase().into()
}

/// Every path that names the file on the way through the links to it.
fn ways_to(path: PathBuf) -> Vec<PathBuf> {
    let mut ways = vec![path];
    while let Some(at) = ways.last().filter(|_| ways.len() <= MOST_LINKS) {
        let above: Vec<_> = at.ancestors().collect();
        let link = above.into_iter().rev().find_map(|link| Some((link, fs::read_link(link).ok()?)));
        let Some((link, to)) = link else { break };
        let folder = link.parent().unwrap_or(link);
        let rest = at.strip_prefix(link).unwrap_or(Path::new(""));
        ways.push(clean(&folder.join(to).join(rest)));
    }
    ways.extend(links::canonical(&ways[0]));
    ways
}

fn shows(link: &Path, source: &Path) -> bool {
    matches!((target(link), located(source)), (Ok(Some(to)), Ok(source)) if same_path(&to, &source))
}

/// Whether apply leaves a file as it is, whoever answers its questions.
fn stays(files: &Files<'_>, file: &TargetFile<'_>) -> bool {
    let outcome = files.preview(file, &mut AfterRelease::default());
    let is_kept = match outcome.state {
        State::InStep | State::AppEdited | State::KeptLeaves | State::GaveBack => true,
        State::Created
        | State::Updated
        | State::Waiting
        | State::Overwritten
        | State::Raced
        | State::NotApplied
        | State::NeedsValues(_)
        | State::BrokenLive(_)
        | State::BrokenRendering(_)
        | State::Unreadable(_)
        | State::InTheWay(_) => false,
    };
    let is_a_file = matches!(outcome.found, Found::Nothing | Found::RealFile);
    is_kept
        && is_a_file
        && !(outcome.changes || outcome.removes)
        && outcome.folder_back.is_none()
        && files.questions(std::slice::from_ref(file)).is_empty()
}
