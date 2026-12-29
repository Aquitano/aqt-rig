//! The part of sync that is not about Git: which release may go on, what the config says, the apply,
//! and what a person reads of each step.

use std::path::PathBuf;

use rig_apply::{
    Extent, Report, SafeCopy, Stopped as ApplyStopped, TakeBack, TakenBack, is_held_by_pin,
};
use rig_config::{
    Config, ConfigError, Literal, Machine as Remembered, Pin, PinCheck, Preference, Release, Rig,
    preference_file,
};
use rig_files::{AppChanged, SettingsError};
use rig_native::doc::Value;
use rig_state::{Remembered as Saved, State as Kept, WantedRelease, load, update};
use rig_status::held_text;
use rig_sync::{
    Checkout, Code, Git, Host, Outgoing, PlansSync, RepoPath, Revision, RevisionView, Scope,
    Setting, SettingState, SharedChange, State, Step, Stopped, SyncSource, Update, Waiting, Why,
    list, one_line,
};
use rig_tools::{Interrupt, Place};

use crate::applying::{Applying, By};
use crate::screen::Screen;
use crate::session::Session;

/// One sync, as the rules in `rig_sync` ask it.
pub struct Syncing<'s, 'm> {
    pub session: &'s mut Session<'m>,
    pub place: Place,
    pub remembered: Remembered,
    pub rig: Rig,
    pub git: Git,
    pub dry_run: bool,
    /// What `rig.ts` gave at the start, for a run that does not move the checkout.
    config: Option<Config>,
    /// The files that apps saved in place of a link, until a commit has them or the run is over.
    taken: Vec<(String, RepoPath, SafeCopy)>,
    /// A dry run planned a revision of its own.
    has_planned: bool,
    /// The release this checkout has to run, while this one is held back for it.
    pub wanted: Option<WantedRelease>,
    /// The newer release to install before sync can go on. A pin that only the working tree has gives
    /// none.
    pub newer: Option<Release>,
    pub applied: Option<Report>,
    /// The run that only put settings back, in place of an apply.
    pub settings: Option<Report>,
    /// The run that put the shared values into the records.
    pub after_share: Option<Report>,
}

impl<'s, 'm> Syncing<'s, 'm> {
    pub fn new(
        session: &'s mut Session<'m>,
        place: Place,
        remembered: Remembered,
        rig: Rig,
        git: Git,
        dry_run: bool,
    ) -> Self {
        Self {
            session,
            place,
            remembered,
            rig,
            git,
            dry_run,
            config: None,
            taken: Vec::new(),
            has_planned: false,
            wanted: None,
            newer: None,
            applied: None,
            settings: None,
            after_share: None,
        }
    }

    fn repo(&self) -> &PathBuf {
        &self.place.repo.path
    }

    fn hold(&mut self, check: &PinCheck) -> Result<(), Stopped> {
        let screen = &mut self.session.screen;
        let is_held =
            is_held_by_pin(&mut |level, label, text| screen.line(level, label, text), check);
        self.wanted = check.want.as_ref().filter(|_| is_held).map(|want| WantedRelease {
            release: want.to_string(),
            repo: Some(self.repo().clone()),
        });
        match check.why_held() {
            Some(why) if is_held => Err(Stopped::new(State::Blocked, Code::RigVersion, why)),
            Some(_) | None => Ok(()),
        }
    }

    /// Why sync cannot read the config. When the pin of the working tree holds this release back, that
    /// is why, since the config may need the other release.
    pub fn unreadable(&mut self, error: &ConfigError) -> Stopped {
        let check = PinCheck::new(self.rig.pin.clone(), self.session.release());
        if check.holds() {
            self.newer = check.newer().filter(|_| self.head_pins_the_same()).cloned();
        }
        match self.hold(&check) {
            Err(held) => held,
            Ok(()) => refused(error),
        }
    }

    fn head_pins_the_same(&self) -> bool {
        let planned = self.git.plan().and_then(|git| git.checkout());
        let Ok(Checkout::Ready { head: Some(head), .. }) = planned else {
            return false;
        };
        let pinned = self.git.read(&head, &rig_config::RIG_FILE.into()).ok().flatten();
        pinned.is_some_and(|data| Rig::parse(&data).0.pin == self.rig.pin)
    }

