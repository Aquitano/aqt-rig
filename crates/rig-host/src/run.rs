//! Compares the machine with its declaration and changes what differs.
//!
//! Every run compares everything again, so it repairs what someone changed by hand and finishes what a
//! run before it left half done. What a comparison cannot see, which is whether a program took in its
//! changed file, is in the record of that file.

use std::collections::{BTreeMap, BTreeSet};

use serde::Serialize;
use similar::TextDiff;

use crate::declared::{Changes, File, Host, Module, Resource, Step};
use crate::shell::{Shell, ShellError};
use crate::store::{Made, Record, Store, StoreError, hash};

#[derive(Clone, Debug)]
pub enum How {
    /// Changes nothing.
    Plan,
    /// Nobody is there: what needs a person waits, and so does everything until the first `ByHand`.
    Unattended,
    /// Someone lets the machine apply what needs no person, now and from now on.
    ByHand,
    /// Someone asked for these modules, also for what waits in them.
    Only(BTreeSet<String>),
}

#[derive(Debug, thiserror::Error)]
pub enum RunError {
    #[error(transparent)]
    Store(#[from] StoreError),
    #[error("this machine has no module {name}; it has {all}")]
    NoModule { name: String, all: String },
    #[error(
        "the user of this machine was {was}, and its home folder still holds what aqt-rig made there; take the modules with files and services of the user out for {was} first"
    )]
    OtherUser { was: String },
    #[error("interrupted; the next run goes on from here")]
    Interrupted,
    #[error("a change of an earlier run is still at work: {0}")]
    Busy(#[source] ShellError),
}

/// Something a run says while it is at work.
#[derive(Clone, Copy, Debug)]
pub enum Event<'a> {
    Changes { module: &'a str, change: &'a str, detail: &'a str },
    Waits { module: &'a str, change: &'a str, detail: &'a str },
    Failed { module: &'a str, why: &'a str },
    Notes { module: &'a str, note: &'a str },
}

#[derive(Clone, Debug, PartialEq, Eq, Serialize)]
pub struct Waiting {
    pub module: String,
    pub changes: Vec<String>,
}

#[derive(Clone, Debug, PartialEq, Eq, Serialize)]
pub struct Failed {
    pub module: String,
    pub why: String,
}

/// What a run did, or what a plan found.
#[derive(Clone, Debug, Default, Serialize)]
pub struct Done {
    pub changed: usize,
    pub waiting: Vec<Waiting>,
    pub failed: Vec<Failed>,
}

/// What is to do about a resource.
struct Change {
    what: String,
    /// The difference, or the script that runs.
    detail: String,
    action: Action,
}

enum Action {
    Install(Vec<String>),
    /// What is there now, if anything.
    Write(Option<Found>),
    /// The content is right, and nobody knows whether `then` ran since it is.
    Settle(Found),
    Step,
}

struct Found {
    mode: String,
    body: Vec<u8>,
}

/// Why a module stopped.
enum Stop {
    Failed(String),
    Run(RunError),
}

impl From<ShellError> for Stop {
    fn from(error: ShellError) -> Self {
        Self::Failed(error.to_string())
    }
}

impl From<StoreError> for Stop {
    fn from(error: StoreError) -> Self {
        Self::Run(error.into())
    }
}

pub struct Run<'a> {
    pub shell: &'a Shell,
    pub store: &'a mut Store,
    pub how: How,
    pub say: &'a mut dyn FnMut(Event<'_>),
    pub is_stopped: &'a dyn Fn() -> bool,
}

