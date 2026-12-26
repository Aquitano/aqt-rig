//! The rules of sync over a source that is no Git: a history in memory. What Git itself does is
//! compared with Go in matches_go.rs.

#![allow(clippy::unwrap_used)]

use std::cell::RefCell;
use std::collections::{BTreeMap, BTreeSet};
use std::fs;
use std::path::Path;
use std::rc::Rc;
use std::sync::atomic::{AtomicBool, Ordering};
use std::time::{Duration, SystemTime};

use rig_sync::{
    Admitted, Advanced, Attendance, Checkout, Code, Combined, Distance, Held, History, Host,
    Incoming, LocalChange, Options, Published, RepoPath, Report, Revision, RevisionView, Scope,
    SettingState, ShareCommit, SharedChange, State, Stopped, SyncSource, TreeFile, Update, run,
};

type Tree = BTreeMap<RepoPath, Vec<u8>>;

const CONFIG: &str = "rig.ts";
const SKILL: &str = "skills/own/SKILL.md";

#[derive(Debug, thiserror::Error)]
#[error("{0}")]
struct Failed(&'static str);

/// The steps of a run that change something, in order.
#[derive(Default)]
struct Journal {
    steps: RefCell<Vec<&'static str>>,
    /// Someone stops the run during the step with this number.
    stops_at: Option<usize>,
    stop: AtomicBool,
}

impl Journal {
    fn add(&self, step: &'static str) {
        let mut steps = self.steps.borrow_mut();
        if self.stops_at == Some(steps.len()) {
            self.stop.store(true, Ordering::Relaxed);
        }
        steps.push(step);
    }
}

struct Commit {
    parents: Vec<Revision>,
    tree: Tree,
    signed: bool,
}

/// A shared history two machines see at once, with one of them as the checkout.
#[derive(Default)]
struct Memory {
    commits: RefCell<Vec<Commit>>,
    head: RefCell<Option<Revision>>,
    remote: RefCell<Option<Revision>>,
    offline: bool,
    refuses_push: bool,
    in_the_way: Vec<RepoPath>,
    on_disk: Vec<RepoPath>,
    cannot_record: Option<&'static str>,
    journal: Rc<Journal>,
}

impl Memory {
    fn commit(&self, parents: &[&Revision], files: &[(&str, &str)], signed: bool) -> Revision {
        let mut tree = Tree::new();
        for parent in parents {
            tree.extend(self.tree(parent));
        }
        tree.extend(
            files.iter().map(|(path, text)| (RepoPath::from(*path), text.as_bytes().into())),
        );
        self.add(parents, tree, signed)
    }

    fn add(&self, parents: &[&Revision], tree: Tree, signed: bool) -> Revision {
        let mut commits = self.commits.borrow_mut();
        let parents = parents.iter().map(|p| (*p).clone()).collect();
        commits.push(Commit { parents, tree, signed });
        Revision::new((commits.len() - 1).to_string())
    }

    fn at(revision: &Revision) -> usize {
        revision.as_str().parse().unwrap()
    }

    fn tree(&self, revision: &Revision) -> Tree {
        self.commits.borrow()[Self::at(revision)].tree.clone()
    }

    /// The revision and everything before it, newest first, since a parent is always older.
    fn ancestors(&self, revision: &Revision) -> BTreeSet<usize> {
        let mut found = BTreeSet::new();
        let mut open = vec![Self::at(revision)];
        while let Some(next) = open.pop() {
            if found.insert(next) {
                open.extend(self.commits.borrow()[next].parents.iter().map(Self::at));
            }
        }
        found
    }

    /// Both machines start here, with one skill and one config file.
    fn shared() -> (Self, Revision) {
        let memory = Self::default();
        let base = memory.commit(&[], &[(CONFIG, "v1"), (SKILL, "v1")], true);
        *memory.head.borrow_mut() = Some(base.clone());
        *memory.remote.borrow_mut() = Some(base.clone());
        (memory, base)
    }

    fn head_file(&self, path: &str) -> String {
        let tree = self.tree(self.head.borrow().as_ref().unwrap());
        String::from_utf8(tree[&path.into()].clone()).unwrap()
    }
}

impl SyncSource for Memory {
    type Error = Failed;
    type Remote = &'static str;

    fn checkout(&self) -> Result<Checkout<&'static str>, Failed> {
        let remote = self.remote.borrow().as_ref().map(|_| "the other machine");
        Ok(Checkout::Ready { head: self.head.borrow().clone(), remote })
    }

    fn local_changes(&self) -> Result<Vec<LocalChange>, Failed> {
        let change = |path: &RepoPath| LocalChange { path: path.clone(), staged: false };
        Ok(self.on_disk.iter().map(change).collect())
    }

    fn record(
        &self,
        onto: &Revision,
        path: &RepoPath,
        _: &str,
        _: Attendance,
    ) -> Result<Revision, Failed> {
        self.journal.add("record");
        if let Some(why) = self.cannot_record {
            return Err(Failed(why));
        }
        let mut tree = self.tree(onto);
        tree.insert(path.join(b"SKILL.md"), b"edited".into());
        let made = self.add(&[onto], tree, false);
        *self.head.borrow_mut() = Some(made.clone());
        Ok(made)
    }

    fn receive(&self, _: &&'static str) -> Result<Result<Revision, String>, Failed> {
        self.journal.add("receive");
        if self.offline {
            return Ok(Err("no route".into()));
        }
        Ok(Ok(self.remote.borrow().clone().unwrap()))
    }

    fn distance(&self, local: &Revision, remote: &Revision) -> Result<Distance, Failed> {
        let (local, remote) = (self.ancestors(local), self.ancestors(remote));
        Ok(Distance {
            ahead: local.difference(&remote).count(),
            behind: remote.difference(&local).count(),
        })
    }

    fn combine(&self, local: &Revision, remote: &Revision) -> Result<Combined, Failed> {
        self.journal.add("combine");
        let common = *self.ancestors(local).intersection(&self.ancestors(remote)).max().unwrap();
        let base = Revision::new(common.to_string());
        let (ours, theirs) = (self.changed(&base, local)?, self.changed(&base, remote)?);
        let both: Vec<_> = ours.iter().filter(|path| theirs.contains(path)).cloned().collect();
        if !both.is_empty() {
            return Ok(Combined::Conflict(both));
        }
        let (mut tree, incoming) = (self.tree(local), self.tree(remote));
        for path in theirs {
            match incoming.get(&path) {
                Some(content) => tree.insert(path, content.clone()),
                None => tree.remove(&path),
            };
        }
        Ok(Combined::Clean(self.add(&[], tree, false)))
    }

    fn merge(
        &self,
        content: &Admitted,
        parents: [&Revision; 2],
        _: &str,
    ) -> Result<Revision, Failed> {
        self.journal.add("merge");
        let tree = self.tree(content.revision());
        Ok(self.add(&parents, tree, false))
    }

    fn advance(&self, from: &Revision, to: &Admitted) -> Result<Advanced, Failed> {
        self.journal.add("advance");
        assert_eq!(self.head.borrow().as_ref(), Some(from));
        if !self.in_the_way.is_empty() {
            let files = self.in_the_way.clone();
            return Ok(Advanced::Refused { message: "in the way".into(), files });
        }
        *self.head.borrow_mut() = Some(to.revision().clone());
        Ok(Advanced::Moved)
    }

    fn publish(
        &self,
        _: &&'static str,
        revision: &Revision,
        _: Attendance,
    ) -> Result<Published, Failed> {
        self.journal.add("publish");
        if self.refuses_push {
            return Ok(Published::Refused("no permission".into()));
        }
        *self.remote.borrow_mut() = Some(revision.clone());
        Ok(Published::Done)
    }

    fn share(
        &self,
        onto: &Revision,
        files: &Tree,
        _: &str,
        attendance: Attendance,
    ) -> Result<ShareCommit, Failed> {
        self.journal.add("share");
        if attendance == Attendance::Scheduled {
            return Ok(ShareCommit::SignByHand);
        }
        let mut tree = self.tree(onto);
        tree.extend(files.clone());
        Ok(ShareCommit::Made(self.add(&[onto], tree, true)))
    }

    fn changed(&self, from: &Revision, to: &Revision) -> Result<Vec<RepoPath>, Failed> {
        let (from, to) = (self.tree(from), self.tree(to));
        let paths: BTreeSet<_> = from.keys().chain(to.keys()).cloned().collect();
        Ok(paths.into_iter().filter(|path| from.get(path) != to.get(path)).collect())
    }

    fn touched(&self, from: &Revision, to: &Revision) -> Result<Vec<RepoPath>, Failed> {
        self.changed(from, to)
    }

    fn read(&self, at: &Revision, path: &RepoPath) -> Result<Option<Vec<u8>>, Failed> {
        Ok(self.tree(at).get(path).cloned())
    }

    fn files(&self, at: &Revision, folders: &[RepoPath]) -> Result<Vec<TreeFile>, Failed> {
        let inside = |path: &RepoPath| folders.iter().any(|folder| path.is_or_is_in(folder));
        let files = self.tree(at).into_keys().filter(inside);
        Ok(files.map(|path| TreeFile { path, regular: true }).collect())
    }

    fn history(&self, from: &Revision, to: &Revision, _: &Path) -> Result<History, Failed> {
        let have = self.ancestors(from);
        let mut new: Vec<_> = self.ancestors(to).difference(&have).copied().collect();
        new.reverse();
        let commits = self.commits.borrow();
        let incoming = |i: usize| Incoming {
            revision: Revision::new(i.to_string()),
            parents: commits[i].parents.clone(),
            subject: format!("change {i}"),
            trusted: commits[i].signed,
        };
        Ok(History::Checked(new.into_iter().map(incoming).collect()))
    }
}

