#![allow(clippy::unwrap_used)]

use std::fs;
use std::io;
#[cfg(unix)]
use std::io::ErrorKind;
use std::path::{Path, PathBuf};

#[cfg(unix)]
use rig_native::links::inspect;
use rig_native::links::{
    Action, Found, GivenBack, Input, LinkError, Plan, Want, plan, records, resolve, target,
};
#[cfg(windows)]
use rig_native::links::{canonical, in_repo};
use rig_native::records::LinkRecord;

fn symlink(text: &Path, at: &Path) -> io::Result<()> {
    #[cfg(unix)]
    return std::os::unix::fs::symlink(text, at);
    #[cfg(windows)]
    if at.parent().unwrap().join(text).is_dir() {
        std::os::windows::fs::symlink_dir(text, at)
    } else {
        std::os::windows::fs::symlink_file(text, at)
    }
}

struct Homes {
    _folder: tempfile::TempDir,
    home: PathBuf,
    repo: PathBuf,
}

fn homes() -> Homes {
    let folder = tempfile::tempdir().unwrap();
    let root = resolve(folder.path()).unwrap();
    let (home, repo) = (root.join("home"), root.join("repo"));
    fs::create_dir_all(&home).unwrap();
    fs::create_dir_all(repo.join("folder")).unwrap();
    fs::write(repo.join("a"), "a").unwrap();
    fs::write(repo.join("b"), "b").unwrap();
    Homes { _folder: folder, home, repo }
}

fn plan_one(homes: &Homes, path: &Path, recorded: &[LinkRecord]) -> Plan {
    let want = Want { path: path.into(), source: "a".into(), ..Want::default() };
    let input = Input {
        home: &homes.home,
        repo: &homes.repo,
        want: &[want],
        clean: &[],
        recorded,
        skills: false,
    };
    plan(&input).unwrap()
}

#[cfg(unix)]
#[test]
fn a_path_that_cannot_be_looked_at_fails_and_keeps_its_record() {
    use std::os::unix::fs::PermissionsExt;

    let homes = homes();
    let closed = homes.home.join("closed");
    fs::create_dir(&closed).unwrap();
    let path = closed.join("link");
    fs::set_permissions(&closed, fs::Permissions::from_mode(0o000)).unwrap();
    if fs::symlink_metadata(&path).is_err_and(|error| error.kind() == ErrorKind::NotFound) {
        return; // root may look anywhere
    }
    let record = LinkRecord { path: path.clone(), source: homes.repo.join("b"), moved_to: None };
    let recorded = [record];
    let input = Input {
        home: &homes.home,
        repo: &homes.repo,
        want: &[],
        clean: std::slice::from_ref(&closed),
        recorded: &recorded,
        skills: false,
    };
    let outcomes =
        [plan_one(&homes, &path, &recorded).execute(true), plan(&input).unwrap().execute(true)];
    let looked =
        [inspect(&path, &homes.repo, true).is_err(), rig_native::links::Seen::at(&path).is_err()];
    fs::set_permissions(&closed, fs::Permissions::from_mode(0o755)).unwrap();
    assert_eq!(looked, [true, true]);
    for (outcomes, failures) in outcomes.iter().zip([1, 2]) {
        assert_eq!(outcomes.iter().filter(|outcome| outcome.error().is_some()).count(), failures);
        assert_eq!(records(false, outcomes, &recorded), recorded);
    }
}

#[cfg(unix)]
#[test]
fn a_link_whose_target_cannot_be_followed_is_the_owners_and_stops_nothing() {
    use std::os::unix::fs::PermissionsExt;

    let homes = homes();
    let closed = homes.home.join("closed");
    fs::create_dir_all(closed.join("in")).unwrap();
    let (foreign, dead) = (homes.home.join("foreign"), homes.home.join("dead"));
    symlink(&closed.join("in/x"), &foreign).unwrap();
    symlink(&homes.repo.join("gone"), &dead).unwrap();
    fs::set_permissions(&closed, fs::Permissions::from_mode(0o000)).unwrap();
    if fs::symlink_metadata(closed.join("in")).is_ok() {
        return; // root may look anywhere
    }
    let input = Input {
        home: &homes.home,
        repo: &homes.repo,
        want: &[],
        clean: std::slice::from_ref(&homes.home),
        recorded: &[],
        skills: false,
    };
    let cleaned = plan(&input).unwrap().execute(false);
    let found = inspect(&foreign, &homes.repo, false);
    let wanted = plan_one(&homes, &foreign, &[]).execute(true);
    fs::set_permissions(&closed, fs::Permissions::from_mode(0o755)).unwrap();
    assert!(cleaned.iter().all(|outcome| outcome.error().is_none()), "{cleaned:?}");
    assert!(fs::symlink_metadata(&dead).is_err(), "the dead link stayed");
    assert_eq!(found.unwrap(), Found::OtherLink(closed.join("in/x")));
    assert!(wanted[0].replaced, "{wanted:?}");
}

