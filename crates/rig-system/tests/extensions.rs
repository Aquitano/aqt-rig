#![cfg(unix)]
#![allow(clippy::panic, clippy::unwrap_used)]

mod support;

use std::collections::BTreeMap;
use std::ffi::OsString;
use std::fmt::Write as _;
use std::fs;
use std::io::Write;
use std::os::unix::fs::PermissionsExt;
use std::path::{Path, PathBuf};
use std::process::{Command, Stdio};
use std::sync::Arc;
use std::time::{Duration, UNIX_EPOCH};

use rig_native::process::{find, tool_path};
use rig_native::records::StateFolder;
use rig_state::{Event, Extensions, Moment};
use rig_system::{
    Call, CallError, ExtensionRun, NodeSearch, Programs, SystemPrograms, install_extensions,
};
use rig_tools::{Environment, Interrupt};
use serde_json::{Value, json};

fn git(folder: &Path, args: &[&str], input: &[u8]) -> String {
    let mut git = Command::new("git");
    git.arg("-C").arg(folder).args(args);
    let names = std::env::vars_os().map(|(name, _)| name);
    for name in names.filter(|name| name.to_string_lossy().starts_with("GIT_")) {
        git.env_remove(name);
    }
    let mut git = git.stdin(Stdio::piped()).stdout(Stdio::piped()).spawn().unwrap();
    git.stdin.take().unwrap().write_all(input).unwrap();
    let output = git.wait_with_output().unwrap();
    assert!(output.status.success(), "git {args:?}");
    String::from_utf8(output.stdout).unwrap().trim().to_owned()
}

fn files(root: &Path, folder: &Path, found: &mut BTreeMap<String, String>) {
    for entry in fs::read_dir(folder).unwrap() {
        let path = entry.unwrap().path();
        if path.is_dir() {
            files(root, &path, found);
        } else {
            let mode = fs::metadata(&path).unwrap().permissions().mode() & 0o777;
            let mode = if mode == 0o700 { "-rwx------" } else { "-rw-------" };
            let name = path.strip_prefix(root).unwrap().to_str().unwrap().to_owned();
            found.insert(name, format!("{mode} {}", fs::read_to_string(&path).unwrap()));
        }
    }
}

fn installed(folder: &StateFolder) -> Option<(Extensions, BTreeMap<String, String>)> {
    let installed = rig_state::load(folder).unwrap().extensions?;
    let at = folder.path().join("extensions").join(&installed.folder);
    let mut found = BTreeMap::new();
    files(&at, &at.join("extensions"), &mut found);
    Some((installed, found))
}
/// Changes an install, which gets it and a copy of it elsewhere.
type Drift = fn(&Path, &Path);