    /// Lets go of the copies whose content the last commit has. An update from the remote may replace
    /// the repo's file, so the others stay.
    fn settle_committed(&mut self) {
        if self.taken.is_empty() {
            return;
        }
        let head = self.git.head().ok().flatten();
        for (target, source, copy) in std::mem::take(&mut self.taken) {
            let stores = |head| self.git.stores(head, &source, copy.content()).unwrap_or(false);
            if !head.as_ref().is_some_and(stores) {
                self.taken.push((target, source, copy));
            } else if let Err(error) = copy.remove() {
                self.session.screen.warn("link", format!("{target}: {error}"));
            }
        }
    }

    /// Lets go of the other copies once the run is over, and names those that hold the only version.
    pub fn settle_rest(&mut self) {
        for (target, source, copy) in std::mem::take(&mut self.taken) {
            let screen = &mut self.session.screen;
            match copy.settle() {
                Ok(None) => {}
                Ok(Some(copy)) => {
                    tell_taken(screen, &target, &source, &TakenBack::Copied(copy), false);
                }
                Err(error) => screen.warn("link", format!("{target}: {error}")),
            }
        }
    }

    /// Applies when something changed or the last apply left something open, and otherwise only puts
    /// settings back.
    fn bring_in_step(&mut self, at: Option<&Revision>) -> Result<Vec<SharedChange>, Stopped> {
        let state = load(&self.session.state()).map_err(|error| failed(&error))?;
        let last = state.apply.as_ref().and_then(Saved::read);
        let why = match last {
            None => Some("it never ran here"),
            Some(last) if last.head.as_ref() != at || self.has_planned => {
                Some("the checkout moved")
            }
            Some(last) if last.error.is_some() || !last.failed.is_empty() => {
                Some("it failed last time")
            }
            Some(last) if !last.held_back.is_empty() => Some("it held back last time"),
            Some(last) if !last.waiting.is_empty() => Some("files waited for values last time"),
            Some(_) => None,
        };
        let why = match why {
            Some(why) => why,
            None => match self.put_settings_back()? {
                Some(changes) => return Ok(changes),
                None => "a JSON or TOML file's target held another kind",
            },
        };
        if self.dry_run {
            self.session.screen.info("apply", format!("would run, {why}"));
            return Ok(Vec::new());
        }
        self.session.screen.info("apply", format!("runs, {why}"));
        // The checkout may have moved since rig.ts ran.
        self.config = None;
        let report = self.run(Extent::Everything);
        let changes = self.shared_changes(&report.app_changed);
        let stopped = report.stopped.as_ref().map(stopped_apply);
        self.applied = Some(report);
        stopped.map_or(Ok(changes), Err)
    }

    /// `None` says that only a whole apply can settle what is there.
    fn put_settings_back(&mut self) -> Result<Option<Vec<SharedChange>>, Stopped> {
        if let Some(config) = &self.config {
            let problems = config.problems();
            if !problems.is_empty() {
                return Err(refused(&problems.into()));
            }
            config.profiles().map(drop).map_err(|error| refused(&error))?;
        }
        let checks = if self.dry_run { "would check" } else { "checks" };
        self.session.screen.info("settings", format!("{checks} the JSON and TOML settings"));
        let report = self.run(Extent::Settings);
        if let Some(ApplyStopped::Settings(SettingsError::KindChanged(_))) = &report.stopped {
            return Ok(None);
        }
        let changes = self.shared_changes(&report.app_changed);
        let stopped = report.stopped.as_ref().map(stopped_apply);
        self.settings = Some(report);
        stopped.map_or(Ok(Some(changes)), Err)
    }

    fn run(&mut self, extent: Extent) -> Report {
        self.session.apply(Applying {
            place: &self.place,
            remembered: &self.remembered,
            profile: None,
            source: &self.git,
            config: self.config.take(),
            by: By::Sync,
            extent,
            dry_run: self.dry_run,
        })
    }

    fn shared_changes(&mut self, changes: &[AppChanged]) -> Vec<SharedChange> {
        changes.iter().map(|changed| self.shared_change(changed)).collect()
    }