impl Run<'_> {
    pub fn go(mut self, host: &Host) -> Result<Done, RunError> {
        self.check_names(host)?;
        self.check_user(host)?;
        if matches!(self.how, How::ByHand) && !self.store.state.is_adopted {
            self.store.state.is_adopted = true;
            self.store.save()?;
        }
        let mut done = Done::default();
        if !matches!(self.how, How::Plan) {
            self.follow_choices(host)?;
            // Waits for a change that a run left at work when it was killed.
            self.shell.work(false, "true", &[], Vec::new()).map_err(RunError::Busy)?;
            self.finish_dpkg(&mut done)?;
        }
        for module in &host.modules {
            if self.is_asked(&module.name) && !self.is_over(module.changes, &done) {
                let resources = module.resources.iter();
                self.module(module, module.changes, resources.map(Work::Bring), &mut done)?;
            }
        }
        self.take_back(host, &mut done)?;
        Ok(done)
    }

    /// What comes after a failure may build on what failed. A module that waits anyway is still looked at,
    /// so that the status names it.
    fn is_over(&self, changes: Changes, done: &Done) -> bool {
        !done.failed.is_empty() && self.may(changes)
    }

    /// A module that goes later is taken back as it last chose, whichever of its resources changed since.
    fn follow_choices(&mut self, host: &Host) -> Result<(), RunError> {
        let mut is_changed = false;
        for record in &mut self.store.state.records {
            let declared = host.modules.iter().find(|module| module.name == record.module);
            if let Some(module) = declared.filter(|module| module.changes != record.changes) {
                record.changes = module.changes;
                is_changed = true;
            }
        }
        if is_changed { Ok(self.store.save()?) } else { Ok(()) }
    }

    fn finish_dpkg(&mut self, done: &mut Done) -> Result<(), RunError> {
        if !self.store.state.is_installing {
            return Ok(());
        }
        if let Err(error) = self.shell.work(false, CONFIGURE, &[], Vec::new()) {
            let why = format!("finish what an earlier run was installing: {error}");
            (self.say)(Event::Failed { module: "dpkg", why: &why });
            done.failed.push(Failed { module: "dpkg".into(), why });
            return Ok(());
        }
        self.store.state.is_installing = false;
        Ok(self.store.save()?)
    }

    /// What was made for one user is neither another's nor to be taken back from them.
    fn check_user(&mut self, host: &Host) -> Result<(), RunError> {
        let state = &mut self.store.state;
        let is_users = |record: &Record| match &record.made {
            Made::File { path, .. } => path.starts_with("~/"),
            Made::Step { user, .. } => *user,
        };
        match &state.user {
            Some(was) if *was == host.user => return Ok(()),
            Some(was) if state.records.iter().any(is_users) => {
                return Err(RunError::OtherUser { was: was.clone() });
            }
            Some(_) | None => {}
        }
        if !matches!(self.how, How::Plan) {
            state.user = Some(host.user.clone());
            self.store.save()?;
        }
        Ok(())
    }

    fn check_names(&self, host: &Host) -> Result<(), RunError> {
        let How::Only(names) = &self.how else { return Ok(()) };
        let declared = host.modules.iter().map(|module| &module.name);
        let recorded = self.store.state.records.iter().map(|record| &record.module);
        let all: BTreeSet<_> = declared.chain(recorded).collect();
        match names.iter().find(|name| !all.contains(name)) {
            Some(name) => Err(RunError::NoModule {
                name: name.clone(),
                all: all.into_iter().cloned().collect::<Vec<_>>().join(", "),
            }),
            None => Ok(()),
        }
    }

    fn is_asked(&self, module: &str) -> bool {
        match &self.how {
            How::Only(names) => names.contains(module),
            How::Plan | How::Unattended | How::ByHand => true,
        }
    }

    /// Whether a change of such a module is made now.
    fn may(&self, changes: Changes) -> bool {
        match self.how {
            How::Plan => false,
            How::Unattended | How::ByHand => {
                changes == Changes::Auto && self.store.state.is_adopted
            }
            How::Only(_) => true,
        }
    }

    /// Whether this replaces a file that was there before aqt-rig, which only a person allows.
    fn takes_over(&self, work: &Work<'_>, action: Option<&Action>) -> bool {
        let Work::Bring(resource) = work else { return false };
        let Some(Action::Write(Some(found))) = action else { return false };
        !matches!(self.how, How::Only(_))
            && resource.id().is_some_and(|id| self.owned(&id, found).is_none())
    }

    /// The record of a file, unless its first write never landed and what is there came from elsewhere.
    fn owned(&self, id: &str, found: &Found) -> Option<&Made> {
        let made = &self.store.record(id)?.made;
        let is_first =
            matches!(made, Made::File { settled: false, before: None, earlier: None, .. });
        (!is_first || made.wrote(&found.body)).then_some(made)
    }

    /// Works through a module until something fails or waits, since what follows may need it.
    fn module<'w>(
        &mut self,
        module: &Module,
        changes: Changes,
        work: impl Iterator<Item = Work<'w>>,
        done: &mut Done,
    ) -> Result<(), RunError> {
        let name = &module.name;
        // What is no longer declared stays while what replaces it may still wait.
        let is_held = done.waiting.iter().any(|other| other.module == *name);
        let mut waiting = Vec::new();
        for each in work {
            if (self.is_stopped)() {
                return Err(RunError::Interrupted);
            }
            let result = self.one(name, changes, !is_held && waiting.is_empty(), &each);
            match result {
                Ok(Outcome::Same) => {}
                Ok(Outcome::Changed) => done.changed += 1,
                Ok(Outcome::Waits(change)) => waiting.push(change),
                Err(Stop::Run(error)) => return Err(error),
                Err(Stop::Failed(why)) => {
                    let why = format!("{}: {why}", each.name());
                    (self.say)(Event::Failed { module: name, why: &why });
                    done.failed.push(Failed { module: name.clone(), why });
                    break;
                }
            }
        }
        if !waiting.is_empty() {
            // What is no longer declared comes after the rest of its module.
            match done.waiting.iter_mut().find(|other| other.module == *name) {
                Some(other) => other.changes.extend(waiting),
                None => done.waiting.push(Waiting { module: name.clone(), changes: waiting }),
            }
        }
        Ok(())
    }

    /// `is_next` is false when something before it in the module waits.
    fn one(
        &mut self,
        module: &str,
        changes: Changes,
        is_next: bool,
        work: &Work<'_>,
    ) -> Result<Outcome, Stop> {
        let (what, detail, action) = match work {
            Work::Bring(resource) => match self.compare(resource)? {
                Some(Change { what, detail, action }) => (what, detail, Some(action)),
                None => {
                    self.note(module, changes, resource)?;
                    return Ok(Outcome::Same);
                }
            },
            Work::TakeBack(record) => (format!("take back {}", record.id), String::new(), None),
        };
        if !is_next || !self.may(changes) || self.takes_over(work, action.as_ref()) {
            (self.say)(Event::Waits { module, change: &what, detail: &detail });
            return Ok(Outcome::Waits(what));
        }
        (self.say)(Event::Changes { module, change: &what, detail: &detail });
        match (work, action) {
            (Work::Bring(resource), Some(action)) => {
                self.change(module, changes, resource, action)?;
            }
            (Work::TakeBack(record), _) => self.undo(module, record)?,
            (Work::Bring(_), None) => {}
        }
        Ok(Outcome::Changed)
    }

    fn compare(&self, resource: &Resource) -> Result<Option<Change>, Stop> {
        match resource {
            Resource::Packages(wanted) => self.compare_packages(wanted),
            Resource::File(file) => self.compare_file(file),
            Resource::Step(step) => Ok((!self.passes(step)?).then(|| Change {
                what: step.name.clone(),
                detail: step.run.trim().into(),
                action: Action::Step,
            })),
        }
    }

    fn compare_packages(
        &self,
        wanted: &BTreeMap<String, Option<String>>,
    ) -> Result<Option<Change>, Stop> {
        let missing = self.missing(wanted)?;
        Ok((!missing.is_empty()).then(|| Change {
            what: format!("install {}", missing.join(" ")),
            detail: String::new(),
            action: Action::Install(missing),
        }))
    }

    /// The packages that are not there as they should be, as apt-get takes them.
    fn missing(&self, wanted: &BTreeMap<String, Option<String>>) -> Result<Vec<String>, Stop> {
        let names: Vec<_> = wanted.keys().map(String::as_str).collect();
        let query = self.shell.ask(false, INSTALLED, &names)?;
        // It answers 1 when it does not know one of them.
        if !matches!(query.code, 0 | 1) {
            return Err(query.failed().into());
        }
        let text = String::from_utf8_lossy(&query.stdout).into_owned();
        let installed: BTreeMap<_, _> = text
            .lines()
            .filter_map(|line| line.strip_prefix("installed "))
            .filter_map(|line| line.split_once(' '))
            .collect();
        let differs = |(name, version): (&String, &Option<String>)| {
            let found = installed.get(name.as_str());
            match version {
                None if found.is_some() => None,
                None => Some(name.clone()),
                Some(version) if found == Some(&version.as_str()) => None,
                Some(version) => Some(format!("{name}={version}")),
            }
        };
        Ok(wanted.iter().filter_map(differs).collect())
    }

    fn compare_file(&self, file: &File) -> Result<Option<Change>, Stop> {
        let found = self.read(&file.path)?;
        let is_same = found
            .as_ref()
            .is_some_and(|found| found.body == file.body.as_bytes() && found.mode == file.mode);
        if let (true, Some(found)) = (is_same, found.as_ref().map(Found::copy)) {
            let record = self.store.record(&file.id()).map(|record| &record.made);
            let is_settled = match record {
                Some(Made::File { hash: of, settled, .. }) => {
                    *settled && *of == hash(file.body.as_bytes())
                }
                Some(Made::Step { .. }) | None => false,
            };
            let Some(then) = file.then.as_ref().filter(|_| !is_settled) else { return Ok(None) };
            return Ok(Some(Change {
                what: format!("put {} into effect", file.path),
                detail: then.clone(),
                action: Action::Settle(found),
            }));
        }
        let what = if found.is_some() { "change" } else { "write" };
        Ok(Some(Change {
            what: format!("{what} {}", file.path),
            detail: difference(found.as_ref(), file),
            action: Action::Write(found),
        }))
    }

    fn read(&self, path: &str) -> Result<Option<Found>, Stop> {
        let (as_user, path) = placed(path);
        let read = match self.shell.ask(as_user, READ, &[path]) {
            // Nothing is in the home folder of an account that is not there.
            Err(ShellError::NoUser(_)) => return Ok(None),
            read => read?,
        };
        match read.code {
            0 => {}
            MISSING => return Ok(None),
            _ => return Err(read.failed().into()),
        }
        let end = read.stdout.iter().position(|byte| *byte == b'\n').unwrap_or_default();
        let mode = String::from_utf8_lossy(&read.stdout[..end]).into_owned();
        Ok(Some(Found { mode, body: read.stdout[end + 1..].to_vec() }))
    }

    fn passes(&self, step: &Step) -> Result<bool, Stop> {
        match self.shell.ask(step.user, &step.check, &[]) {
            Err(ShellError::NoUser(_)) => Ok(false),
            ran => Ok(ran?.code == 0),
        }
    }

    /// Keeps the record of something that is as it should be in step with its declaration.
    fn note(&mut self, module: &str, changes: Changes, resource: &Resource) -> Result<(), Stop> {
        if matches!(self.how, How::Plan) {
            return Ok(());
        }
        let Some(id) = resource.id() else { return Ok(()) };
        let old = self.store.record(&id).map(|record| record.made.clone());
        let made = match (resource, old) {
            (Resource::File(file), Some(Made::File { before, .. })) => file.settled(before),
            // It was there before, as it has to be.
            (Resource::File(file), _) => {
                self.store.keep_before(&id, file.body.as_bytes())?;
                file.settled(Some(file.mode.clone()))
            }
            (Resource::Step(step), Some(Made::Step { .. })) => match step.record() {
                Some(made) => made,
                None => return Ok(self.store.forget(&id)?),
            },
            // Something else did it, so taking it back is not for aqt-rig.
            (Resource::Step(_), _) | (Resource::Packages(_), _) => return Ok(()),
        };
        Ok(self.store.keep(Record { id, module: module.into(), changes, made })?)
    }

    fn change(
        &mut self,
        module: &str,
        changes: Changes,
        resource: &Resource,
        action: Action,
    ) -> Result<(), Stop> {
        let record = |id, made| Record { id, module: module.into(), changes, made };
        match (resource, action) {
            (Resource::Packages(wanted), Action::Install(missing)) => {
                self.store.state.is_installing = true;
                self.store.save()?;
                let missing: Vec<_> = missing.iter().map(String::as_str).collect();
                self.shell.work(false, INSTALL, &missing, Vec::new())?;
                self.store.state.is_installing = false;
                self.store.save()?;
                let missing = self.missing(wanted)?;
                if !missing.is_empty() {
                    let missing = missing.join(" ");
                    return Err(Stop::Failed(format!("apt installed no package named {missing}")));
                }
            }
            (Resource::File(file), action @ (Action::Write(_) | Action::Settle(_))) => {
                let id = file.id();
                let (found, is_written) = match action {
                    Action::Settle(found) => (Some(found), true),
                    Action::Write(found) => (found, false),
                    Action::Install(_) | Action::Step => (None, false),
                };
                let old = match &found {
                    Some(found) => self.owned(&id, found),
                    None => self.store.record(&id).map(|old| &old.made),
                };
                let (before, earlier) = match (old, &found) {
                    (Some(old @ Made::File { before, .. }), found) => {
                        let own = found.as_ref().filter(|found| old.wrote(&found.body));
                        (before.clone(), own.map(|found| hash(&found.body)))
                    }
                    (_, Some(found)) => {
                        self.store.keep_before(&id, &found.body)?;
                        (Some(found.mode.clone()), None)
                    }
                    (_, None) => (None, None),
                };
                self.store.keep(record(id.clone(), file.due(before.clone(), earlier)))?;
                if !is_written {
                    let check = file.check.as_deref();
                    self.write(&file.path, &file.mode, check, file.body.as_bytes())?;
                }
                self.settle(&file.path, file.then.as_deref())?;
                self.store.keep(record(id, file.settled(before)))?;
            }
            (Resource::Step(step), Action::Step) => {
                // First, so that what a step cut off in the middle did is taken back too.
                if let Some(made) = step.record() {
                    self.store.keep(record(step.id(), made))?;
                }
                self.shell.work(step.user, &step.run, &[], Vec::new())?;
                if !self.passes(step)? {
                    return Err(Stop::Failed("it ran, and its check still fails".into()));
                }
            }
            (Resource::Packages(_) | Resource::File(_) | Resource::Step(_), _) => {}
        }
        Ok(())
    }

    fn write(&self, path: &str, mode: &str, check: Option<&str>, body: &[u8]) -> Result<(), Stop> {
        let (as_user, path) = placed(path);
        let args = [path, mode, check.unwrap_or_default()];
        Ok(self.shell.work(as_user, WRITE, &args, body.to_vec())?)
    }

    fn settle(&self, path: &str, then: Option<&str>) -> Result<(), Stop> {
        let Some(then) = then else { return Ok(()) };
        Ok(self.shell.work(placed(path).0, then, &[], Vec::new())?)
    }

    /// Takes back what is no longer declared, the last first.
    fn take_back(&mut self, host: &Host, done: &mut Done) -> Result<(), RunError> {
        let declared: BTreeMap<_, _> =
            host.modules.iter().map(|module| (&module.name, module.changes)).collect();
        let resources = host.modules.iter().flat_map(|module| &module.resources);
        let ids: BTreeSet<_> = resources.filter_map(Resource::id).collect();
        let left: Vec<_> = self
            .store
            .state
            .records
            .iter()
            .rev()
            .filter(|old| !ids.contains(&old.id))
            .cloned()
            .collect();
        let mut modules: Vec<(String, Changes, Vec<Record>)> = Vec::new();
        for record in left.into_iter().filter(|record| self.is_asked(&record.module)) {
            let changes = declared.get(&record.module).copied().unwrap_or(record.changes);
            match modules.iter_mut().find(|(name, ..)| *name == record.module) {
                Some((.., records)) => records.push(record),
                None => modules.push((record.module.clone(), changes, vec![record])),
            }
        }
        for (name, changes, records) in modules {
            if self.is_over(changes, done) {
                continue;
            }
            let module = Module { name, changes, resources: Vec::new() };
            self.module(&module, changes, records.iter().map(Work::TakeBack), done)?;
        }
        Ok(())
    }

    fn undo(&mut self, module: &str, record: &Record) -> Result<(), Stop> {
        match &record.made {
            Made::Step { user, undo, .. } => {
                self.shell.work(*user, undo, &[], Vec::new())?;
            }
            made @ Made::File { path, before, then, .. } => {
                let found = self.read(path)?;
                let is_own = found.as_ref().is_none_or(|found| made.wrote(&found.body));
                // A run that was cut off here has put it back already.
                let given_back = match before {
                    Some(_) => Some(self.store.read_before(&record.id)?),
                    None => None,
                };
                let is_back = match (&found, &given_back) {
                    (Some(found), Some(before)) => found.body == *before,
                    (None, None) => true,
                    (Some(_), None) | (None, Some(_)) => false,
                };
                if is_own || is_back {
                    match (before, &given_back) {
                        (Some(mode), Some(body)) => self.write(path, mode, None, body)?,
                        _ => {
                            let (as_user, path) = placed(path);
                            self.shell.work(as_user, REMOVE, &[path], Vec::new())?;
                        }
                    }
                    self.settle(path, then.as_deref())?;
                } else {
                    let note = format!("{path} stays, since someone changed it");
                    (self.say)(Event::Notes { module, note: &note });
                }
            }
        }
        Ok(self.store.forget(&record.id)?)
    }
}