#[test]
fn a_changed_install_is_repaired_even_when_the_commit_is_unchanged() {
    use std::os::unix::fs::symlink;
    const ENTRY: &str = "extensions/a/index.ts";
    const HELPER: &str = "extensions/lib/helper.ts";
    let drifts: [(&str, bool, Drift); 10] = [
        ("extra entry point", false, |install, _| {
            fs::write(install.join("extensions/lib/index.ts"), "// extra").unwrap();
        }),
        ("empty", false, |install, _| fs::write(install.join(ENTRY), "").unwrap()),
        ("other text", false, |install, _| fs::write(install.join(HELPER), "// hElper").unwrap()),
        ("gone", false, |install, _| fs::remove_file(install.join(HELPER)).unwrap()),
        ("a link", false, |install, elsewhere| {
            fs::remove_file(install.join(ENTRY)).unwrap();
            symlink(elsewhere.join(ENTRY), install.join(ENTRY)).unwrap();
        }),
        ("a linked folder", false, |install, elsewhere| {
            fs::remove_dir_all(install.join("extensions/lib")).unwrap();
            symlink(elsewhere.join("extensions/lib"), install.join("extensions/lib")).unwrap();
        }),
        ("a linked helper", false, |install, elsewhere| {
            fs::remove_dir_all(install.join(".rig")).unwrap();
            symlink(elsewhere.join(".rig"), install.join(".rig")).unwrap();
        }),
        ("a folder", false, |install, _| {
            fs::remove_file(install.join(HELPER)).unwrap();
            fs::create_dir(install.join(HELPER)).unwrap();
        }),
        ("no script", false, |install, _| {
            let mode = fs::Permissions::from_mode(0o600);
            fs::set_permissions(install.join("extensions/lib/run.sh"), mode).unwrap();
        }),
        ("nothing", true, |_, _| {}),
    ];
    let root = tempfile::tempdir().unwrap();
    let repo = root.path().join("repo");
    fs::create_dir(&repo).unwrap();
    git(&repo, &["init", "-q", "-b", "main"], b"");
    let mut stream = String::new();
    for (mark, more) in [
        "M 100644 inline rig.yaml\ndata 0\n\nM 100644 inline extensions/a/index.ts\ndata 6\n// one\nM 100644 inline extensions/lib/helper.ts\ndata 9\n// helper\nM 100755 inline extensions/lib/run.sh\ndata 9\n#!/bin/sh\n",
        "from refs/heads/c0\nM 100644 inline README\ndata 1\nx\n",
    ]
    .iter()
    .enumerate()
    {
        write!(stream, "commit refs/heads/c{mark}\ncommitter a <a@b.c> 1 +0000\ndata 1\nx\n{more}\n").unwrap();
    }
    git(&repo, &["fast-import", "--quiet"], stream.as_bytes());
    let commits = ["c0", "c1"].map(|branch| git(&repo, &["rev-parse", branch], b""));

    for (at, (name, stays, change)) in drifts.into_iter().enumerate() {
        for commit in &commits {
            let home = root.path().join(format!("{at}-{commit}"));
            let folder = StateFolder::of(&home);
            let install = |commit: &str| {
                git(&repo, &["update-ref", "refs/heads/main", commit], b"");
                install_extensions(&folder, &repo, &|_| Ok("// helper".into())).unwrap();
                installed(&folder).unwrap()
            };
            let (before, files) = install(&commits[0]);
            let current = folder.path().join("extensions").join(&before.folder);
            let elsewhere = home.join("elsewhere");
            assert!(
                Command::new("cp")
                    .arg("-R")
                    .args([&current, &elsewhere])
                    .status()
                    .unwrap()
                    .success()
            );
            change(&current, &elsewhere);
            let (after, repaired) = install(commit);
            assert_eq!(after.folder == before.folder, stays, "{name}");
            assert_eq!(repaired, files, "{name}");
            assert_eq!(after.commit, *commit);
            assert_eq!(install(commit).0.folder, after.folder);
        }
    }
}
#[test]
fn a_checkout_that_cannot_be_read_keeps_the_install() {
    let root = tempfile::tempdir().unwrap();
    let repo = root.path().join("repo");
    fs::create_dir_all(repo.join("inner")).unwrap();
    git(&repo, &["init", "-q", "-b", "main"], b"");
    let folder = StateFolder::of(&root.path().join("home"));
    let install = |repo: &Path| install_extensions(&folder, repo, &|_| Ok("// helper".into()));
    // A branch without a commit, and a folder inside another checkout.
    install(&repo).unwrap();
    install(&repo.join("inner")).unwrap();
    assert!(!folder.path().exists());
    let file =
        "M 100644 inline extensions/a/index.ts\ndata 1\nx\nM 100644 inline rig.yaml\ndata 0\n";
    let commit =
        format!("commit refs/heads/main\ncommitter a <a@b.c> 1 +0000\ndata 1\nx\n{file}\n");
    git(&repo, &["fast-import", "--quiet"], commit.as_bytes());
    install(&repo).unwrap();
    let before = installed(&folder);
    assert!(before.is_some());
    let branch = repo.join(".git/refs/heads/main");
    for (broken, why) in
        [("ab".repeat(20) + "\n", "is not in the repo"), ("x\n".into(), "read the commit")]
    {
        fs::write(&branch, broken).unwrap();
        let error = install(&repo).unwrap_err().to_string();
        assert!(error.contains(why), "{error}");
        assert_eq!(installed(&folder), before);
    }

    // A commit that has the paths, in a store that lost what is there.
    fs::remove_file(&branch).unwrap();
    let commit =
        commit.replace("ndata 1\nx\nM", "ndata 1\ny\nM") + "M 100644 inline rig.yaml\ndata 1\n\n";
    git(&repo, &["fast-import", "--quiet"], commit.as_bytes());
    for path in ["extensions", "rig.yaml"] {
        let object = git(&repo, &["rev-parse", &format!("HEAD:{path}")], b"");
        let (start, rest) = object.split_at(2);
        let object = repo.join(".git/objects").join(start).join(rest);
        let away = root.path().join("away");
        fs::rename(&object, &away).unwrap();
        assert!(install(&repo).is_err(), "{path}");
        assert_eq!(installed(&folder), before, "{path}");
        fs::rename(&away, &object).unwrap();
    }
    install(&repo).unwrap();
    assert_ne!(installed(&folder), before);
}