    fn shared_change(&mut self, changed: &AppChanged) -> SharedChange {
        let AppChanged { target, key: path, value, allowed, conflict } = changed;
        let (file, key) = (target.clone(), path.to_string());
        if *conflict {
            return SharedChange::Conflict { file, key };
        }
        let screen = &mut self.session.screen;
        let value = match value {
            Value::String(text) if *allowed => Literal::Text(text.clone()),
            Value::Bool(yes) if *allowed => Literal::Bool(*yes),
            Value::Object(_)
            | Value::Array(_)
            | Value::String(_)
            | Value::Bytes(_)
            | Value::Integer(_)
            | Value::Float(_)
            | Value::Bool(_)
            | Value::Null
            | Value::Datetime(_) => {
                screen.warn("shared", format!("{key} in {file}: not shared, the app's value is not one sync() allows there"));
                return SharedChange::NotAllowed { file, key };
            }
        };
        let preference = Preference { target: target.clone(), key: path.clone(), value };
        match preference.encode() {
            Ok(content) => {
                let path = RepoPath::new(preference_file(target, path));
                SharedChange::Share { file, key, path, content }
            }
            Err(error) => {
                screen.warn("shared", format!("{key} in {file}: not shared, its file {error}"));
                SharedChange::NotAllowed { file, key }
            }
        }
    }
}

impl Host for Syncing<'_, '_> {
    fn scope(&mut self) -> Result<Scope, Stopped> {
        let config = self.session.read_config(&self.place.repo.path).map_err(|_| interrupted())?;
        let shared = match config.shared() {
            Ok(shared) => shared,
            Err(error) => return Err(self.unreadable(&error)),
        };
        self.config = Some(config);
        Scope::read(self.repo(), shared.skill_folders, shared.marks).map_err(|error| failed(&error))
    }

    fn take_back(&mut self, scope: &Scope) -> Result<(), Stopped> {
        let folder = self.session.state();
        if !self.dry_run {
            update(&folder, Kept::note_linked).map_err(|error| failed(&error))?;
        }
        let state = load(&folder).map_err(|error| failed(&error))?;
        // The records say what this machine links only while the last apply was of this commit.
        let head = self.git.head().map_err(|error| failed(&error))?;
        let last = state.apply.as_ref().and_then(Saved::read);
        let is_current = last.is_some_and(|last| {
            last.head == head && last.error.is_none() && last.held_back.is_empty()
        });
        if !is_current || state.replaced_links(&self.place.repo.path).is_empty() {
            return Ok(());
        }
        let os = self.session.os();
        let plan = self.config.as_ref().and_then(|config| {
            let choice = config.choose_profile(&self.remembered, os).ok()??;
            config.plan(&choice.profile, os).ok()
        });
        // The apply says why there is no plan.
        let Some(plan) = plan else { return Ok(()) };
        let changes = self.git.local_changes().map_err(|error| failed(&error))?;
        let take = TakeBack {
            place: &self.place,
            plan: &plan,
            scope,
            is_draft: &|path| changes.iter().any(|change| change.path == *path),
            is_hidden: &|path, content| match &head {
                Some(head) => {
                    self.git.hides(head, path, content).map_err(|error| error.to_string())
                }
                None => Ok(false),
            },
            now: self.session.now().time(),
            is_preview: self.dry_run,
        };
        for (target, source, became) in take.run(&state) {
            tell_taken(&mut self.session.screen, &target, &source, &became, self.dry_run);
            if let TakenBack::Taken(Some(copy)) | TakenBack::LinkedAgain(Some(copy)) = became {
                self.taken.push((target, source, copy));
            }
        }
        Ok(())
    }

    fn accepts(&mut self, rig_yaml: Option<&[u8]>) -> Result<(), Stopped> {
        // Apply reports the other problems, since the pinned release may know keys this one does not.
        let pin: Option<Pin> = rig_yaml.and_then(|data| Rig::parse(data).0.pin);
        let check = PinCheck::new(pin, self.session.release());
        self.newer = check.newer().cloned();
        if self.newer.is_some() && self.git.head().is_ok_and(|head| head.is_none()) {
            self.newer = None;
        }
        self.hold(&check)
    }

    fn activate(&mut self, revision: Option<&Revision>) -> Result<Vec<SharedChange>, Stopped> {
        if self.applied.is_none() && self.settings.is_none() {
            return self.bring_in_step(revision);
        }
        // The shared value is out, so the records have to hold it even when someone interrupts now.
        self.place.interrupt = Interrupt::default();
        let report = self.run(Extent::Settings);
        let stopped = report.stopped.as_ref().map(stopped_apply);
        self.after_share = Some(report);
        stopped.map_or(Ok(Vec::new()), Err)
    }