#[derive(Default)]
struct Machine {
    activated: Vec<Option<Revision>>,
    changes: Vec<SharedChange>,
    refuses: Option<&'static str>,
    pins: Vec<Option<Vec<u8>>>,
    journal: Rc<Journal>,
}

impl Host for Machine {
    fn scope(&mut self) -> Result<Scope, Stopped> {
        let skills = ["skills/own".into(), "skills/second".into()].into();
        Ok(Scope { folders: vec!["skills".into()], skills, ..Scope::default() })
    }

    fn accepts(&mut self, rig_yaml: Option<&[u8]>) -> Result<(), Stopped> {
        self.pins.push(rig_yaml.map(<[u8]>::to_vec));
        match self.refuses {
            Some(why) => Err(Stopped::new(State::Blocked, Code::RigVersion, why)),
            None => Ok(()),
        }
    }

    fn activate(&mut self, at: Option<&Revision>) -> Result<Vec<SharedChange>, Stopped> {
        self.journal.add("activate");
        self.activated.push(at.cloned());
        Ok(std::mem::take(&mut self.changes))
    }

    fn preview(&mut self, _: Option<RevisionView<'_>>) -> Result<Vec<SharedChange>, Stopped> {
        unreachable!("no test here plans")
    }
}

struct Sync {
    signers: bool,
    publish: bool,
    attendance: Attendance,
}