/// A node that is `version` and writes down how it was started.
fn node(at: &Path, version: &str) {
    let script = format!(
        r#"#!/bin/sh
{{ echo "$(basename "$PWD") $*"; env | grep -E '^(PATH|HOME|DOTFILES|AQT_RIG_EVENT|MISE_AUTO_INSTALL|MISE_NOT_FOUND_AUTO_INSTALL|KEPT|OP_TOKEN)=' | sort; }} >> "$HOME/log"
if [ "$1" = --version ]; then {version}; exit; fi
cat >> "$HOME/log"
echo "said by $(basename "$PWD")"
case "$(basename "$PWD")" in
bad) printf 'x.ts:3\n\nError:   no\thub\n    at x.ts:3 {{\n  code: 1\n}}\n\nNode.js v24.1.0\n' >&2; exit 3 ;;
quiet) exit 4 ;;
esac
"#
    );
    fs::create_dir_all(at.parent().unwrap()).unwrap();
    fs::write(at, script).unwrap();
    fs::set_permissions(at, fs::Permissions::from_mode(0o755)).unwrap();
}

/// A home with three extensions, a folder of helpers and the nodes of a case.
fn home(home: &Path, on_path: Option<&str>, own: Option<&str>) -> Value {
    let folder = StateFolder::of(home);
    let at = folder.path().join("extensions").join("live").join("extensions");
    for file in ["bad/index.ts", "good/index.ts", "quiet/index.ts", "lib/x.ts", "Upper/index.ts"] {
        fs::create_dir_all(at.join(file).parent().unwrap()).unwrap();
        fs::write(at.join(file), "").unwrap();
    }
    rig_state::update(&folder, |state| state.extensions = Some(Extensions::new("c0", "live")))
        .unwrap();
    // An empty folder on the tool path hides no node of this machine: PATH has none.
    fs::create_dir_all(home.join(".local/bin")).unwrap();
    if let Some(version) = on_path {
        node(&home.join(".local/bin/node"), version);
    }
    let own_at = home.join("own/node");
    if let Some(version) = own {
        node(&own_at, version);
    }
    json!({ "Home": home, "Own": own.map(|_| own_at) })
}

/// The programs of a home. Homebrew's folder is first on the tool path of macOS, where a Node would
/// hide the ones of a case.
struct WithoutHomebrew {
    programs: SystemPrograms,
    path: OsString,
}

const HOMEBREW: &str = "/opt/homebrew/bin:";

impl WithoutHomebrew {
    fn new(home: &Path, interrupt: Interrupt) -> Self {
        let path = tool_path(home, |name| environment().get(name));
        let path = path.to_str().unwrap().replacen(HOMEBREW, "", 1).into();
        Self { programs: SystemPrograms::new(home.into(), environment(), interrupt), path }
    }
}

impl Programs for WithoutHomebrew {
    fn find(&self, program: &str) -> Option<PathBuf> {
        find(program.as_ref(), &self.path, |name| environment().get(name))
    }

    fn run(&self, call: &Call<'_>) -> Result<Vec<u8>, CallError> {
        self.programs.run(call)
    }
}

fn environment() -> Environment {
    let variables = [("PATH", "/usr/bin:/bin"), ("KEPT", "1"), ("OP_TOKEN", "s3cret")];
    variables
        .map(|(name, value)| (OsString::from(name), OsString::from(value)))
        .into_iter()
        .collect()
}

fn at() -> Moment {
    Moment::in_zone(UNIX_EPOCH + Duration::from_secs(1_790_000_000), &jiff::tz::TimeZone::UTC)
}

/// UTC, whatever zone this machine is in.
#[test]
fn no_extension_starts_after_an_interrupt() {
    let root = tempfile::tempdir().unwrap();
    let case = home(root.path(), Some("echo v24.1.0"), None);
    let interrupt = Interrupt::default();
    let programs = WithoutHomebrew::new(root.path(), interrupt.clone());
    let folder = StateFolder::of(root.path());
    let raised = interrupt.clone();
    let run = ExtensionRun {
        node: NodeSearch {
            programs: &programs,
            folder: &folder,
            home: Path::new(case["Home"].as_str().unwrap()),
            repo: Path::new("/the/repo"),
            own: None,
        },
        events: &[Event::Sync],
        status: b"{}",
        now: &at,
        // The first one is stopped once it speaks.
        output: Arc::new(move |_, _| raised.raise()),
    };
    assert!(programs.find("node").is_some());
    let errors: Vec<_> = run.run().unwrap().into_iter().map(|failed| failed.error).collect();
    let log = fs::read_to_string(root.path().join("log")).unwrap();
    assert!(!log.contains("good index.ts") && !log.contains("quiet"), "{log}");
    assert_eq!(errors[1..], ["interrupted before it started"; 2]);
}