    fn preview(&mut self, at: Option<RevisionView<'_>>) -> Result<Vec<SharedChange>, Stopped> {
        self.bring_in_step(at.map(|at| at.revision()))
    }

    fn passed(&mut self, step: Step<'_>) {
        if let Step::Arrived = step {
            if !self.dry_run {
                let repo = self.repo().clone();
                self.session.ensure_hook(&repo);
            }
            return;
        }
        if let Step::PastCommits = step {
            return self.settle_committed();
        }
        self.has_planned |= self.dry_run && matches!(step, Step::Recorded(_));
        tell(&mut self.session.screen, step, self.dry_run);
    }
}

fn failed(error: &dyn std::error::Error) -> Stopped {
    Stopped::new(State::Error, Code::Unexpected, one_line(&error.to_string()))
}

fn interrupted() -> Stopped {
    Stopped::new(State::Error, Code::Unfinished, "interrupted")
}

fn refused(error: &ConfigError) -> Stopped {
    let code = match error {
        ConfigError::Problems(_) => Code::ConfigInvalid,
        ConfigError::UnknownProfile(_) => Code::ProfileUnknown,
        ConfigError::NoRigFile(_)
        | ConfigError::NoProfileForSkills
        | ConfigError::UnknownProfileForSkills(_) => Code::Unexpected,
    };
    Stopped::new(State::Error, code, one_line(&error.to_string()))
}

fn stopped_apply(stopped: &ApplyStopped) -> Stopped {
    match stopped {
        ApplyStopped::Interrupted => interrupted(),
        ApplyStopped::Config(error) => refused(error),
        ApplyStopped::Busy
        | ApplyStopped::State(_)
        | ApplyStopped::Source(_)
        | ApplyStopped::UnknownFile(_)
        | ApplyStopped::Settings(_)
        | ApplyStopped::Values(_)
        | ApplyStopped::Ask(_)
        | ApplyStopped::Link(_)
        | ApplyStopped::Worker(_)
        | ApplyStopped::WorkerPolicy(_)
        | ApplyStopped::Save { .. } => failed(stopped),
    }
}

fn commits(n: usize) -> String {
    if n == 1 { "1 commit".into() } else { format!("{n} commits") }
}

fn tell_taken(
    screen: &mut Screen,
    target: &str,
    source: &RepoPath,
    became: &TakenBack,
    dry_run: bool,
) {
    let was = format!("{target}: an app replaced the link with a file of its own");
    match became {
        TakenBack::Taken(_) if dry_run => screen.ok("link", format!("{was}; would be copied to {source}, linked again and committed, which the rest of this preview leaves out")),
        TakenBack::Taken(_) => {
            screen.ok("link", format!("{was}; copied to {source} and linked again"));
        }
        TakenBack::LinkedAgain(_) => {
            let linked = if dry_run { "would be linked again" } else { "linked again" };
            screen.ok("link", format!("{was} that holds what {source} does; {linked}"));
        }
        TakenBack::Waits => {
            let why = "it or the repo's file changed a moment ago, so a later sync takes it";
            screen.info("link", format!("{was}; {why}"));
        }
        TakenBack::Diverged => screen.warn("link", format!("{was}, and {source} may have changed since; both are kept. To keep the app's, copy it over {source}, and the next sync links it again")),
        TakenBack::Hidden => screen.warn("link", format!("{was}, and a filter of git hides what it changed in {source}, so no commit can share it; both are kept")),
        TakenBack::NoFile => screen.warn("link", format!("{target}: something that is no single file replaced the link, and both are kept; merge it into {source}, move it away, and run aqt-rig apply")),
        TakenBack::Copied(copy) => {
            let copy = copy.display();
            screen.warn("link", format!("{was}, and {source} changed before a commit had that; the app's version is in {copy}"));
        }
        TakenBack::Failed(why) => screen.warn("link", format!("{was}, which stays: {why}")),
    }
}

