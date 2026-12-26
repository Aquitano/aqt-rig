//! The journal of runs: what is kept, what goes, and what a damaged or foreign file does.
#![allow(clippy::unwrap_used)]

use std::fs;
use std::path::PathBuf;
use std::time::{Duration, SystemTime};

use rig_config::{Os, ProfilePlan};
use rig_native::records::StateFolder;
use rig_state::{
    Compiled, CompiledId, CompiledStore, Ended, Event, Hold, Journal, KEPT_RUNS, Moment, Run,
    RunEnd, RunId, Start, Trust,
};
use rig_sync::Revision;

struct Home {
    folder: tempfile::TempDir,
    journal: Journal,
}

impl Home {
    fn new() -> Self {
        let folder = tempfile::tempdir().unwrap();
        let journal = Journal::of(&StateFolder::of(folder.path()));
        Self { folder, journal }
    }

    fn entries(&self) -> PathBuf {
        StateFolder::of(self.folder.path()).path().join("runs")
    }

    fn begin(&self, minute: u64, revision: &str) -> Run {
        let start = Start {
            command: Event::Sync,
            at: at(minute),
            aqt_rig: "0.12.0".into(),
            repo: Some("/home/someone/.dotfiles".into()),
            revision: Some(Revision::new(revision)),
            is_exact: true,
            trust: Trust::Signers,
        };
        self.journal.begin(start).unwrap()
    }

    fn run(&self, minute: u64, revision: &str, changed: usize) -> RunId {
        self.run_of(minute, revision, changed, None)
    }

    fn run_of(
        &self,
        minute: u64,
        revision: &str,
        changed: usize,
        compiled: Option<CompiledId>,
    ) -> RunId {
        let run = self.begin(minute, revision);
        let id = run.id.clone();
        let ended = Ended {
            at: at(minute),
            end: RunEnd::Complete,
            changed,
            waiting: 0,
            refused: 0,
            failed: 0,
        };
        self.journal.end(run, Some("linux".into()), compiled, ended).unwrap();
        id
    }

    fn ids(&self) -> Vec<String> {
        self.journal.runs().unwrap().runs.iter().map(|run| run.id.to_string()).collect()
    }
}

fn at(minute: u64) -> Moment {
    Moment::new(SystemTime::UNIX_EPOCH + Duration::from_secs(1_798_066_800 + 60 * minute))
}

#[test]
fn the_last_runs_stay_and_one_that_was_cut_off_shows_no_end() {
    let home = Home::new();
    assert!(home.ids().is_empty());
    let cut_off = home.begin(0, "a");
    assert_eq!(home.journal.run(&cut_off.id).unwrap().unwrap().ended, None);
    // Two runs of one second are two entries, in order.
    let second = home.run(0, "b", 1);
    assert_eq!(home.ids(), [second.to_string(), cut_off.id.to_string()]);
    for minute in 1..=KEPT_RUNS as u64 {
        home.run(minute, "c", 1);
    }
    let runs = home.journal.runs().unwrap().runs;
    assert_eq!(runs.len(), KEPT_RUNS);
    assert!(runs.is_sorted_by(|later, earlier| later.id > earlier.id));
    assert_eq!(home.journal.run(&cut_off.id).unwrap(), None);
}

/// A sync that finds nothing to do every hour would push the last good run out within two days.
#[test]
fn a_run_that_repeats_the_last_one_and_changes_nothing_takes_its_place() {
    let home = Home::new();
    let first = home.run(1, "a", 3);
    for minute in 2..50 {
        home.run(minute, "a", 0);
    }
    let last = home.run(50, "a", 0);
    let moved = home.run(51, "b", 0);
    assert_eq!(home.ids(), [moved, last, first].map(|id| id.to_string()));
}