enum Work<'a> {
    Bring(&'a Resource),
    TakeBack(&'a Record),
}

impl Work<'_> {
    fn name(&self) -> String {
        match self {
            Self::Bring(Resource::Packages(_)) => "packages".into(),
            Self::Bring(Resource::File(file)) => file.path.clone(),
            Self::Bring(Resource::Step(step)) => step.name.clone(),
            Self::TakeBack(record) => record.id.clone(),
        }
    }
}

enum Outcome {
    Same,
    Changed,
    Waits(String),
}

impl Found {
    fn copy(&self) -> Self {
        Self { mode: self.mode.clone(), body: self.body.clone() }
    }
}

impl File {
    /// The record while it is being written.
    fn due(&self, before: Option<String>, earlier: Option<String>) -> Made {
        Made::File {
            path: self.path.clone(),
            hash: hash(self.body.as_bytes()),
            earlier,
            before,
            then: self.then.clone(),
            settled: false,
        }
    }

    /// The record once its `then` ran.
    fn settled(&self, before: Option<String>) -> Made {
        Made::File {
            path: self.path.clone(),
            hash: hash(self.body.as_bytes()),
            earlier: None,
            before,
            then: self.then.clone(),
            settled: true,
        }
    }
}

impl Made {
    /// Whether aqt-rig wrote this content.
    fn wrote(&self, body: &[u8]) -> bool {
        match self {
            Self::File { hash: last, earlier, .. } => {
                let found = hash(body);
                found == *last || Some(&found) == earlier.as_ref()
            }
            Self::Step { .. } => false,
        }
    }
}