#[cfg(target_os = "linux")]
#[test]
fn names_that_are_not_text_are_told_apart_and_never_recorded() {
    use std::ffi::OsStr;
    use std::os::unix::ffi::OsStrExt;

    let homes = homes();
    let [one, two] = [b"\xff", b"\xfe"].map(|name| homes.repo.join(OsStr::from_bytes(name)));
    fs::write(&one, "one").unwrap();
    fs::write(&two, "two").unwrap();
    let link = homes.home.join("link");
    rig_native::links::make(&link, &one).unwrap();
    assert_eq!(target(&link).unwrap(), Some(one));
    assert_ne!(target(&link).unwrap(), Some(two));

    let path = homes.home.join(OsStr::from_bytes(b"\xff"));
    let outcomes = plan_one(&homes, &path, &[]).execute(true);
    assert!(matches!(outcomes[0].error(), Some(LinkError::NotText(_))), "{outcomes:?}");
    assert!(fs::symlink_metadata(&path).is_err(), "a link was made that no record can hold");

    rig_native::links::make(&path, &homes.repo.join("a")).unwrap();
    let outcomes = plan_one(&homes, &path, &[]).execute(true);
    assert!(matches!(outcomes[0].entry.action, Action::InPlace), "{outcomes:?}");
    assert_eq!((outcomes[0].error().is_none(), records(false, &outcomes, &[])), (true, vec![]));
}

#[test]
fn a_yes_covers_only_what_the_question_was_about() {
    let homes = homes();
    let path = homes.home.join("file");
    fs::write(&path, "asked about").unwrap();
    let asked = plan_one(&homes, &path, &[]);
    fs::write(homes.home.join("new"), "came later").unwrap();
    fs::rename(homes.home.join("new"), &path).unwrap();
    let mut again = plan_one(&homes, &path, &[]);
    again.entries[0].seen = asked.entries[0].seen.clone();
    let outcomes = again.execute(true);
    assert!(!outcomes[0].replaced && outcomes[0].error().is_none(), "{outcomes:?}");
    assert!(matches!(outcomes[0].entry.action, Action::InTheWay(Found::RealFile)));
    assert_eq!(fs::read_to_string(&path).unwrap(), "came later");

    let outcomes = plan_one(&homes, &path, &[]).execute(true);
    assert_eq!(fs::read_to_string(outcomes[0].moved.as_ref().unwrap()).unwrap(), "came later");
    assert_eq!(fs::read_to_string(&path).unwrap(), "a");
}

#[test]
fn what_is_in_the_way_moves_to_the_place_that_was_chosen_or_stays() {
    let homes = homes();
    let path = homes.home.join("file");
    fs::write(&path, "agreed").unwrap();
    let mut plan = plan_one(&homes, &path, &[]);
    plan.entries[0].choose_backup().unwrap();
    let backup = plan.entries[0].backup.clone();
    fs::write(&backup, "came later").unwrap();
    let outcomes = plan.execute(true);
    assert!(outcomes[0].error().is_some(), "{outcomes:?}");
    assert_eq!(fs::read_to_string(&path).unwrap(), "agreed");
    assert_eq!(fs::read_to_string(&backup).unwrap(), "came later");
    assert_eq!(fs::read_dir(&homes.home).unwrap().count(), 2);
}

fn plan_removal(homes: &Homes, clean: &[PathBuf], recorded: &[LinkRecord]) -> Plan {
    let (home, repo) = (&homes.home, &homes.repo);
    plan(&Input { home, repo, want: &[], clean, recorded, skills: false }).unwrap()
}

#[test]
fn a_link_that_changed_after_it_was_found_in_place_is_not_recorded() {
    let homes = homes();
    let path = homes.home.join("link");
    rig_native::links::make(&path, &homes.repo.join("a")).unwrap();
    let plan = plan_one(&homes, &path, &[]);
    fs::remove_file(&path).unwrap();
    rig_native::links::make(&path, &homes.repo.join("b")).unwrap();
    let outcomes = plan.execute(true);
    assert_eq!(records(false, &outcomes, &[]), []);
    assert_eq!(target(&path).unwrap(), Some(homes.repo.join("b")));
}

#[test]
fn a_source_that_appears_after_the_plan_is_still_reported_as_missing() {
    let homes = homes();
    let path = homes.home.join("link");
    fs::remove_file(homes.repo.join("a")).unwrap();
    let plan = plan_one(&homes, &path, &[]);
    fs::write(homes.repo.join("a"), "back").unwrap();
    let outcomes = plan.execute(true);
    assert!(matches!(outcomes[0].error(), Some(LinkError::SourceMissing(_))), "{outcomes:?}");
}