fn tell(screen: &mut Screen, step: Step<'_>, dry_run: bool) {
    match step {
        Step::Waits(waiting, scope) => screen.info("waiting", counted(waiting, scope)),
        Step::LeftToOwner(names) => {
            let names = list(names);
            let text = format!("{names}: not committed before the first commit, which is yours");
            screen.info("commit", text);
        }
        Step::Recorded(name) => {
            let done = if dry_run { "would be committed" } else { "committed" };
            screen.ok("commit", format!("{name}: {done}"));
        }
        Step::StaysLocal => screen.info("remote", "none, the repo is local only; sync commits and applies, and fetches and pushes nothing"),
        Step::Received(remote) => screen.ok("fetch", format!("fetched {remote:#}")),
        Step::Updated(how, incoming) => {
            let how = match how {
                Update::FastForward => "fast-forward",
                Update::Merge => "merge",
            };
            let did = if dry_run { "would" } else { "did a" };
            screen.ok("update", format!("{did} {how}, {} incoming", commits(incoming)));
        }
        Step::Arrived | Step::PastCommits => {}
        Step::Held(n, files) => screen.warn("held", format!("{} not pushed: they change files outside own skills ({}); push them yourself", commits(n), list(files))),
        Step::Published(outgoing) => {
            let did = if dry_run { "would push" } else { "pushed" };
            screen.ok("push", format!("{did} {}", told(outgoing)));
        }
        Step::Kept(outgoing) => {
            screen.info("push", format!("{} not pushed (--no-push)", told(outgoing)));
        }
        Step::PublishFailed(why) => {
            screen.fail("push", format!("failed, retried next run: {why}"));
        }
        Step::Decided(settings, held) => {
            let kept: Vec<_> = settings
                .iter()
                .filter(|setting| setting.state == SettingState::Conflict)
                .map(|Setting { file, key, .. }| format!("{key} in {file}"))
                .collect();
            if !kept.is_empty() {
                let text = format!("{}: kept here, the repo's value changed too", list(&kept));
                screen.warn("shared", text);
            }
            if let Some(why) = held.filter(|_| settings.len() > kept.len()) {
                screen.info("shared", format!("nothing shared: {}", held_text(why)));
            }
        }
        Step::Shared(names) => {
            let did = if dry_run { "would share" } else { "shared" };
            screen.ok("shared", format!("{did} {}", list(names)));
        }
        Step::NotShared(why, message) => {
            use rig_sync::Held;
            let message = message.unwrap_or_default();
            match why {
                Held::PushFailed => {
                    screen.fail("shared", format!("push failed, retried next run: {message}"));
                }
                Held::SignFailed => screen.warn("shared", format!("not shared, {}; retried next run: {message}", held_text(why))),
                Held::ConfigUnpushed
                | Held::NoPush
                | Held::NotAllowed
                | Held::NoCommit
                | Held::SignByHand => {
                    screen.info("shared", format!("not shared, {}", held_text(why)));
                }
            }
        }
    }
}

/// How many commits, and what they hold.
fn told(outgoing: &Outgoing) -> String {
    let what = match (outgoing.has_skills, outgoing.has_marks) {
        (true, true) => "own skills and files marked sync: true",
        (false, true) => "files marked sync: true",
        (_, false) => "own skills",
    };
    format!("{} of {what}", commits(outgoing.revisions))
}

/// Counts the waiting files by why they wait, the marked ones apart from those of skills.
fn counted(waiting: &[Waiting], scope: &Scope) -> String {
    let is_mark = |file: &Waiting| {
        scope.mark_of(&file.path).is_some() && scope.skill_of(&file.path).is_none()
    };
    let mut parts = Vec::new();
    for why in [Why::Quiet, Why::Staged, Why::NestedRepo, Why::CopiedSkill, Why::OutsideSkills] {
        for marked in [false, true] {
            let n =
                waiting.iter().filter(|file| file.why == why && is_mark(file) == marked).count();
            if n == 0 {
                continue;
            }
            let what = match (why, marked) {
                (Why::Quiet, true) => " marked sync: true and changed within the quiet period",
                (Why::Quiet, false) => " of own skills changed within the quiet period",
                (Why::Staged, true) => " marked sync: true with staged changes",
                (Why::Staged, false) => " of own skills with staged changes",
                (Why::NestedRepo, true) => {
                    " marked sync: true in a folder that holds a git repository of its own; remove its .git"
                }
                (Why::NestedRepo, false) => {
                    " of own skills that hold a git repository of their own; remove its .git"
                }
                (Why::CopiedSkill, _) => " in skills copied from other repos",
                (Why::OutsideSkills, _) => " outside skills",
            };
            parts.push(format!("{n} {}{what}", if n == 1 { "file" } else { "files" }));
        }
    }
    parts.join(", ")
}