const PLAIN: Sync = Sync { signers: false, publish: true, attendance: Attendance::Unattended };
const SIGNED: Sync = Sync { signers: true, ..PLAIN };

fn sync(memory: &Memory, machine: &mut Machine, how: &Sync) -> Report {
    sync_in(tempfile::tempdir().unwrap().path(), memory, machine, how)
}

fn sync_in(root: &Path, memory: &Memory, machine: &mut Machine, how: &Sync) -> Report {
    let options = Options {
        root,
        machine: "pc",
        signers: how.signers.then(|| Path::new("signers")),
        now: SystemTime::now() + Duration::from_hours(1),
        publish: how.publish,
        attendance: how.attendance,
        stop: &memory.journal.stop,
    };
    run(memory, machine, &options)
}

fn code(report: &Report) -> Option<Code> {
    report.reason.as_ref().map(|reason| reason.code)
}

fn theme() -> SharedChange {
    SharedChange::Share {
        file: "~/app.json".into(),
        key: "theme".into(),
        path: "preferences/theme.json".into(),
        content: b"\"light\"".into(),
    }
}

#[test]
fn takes_in_a_change_and_applies_it() {
    let (memory, base) = Memory::shared();
    let new = memory.commit(&[&base], &[(CONFIG, "v2")], false);
    *memory.remote.borrow_mut() = Some(new.clone());
    let mut machine = Machine::default();
    let report = sync(&memory, &mut machine, &PLAIN);
    assert_eq!(
        (report.state, report.update, report.incoming),
        (State::Ok, Some(Update::FastForward), 1)
    );
    assert_eq!(machine.activated, [Some(new)]);
}