#[test]
fn a_dead_link_that_leads_somewhere_again_is_not_cleaned_up() {
    let homes = homes();
    let path = homes.home.join("link");
    symlink(&homes.repo.join("gone"), &path).unwrap();
    let plan = plan_removal(&homes, std::slice::from_ref(&homes.home), &[]);
    assert!(matches!(plan.entries[0].action, Action::RemoveDead));
    fs::write(homes.repo.join("gone"), "back").unwrap();
    assert!(plan.execute(true).is_empty());
    assert_eq!(fs::read_to_string(&path).unwrap(), "back");
}

#[test]
fn a_recorded_dead_link_that_leads_somewhere_again_goes_with_its_record() {
    let homes = homes();
    let (path, source) = (homes.home.join("link"), homes.repo.join("gone"));
    symlink(&source, &path).unwrap();
    let recorded = [LinkRecord { path: path.clone(), source: source.clone(), moved_to: None }];
    let plan = plan_removal(&homes, std::slice::from_ref(&homes.home), &recorded);
    fs::write(&source, "back").unwrap();
    let outcomes = plan.execute(false);
    assert!(outcomes.len() == 1 && outcomes[0].removed, "{outcomes:?}");
    assert!(fs::symlink_metadata(&path).is_err(), "the link stayed without a record");
    assert_eq!(records(false, &outcomes, &recorded), []);
}

#[test]
fn a_recorded_dead_link_in_a_folder_to_clean_gives_back_what_it_replaced() {
    let homes = homes();
    let (path, copy) = (homes.home.join("link"), homes.home.join("copy"));
    let source = homes.repo.join("gone");
    symlink(&source, &path).unwrap();
    fs::write(&copy, "the owner's").unwrap();
    let record = LinkRecord { path: path.clone(), source, moved_to: Some(copy) };
    let outcomes =
        plan_removal(&homes, std::slice::from_ref(&homes.home), &[record]).execute(false);
    assert_eq!(outcomes[0].copy, Some(GivenBack::Restored), "{outcomes:?}");
    assert_eq!(fs::read_to_string(&path).unwrap(), "the owner's");
}

#[test]
fn a_copy_stays_below_a_file_and_keeps_its_record_while_its_folder_is_missing() {
    let homes = homes();
    let (folder, copy) = (homes.home.join("dir"), homes.home.join("copy"));
    fs::write(&copy, "the owner's").unwrap();
    let recorded = [LinkRecord {
        path: folder.join("sub"),
        source: homes.repo.join("a"),
        moved_to: Some(copy.clone()),
    }];
    let outcomes = plan_removal(&homes, &[], &recorded).execute(false);
    assert!(outcomes[0].error().is_some(), "{outcomes:?}");
    assert_eq!(records(false, &outcomes, &recorded), recorded);

    fs::write(&folder, "a file").unwrap();
    let plan = plan_removal(&homes, &[], &recorded);
    assert!(matches!(plan.entries[0].action, Action::MoveBack));
    let outcomes = plan.execute(false);
    assert!(outcomes[0].error().is_none(), "{outcomes:?}");
    assert_eq!(outcomes[0].copy, Some(GivenBack::Kept));
    assert_eq!(fs::read_to_string(&copy).unwrap(), "the owner's");
}

#[cfg(windows)]
#[test]
fn a_folder_link_is_a_junction_that_leads_and_goes_like_a_link() {
    let homes = homes();
    let (junction, source) = (homes.home.join("folder"), homes.repo.join("folder"));
    fs::write(source.join("file"), "text").unwrap();
    rig_native::links::make(&junction, &source).unwrap();
    assert_eq!(fs::read_to_string(junction.join("file")).unwrap(), "text");
    assert_eq!(target(&junction).unwrap(), Some(source.clone()));
    assert_eq!(canonical(&junction.join("new")).unwrap(), source.join("new"));
    assert!(in_repo(&junction.join("new"), &homes.repo).unwrap());

    // A relative link below a junction is read from where the junction is.
    symlink(Path::new(r"..\a"), &source.join("up")).unwrap();
    assert_eq!(target(&junction.join("up")).unwrap(), Some(homes.home.join("a")));

    let record = LinkRecord { path: junction.clone(), source, moved_to: None };
    let input = Input {
        home: &homes.home,
        repo: &homes.repo,
        want: &[],
        clean: &[],
        recorded: &[record],
        skills: false,
    };
    let outcomes = plan(&input).unwrap().execute(false);
    assert!(outcomes[0].removed, "{outcomes:?}");
    assert!(fs::symlink_metadata(&junction).is_err());
    assert!(homes.repo.join("folder").join("file").exists(), "the source went with the junction");
}
