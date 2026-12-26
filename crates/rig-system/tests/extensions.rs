//! Installs the extensions of a random history and runs them with a node that writes down how it was
//! started, and compares both with Go.
#![cfg(unix)]
#![allow(clippy::panic, clippy::unwrap_used)]

mod support;

use std::collections::{BTreeMap, HashMap};
use std::ffi::OsString;
use std::fmt::Write as _;
use std::fs;
use std::io::Write;
use std::os::unix::fs::PermissionsExt;
use std::path::{Path, PathBuf};
use std::process::{Command, Stdio};
use std::sync::{Arc, Mutex};
use std::time::{Duration, UNIX_EPOCH};

use rig_native::process::{Stream, find, tool_path};
use rig_native::records::StateFolder;
use rig_state::{Event, Extensions, Moment};
use rig_system::{
    Call, CallError, ExtensionRun, NodeSearch, Programs, SystemPrograms, has_extension,
    install_extensions,
};
use rig_tools::{Environment, Interrupt};
use serde_json::{Value, json};
use support::Dice;

const COMMITS: usize = 70;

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

fn repo(root: &Path, dice: &mut Dice) -> (PathBuf, Vec<String>) {
    let repo = root.join("repo");
    fs::create_dir(&repo).unwrap();
    git(&repo, &["init", "-q", "-b", "main"], b"");
    let mut stream = String::new();
    for commit in 1..=COMMITS {
        write!(stream, "commit refs/heads/c{commit:03}\nmark :{commit}\n").unwrap();
        write!(stream, "committer a <a@example.test> 1790000000 +0000\ndata 1\nx\n").unwrap();
        if commit > 1 {
            writeln!(stream, "from :{}", commit - 1).unwrap();
        } else {
            stream += "M 100644 inline rig.yaml\ndata 0\n\n";
        }
        let file = |mode: &str, path: &str, text: &str| {
            format!("M {mode} inline {path}\ndata {}\n{text}\n", text.len())
        };
        let text = dice.one(&["// one", "// two\n", "// three\r\n"]);
        stream += &match dice.below(16) {
            0..=4 => file("100644", "notes.md", &commit.to_string()),
            5 | 6 => file("100644", "extensions/hello/index.ts", text),
            7 => file("100644", "extensions/b-2/index.ts", text),
            8 => file("100644", "extensions/lib/format.ts", text),
            9 => file("100755", "extensions/hello/run.sh", text),
            10 => file("120000", "extensions/link", "hello"),
            11 => "D extensions/link\n".into(),
            12 => "D extensions\n".into(),
            13 => file(
                "100644",
                "rig.yaml",
                dice.one(&["nope: 1\n", "sync: 1\n", "sync:\n  branch: x\n"]),
            ),
            14 => file("100644", "rig.yaml", ""),
            _ => dice.one(&["D rig.yaml\n", "M 100644 inline rig.yaml\ndata 0\n\n"]).into(),
        };
        stream.push('\n');
    }
    git(&repo, &["fast-import", "--quiet"], stream.as_bytes());
    let commits = git(&repo, &["for-each-ref", "--format=%(objectname)", "refs/heads"], b"");
    (repo, commits.lines().map(str::to_owned).collect())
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

fn ask(repo: &Path, home: &Path, commits: &[String]) -> Vec<Value> {
    ask_each(repo, &[(home.into(), commits.to_vec())]).remove(0)
}

fn ask_each(repo: &Path, homes: &[(PathBuf, Vec<String>)]) -> Vec<Vec<Value>> {
    let homes: Vec<_> =
        homes.iter().map(|(home, commits)| json!({ "Home": home, "Commits": commits })).collect();
    let asked = json!({ "Repo": repo, "Homes": homes }).to_string();
    let go = rig_oracle::ask("./internal/extensions", "TestOracleInstalls", asked.as_bytes());
    serde_json::from_slice(&go).unwrap()
}

#[test]
fn each_commit_installs_what_go_installs_and_the_same_folder_is_never_installed_again() {
    let root = tempfile::tempdir().unwrap();
    let mut dice = Dice(1);
    let (repo, commits) = repo(root.path(), &mut dice);
    let homes = ["go", "rust"].map(|name| root.path().join(name));
    let go = ask(&repo, &homes[0], &commits);
    assert_eq!(go.len(), COMMITS);
    // The helper has types for the files beside it.
    let helpers: HashMap<String, String> = go
        .iter()
        .map(|go| (go["Files"].to_string(), go["Helper"].as_str().unwrap().to_owned()))
        .collect();
    let helper = |install: &Path| {
        let mut found = BTreeMap::new();
        files(install, &install.join("extensions"), &mut found);
        helpers.get(&json!(found).to_string()).cloned().ok_or_else(|| "no helper".to_owned())
    };
    let folder = StateFolder::of(&homes[1]);
    let (mut errors, mut kept, mut moved) = (0, 0, 0);
    let mut last: Option<(Extensions, BTreeMap<String, String>)> = None;
    for (commit, go) in commits.iter().zip(&go) {
        git(&repo, &["update-ref", "refs/heads/main", commit], b"");
        let error = install_extensions(&folder, &repo, &helper).err();
        let error = error.map(|error| error.to_string()).unwrap_or_default();
        let now = installed(&folder);
        let rust = json!({
            "Error": error, "Has": has_extension(&repo).unwrap(),
            "Commit": now.as_ref().map(|(now, _)| now.commit.as_str()).unwrap_or_default(),
            "Files": now.as_ref().map(|(_, files)| files.clone()).unwrap_or_default(),
        });
        for part in ["Error", "Has", "Commit", "Files"] {
            assert_eq!(rust[part], go[part], "{part} at {commit}");
        }
        errors += usize::from(!error.is_empty());
        if let (Some((before, had)), Some((now, has))) = (&last, &now)
            && before.commit != now.commit
        {
            assert_eq!(had == has, before.folder == now.folder, "{commit}");
            if had == has { kept += 1 } else { moved += 1 }
        }
        last = now;
    }
    println!("{errors} errors, {kept} kept, {moved} new installs");
    assert!(errors >= 5 && kept >= 10 && moved >= 5);

    // Each program takes the install of the other for its own.
    let at = commits.iter().zip(&go).rfind(|(commit, go)| go["Commit"] == ***commit).unwrap().0;
    let one = std::slice::from_ref(at);
    ask(&repo, &homes[0], one);
    git(&repo, &["update-ref", "refs/heads/main", at], b"");
    install_extensions(&folder, &repo, &helper).unwrap();
    let folders = || homes.each_ref().map(|home| installed(&StateFolder::of(home)).unwrap().0);
    let before = folders();
    let taken_over = StateFolder::of(&homes[0]);
    let left = taken_over.path().join("extensions").join("left by a run that was cut off");
    fs::create_dir(&left).unwrap();
    install_extensions(&taken_over, &repo, &helper).unwrap();
    assert!(!left.exists());
    ask(&repo, &homes[1], one);
    assert_eq!(folders(), before);
}

/// Changes an install, which gets it and a copy of it elsewhere.
type Drift = fn(&Path, &Path);

#[test]
fn an_install_that_changed_on_disk_is_made_again_when_go_makes_it_again() {
    use std::os::unix::fs::symlink;
    const ENTRY: &str = "extensions/a/index.ts";
    const HELPER: &str = "extensions/lib/helper.ts";
    let drifts: [(&str, bool, Drift); 9] = [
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
    let mut cases = Vec::new();
    for (at, drift) in drifts.into_iter().enumerate() {
        for commit in &commits {
            let homes = ["go", "rust"].map(|who| root.path().join(format!("{who}-{at}-{commit}")));
            cases.push((drift, commit, homes));
        }
    }
    // Go writes both installs, so each program is asked about the same one.
    let homes = cases.iter().flat_map(|(_, _, homes)| homes);
    let homes: Vec<_> = homes.map(|home| (home.clone(), commits[..1].to_vec())).collect();
    let first: Vec<_> = ask_each(&repo, &homes).into_iter().flatten().collect();
    for (((_, _, change), _, homes), first) in cases.iter().zip(first.chunks(2)) {
        for (home, first) in homes.iter().zip(first) {
            let install = StateFolder::of(home).path().join("extensions");
            let install = install.join(first["Folder"].as_str().unwrap());
            let elsewhere = home.join("elsewhere");
            let copied = Command::new("cp").arg("-R").args([&install, &elsewhere]).status();
            assert!(copied.unwrap().success());
            change(&install, &elsewhere);
        }
    }
    let homes = cases.iter().map(|(_, commit, [home, _])| (home.clone(), vec![(*commit).clone()]));
    let go = ask_each(&repo, &homes.collect::<Vec<_>>());
    for ((((name, stays, _), commit, homes), first), go) in
        cases.iter().zip(first.chunks(2)).zip(go.iter().flatten())
    {
        assert_eq!(go["Folder"] == first[0]["Folder"], *stays, "{name} at {commit} in Go");
        assert_eq!(go["Files"], first[0]["Files"], "{name} at {commit} in Go");
        git(&repo, &["update-ref", "refs/heads/main", commit], b"");
        let folder = StateFolder::of(&homes[1]);
        let helper = first[1]["Helper"].as_str().unwrap();
        let mut last = None;
        for _ in 0..2 {
            install_extensions(&folder, &repo, &|_| Ok(helper.into())).unwrap();
            let (now, files) = installed(&folder).unwrap();
            assert_eq!(json!(files), go["Files"], "{name} at {commit}");
            assert_eq!(now.commit, **commit, "{name} at {commit}");
            assert_eq!(
                now.folder == first[1]["Folder"].as_str().unwrap(),
                *stays,
                "{name} at {commit}"
            );
            assert!(last.is_none_or(|last| last == now.folder), "{name} at {commit}");
            last = Some(now.folder);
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
    Moment::in_zone(UNIX_EPOCH + Duration::from_secs(1_790_000_000), &rig_zone())
}

/// UTC, whatever zone this machine is in.
fn rig_zone() -> jiff::tz::TimeZone {
    jiff::tz::TimeZone::UTC
}

#[test]
fn extensions_start_with_the_node_input_and_variables_of_go() {
    let root = tempfile::tempdir().unwrap();
    let bare = WithoutHomebrew::new(root.path(), Interrupt::default());
    // The tool path has folders of the system too.
    let has_node = bare.find("node").is_some();
    let (new, old, broken) = ("echo v24.1.0", "echo v20.0.0", "echo no >&2; exit 1");
    let cases = [
        (Some(new), None),
        (Some(old), None),
        (Some(old), Some(new)),
        (Some(old), Some(old)),
        (Some(broken), None),
        (None, None),
        (None, Some(new)),
    ];
    let cases: Vec<_> =
        cases.into_iter().filter(|(on_path, _)| on_path.is_some() || !has_node).collect();
    let homes = |who: &str| {
        let home_of = |(n, (on_path, own)): (usize, &(Option<&str>, Option<&str>))| {
            home(&root.path().join(format!("{who}{n}")), *on_path, *own)
        };
        cases.iter().enumerate().map(home_of).collect::<Vec<_>>()
    };
    let (go_homes, rust_homes) = (homes("g"), homes("r"));
    let asked = serde_json::to_vec(&go_homes).unwrap();
    let go = rig_oracle::ask("./internal/extensions", "TestOracleRuns", &asked);
    let go: Vec<String> = serde_json::from_slice(&go).unwrap();
    assert_eq!(go.len(), cases.len());
    for ((go, go_home), rust_home) in go.iter().zip(&go_homes).zip(&rust_homes) {
        let home = Path::new(rust_home["Home"].as_str().unwrap());
        let folder = StateFolder::of(home);
        let programs = WithoutHomebrew::new(home, Interrupt::default());
        let said = Arc::new(Mutex::new(Vec::new()));
        let heard = Arc::clone(&said);
        let run = ExtensionRun {
            node: NodeSearch {
                programs: &programs,
                folder: &folder,
                home,
                repo: Path::new("/the/repo"),
                own: rust_home["Own"].as_str().map(Path::new),
            },
            events: &[Event::Sync, Event::Upgrade],
            status: b"{\"status\": 1}\n",
            now: &at,
            output: Arc::new(move |stream, bytes| {
                if stream == Stream::Stdout {
                    heard.lock().unwrap().extend_from_slice(bytes);
                }
            }),
        };
        let failed = run.run().unwrap();
        let hide = |text: &str| text.replace(home.to_str().unwrap(), "$HOME");
        let rust: Value = serde_json::from_str(&hide(&json!(failed).to_string())).unwrap();
        // Go writes a list nothing was added to as null.
        let go: Option<Value> = serde_json::from_str(go).unwrap();
        assert_eq!(rust, go.unwrap_or_else(|| json!([])));
        let log = |home: &str| {
            let log = fs::read_to_string(Path::new(home).join("log")).unwrap_or_default();
            log.replace(home, "$HOME").replace(HOMEBREW, "")
        };
        let go_log = log(go_home["Home"].as_str().unwrap());
        assert_eq!(log(home.to_str().unwrap()), go_log);
        assert!(!go_log.contains("s3cret"));
        let ran = go_log.contains("AQT_RIG_EVENT=upgrade");
        assert_eq!(String::from_utf8_lossy(&said.lock().unwrap()).contains("said by good"), ran);
        assert_eq!(failed.len(), if ran { 4 } else { 6 });
        let saved = rig_state::load(&folder).unwrap().extensions.unwrap().failed;
        assert_eq!(
            saved.iter().filter_map(|failure| failure.read()).collect::<Vec<_>>(),
            failed.iter().collect::<Vec<_>>()
        );
    }
}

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