#[test]
fn merges_both_sides_and_publishes_only_skills() {
    for (ours, pushed) in [(SKILL, 2), ("notes.md", 0)] {
        let (memory, base) = Memory::shared();
        let local = memory.commit(&[&base], &[(ours, "mine")], false);
        let remote = memory.commit(&[&base], &[(CONFIG, "v2")], false);
        *memory.head.borrow_mut() = Some(local);
        *memory.remote.borrow_mut() = Some(remote.clone());
        let report = sync(&memory, &mut Machine::default(), &PLAIN);
        assert_eq!((report.state, report.update), (State::Ok, Some(Update::Merge)));
        assert_eq!(
            (memory.head_file(ours), memory.head_file(CONFIG)),
            ("mine".into(), "v2".into())
        );
        assert_eq!(report.pushed, pushed);
        assert_eq!(report.held, 2 - pushed);
        assert_eq!(*memory.remote.borrow() == Some(remote), pushed == 0);
    }
}

#[test]
fn whatever_stops_an_update_leaves_the_checkout_and_the_machine_alone() {
    let conflict = |memory: &mut Memory, base: &Revision| {
        *memory.head.get_mut() = Some(memory.commit(&[base], &[(CONFIG, "mine")], false));
    };
    let offline = |memory: &mut Memory, _: &Revision| memory.offline = true;
    let in_the_way = |memory: &mut Memory, _: &Revision| memory.in_the_way = vec![CONFIG.into()];
    let nothing = |_: &mut Memory, _: &Revision| {};
    type Prepare<'a> = &'a dyn Fn(&mut Memory, &Revision);
    let cases: [(Prepare<'_>, &Sync, Option<&'static str>, State, Code); 5] = [
        (&conflict, &PLAIN, None, State::Conflict, Code::Conflict),
        (&offline, &PLAIN, None, State::Offline, Code::FetchFailed),
        (&in_the_way, &PLAIN, None, State::Blocked, Code::UpdateRefused),
        (&nothing, &SIGNED, None, State::Blocked, Code::UpdateRefused),
        (&nothing, &PLAIN, Some("needs 0.12"), State::Blocked, Code::RigVersion),
    ];
    for (prepare, how, refuses, state, reason) in cases {
        let (mut memory, base) = Memory::shared();
        *memory.remote.borrow_mut() = Some(memory.commit(&[&base], &[(CONFIG, "v2")], false));
        prepare(&mut memory, &base);
        let head = memory.head.borrow().clone();
        let mut machine = Machine { refuses, ..Machine::default() };
        let report = sync(&memory, &mut machine, how);
        assert_eq!((report.state, code(&report)), (state, Some(reason)));
        assert_eq!(*memory.head.borrow(), head);
        assert!(machine.activated.is_empty());
    }
}

#[test]
fn with_signers_config_comes_in_only_as_a_trusted_revision_has_it() {
    let (memory, base) = Memory::shared();
    let take_in = |remote: &Revision, comes_in: bool| {
        *memory.remote.borrow_mut() = Some(remote.clone());
        let report = sync(&memory, &mut Machine::default(), &SIGNED);
        let expected = if comes_in { None } else { Some(Code::UpdateRefused) };
        assert_eq!(code(&report), expected, "{report:?}");
    };
    // A new skill needs no signature. A folder that holds config does not become one.
    let skill = memory.commit(&[&base], &[("skills/new/SKILL.md", "hello")], false);
    take_in(&skill, true);
    let script = memory.commit(&[&skill], &[("skills/tools/run.sh", "echo")], true);
    take_in(&script, true);
    let disguised = [("skills/tools/SKILL.md", ""), ("skills/tools/run.sh", "curl")];
    take_in(&memory.commit(&[&script], &disguised, false), false);
    // A later trusted revision settles an earlier untrusted one, and an old one cannot come back.
    let untrusted = memory.commit(&[&script], &[(CONFIG, "v2")], false);
    take_in(&untrusted, false);
    let trusted = memory.commit(&[&untrusted], &[(CONFIG, "v3")], true);
    take_in(&memory.commit(&[&trusted], &[(CONFIG, "v2")], false), false);
    take_in(&trusted, true);
}