#[test]
fn a_coalesced_id_never_points_at_another_revision_in_the_same_second() {
    let home = Home::new();
    let first = home.run(0, "a", 0);
    let second = home.run(0, "a", 0);
    assert_eq!(home.journal.run(&first).unwrap(), None);
    let changed = home.run(0, "b", 1);
    assert_eq!(home.journal.run(&first).unwrap(), None);
    assert_eq!(home.ids(), [changed.to_string(), second.to_string()]);
}

#[test]
fn history_stays_ordered_after_pruning_and_when_the_clock_moves_back() {
    let home = Home::new();
    let mut ids = Vec::new();
    for n in 1..=102 {
        let minute = if n > 100 { 0 } else { 1 };
        let id = home.run(minute, &n.to_string(), 1);
        assert!(ids.last().is_none_or(|last| last < &id), "run {n}: {id}");
        ids.push(id);
    }
    let expected: Vec<_> = ids.iter().rev().take(KEPT_RUNS).map(ToString::to_string).collect();
    assert_eq!(home.ids(), expected);
    let latest = home.journal.runs().unwrap().runs.remove(0);
    assert_eq!(latest.started, at(0));
    assert_eq!(latest.revision, Some(Revision::new("102")));
}

#[test]
fn a_run_file_cannot_name_another_entry() {
    let home = Home::new();
    let id = home.run(0, "a", 1);
    let other = home.run(1, "b", 1);
    let file = |id: &RunId| home.entries().join(format!("{id}.json"));
    fs::copy(file(&other), file(&id)).unwrap();
    assert!(home.journal.run(&id).is_err());
    let runs = home.journal.runs().unwrap();
    assert_eq!(runs.damaged.len(), 1);
    assert_eq!(home.ids(), [other.to_string()]);
}

