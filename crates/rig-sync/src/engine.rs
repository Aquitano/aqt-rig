use std::collections::BTreeMap;
use std::convert::Infallible;
use std::fmt::Display;
use std::fs;
use std::path::Path;
use std::sync::atomic::AtomicBool;
use std::time::SystemTime;

use rig_native::if_there;

use crate::path::RepoPath;
use crate::report::{
    Code, Committed, Held, Report, Setting, SettingState, State, Stopped, Update, Waiting, list,
    one_line,
};
use crate::scope::Scope;
use crate::source::{
    Advanced, Checkout, Combined, Distance, PlansSync, Published, Revision, ShareCommit, SyncSource,
};
use crate::steps::Steps;
use crate::survey::{pending, touched};
use crate::trust::{Admitted, Candidate, admit};

const RIG: &str = "rig.yaml";

/// Who could answer a question while sync runs.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Attendance {
    /// The timer started it.
    Scheduled,
    /// Someone started it without a terminal.
    Unattended,
    Terminal,
}

#[derive(Clone, Debug)]
pub struct Options<'a> {
    /// The checkout on disk.
    pub root: &'a Path,
    /// This machine's name in the messages of the revisions it makes.
    pub machine: &'a str,
    /// The keys that may change config, or `None` when everyone who can publish may.
    pub signers: Option<&'a Path>,
    pub now: SystemTime,
    pub publish: bool,
    pub attendance: Attendance,
    /// Set by the program when someone stops it. See [`run`].
    pub stop: &'a AtomicBool,
}

/// A value an app changed at a key that `sync()` wraps.
#[derive(Clone, Debug, PartialEq, Eq)]
pub enum SharedChange {
    /// The repo changed the value too, so the app's stays on this machine.
    Conflict {
        file: String,
        key: String,
    },
    /// `sync()` does not list this value.
    NotAllowed {
        file: String,
        key: String,
    },
    Share {
        file: String,
        key: String,
        path: RepoPath,
        content: Vec<u8>,
    },
}

/// The rest of aqt-rig, as sync needs it.
pub trait Host {
    /// Reads what the config says about skills and marks.
    fn scope(&mut self) -> Result<Scope, Stopped>;
    /// Brings changes that apps saved beside a marked file into the repo, before sync looks for what
    /// to commit. It comes after [`Host::scope`].
    fn take_back(&mut self, _: &Scope) -> Result<(), Stopped> {
        Ok(())
    }
    /// Whether this release may use the repo at a revision with this `rig.yaml`.
    fn accepts(&mut self, rig_yaml: Option<&[u8]>) -> Result<(), Stopped>;
    /// Makes the machine match the checkout, which is now at `revision`, and returns the shared
    /// values apps changed.
    fn activate(&mut self, revision: Option<&Revision>) -> Result<Vec<SharedChange>, Stopped>;
    /// The shared values [`Host::activate`] would find, for a dry run. It changes nothing.
    fn preview(&mut self, at: Option<RevisionView<'_>>) -> Result<Vec<SharedChange>, Stopped>;
    /// Learns of each step when it is done. A dry run tells the ones it plans.
    fn passed(&mut self, _: Step<'_>) {}
}

/// A revision that a dry run would bring the checkout to, and its files. Only the plan may have it, so
/// the checkout and its Git cannot be asked for it.
#[derive(Clone, Copy)]
pub struct RevisionView<'a> {
    revision: &'a Revision,
    source: &'a dyn Files,
}

impl<'a> RevisionView<'a> {
    fn new(source: &'a impl SyncSource, revision: &'a Revision) -> Self {
        Self { revision, source }
    }

    pub fn revision(&self) -> &'a Revision {
        self.revision
    }

    /// `None` when the revision has no such file. Nothing is read before this asks for it.
    pub fn read(&self, path: &RepoPath) -> Result<Option<Vec<u8>>, Stopped> {
        self.source.file(self.revision, path)
    }
}

/// All of a source that a view reaches, whatever its types are.
trait Files {
    fn file(&self, at: &Revision, path: &RepoPath) -> Result<Option<Vec<u8>>, Stopped>;
}