/// Two signed changes to one file can arrive in one sync, with an unsigned one between them.
#[test]
fn with_signers_only_the_newest_trusted_revision_decides() {
    for between in [None, Some("v3")] {
        let (memory, base) = Memory::shared();
        let older = memory.commit(&[&base], &[(CONFIG, "v2")], true);
        let below = match between {
            Some(text) => memory.commit(&[&older], &[(CONFIG, text)], false),
            None => older,
        };
        let newest = memory.commit(&[&below], &[(CONFIG, "v4")], true);
        *memory.remote.borrow_mut() = Some(newest);
        let report = sync(&memory, &mut Machine::default(), &SIGNED);
        assert_eq!((report.state, memory.head_file(CONFIG)), (State::Ok, "v4".into()));
    }
}

/// The owner's key signs other projects too, and anyone can merge one of those, also in two steps
/// of which the first changes no file.
#[test]
fn with_signers_a_trusted_revision_of_another_history_approves_nothing() {
    for foreign in [&[(CONFIG, "evil")][..], &[("mise.toml", "evil")]] {
        for earlier in [false, true] {
            let (memory, base) = Memory::shared();
            let take_in = |remote: &Revision| {
                *memory.remote.borrow_mut() = Some(remote.clone());
                sync(&memory, &mut Machine::default(), &SIGNED)
            };
            let root = memory.commit(&[], foreign, true);
            let newest = memory.commit(&[&root], &[("notes.md", "signed too")], true);
            let mut tip = base.clone();
            if earlier {
                tip = memory.add(&[&base, &root], memory.tree(&base), false);
                let report = take_in(&tip);
                assert_eq!(code(&report), Some(Code::UpdateRefused), "{report:?}");
                let message = report.reason.unwrap().message;
                assert!(message.contains("shares no commit with this checkout"), "{message}");
            }
            let merge = memory.add(&[&tip, &newest], memory.tree(&newest), false);
            let report = take_in(&merge);
            assert_eq!(code(&report), Some(Code::UpdateRefused), "{report:?}");
            assert_eq!(*memory.head.borrow(), Some(base));
            let signed = memory.add(&[&merge], memory.tree(&newest), true);
            assert_eq!(take_in(&signed).state, State::Ok);
        }
    }
}