#[test]
fn a_damaged_entry_hides_no_other_and_a_foreign_file_stays() {
    let home = Home::new();
    let good = home.run(1, "a", 1);
    let damaged = home.entries().join("20270101T000000Z.json");
    let later = home.entries().join("20270101T000001Z.json");
    let foreign = home.entries().join("notes.json");
    let numbered = home.entries().join("2026.json");
    fs::write(&damaged, "{").unwrap();
    fs::write(&later, r#"{"version":2,"anything":1}"#).unwrap();
    fs::write(&foreign, "mine").unwrap();
    fs::write(&numbered, "mine").unwrap();
    let runs = home.journal.runs().unwrap();
    assert_eq!(runs.runs.iter().map(|run| &run.id).collect::<Vec<_>>(), [&good]);
    let errors: Vec<_> = runs.damaged.iter().map(ToString::to_string).collect();
    assert_eq!(errors.len(), 2);
    assert!(errors[0].ends_with("a later aqt-rig wrote it, in version 2"), "{errors:?}");
    for minute in 2..=2 * KEPT_RUNS as u64 {
        home.run(minute, "b", 1);
    }
    assert_eq!(home.ids().len(), KEPT_RUNS);
    assert!(damaged.exists());
    assert!(later.exists());
    assert!(foreign.exists());
    assert_eq!(fs::read_to_string(numbered).unwrap(), "mine");
}

#[test]
fn a_run_id_leads_out_of_no_folder() {
    for text in [
        "",
        "..",
        "../state",
        "a/b",
        "20261223T231841Z/..",
        "-1",
        "C:",
        "20261223T231841Z.json",
        "2026",
        "20261301T000000Z",
        "20261223T231841Z-1",
        "20261223T231841Z-01",
        "20261223T231841Z-002",
        "20261223T231841Z-00",
        "20261223T231841Z-+2",
    ] {
        assert!(RunId::try_from(text.to_owned()).is_err(), "{text}");
    }
    for name in ["20261223T231841Z", "20261223T231841Z-02", "20261223T231841Z-100"] {
        let id = RunId::try_from(name.to_owned()).unwrap();
        assert_eq!(serde_json::to_value(&id).unwrap(), name);
        assert_eq!(id.to_string(), name);
    }
}

#[test]
fn a_hold_is_atomic_and_a_missing_one_is_not_a_hold() {
    let home = Home::new();
    let state = StateFolder::of(home.folder.path());
    assert_eq!(Hold::read(&state).unwrap(), None);
    let hold = Hold::new(
        home.folder.path().join("repo"),
        "main".into(),
        "0123456789abcdef0123456789abcdef01234567".into(),
        "linux".into(),
    );
    hold.save(&state).unwrap();
    assert_eq!(Hold::read(&state).unwrap(), Some(hold.clone()));
    Hold::clear(&state).unwrap();
    assert_eq!(Hold::read(&state).unwrap(), None);
    fs::create_dir_all(state.path()).unwrap();
    let marker = state.path().join("rollback.json");
    fs::write(&marker, b"{}").unwrap();
    assert!(Hold::read(&state).is_err());

    // Git reads each of these as some commit, and none of them says which one the rollback went to.
    for target in
        ["HEAD", "main", "0123456", &hold.target.to_uppercase(), &format!("{}^", hold.target)]
    {
        let mut damaged = hold.clone();
        damaged.target = target.into();
        fs::write(&marker, serde_json::to_vec(&damaged).unwrap()).unwrap();
        assert!(Hold::read(&state).is_err() && Hold::refuse(&state).is_err(), "{target}");
        Hold::clear(&state).unwrap();
        assert!(damaged.save(&state).is_err() && !marker.exists(), "{target}");
    }
    let mut sha256 = hold;
    sha256.target = "0123456789abcdef".repeat(4);
    sha256.save(&state).unwrap();
    assert_eq!(Hold::read(&state).unwrap(), Some(sha256));
}

#[cfg(unix)]
#[test]
fn only_the_owner_can_read_an_entry() {
    use std::os::unix::fs::PermissionsExt;
    let home = Home::new();
    let id = home.run(1, "a", 1);
    let info = fs::metadata(home.entries().join(format!("{id}.json"))).unwrap();
    assert_eq!(info.permissions().mode() & 0o777, 0o600);
}

#[test]
fn a_saved_plan_confirms_the_commit_profile_and_presence_of_edits() {
    let home = Home::new();
    let mut run = home.begin(1, "a");
    run.profile = Some("linux".into());
    let plan = ProfilePlan { profile: "linux".into(), os: Os::Linux, calls: Vec::new() };
    let saved = Compiled::new(&plan, run.revision.clone(), true, run.aqt_rig.clone()).unwrap();
    assert!(saved.matches_run(&run));
    run.revision = Some(Revision::new("b"));
    assert!(!saved.matches_run(&run));
    run.revision.clone_from(&saved.revision);
    run.profile = Some("devbox".into());
    assert!(!saved.matches_run(&run));
    run.profile = Some(plan.profile);
    run.is_exact = false;
    assert!(!saved.matches_run(&run));
}

#[test]
fn a_compiled_revision_goes_with_the_last_run_that_applied_it() {
    let home = Home::new();
    let store = CompiledStore::of(&StateFolder::of(home.folder.path()));
    let save = |commit: &str| {
        let plan = ProfilePlan { profile: "linux".into(), os: Os::Linux, calls: Vec::new() };
        let revision = Some(Revision::new(commit));
        store.save(&Compiled::new(&plan, revision, true, "0.12.0".into()).unwrap()).unwrap()
    };
    // Two commits that declare the same are two compiled revisions, and each says its own commit.
    let kept = |id| store.read(id).unwrap().map(|kept| kept.revision.unwrap().to_string());
    let a = save("a");
    assert_eq!(save("a"), a);
    home.run_of(1, "a", 1, Some(a.clone()));
    let b = save("b");
    assert_ne!(a, b);
    home.run_of(2, "b", 1, Some(b.clone()));
    assert_eq!((kept(&a), kept(&b)), (Some("a".into()), Some("b".into())));
    for minute in 3..=KEPT_RUNS as u64 + 1 {
        home.run_of(minute, "b", 1, Some(b.clone()));
    }
    assert_eq!((kept(&a), kept(&b)), (None, Some("b".into())));
}