impl<S: SyncSource> Files for S {
    fn file(&self, at: &Revision, path: &RepoPath) -> Result<Option<Vec<u8>>, Stopped> {
        self.read(at, path).map_err(Stopped::unexpected)
    }
}

/// What a run got done, in the order it happens. What stopped it is in its [`Report`].
pub enum Step<'a> {
    /// The commits of this run are made, or one of them failed or was interrupted.
    PastCommits,
    /// These wait, by the skills and marks of the scope.
    Waits(&'a [Waiting], &'a Scope),
    /// These are ready, but the first revision of a repo is the owner's.
    LeftToOwner(&'a [String]),
    Recorded(&'a str),
    /// There is no remote.
    StaysLocal,
    Received(&'a dyn Display),
    Updated(Update, usize),
    /// The checkout has what the remote had. Publishing comes next.
    Arrived,
    /// So many revisions wait for the owner, since they change these files.
    Held(usize, &'a [RepoPath]),
    Published(&'a Outgoing),
    /// The options say to publish nothing.
    Kept(&'a Outgoing),
    PublishFailed(&'a str),
    /// What happens to each value an app changed. The last part is why none is shared.
    Decided(&'a [Setting], Option<Held>),
    /// These values are out and the checkout has them, or would be.
    Shared(&'a [String]),
    NotShared(Held, Option<&'a str>),
}

/// The revisions that only this machine has, which sync may publish.
pub struct Outgoing {
    pub revisions: usize,
    pub has_skills: bool,
    pub has_marks: bool,
}

/// Runs sync once. Whatever stops it is in the report.
///
/// The program must handle the first SIGINT and SIGTERM, or Ctrl-C on Windows, by setting
/// [`Options::stop`] and must not exit then. The run ends before its next step. A second signal may
/// end the program, since a fetch can take minutes.
pub fn run<S: SyncSource>(source: &S, host: &mut impl Host, options: &Options<'_>) -> Report {
    let steps = Steps::new(source, host, options.stop);
    let mut run = Run { steps, options, report: Report::default() };
    let ended = run.all();
    if let Err(stopped) = run.steps.end(ended) {
        run.report.state = stopped.state;
        run.report.reason = Some(stopped);
    }
    run.report
}

/// Works out what [`run`] would do. It asks the remote what is new and changes nothing else.
pub fn plan<S: PlansSync>(source: &S, host: &mut impl Host, options: &Options<'_>) -> Report {
    let planned = match source.plan() {
        Ok(planned) => planned,
        Err(error) => {
            let stopped = Stopped::unexpected(error);
            return Report { state: stopped.state, reason: Some(stopped), ..Report::default() };
        }
    };
    let mut report = run(&planned, &mut Previewed { host, source: &planned }, options);
    for commit in &mut report.committed {
        commit.hash = None;
    }
    report
}

/// A host whose machine stays as it is.
struct Previewed<'a, H, S> {
    host: &'a mut H,
    source: &'a S,
}

impl<H: Host, S: SyncSource> Host for Previewed<'_, H, S> {
    fn scope(&mut self) -> Result<Scope, Stopped> {
        self.host.scope()
    }

    fn take_back(&mut self, scope: &Scope) -> Result<(), Stopped> {
        self.host.take_back(scope)
    }

    fn accepts(&mut self, rig_yaml: Option<&[u8]>) -> Result<(), Stopped> {
        self.host.accepts(rig_yaml)
    }

    fn activate(&mut self, revision: Option<&Revision>) -> Result<Vec<SharedChange>, Stopped> {
        self.preview(revision.map(|revision| RevisionView::new(self.source, revision)))
    }

    fn preview(&mut self, at: Option<RevisionView<'_>>) -> Result<Vec<SharedChange>, Stopped> {
        self.host.preview(at)
    }

    fn passed(&mut self, step: Step<'_>) {
        self.host.passed(step);
    }
}

struct Run<'a, S, H> {
    steps: Steps<'a, S, H>,
    options: &'a Options<'a>,
    report: Report,
}

impl<S: SyncSource, H: Host> Run<'_, S, H> {
    fn all(&mut self) -> Result<(), Stopped> {
        let (head, remote) = match self.steps.source(S::checkout)? {
            Checkout::Ready { head, remote } => (head, remote),
            Checkout::NotReady { code, message } => {
                return Err(Stopped::new(State::Blocked, code, message));
            }
        };
        self.report.local_only = remote.is_none();
        let scope = self.steps.host(H::scope)?;
        self.steps.host(|host| host.take_back(&scope))?;
        let committed = self.commit(&scope, head);
        self.steps.tell(Step::PastCommits);
        let head = committed?;
        if remote.is_none() {
            self.steps.tell(Step::StaysLocal);
        }
        let at = match (&remote, head) {
            (Some(remote), Some(head)) => Some(self.exchange(&scope, remote, head)?),
            (Some(_), None) => {
                return Err(Stopped::unexpected("the branch has no commit of its own yet"));
            }
            (None, None) => {
                let rig = self.rig_on_disk()?;
                self.steps.host(|host| host.accepts(rig.as_deref()))?;
                None
            }
            (None, Some(head)) => {
                self.accepts(&head)?;
                Some(head)
            }
        };
        if remote.is_none() {
            self.steps.tell(Step::Arrived);
        }
        let changes = self.steps.host(|host| host.activate(at.as_ref()))?;
        self.share(remote.as_ref(), at, changes)
    }

    /// Before the first revision, only the working tree can name the release it needs.
    fn rig_on_disk(&self) -> Result<Option<Vec<u8>>, Stopped> {
        let path = self.options.root.join(RIG);
        if_there(fs::read(&path))
            .map_err(|error| Stopped::unexpected(format!("{}: {error}", path.display())))
    }

    /// Gives each own skill and each marked file that is ready a revision of its own.
    fn commit(
        &mut self,
        scope: &Scope,
        head: Option<Revision>,
    ) -> Result<Option<Revision>, Stopped> {
        let changes = self.steps.source(S::local_changes)?;
        if changes.is_empty() {
            return Ok(head);
        }
        let (root, now) = (self.options.root, self.options.now);
        let pending = self
            .steps
            .source(|source| pending(source, root, scope, head.as_ref(), &changes, now))?;
        self.report.waiting = pending.waiting;
        if !self.report.waiting.is_empty() {
            self.steps.tell(Step::Waits(&self.report.waiting, scope));
        }
        let skills = pending.skills.into_iter().map(|path| {
            let name = String::from_utf8_lossy(path.name()).into_owned();
            ("skills", name.clone(), path, Some(name))
        });
        let marks = pending.marks.into_iter().map(|path| ("files", path.to_string(), path, None));
        let ready = skills.chain(marks);
        // The first revision of a repo is the owner's.
        let Some(mut head) = head else {
            let names: Vec<_> = ready.map(|(_, name, ..)| name).collect();
            if !names.is_empty() {
                self.steps.tell(Step::LeftToOwner(&names));
            }
            return Ok(None);
        };
        for (kind, name, path, skill) in ready {
            let message = format!("chore({kind}): sync {name} from {}", self.options.machine);
            let attendance = self.options.attendance;
            head = self.steps.source(|source| source.record(&head, &path, &message, attendance))?;
            let file = skill.is_none().then_some(path);
            self.report.committed.push(Committed { skill, file, hash: Some(head.clone()) });
            self.steps.tell(Step::Recorded(&name));
        }
        Ok(Some(head))
    }

    /// Takes in what the remote has and publishes what this machine may, and returns where the
    /// checkout is then.
    fn exchange(
        &mut self,
        scope: &Scope,
        remote: &S::Remote,
        head: Revision,
    ) -> Result<Revision, Stopped> {
        let tip = self
            .steps
            .source(|source| source.receive(remote))?
            .map_err(|why| Stopped::new(State::Offline, Code::FetchFailed, one_line(&why)))?;
        self.steps.tell(Step::Received(remote));
        let distance = self.steps.source(|source| source.distance(&head, &tip))?;
        let at = if distance.behind == 0 {
            self.accepts(&head)?;
            head
        } else {
            self.update(scope, remote, [&head, &tip], distance)?
        };
        self.steps.tell(Step::Arrived);
        self.publish(scope, remote, &at, &tip)?;
        Ok(at)
    }

    fn update(
        &mut self,
        scope: &Scope,
        remote: &S::Remote,
        [head, tip]: [&Revision; 2],
        distance: Distance,
    ) -> Result<Revision, Stopped> {
        let merges = distance.ahead > 0;
        let content = if merges {
            match self.steps.source(|source| source.combine(head, tip))? {
                Combined::Clean(content) => content,
                Combined::Conflict(files) => {
                    let message = "this machine and the remote changed the same files";
                    return Err(Stopped::new(State::Conflict, Code::Conflict, message).about(files));
                }
                Combined::Refused(why) => {
                    return Err(Stopped::new(State::Blocked, Code::UpdateRefused, one_line(&why)));
                }
            }
        } else {
            tip.clone()
        };
        let candidate = Candidate { head, remote: tip, content };
        let (root, signers) = (self.options.root, self.options.signers);
        let mut admitted = self.steps.source(|source| {
            Ok::<_, Infallible>(admit(source, root, scope, signers, candidate))
        })??;
        self.accepts(admitted.revision())?;
        if merges {
            let message = format!("chore(sync): merge {remote} on {}", self.options.machine);
            let merged =
                self.steps.source(|source| source.merge(&admitted, [head, tip], &message))?;
            admitted = Admitted::own(merged);
        }
        self.advance(head, &admitted)?;
        let how = if merges { Update::Merge } else { Update::FastForward };
        self.report.update = Some(how);
        self.report.incoming = distance.behind;
        self.steps.tell(Step::Updated(how, distance.behind));
        Ok(admitted.revision().clone())
    }

    fn accepts(&mut self, at: &Revision) -> Result<(), Stopped> {
        let rig = self.steps.source(|source| source.read(at, &RIG.into()))?;
        self.steps.host(|host| host.accepts(rig.as_deref()))
    }

    fn advance(&self, from: &Revision, to: &Admitted) -> Result<(), Stopped> {
        match self.steps.source(|source| source.advance(from, to))? {
            Advanced::Moved => Ok(()),
            Advanced::Refused { message, files } => {
                Err(Stopped::new(State::Blocked, Code::UpdateRefused, one_line(&message))
                    .about(files))
            }
        }
    }

    /// Publishes when everything the remote lacks is own skills and marked files. Config waits for
    /// the owner's own push.
    fn publish(
        &mut self,
        scope: &Scope,
        remote: &S::Remote,
        at: &Revision,
        tip: &Revision,
    ) -> Result<(), Stopped> {
        let ahead = self.steps.source(|source| source.distance(at, tip))?.ahead;
        if ahead == 0 {
            return Ok(());
        }
        let (scope, touched) = self.steps.source(|source| touched(source, scope, tip, at))?;
        let config: Vec<_> = touched.iter().filter(|path| !scope.owns(path)).cloned().collect();
        let is_skill = |path: &RepoPath| scope.skill_of(path).is_some();
        let outgoing = Outgoing {
            revisions: ahead,
            has_skills: touched.iter().any(is_skill),
            has_marks: !touched.iter().all(is_skill),
        };
        if !config.is_empty() {
            self.report.held = ahead;
            self.report.held_by = config;
            self.steps.tell(Step::Held(ahead, &self.report.held_by));
        } else if self.options.publish {
            let attendance = self.options.attendance;
            match self.steps.source(|source| source.publish(remote, at, attendance))? {
                Published::Done => {
                    self.report.pushed = ahead;
                    self.steps.tell(Step::Published(&outgoing));
                }
                Published::Refused(why) => {
                    self.steps.tell(Step::PublishFailed(&one_line(&why)));
                    self.push_failed(&why);
                }
            }
        } else {
            self.steps.tell(Step::Kept(&outgoing));
        }
        Ok(())
    }

    /// A failed push does not stop the run: the machine still applies what it has.
    fn push_failed(&mut self, why: &str) {
        let reason = Stopped::new(State::PushFailed, Code::PushFailed, one_line(why));
        self.report.state = reason.state;
        self.report.reason = Some(reason);
    }

    /// Shares the values apps changed in one revision, which goes out before the checkout moves to
    /// it. A refused push leaves nothing behind, and the next run tries again.
    fn share(
        &mut self,
        remote: Option<&S::Remote>,
        at: Option<Revision>,
        changes: Vec<SharedChange>,
    ) -> Result<(), Stopped> {
        let held = self.sharing_held(at.as_ref());
        let mut files = BTreeMap::new();
        let mut names = Vec::new();
        for change in changes {
            let (file, key, state) = match change {
                SharedChange::Conflict { file, key } => (file, key, SettingState::Conflict),
                SharedChange::NotAllowed { file, key } => {
                    (file, key, SettingState::Held(Held::NotAllowed))
                }
                SharedChange::Share { file, key, path, content } => match held {
                    Some(why) => (file, key, SettingState::Held(why)),
                    None => {
                        names.push(format!("{key} in {file}"));
                        files.insert(path, content);
                        // It counts as shared only once it is out.
                        (file, key, SettingState::Shared)
                    }
                },
            };
            self.report.settings.push(Setting { file, key, state });
        }
        if !self.report.settings.is_empty() {
            self.steps.tell(Step::Decided(&self.report.settings, held));
        }
        let Some(at) = at.filter(|_| !files.is_empty()) else { return Ok(()) };
        let message =
            format!("chore(settings): sync {} from {}", list(&names), self.options.machine);
        let result = self.make_shared(remote, &at, &files, &message, &names);
        // A value that did not go out was not shared, whatever stopped it.
        let retract = |report: &mut Report| {
            report.settings.retain(|setting| setting.state != SettingState::Shared);
        };
        let Some(shared) = result.inspect_err(|_| retract(&mut self.report))? else {
            return Ok(());
        };
        self.steps.must_finish();
        let moved = self.advance(&at, &Admitted::own(shared.clone()));
        if moved.is_err() && remote.is_none() {
            retract(&mut self.report);
        }
        moved?;
        self.steps.tell(Step::Shared(&names));
        self.steps.host(|host| host.activate(Some(&shared))).map(drop)
    }

    /// Makes and publishes the revision with the shared values, or holds them and says why.
    fn make_shared(
        &mut self,
        remote: Option<&S::Remote>,
        at: &Revision,
        files: &BTreeMap<RepoPath, Vec<u8>>,
        message: &str,
        names: &[String],
    ) -> Result<Option<Revision>, Stopped> {
        let attendance = self.options.attendance;
        let made = self.steps.source(|source| source.share(at, files, message, attendance))?;
        let held = match made {
            ShareCommit::Planned => {
                self.steps.tell(Step::Shared(names));
                return Ok(None);
            }
            ShareCommit::SignByHand => {
                self.steps.tell(Step::NotShared(Held::SignByHand, None));
                Held::SignByHand
            }
            ShareCommit::SignFailed(why) => {
                self.steps.tell(Step::NotShared(Held::SignFailed, Some(&one_line(&why))));
                Held::SignFailed
            }
            ShareCommit::Made(shared) => {
                let published = match remote {
                    Some(remote) => {
                        self.steps.source(|source| source.publish(remote, &shared, attendance))?
                    }
                    None => Published::Done,
                };
                match published {
                    Published::Done => return Ok(Some(shared)),
                    Published::Refused(why) => {
                        self.steps.tell(Step::NotShared(Held::PushFailed, Some(&one_line(&why))));
                        self.push_failed(&why);
                        Held::PushFailed
                    }
                }
            }
        };
        self.hold_shared(held);
        Ok(None)
    }

    fn hold_shared(&mut self, why: Held) {
        for setting in &mut self.report.settings {
            if setting.state == SettingState::Shared {
                setting.state = SettingState::Held(why);
            }
        }
    }

    /// A shared value goes out only after every config revision of this machine.
    fn sharing_held(&self, at: Option<&Revision>) -> Option<Held> {
        if at.is_none() {
            Some(Held::NoCommit)
        } else if self.report.held > 0 {
            Some(Held::ConfigUnpushed)
        } else if self.report.local_only {
            None
        } else if !self.options.publish {
            Some(Held::NoPush)
        } else if self.report.state == State::PushFailed {
            Some(Held::PushFailed)
        } else {
            None
        }
    }
}