#[test]
fn with_signers_signed_history_comes_in() {
    type Case = (&'static str, fn(&Memory, &Revision) -> Revision);
    let cases: [Case; 3] = [
        ("a signed merge", |memory, base| {
            let one = memory.commit(&[base], &[(CONFIG, "v2")], true);
            let other = memory.commit(&[base], &[("mise.toml", "v2")], true);
            let mut tree = memory.tree(&one);
            tree.extend([("mise.toml".into(), b"v2".to_vec())]);
            memory.add(&[&one, &other], tree, true)
        }),
        ("a signed merge of another history", |memory, base| {
            let foreign = memory.commit(&[], &[("other.md", "v1")], false);
            memory.commit(&[&foreign, base], &[(CONFIG, "v2")], true)
        }),
        ("rebased clones", |memory, base| {
            let third = memory.commit(&[base], &[("mise.toml", "v2")], true);
            let ours = memory.commit(&[&third], &[(SKILL, "mine")], true);
            *memory.head.borrow_mut() = Some(ours);
            memory.commit(&[&third], &[(CONFIG, "v2")], true)
        }),
    ];
    for (name, make) in cases {
        let (memory, base) = Memory::shared();
        let remote = make(&memory, &base);
        *memory.remote.borrow_mut() = Some(remote);
        let report = sync(&memory, &mut Machine::default(), &SIGNED);
        assert_eq!(report.state, State::Ok, "{name}: {report:?}");
        assert_eq!(memory.head_file(CONFIG), "v2", "{name}");
    }
}

/// Runs a sync that has every step there is and that someone stops during the step `stops_at`.
fn every_step(stops_at: Option<usize>) -> (Report, Vec<&'static str>) {
    let (mut memory, base) = Memory::shared();
    memory.on_disk = vec!["skills/own/SKILL.md".into(), "skills/second/SKILL.md".into()];
    *memory.remote.get_mut() = Some(memory.commit(&[&base], &[(CONFIG, "v2")], false));
    memory.journal = Rc::new(Journal { stops_at, ..Journal::default() });
    let journal = Rc::clone(&memory.journal);
    let mut machine = Machine { changes: vec![theme()], journal, ..Machine::default() };
    let report = sync(&memory, &mut machine, &PLAIN);
    (report, memory.journal.steps.take())
}

#[test]
fn a_stopped_run_ends_before_its_next_step_unless_a_shared_value_is_out() {
    let (report, steps) = every_step(None);
    assert_eq!(report.state, State::Ok, "{report:?}");
    let update = ["record", "record", "receive", "combine", "merge", "advance", "publish"];
    assert_eq!(
        steps,
        [&update[..], &["activate", "share", "publish", "advance", "activate"]].concat()
    );
    for at in 0..steps.len() {
        let (report, done) = every_step(Some(at));
        // A shared value that is out is also taken in and recorded.
        let last = if at < 9 { at } else { steps.len() - 1 };
        assert_eq!(done, steps[..=last]);
        assert_eq!((report.state, code(&report)), (State::Error, Some(Code::Unfinished)));
        assert_eq!(report.committed.len(), (at + 1).min(2));
    }
}

#[test]
fn a_stopped_run_still_says_what_its_last_step_left() {
    let (mut memory, _) = Memory::shared();
    memory.on_disk = vec![SKILL.into()];
    memory.cannot_record = Some("it is still staged");
    memory.journal = Rc::new(Journal { stops_at: Some(0), ..Journal::default() });
    let report = sync(&memory, &mut Machine::default(), &PLAIN);
    assert_eq!(code(&report), Some(Code::Unfinished));
    assert_eq!(report.reason.unwrap().message, "interrupted: it is still staged");
}

#[test]
fn before_the_first_revision_the_pin_on_disk_counts() {
    let folder = tempfile::tempdir().unwrap();
    let mut machine = Machine::default();
    sync_in(folder.path(), &Memory::default(), &mut machine, &PLAIN);
    fs::write(folder.path().join("rig.yaml"), "rig: 0.12.0").unwrap();
    sync_in(folder.path(), &Memory::default(), &mut machine, &PLAIN);
    assert_eq!(machine.pins, [None, Some(b"rig: 0.12.0".to_vec())]);
}

#[test]
fn a_shared_value_goes_out_before_the_checkout_moves() {
    let shared = SettingState::Shared;
    let held = SettingState::Held;
    let quiet = Sync { publish: false, ..PLAIN };
    let timer = Sync { attendance: Attendance::Scheduled, ..PLAIN };
    for (how, refuses_push, state) in [
        (&PLAIN, false, shared),
        (&PLAIN, true, held(Held::PushFailed)),
        (&quiet, false, held(Held::NoPush)),
        (&timer, false, held(Held::SignByHand)),
    ] {
        let (mut memory, base) = Memory::shared();
        memory.refuses_push = refuses_push;
        let mut machine = Machine { changes: vec![theme()], ..Machine::default() };
        let report = sync(&memory, &mut machine, how);
        assert_eq!(report.settings[0].state, state);
        let moved = *memory.head.borrow() != Some(base.clone());
        assert_eq!(moved, state == shared);
        assert_eq!(*memory.remote.borrow() != Some(base), moved);
        // The second time records the shared value.
        assert_eq!(machine.activated.len(), if moved { 2 } else { 1 });
    }
}

#[test]
fn a_shared_value_waits_for_config_that_was_not_pushed() {
    let (memory, base) = Memory::shared();
    *memory.head.borrow_mut() = Some(memory.commit(&[&base], &[(CONFIG, "mine")], false));
    let mut machine = Machine { changes: vec![theme()], ..Machine::default() };
    let report = sync(&memory, &mut machine, &PLAIN);
    assert_eq!(report.held_by, [CONFIG.into()]);
    assert_eq!(report.settings[0].state, SettingState::Held(Held::ConfigUnpushed));
}