impl Step {
    fn record(&self) -> Option<Made> {
        let undo = self.undo.clone()?;
        Some(Made::Step { name: self.name.clone(), user: self.user, undo })
    }
}

/// Whether a path is the user's, and the path as the scripts below take it, where ~/ is $HOME.
fn placed(path: &str) -> (bool, &str) {
    (path.starts_with("~/"), path)
}

fn difference(found: Option<&Found>, file: &File) -> String {
    let old = found.map(|found| String::from_utf8_lossy(&found.body)).unwrap_or_default();
    let mut text = String::new();
    if let Some(found) = found.filter(|found| found.mode != file.mode) {
        text = format!("mode {} -> {}\n", found.mode, file.mode);
    }
    text + &TextDiff::from_lines(&*old, &*file.body).unified_diff().context_radius(1).to_string()
}

/// Exit code of `READ` when nothing is there.
const MISSING: i32 = 3;

const READ: &str = r#"
p=$1; case $p in "~/"*) p=$HOME/${p#"~/"} ;; esac
if [ -L "$p" ] || { [ -e "$p" ] && [ ! -f "$p" ]; }; then echo "$p is no plain file" >&2; exit 4; fi
if [ "$(id -u)" = 0 ] && [ "$p" = "$1" ]; then
  # Someone who can write to a folder on the way could swap the file under root. An access list shows
  # in the bits of the group.
  d=$(readlink -m -- "$(dirname -- "$p")")
  while :; do
    if [ -e "$d" ] && [ -n "$(find "$d" -maxdepth 0 \( ! -user root -o -perm /22 ! -perm -1000 \))" ]; then
      echo "others than root can write to $d, so root writes nothing there; a path from ~/ is written as the user" >&2
      exit 4
    fi
    [ "$d" != / ] || break
    d=$(dirname -- "$d")
  done
fi
[ -e "$p" ] || exit 3
if [ "$(stat -c %u -- "$p")" != "$(id -u)" ]; then echo "$p belongs to $(stat -c %U -- "$p")" >&2; exit 4; fi
stat -c %a -- "$p"
cat -- "$p"
"#;

/// Renames a finished file into place. The next run clears away what an interrupted one left.
const WRITE: &str = r#"
umask 022
p=$1; case $p in "~/"*) p=$HOME/${p#"~/"} ;; esac
d=$(dirname -- "$p")
mkdir -p -- "$d"
rm -f -- "$d"/.aqt-rig-host-*
t=$(mktemp -- "$d/.aqt-rig-host-XXXXXX")
trap 'rm -f -- "$t"' EXIT
cat >"$t"
chmod -- "$2" "$t"
if [ -n "$3" ]; then
  q=$(printf %q "$t")
  bash -euc "${3//%s/"$q"}"
fi
sync -- "$t"
mv -fT -- "$t" "$p"
sync -- "$d"
"#;

const REMOVE: &str = r#"
p=$1; case $p in "~/"*) p=$HOME/${p#"~/"} ;; esac
rm -f -- "$p"
"#;

const INSTALLED: &str =
    r#"dpkg-query -W -f '${db:Status-Status} ${Package} ${Version}\n' -- "$@" 2>/dev/null"#;

const CONFIGURE: &str = "dpkg --configure -a";

/// Other programs, such as unattended-upgrades, hold the locks for a while.
const INSTALL: &str = r#"
for _ in $(seq 24); do
  if apt-get -q update; then break; fi
  sleep 5
done
apt-get -q -y -o DPkg::Lock::Timeout=300 -o Dpkg::Options::=--force-confold \
  --no-install-recommends --no-remove install -- "$@"
"#;
