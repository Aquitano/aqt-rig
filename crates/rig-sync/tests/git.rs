//! Git checkout, signature and process behavior beyond the numbered sync scenarios.

#![allow(clippy::unwrap_used)]
#![cfg(target_os = "linux")]

use std::collections::BTreeMap;
use std::ffi::{OsStr, OsString};
use std::fs;
use std::io::{BufRead, BufReader, Write};
use std::net::TcpListener;
use std::os::unix::ffi::OsStrExt;
use std::os::unix::fs::PermissionsExt;
use std::path::{Path, PathBuf};
use std::process::{Command, Stdio};
use std::sync::atomic::AtomicBool;
use std::sync::{Arc, Mutex};
use std::thread;
use std::time::{Duration, SystemTime};

use rig_native::process::{self, Limits, Terminal};
use rig_sync::{
    Attendance, Basis, Checkout, Code, Contents, Departure, Git, GitError, History, Host,
    NotVouched, Options, Published, Report, Revision, RevisionView, Scope, ShareCommit,
    SharedChange, State, Stopped, Surveyed, SyncSource, Update, Why, may_have_history, plan, run,
};
use tempfile::TempDir;

const SKILL: &str = "skills/own/SKILL.md";
const SKILL_FOLDER: &str = "skills/own";

fn command(folder: &Path, args: &[&str]) -> Command {
    let identity = ["-c", "user.name=test", "-c", "user.email=test@example.org"];
    let mut git = Command::new("git");
    git.arg("-C").arg(folder).args(identity).args(args);
    for (name, _) in std::env::vars_os().filter(|(name, _)| name.as_bytes().starts_with(b"GIT_")) {
        git.env_remove(name);
    }
    git
}

fn git(folder: &Path, args: &[&str]) -> String {
    // Another fork can briefly hold a writer to the freshly created Git wrapper.
    let limits = Limits { deadline: None, terminal: Terminal::Shared, output: usize::MAX };
    let output = process::run(command(folder, args), limits).unwrap();
    String::from_utf8_lossy(&output.stdout.kept).trim_end().to_owned()
}

fn write(path: &Path, content: impl AsRef<[u8]>) {
    fs::create_dir_all(path.parent().unwrap()).unwrap();
    fs::write(path, content).unwrap();
}

fn script(path: &Path, lines: &str) -> String {
    write(path, format!("#!/bin/sh\n{lines}\n"));
    fs::set_permissions(path, fs::Permissions::from_mode(0o755)).unwrap();
    path.to_str().unwrap().into()
}

/// A folder with a clone that has one skill and one config file, and the bare remote it follows.
struct World {
    folder: TempDir,
    root: PathBuf,
    remote: PathBuf,
}

impl World {
    fn new() -> Self {
        Self::named(OsStr::new("repo"))
    }

    fn named(name: &OsStr) -> Self {
        let folder = tempfile::tempdir().unwrap();
        let (root, remote) = (folder.path().join(name), folder.path().join("remote.git"));
        git(folder.path(), &["init", "-q", "--bare", "--initial-branch=main", "remote.git"]);
        fs::create_dir(&root).unwrap();
        git(&root, &["init", "-q", "--initial-branch=main"]);
        for (key, value) in [
            ("user.name", "test"),
            ("user.email", "test@example.org"),
            ("commit.gpgSign", "false"),
            // The config of whoever runs this could start a daemon here.
            ("core.fsmonitor", "false"),
            ("remote.origin.url", "../remote.git"),
            ("remote.origin.fetch", "+refs/heads/*:refs/remotes/origin/*"),
        ] {
            git(&root, &["config", key, value]);
        }
        write(&root.join(SKILL), "v1");
        write(&root.join("rig.yaml"), "");
        let world = Self { folder, root, remote };
        world.commit("base");
        git(&world.root, &["push", "-q", "-u", "origin", "main"]);
        world
    }

    fn path(&self, name: &str) -> PathBuf {
        self.folder.path().join(name)
    }

    fn commit(&self, message: &str) -> Revision {
        git(&self.root, &["add", "-A"]);
        git(&self.root, &["commit", "-q", "--no-gpg-sign", "--allow-empty", "-m", message]);
        self.head()
    }

    fn head(&self) -> Revision {
        Revision::new(git(&self.root, &["rev-parse", "HEAD"]))
    }

    fn config(&self, key: &str, value: &str) {
        git(&self.root, &["config", key, value]);
    }

    /// Gives the remote a commit, whose objects the clone does not have either.
    fn incoming(&self, path: &str, content: &str) {
        let other = tempfile::tempdir().unwrap();
        git(other.path(), &["clone", "-q", self.remote.to_str().unwrap(), "."]);
        write(&other.path().join(path), content);
        git(other.path(), &["add", "-A"]);
        git(other.path(), &["commit", "-q", "--no-gpg-sign", "-m", "incoming"]);
        git(other.path(), &["push", "-q", "origin", "main"]);
    }

    fn source(&self) -> Git {
        Git::new(self.root.clone(), "main".into(), Some("/usr/bin/ssh-keygen".into()))
    }

    fn sync(&self) -> Report {
        let stop = AtomicBool::new(false);
        run(&self.source(), &mut Skills::of(&self.root), &options(&self.root, &stop))
    }

    fn plan(&self, host: &mut Skills<'_>) -> Report {
        let stop = AtomicBool::new(false);
        plan(&self.source(), host, &options(&self.root, &stop))
    }

    fn record(&self, attendance: Attendance) -> Result<Revision, GitError> {
        self.record_path(SKILL_FOLDER, attendance)
    }

    fn record_path(&self, path: &str, attendance: Attendance) -> Result<Revision, GitError> {
        self.source().record(&self.head(), &path.into(), "record", attendance)
    }

    fn share(&self, attendance: Attendance) -> ShareCommit {
        let files = BTreeMap::from([("preferences/a.json".into(), b"{}".to_vec())]);
        self.source().share(&self.head(), &files, "share", attendance).unwrap()
    }

    /// What the owner has staged, changed or not added.
    fn status(&self) -> String {
        git(&self.root, &["status", "--porcelain", "-uall"])
    }
}

fn options<'a>(root: &'a Path, stop: &'a AtomicBool) -> Options<'a> {
    Options {
        root,
        machine: "pc",
        signers: None,
        now: SystemTime::now() + Duration::from_hours(1),
        publish: true,
        attendance: Attendance::Unattended,
        stop,
    }
}

struct Skills<'a> {
    root: &'a Path,
    activated: usize,
    changes: Vec<SharedChange>,
    /// What a dry run asks the planned revision for, and what it has there.
    wanted: &'a [&'a str],
    previewed: Option<(Revision, Vec<Option<Vec<u8>>>)>,
}

impl<'a> Skills<'a> {
    fn of(root: &'a Path) -> Self {
        Self { root, activated: 0, changes: Vec::new(), wanted: &[], previewed: None }
    }
}

impl Host for Skills<'_> {
    fn scope(&mut self) -> Result<Scope, Stopped> {
        Ok(Scope::read(self.root, vec!["skills".into()], Vec::new()).unwrap())
    }

    fn accepts(&mut self, _: Option<&[u8]>) -> Result<(), Stopped> {
        Ok(())
    }

    fn activate(&mut self, _: Option<&Revision>) -> Result<Vec<SharedChange>, Stopped> {
        self.activated += 1;
        Ok(std::mem::take(&mut self.changes))
    }

    fn preview(&mut self, at: Option<RevisionView<'_>>) -> Result<Vec<SharedChange>, Stopped> {
        let at = at.unwrap();
        let files = self.wanted.iter().map(|path| at.read(&(*path).into()));
        self.previewed = Some((at.revision().clone(), files.collect::<Result<_, _>>()?));
        Ok(std::mem::take(&mut self.changes))
    }
}

const CHILD: &str = "AQT_RIG_TEST_CHILD";

/// Runs `test` once more in a process of its own with these variables, since a test cannot change
/// its own environment safely. It is true in that process.
fn with_env(test: &str, env: &[(&str, &OsStr)]) -> bool {
    if std::env::var_os(CHILD).is_some() {
        return true;
    }
    let mut child = Command::new(std::env::current_exe().unwrap());
    child.args(["--exact", test, "--nocapture"]).env(CHILD, "1");
    child.env_remove("GIT_SSH_COMMAND").env_remove("GIT_SSH").envs(env.iter().copied());
    let output = child.stdin(Stdio::null()).output().unwrap();
    assert!(output.status.success(), "{}", String::from_utf8_lossy(&output.stderr));
    assert!(String::from_utf8_lossy(&output.stdout).contains("1 passed"), "no test {test}");
    false
}

/// A PATH where git is a script that runs `lines` with the arguments of git first.
fn wrapped_git(folder: &Path, lines: &str) -> OsString {
    let path = std::env::var_os("PATH").unwrap();
    let real = std::env::split_paths(&path).map(|dir| dir.join("git")).find(|git| git.exists());
    let real = real.unwrap();
    script(&folder.join("git"), &format!("{lines}\nexec '{}' \"$@\"", real.display()));
    let folders = std::iter::once(folder.to_path_buf()).chain(std::env::split_paths(&path));
    std::env::join_paths(folders).unwrap()
}

/// Git would commit the inner repository as an entry without its files.
#[test]
fn a_skill_with_a_repository_in_a_folder_that_is_no_utf8_waits() {
    let world = World::new();
    let skill = world.root.join("skills/cloned");
    let inner = skill.join(OsStr::from_bytes(b"caf\xe9"));
    fs::create_dir_all(&inner).unwrap();
    fs::write(skill.join("SKILL.md"), "a skill").unwrap();
    git(&inner, &["init", "-q"]);
    fs::write(inner.join("notes.md"), "only here").unwrap();
    let report = world.sync();
    assert_eq!((report.state, report.committed.len()), (State::Ok, 0), "{report:?}");
    assert!(!report.waiting.is_empty());
    assert!(report.waiting.iter().all(|waiting| waiting.why == Why::NestedRepo), "{report:?}");
}

#[test]
fn a_checkout_in_a_folder_with_an_odd_name_is_seen_as_it_is() {
    let names = [&b"caf\xe9"[..], b" leading", b"trailing ", b"trailing\r", b"line\nbreak", b"a:b"];
    for name in names.map(OsStr::from_bytes) {
        let world = World::named(name);
        write(&world.root.join(SKILL), "v2");
        assert_eq!(world.plan(&mut Skills::of(&world.root)).committed.len(), 1, "{name:?}");
        let git_dir = world.root.join(".git");
        for marker in
            ["MERGE_HEAD", "rebase-merge", "rebase-apply", "CHERRY_PICK_HEAD", "REVERT_HEAD"]
        {
            fs::write(git_dir.join(marker), "").unwrap();
            let found = world.source().checkout().unwrap();
            let in_progress =
                matches!(&found, Checkout::NotReady { code: Code::OperationInProgress, .. });
            assert!(in_progress, "{name:?} with {marker}: {found:?}");
            fs::remove_file(git_dir.join(marker)).unwrap();
        }
        git(&world.root, &["checkout", "-q", "--", "."]);
        world.incoming("rig.ts", "v2");
        fs::write(git_dir.join("index.lock"), "").unwrap();
        let report = world.sync();
        assert_eq!(report.state, State::Error, "{name:?}: {report:?}");
        assert!(report.reason.unwrap().message.contains("another git command"));
    }
}

/// The process group and the session in a stat file of /proc.
fn stands(stat: &Path) -> (String, String) {
    let text = fs::read_to_string(stat).unwrap();
    let (_, fields) = text.rsplit_once(") ").unwrap();
    let mut fields = fields.split(' ').skip(2).map(String::from);
    (fields.next().unwrap(), fields.next().unwrap())
}

/// A hook and a signing program ask in the session of the terminal. A session of its own has none.
#[test]
fn only_what_the_owner_may_answer_stays_with_the_terminal() {
    let world = World::new();
    let (stat, input) = (world.path("stat"), world.path("input"));
    let notes = format!(
        "cat /proc/$$/stat > '{}'\nreadlink /proc/$PPID/fd/0 > '{}'",
        stat.display(),
        input.display()
    );
    script(&world.root.join(".git/hooks/pre-commit"), &notes);
    script(&world.root.join(".git/hooks/pre-push"), &notes);
    script(&world.root.join(".git/hooks/post-merge"), &notes);
    let signs = script(&world.path("gpg"), &notes);
    let own_input = fs::read_link("/proc/self/fd/0").unwrap();
    let own = stands(Path::new("/proc/self/stat"));
    let check = |what: &str, shared: bool| {
        let found = stands(&stat);
        if shared {
            assert_eq!(found, own, "{what}");
            let input = fs::read_to_string(&input).unwrap();
            assert_eq!(Path::new(input.trim_end()), own_input, "{what}");
        } else {
            assert_ne!(found.1, own.1, "{what}");
        }
        fs::remove_file(&stat).unwrap();
    };
    let Checkout::Ready { remote: Some(remote), .. } = world.source().checkout().unwrap() else {
        panic!("no remote");
    };
    for attendance in [Attendance::Terminal, Attendance::Unattended, Attendance::Scheduled] {
        let shared = attendance == Attendance::Terminal;
        write(&world.root.join(SKILL), format!("{attendance:?}"));
        let head = world.record(attendance).unwrap();
        check("commit", shared);
        world.source().publish(&remote, &head, attendance).unwrap();
        check("push", shared);
    }
    world.config("commit.gpgSign", "true");
    world.config("gpg.format", "openpgp");
    world.config("gpg.program", &signs);
    for attendance in [Attendance::Terminal, Attendance::Unattended] {
        world.share(attendance);
        check("sign", attendance == Attendance::Terminal);
    }
    world.config("commit.gpgSign", "false");
    world.incoming("rig.ts", "v2");
    let stop = AtomicBool::new(false);
    let at_terminal = Options { attendance: Attendance::Terminal, ..options(&world.root, &stop) };
    let report = run(&world.source(), &mut Skills::of(&world.root), &at_terminal);
    assert_eq!(report.update, Some(Update::FastForward), "{report:?}");
    check("merge", false);
}

#[test]
fn a_commit_that_fails_leaves_nothing_staged() {
    let world = World::new();
    write(&world.root.join(SKILL), "v2");
    let new = "skills/own/new.md";
    write(&world.root.join(new), "new");
    let hook = world.root.join(".git/hooks/pre-commit");
    script(&hook, "echo no >&2; exit 1");
    let error = world.record(Attendance::Unattended).unwrap_err();
    assert!(matches!(&error, GitError::Failed { message, .. } if message == "no"), "{error:?}");
    assert_eq!(world.status(), format!(" M {SKILL}\n?? {new}"));
    script(&hook, "kill -9 $PPID");
    let error = world.record(Attendance::Unattended).unwrap_err();
    assert!(matches!(error, GitError::Killed { .. }), "{error:?}");
    assert_eq!(world.status(), format!(" M {SKILL}\n?? {new}"));
    assert!(!world.root.join(".git/index.lock").exists());
    fs::remove_file(hook).unwrap();
    let report = world.sync();
    assert_eq!((report.state, report.committed.len()), (State::Ok, 1), "{report:?}");
}

#[test]
fn a_post_commit_kill_leaves_the_owner_index_clean() {
    let world = World::new();
    write(&world.root.join(SKILL), "v2");
    let hook = world.root.join(".git/hooks/post-commit");
    script(&hook, "kill -9 $PPID");

    let error = world.record(Attendance::Unattended).unwrap_err();

    assert!(matches!(error, GitError::Killed { .. }), "{error:?}");
    assert_eq!(git(&world.root, &["show", &format!("HEAD:{SKILL}")]), "v2");
    assert_eq!(world.status(), "");
}

#[test]
fn recording_a_skill_keeps_other_owner_staging() {
    let world = World::new();
    write(&world.root.join(SKILL), "v2");
    write(&world.root.join("owner.txt"), "owner change");
    git(&world.root, &["add", "--", "owner.txt"]);

    world.record(Attendance::Unattended).unwrap();

    assert_eq!(world.status(), "A  owner.txt");
}

#[test]
fn recording_a_skill_keeps_an_assume_unchanged_file_untouched() {
    let world = World::new();
    git(&world.root, &["update-index", "--assume-unchanged", SKILL]);
    write(&world.root.join(SKILL), "v2");
    write(&world.root.join("skills/own/new.md"), "new");

    world.record(Attendance::Unattended).unwrap();

    assert_eq!(git(&world.root, &["show", &format!("HEAD:{SKILL}")]), "v1");
    assert_eq!(
        git(&world.root, &["show", "--format=", "--name-only", "HEAD"]),
        "skills/own/new.md"
    );
    assert!(git(&world.root, &["ls-files", "-v", "--", SKILL]).starts_with("h "));
}

#[test]
fn recording_a_skill_keeps_a_commit_made_by_the_owner_during_the_hook() {
    let world = World::new();
    write(&world.root.join(SKILL), "v2");
    write(&world.root.join("owner.txt"), "owner");
    let hook = world.root.join(".git/hooks/pre-commit");
    script(
        &hook,
        "if [ -z \"$AQT_OWNER_COMMITTED\" ]; then export AQT_OWNER_COMMITTED=1; unset GIT_INDEX_FILE; git add -- owner.txt; git commit -qm owner -- owner.txt; fi",
    );

    let error = world.record(Attendance::Unattended).unwrap_err();

    assert!(matches!(error, GitError::Failed { code: 128, .. }), "{error:?}");
    assert_eq!(git(&world.root, &["show", &format!("HEAD:{SKILL}")]), "v1");
    assert_eq!(git(&world.root, &["show", "HEAD:owner.txt"]), "owner");
    assert!(world.status().contains(SKILL), "{}", world.status());
}

#[test]
fn recording_an_intent_to_add_skill_catches_up_the_owner_index() {
    let world = World::new();
    let path = "skills/own/new.md";
    write(&world.root.join(path), "v1");
    git(&world.root, &["add", "-N", "--", path]);

    world.record(Attendance::Unattended).unwrap();

    assert_eq!(world.status(), "");
    write(&world.root.join(path), "v2");
    world.record(Attendance::Unattended).unwrap();
    assert_eq!(git(&world.root, &["show", &format!("HEAD:{path}")]), "v2");
}

#[test]
fn recording_a_skill_keeps_owner_staging_from_a_failed_hook() {
    let world = World::new();
    write(&world.root.join(SKILL), "v2");
    let hook = world.root.join(".git/hooks/pre-commit");
    script(
        &hook,
        &format!(
            "unset GIT_INDEX_FILE; echo owner > {SKILL}; git add {SKILL}; echo disk > {SKILL}; exit 1"
        ),
    );

    let error = world.record(Attendance::Unattended).unwrap_err();

    assert!(matches!(error, GitError::Failed { .. }), "{error:?}");
    assert_eq!(git(&world.root, &["show", &format!(":{SKILL}")]), "owner");
}

#[test]
fn recording_a_skill_keeps_owner_staging_from_a_successful_hook() {
    let world = World::new();
    write(&world.root.join(SKILL), "v2");
    let hook = world.root.join(".git/hooks/post-commit");
    script(&hook, &format!("unset GIT_INDEX_FILE; echo owner > {SKILL}; git add {SKILL}"));

    world.record(Attendance::Unattended).unwrap();

    assert_eq!(git(&world.root, &["show", &format!("HEAD:{SKILL}")]), "v2");
    assert_eq!(git(&world.root, &["show", &format!(":{SKILL}")]), "owner");
}

#[test]
fn recording_a_skill_preserves_hook_pathspec_globs() {
    let world = World::new();
    write(&world.root.join(SKILL), "secret");
    let hook = world.root.join(".git/hooks/pre-commit");
    script(
        &hook,
        "if git diff --cached -- '*.md' | grep -q secret; then echo secret >&2; exit 1; fi",
    );

    let error = world.record(Attendance::Unattended).unwrap_err();

    assert!(matches!(&error, GitError::Failed { message, .. } if message == "secret"), "{error:?}");
    assert_eq!(world.status(), " M skills/own/SKILL.md");
}

#[test]
fn a_record_repaired_by_the_next_checkout_after_the_index_is_locked() {
    let world = World::new();
    write(&world.root.join(SKILL), "v2");
    let hook = world.root.join(".git/hooks/post-commit");
    script(&hook, ": > \"$(git rev-parse --git-dir)/index.lock\"");

    assert!(world.record(Attendance::Unattended).is_err());
    assert_eq!(world.status(), "MM skills/own/SKILL.md");
    fs::remove_file(world.root.join(".git/index.lock")).unwrap();
    world.source().checkout().unwrap();
    assert_eq!(world.status(), "");
}

#[test]
fn recording_a_path_with_pattern_characters_commits_that_path() {
    let world = World::new();
    let path = "skills/[own]/skill*.md";
    write(&world.root.join(path), "v2");

    world.record_path(path, Attendance::Unattended).unwrap();

    assert_eq!(git(&world.root, &["show", "--format=", "--name-only", "HEAD"]), path);
    assert_eq!(world.status(), "");
}

#[test]
fn recording_a_folder_replaced_by_a_file_commits_both_sides() {
    let world = World::new();
    let old = "skills/own/nested/file.md";
    let replacement = "skills/own/nested";
    write(&world.root.join(old), "old");
    world.commit("nested");
    fs::remove_dir_all(world.root.join("skills/own/nested")).unwrap();
    write(&world.root.join(replacement), "new");

    world.record(Attendance::Unattended).unwrap();

    assert_eq!(
        git(&world.root, &["show", "--format=", "--name-status", "HEAD"]),
        format!("A\t{replacement}\nD\t{old}")
    );
    assert_eq!(world.status(), "");
}

#[test]
fn a_git_that_was_killed_did_not_refuse() {
    let folder = tempfile::tempdir().unwrap();
    let path = wrapped_git(
        folder.path(),
        "for arg in \"$@\"; do [ \"$arg\" = \"$(cat \"$KILLED\")\" ] && kill -9 $$; done",
    );
    let killed = folder.path().join("killed");
    fs::write(&killed, "").unwrap();
    let env = [("PATH", path.as_os_str()), ("KILLED", killed.as_os_str())];
    if !with_env("a_git_that_was_killed_did_not_refuse", &env) {
        return;
    }
    let killed = std::env::var_os("KILLED").unwrap();
    for (command, state) in [
        ("fetch", State::Offline),
        ("merge-tree", State::Error),
        ("merge", State::Error),
        ("push", State::PushFailed),
    ] {
        let world = World::new();
        world.incoming("rig.ts", "v2");
        write(&world.root.join(SKILL), "v2");
        fs::write(&killed, command).unwrap();
        let report = world.sync();
        fs::write(&killed, "").unwrap();
        assert_eq!(report.state, state, "{command}: {report:?}");
        assert!(report.reason.unwrap().message.contains("SIGKILL"), "{command}");
    }
}

/// Answers each request with 401 until one logs in as me with the password token, and returns
/// whether one did.
fn asks_for_a_password() -> (u16, Arc<Mutex<bool>>) {
    let server = TcpListener::bind("127.0.0.1:0").unwrap();
    let port = server.local_addr().unwrap().port();
    let sent = Arc::new(Mutex::new(false));
    let seen = Arc::clone(&sent);
    thread::spawn(move || {
        for stream in server.incoming() {
            let mut stream = stream.unwrap();
            let lines = BufReader::new(&stream).lines().map(Result::unwrap);
            let head: Vec<_> = lines.take_while(|line| !line.is_empty()).collect();
            let authorized = head.iter().any(|line| line.ends_with(" bWU6dG9rZW4="));
            *seen.lock().unwrap() |= authorized;
            let status = if authorized {
                "404 Not Found"
            } else {
                "401 Unauthorized\r\nWWW-Authenticate: Basic realm=\"test\""
            };
            let rest = "Content-Length: 0\r\nConnection: close";
            write!(stream, "HTTP/1.1 {status}\r\n{rest}\r\n\r\n").unwrap();
        }
    });
    (port, sent)
}

#[test]
fn a_fetch_never_asks_and_keeps_a_token_in_the_url_to_itself() {
    let world = World::new();
    let (port, sent) = asks_for_a_password();
    world.config("remote.origin.url", &format!("http://ghp_SECRET@127.0.0.1:{port}/repo.git"));
    let asked = world.path("asked");
    let askpass = script(&world.path("askpass"), &format!("touch '{}'", asked.display()));
    world.config("core.askPass", &askpass);
    world.config("credential.helper", "");
    let report = world.sync();
    let message = report.reason.unwrap().message;
    assert_eq!(report.state, State::Offline);
    assert!(message.contains("terminal prompts disabled"), "{message}");
    assert!(message.contains(&format!("'http://127.0.0.1:{port}")), "{message}");
    assert!(!asked.exists() && !*sent.lock().unwrap());

    let helper = script(&world.path("helper"), "echo username=me; echo password=token");
    git(&world.root, &["config", "--add", "credential.helper", &helper]);
    assert_eq!(world.sync().state, State::Offline);
    assert!(*sent.lock().unwrap() && !asked.exists());
}

#[test]
fn ssh_runs_in_batch_mode_with_the_owners_command() {
    if !with_env("ssh_runs_in_batch_mode_with_the_owners_command", &[]) {
        return;
    }
    for (name, batch) in [("ssh", true), ("plink", false)] {
        let world = World::new();
        let log = world.path("log");
        let program =
            script(&world.path(name), &format!("echo \"$@\" >> '{}'; exit 1", log.display()));
        world.config("remote.origin.url", "ssh://example.invalid/repo.git");
        world.config("core.sshCommand", &format!("'{program}' -i owner-key"));
        assert_eq!(world.sync().state, State::Offline);
        let args = fs::read_to_string(log).unwrap();
        assert!(args.contains("-i owner-key"), "{args}");
        assert_eq!(args.contains("BatchMode=yes"), batch, "{name}: {args}");
    }
}

#[test]
fn a_push_sends_no_tags() {
    let world = World::new();
    world.config("push.followTags", "true");
    world.config("fetch.pruneTags", "false");
    write(&world.root.join(SKILL), "v2");
    world.commit("edit");
    git(&world.root, &["tag", "-a", "-m", "mine", "v1"]);
    assert_eq!(world.sync().pushed, 1);
    assert_eq!(git(&world.remote, &["tag"]), "");
}

#[test]
fn git_works_on_its_own_checkout_and_gets_no_token() {
    let other = World::new();
    let git_dir = other.root.join(".git");
    let (index, objects) = (git_dir.join("index"), git_dir.join("objects"));
    let env = [
        ("GIT_DIR", git_dir.as_os_str()),
        ("GIT_WORK_TREE", other.root.as_os_str()),
        ("GIT_INDEX_FILE", index.as_os_str()),
        ("GIT_OBJECT_DIRECTORY", objects.as_os_str()),
        ("OP_TOKEN", OsStr::new("op-secret")),
        ("OP_SERVICE_ACCOUNT_TOKEN", OsStr::new("op-secret")),
        ("GIT_LITERAL_PATHSPECS", OsStr::new("1")),
        // These carry settings, on some machines the credential helper.
        ("GIT_CONFIG_COUNT", OsStr::new("1")),
        ("GIT_CONFIG_KEY_0", OsStr::new("user.name")),
        ("GIT_CONFIG_VALUE_0", OsStr::new("from the environment")),
    ];
    let before = (other.head(), files(&other.root));
    if !with_env("git_works_on_its_own_checkout_and_gets_no_token", &env) {
        assert!(before == (other.head(), files(&other.root)), "git wrote to the other repository");
        return;
    }
    let world = World::new();
    let seen = world.path("env");
    script(&world.root.join(".git/hooks/pre-commit"), &format!("env > '{}'", seen.display()));
    write(&world.root.join(SKILL), "v2");
    let report = world.sync();
    assert_eq!((report.state, report.pushed), (State::Ok, 1), "{report:?}");
    let author = git(&world.root, &["log", "-1", "--format=%an"]);
    assert_eq!(author, "from the environment");
    let seen = fs::read_to_string(seen).unwrap();
    assert!(!seen.contains("op-secret"), "{seen}");
}

/// Every file below a folder with its content.
fn files(root: &Path) -> BTreeMap<PathBuf, Vec<u8>> {
    let mut found = BTreeMap::new();
    let mut folders = vec![root.to_path_buf()];
    while let Some(folder) = folders.pop() {
        for entry in fs::read_dir(folder).unwrap().map(Result::unwrap) {
            if entry.file_type().unwrap().is_dir() {
                folders.push(entry.path());
            } else {
                found.insert(entry.path(), fs::read(entry.path()).unwrap());
            }
        }
    }
    found
}

#[test]
fn a_dry_run_says_what_a_run_does_and_changes_nothing() {
    let world = World::new();
    world.incoming("rig.ts", "v2");
    git(&world.root, &["fetch", "-q"]);
    write(&world.root.join(SKILL), "v2");
    world.config("core.splitIndex", "true");
    let theme = SharedChange::Share {
        file: "~/app.json".into(),
        key: "theme".into(),
        path: "preferences/theme.json".into(),
        content: b"\"light\"".into(),
    };
    let state = || {
        let mut files = files(world.folder.path());
        files.remove(&world.root.join(".git/FETCH_HEAD"));
        files
    };
    let before = state();
    let mut host = Skills { changes: vec![theme], ..Skills::of(&world.root) };
    let mut planned = world.plan(&mut host);
    assert_eq!(host.activated, 0);
    assert!(before == state(), "the dry run changed a file");
    assert_eq!((planned.committed.len(), planned.settings.len()), (1, 1), "{planned:?}");
    assert_eq!(planned.committed[0].hash, None);

    let mut done = world.sync();
    assert_eq!((done.update, done.pushed), (Some(Update::Merge), 2), "{done:?}");
    done.committed[0].hash = None;
    planned.settings.clear();
    assert_eq!(planned, done);
}

/// The merge that a dry run plans is in no store of the clone, so its Git cannot show it.
#[test]
fn a_dry_run_shows_its_host_the_files_of_a_merge_that_only_the_plan_has() {
    let world = World::new();
    world.incoming("rig.ts", "incoming");
    git(&world.root, &["fetch", "-q"]);
    write(&world.root.join(SKILL), "local");
    let state = || {
        let mut files = files(world.folder.path());
        files.remove(&world.root.join(".git/FETCH_HEAD"));
        files
    };
    let before = state();
    let wanted = ["rig.ts", SKILL, "rig.yaml", "missing"];
    let mut host = Skills { wanted: &wanted, ..Skills::of(&world.root) };
    let planned = world.plan(&mut host);
    assert_eq!((planned.state, planned.update), (State::Ok, Some(Update::Merge)), "{planned:?}");
    let (merged, seen) = host.previewed.unwrap();
    let file = |text: &str| Some(text.as_bytes().to_vec());
    assert_eq!(seen, [file("incoming"), file("local"), file(""), None]);

    assert!(!world.root.join("rig.ts").exists());
    for path in wanted {
        assert_eq!(world.source().read(&merged, &path.into()).unwrap(), None, "{path}");
    }
    assert_eq!(host.activated, 0);
    assert!(before == state(), "the dry run changed a file");
}

#[test]
fn a_dry_run_keeps_the_unpublished_skill_and_its_index_private() {
    let folder = tempfile::tempdir().unwrap();
    let modes = folder.path().join("modes");
    let path = wrapped_git(
        folder.path(),
        r#"if [ -n "$GIT_INDEX_FILE" ]; then
            stat -c 'index %a' "$(dirname "$GIT_INDEX_FILE")" >> "$MODES"
            stat -c 'objects %a' "$GIT_OBJECT_DIRECTORY" >> "$MODES"
        fi"#,
    );
    let env = [("PATH", path.as_os_str()), ("MODES", modes.as_os_str())];
    if with_env("a_dry_run_keeps_the_unpublished_skill_and_its_index_private", &env) {
        let world = World::new();
        write(&world.root.join(SKILL), "unpublished");
        let planned = world.plan(&mut Skills::of(&world.root));
        assert_eq!(planned.committed.len(), 1, "{planned:?}");
        return;
    }
    let modes = fs::read_to_string(modes).unwrap();
    let mut seen = modes.lines().collect::<Vec<_>>();
    seen.sort_unstable();
    seen.dedup();
    assert_eq!(seen, ["index 700", "objects 700"]);
}

/// The clone's refs follow the remote, so what they name must not go with the plan.
#[test]
fn a_dry_run_that_fetches_leaves_a_sound_clone() {
    let world = World::new();
    world.incoming("rig.ts", "v2");
    let index = || fs::read(world.root.join(".git/index")).unwrap();
    let before = (world.head(), world.status(), index(), files(&world.remote));
    let planned = world.plan(&mut Skills::of(&world.root));
    assert_eq!((planned.state, planned.incoming), (State::Ok, 1), "{planned:?}");
    git(&world.root, &["fsck"]);
    assert!(before == (world.head(), world.status(), index(), files(&world.remote)));
}

#[test]
fn a_dry_run_predicts_whether_git_takes_the_update() {
    const LINES: &str = "1\n2\n3\n4\n5\n6\n7\n8\n9\n";
    type Local = fn(&World);
    let cases: [(&str, (&str, &str), Local, State); 6] = [
        (
            "both edit a skill",
            (SKILL, &LINES.replace('1', "one")),
            |world| {
                write(&world.root.join(SKILL), LINES.replace('9', "nine"));
            },
            State::Ok,
        ),
        (
            "both edit a skill alike",
            (SKILL, "v2"),
            |world| {
                write(&world.root.join(SKILL), "v2");
            },
            State::Ok,
        ),
        (
            "a file where a folder comes",
            ("tools/run.sh", "v2"),
            |world| {
                write(&world.root.join("tools"), "mine");
            },
            State::Blocked,
        ),
        (
            "a folder where a file comes",
            ("tools", "v2"),
            |world| {
                write(&world.root.join("tools/run.sh"), "mine");
            },
            State::Blocked,
        ),
        (
            "a staged file that is gone from disk",
            ("new.md", "v2"),
            |world| {
                write(&world.root.join("new.md"), "mine");
                git(&world.root, &["add", "new.md"]);
                fs::remove_file(world.root.join("new.md")).unwrap();
            },
            State::Blocked,
        ),
        (
            "a file that is gone from disk",
            ("rig.yaml", "v2"),
            |world| {
                fs::remove_file(world.root.join("rig.yaml")).unwrap();
            },
            State::Ok,
        ),
    ];
    for (name, (path, content), local, state) in cases {
        let world = World::new();
        write(&world.root.join(SKILL), LINES);
        world.commit("lines");
        git(&world.root, &["push", "-q", "origin", "main"]);
        world.incoming(path, content);
        local(&world);
        let planned = world.plan(&mut Skills::of(&world.root));
        let done = world.sync();
        assert_eq!(done.state, state, "{name}: {done:?}");
        let outcome = |report: &Report| {
            let code = report.reason.as_ref().map(|reason| reason.code);
            (report.state, code, report.update, report.incoming, report.pushed)
        };
        assert_eq!(outcome(&planned), outcome(&done), "{name}: {planned:?}");
    }
}

const OLD: &str = "a_git_that_cannot_check_ssh_signatures_lets_nothing_in";

#[test]
fn a_git_that_cannot_check_ssh_signatures_lets_nothing_in() {
    let folder = tempfile::tempdir().unwrap();
    let says = "for arg in \"$@\"; do \
        [ \"$arg\" = version ] && echo 'git version 2.33.8' && exit; done";
    let path = wrapped_git(folder.path(), says);
    if !with_env(OLD, &[("PATH", path.as_os_str())]) {
        return;
    }
    let world = World::new();
    let signers = world.path("signers");
    fs::write(&signers, "").unwrap();
    let head = world.head();
    let history = world.source().history(&head, &head, &signers).unwrap();
    let History::CannotCheck(why) = history else { panic!("{history:?}") };
    assert!(why.contains("2.33.8"), "{why}");
    let refused = world.source().vouch(&head, &signers).unwrap_err();
    assert!(matches!(refused, NotVouched::CannotCheck(_)), "{refused}");
}

fn keygen(key: &Path, passphrase: &str) {
    let args = ["-q", "-t", "ed25519", "-C", "test", "-N", passphrase, "-f"];
    assert!(Command::new("ssh-keygen").args(args).arg(key).status().unwrap().success());
}

/// The owner's config cannot replace the program that checks or revoke a key, and the signers file
/// alone says which key counts.
#[test]
fn a_signature_counts_by_the_signers_file_alone() {
    let world = World::new();
    let base = world.head();
    let (key, signers) = (world.path("key"), world.path("signers"));
    keygen(&key, "");
    let public = fs::read_to_string(world.path("key.pub")).unwrap();
    fs::write(&signers, format!("test@example.org {public}")).unwrap();
    world.config("gpg.format", "ssh");
    world.config("user.signingKey", key.to_str().unwrap());
    git(&world.root, &["commit", "-q", "-S", "--allow-empty", "-m", "signed"]);
    world.config("gpg.ssh.program", "false");
    world.config("gpg.ssh.revocationFile", world.path("key.pub").to_str().unwrap());
    world.config("gpg.ssh.allowedSignersFile", "/dev/null");
    let trusted = |to: &Revision| {
        let history = world.source().history(&base, to, &signers).unwrap();
        let History::Checked(incoming) = history else { panic!("{history:?}") };
        incoming[0].trusted
    };
    assert!(trusted(&world.head()));
    let vouch = |of: &Revision| world.source().vouch(of, &signers);
    vouch(&world.head()).unwrap();
    let info = world.root.join(".git/info");
    fs::remove_dir_all(&info).unwrap();
    fs::write(&info, "").unwrap();
    let refused = vouch(&world.head()).unwrap_err();
    assert!(matches!(refused, NotVouched::Failed(_)), "{refused}");
    fs::remove_file(&info).unwrap();
    // It leads to the signed commit now, and could lead to another one later.
    git(&world.root, &["tag", "-a", "--no-sign", "-m", "tag", "tag"]);
    for name in ["HEAD", "main", &git(&world.root, &["rev-parse", "tag"])] {
        assert!(vouch(&Revision::new(name)).is_err(), "{name}");
    }

    // Git shows a good OpenPGP signature as G too, and never looks at the other header.
    let good = "[GNUPG:] GOODSIG 0123456789ABCDEF test";
    let says = format!("cat > /dev/null; printf '\\n{good}\\n[GNUPG:] TRUST_ULTIMATE\\n'");
    world.config("gpg.program", &script(&world.path("gpg"), &says));
    let pgp = "gpgsig -----BEGIN PGP SIGNATURE-----\n \n x\n -----END PGP SIGNATURE-----\n";
    let ssh = "gpgsig-sha256 -----BEGIN SSH SIGNATURE-----\n x\n -----END SSH SIGNATURE-----\n";
    let unsigned = git(&world.root, &["cat-file", "commit", base.as_str()]);
    let (header, message) = unsigned.split_once("\n\n").unwrap();
    for signatures in [pgp.to_owned(), format!("{ssh}{pgp}"), format!("{pgp}{ssh}")] {
        let object = world.path("object");
        let commit = format!("{header}\nparent {base}\n{signatures}\n{message}\n");
        // A parent stands before the author.
        let commit = commit.replacen(&format!("\nparent {base}"), "", 1);
        let commit = commit.replacen("\nauthor", &format!("\nparent {base}\nauthor"), 1);
        fs::write(&object, commit).unwrap();
        let args = ["hash-object", "-t", "commit", "-w", object.to_str().unwrap()];
        let forged = Revision::new(git(&world.root, &args));
        let shown = git(&world.root, &["log", "-1", "--format=%G?", forged.as_str()]);
        assert_eq!(shown, "G");
        assert!(!trusted(&forged), "{signatures}");
        git(&world.root, &["update-ref", "HEAD", forged.as_str()]);
        let refused = vouch(&forged).unwrap_err();
        assert!(matches!(refused, NotVouched::Unsigned { .. }), "{refused}");
    }
}

#[test]
fn a_share_commit_is_signed_as_the_config_says_or_not_made() {
    let world = World::new();
    let made = |attendance| matches!(world.share(attendance), ShareCommit::Made(_));
    world.config("gpg.format", "openpgp");
    world.config("gpg.program", "false");
    assert!(made(Attendance::Unattended));
    world.config("commit.gpgSign", "yes");
    assert!(matches!(world.share(Attendance::Unattended), ShareCommit::SignFailed(_)));
    assert_eq!(world.share(Attendance::Scheduled), ShareCommit::SignByHand);

    let key = world.path("key");
    keygen(&key, "");
    world.config("gpg.format", "ssh");
    world.config("user.signingKey", key.to_str().unwrap());
    assert!(made(Attendance::Scheduled));
    // Either could be a program with a window of its own.
    for (setting, value) in
        [("gpg.ssh.program", "ssh-keygen"), ("gpg.ssh.defaultKeyCommand", "ssh-add -L")]
    {
        world.config(setting, value);
        assert!(made(Attendance::Unattended));
        assert_eq!(world.share(Attendance::Scheduled), ShareCommit::SignByHand, "{setting}");
        git(&world.root, &["config", "--unset", setting]);
    }
}

struct Agent(String);

impl Drop for Agent {
    fn drop(&mut self) {
        let _ = Command::new("kill").arg(&self.0).status();
    }
}

#[test]
fn only_a_run_at_the_terminal_reaches_a_passphrase_or_the_agent() {
    let folder = tempfile::tempdir().unwrap();
    let askpass = script(&folder.path().join("askpass"), "echo secret");
    let socket = folder.path().join("agent");
    let env = [
        ("SSH_ASKPASS", OsStr::new(&askpass)),
        ("SSH_ASKPASS_REQUIRE", OsStr::new("force")),
        ("SSH_AUTH_SOCK", socket.as_os_str()),
    ];
    if !with_env("only_a_run_at_the_terminal_reaches_a_passphrase_or_the_agent", &env) {
        return;
    }
    let socket = std::env::var_os("SSH_AUTH_SOCK").unwrap();
    let started = Command::new("ssh-agent").arg("-s").arg("-a").arg(socket).output().unwrap();
    let started = String::from_utf8(started.stdout).unwrap();
    let pid = started.split("SSH_AGENT_PID=").nth(1).and_then(|rest| rest.split(';').next());
    let _agent = Agent(pid.unwrap().into());

    let world = World::new();
    let (locked, held) = (world.path("locked"), world.path("held"));
    keygen(&locked, "secret");
    keygen(&held, "secret");
    assert!(Command::new("ssh-add").arg("-q").arg(&held).status().unwrap().success());
    fs::remove_file(&held).unwrap();
    world.config("commit.gpgSign", "true");
    world.config("gpg.format", "ssh");
    for key in [locked, held.with_extension("pub")] {
        world.config("user.signingKey", key.to_str().unwrap());
        let quiet = world.share(Attendance::Unattended);
        assert!(matches!(quiet, ShareCommit::SignFailed(_)), "{key:?}: {quiet:?}");
        assert_eq!(world.share(Attendance::Scheduled), ShareCommit::SignByHand);
        let made = world.share(Attendance::Terminal);
        assert!(matches!(made, ShareCommit::Made(_)), "{key:?}: {made:?}");
    }
}

#[test]
fn a_push_that_the_remote_refuses_says_why() {
    let world = World::new();
    script(
        &world.remote.join("hooks/pre-receive"),
        "echo 'see https://me:pw@example.org' >&2; exit 1",
    );
    let Checkout::Ready { remote: Some(remote), .. } = world.source().checkout().unwrap() else {
        panic!("no remote");
    };
    let head = world.commit("more");
    let published = world.source().publish(&remote, &head, Attendance::Unattended).unwrap();
    let Published::Refused(why) = published else { panic!("{published:?}") };
    assert!(why.contains("see https://example.org"), "{why}");
}

#[test]
fn a_run_starts_from_a_commit_and_whether_the_checkout_holds_just_that() {
    let world = World::new();
    let head = Some(world.head());
    assert_eq!(world.source().basis(), Basis { head: head.clone(), is_exact: true });
    write(&world.root.join("new"), "");
    assert_eq!(world.source().basis(), Basis { head: head.clone(), is_exact: false });
    fs::remove_file(world.root.join("new")).unwrap();
    // Git reads no branch while a remote has a url without a value.
    let config = world.root.join(".git/config");
    let sound = fs::read_to_string(&config).unwrap();
    write(&config, format!("{sound}[remote \"broken\"]\n\turl\n"));
    assert_eq!(world.source().basis(), Basis { head: head.clone(), is_exact: true });
    assert_eq!(world.source().survey().standing.head, head);
    write(&config, sound);
    // An index that cannot be read hides what changed and not the commit.
    write(&world.root.join(".git/index"), "damaged");
    assert_eq!(world.source().basis(), Basis { head, is_exact: false });

    let empty = tempfile::tempdir().unwrap();
    let source = || Git::new(empty.path().into(), "main".into(), None);
    assert_eq!(source().basis(), Basis::default());
    git(empty.path(), &["init", "-q"]);
    assert_eq!(source().basis(), Basis { head: None, is_exact: true });
}

#[test]
fn what_was_read_departs_from_a_commit_whatever_the_disk_holds_now() {
    for format in ["sha1", "sha256"] {
        let root = tempfile::tempdir().unwrap();
        git(root.path(), &["init", "-q", &format!("--object-format={format}")]);
        write(&root.path().join(".gitattributes"), "config/*.ts text eol=lf\n");
        // The config is a folder of the repository, and a file of that name is above it too.
        write(&root.path().join("rig.ts"), "above\n");
        let config = root.path().join("config");
        write(&config.join("rig.ts"), "one\n");
        write(&config.join("empty"), "");
        write(&config.join("lib/a.ts"), "a\n");
        let commit = |message| {
            git(root.path(), &["add", "-A"]);
            git(root.path(), &["commit", "-q", "--no-gpg-sign", "-m", message]);
            Revision::new(git(root.path(), &["rev-parse", "HEAD"]))
        };
        let first = commit("one");
        write(&config.join("rig.ts"), "two\n");
        commit("two");
        let departs = |at: Option<&Revision>, file: &str, read: Option<&str>| {
            let source = Git::new(config.clone(), "main".into(), None);
            let read = Contents::from([(file.into(), read.map(|text| text.as_bytes().to_vec()))]);
            let found = source.departures(at, &[file.into()], &read).unwrap();
            found
                .into_iter()
                .map(|departed| (departed.path.to_string(), departed.how))
                .collect::<Vec<_>>()
        };
        let differs = |file: &str| vec![(file.to_owned(), Departure::Differs)];
        let reads = Contents::from([
            ("rig.ts".into(), Some(b"draft\n".to_vec())),
            ("rig.ts".into(), Some(b"two\n".to_vec())),
        ]);
        let source = Git::new(config.clone(), "main".into(), None);
        let found = source.departures(None, &["rig.ts".into()], &reads).unwrap();
        assert_eq!(found.len(), 1, "an earlier read used a discarded draft");
        assert_eq!(found[0].how, Departure::Differs);
        assert_eq!(departs(None, "rig.ts", Some("two\n")), []);
        assert_eq!(departs(None, "rig.ts", Some("two\r\n")), [], "git changes the line ending");
        assert_eq!(departs(None, "rig.ts", Some("one\n")), differs("rig.ts"));
        assert_eq!(departs(Some(&first), "rig.ts", Some("two\n")), differs("rig.ts"));
        assert_eq!(departs(None, "rig.ts", None), differs("rig.ts"));
        assert_eq!(departs(None, "empty", Some("")), []);
        assert_eq!(departs(None, "empty", None), differs("empty"));
        // An import found no folder, and one is back.
        assert_eq!(departs(None, "lib", None), differs("lib"));
        assert_eq!(departs(None, "gone.ts", None), []);
        let gone = vec![("gone.ts".to_owned(), Departure::NotInHead { ignored_by: None })];
        assert_eq!(departs(None, "gone.ts", Some("draft")), gone);
    }
}

#[test]
fn git_is_asked_wherever_it_could_find_a_repository() {
    let world = World::new();
    let worktree = world.path("worktree");
    git(&world.root, &["worktree", "add", "-q", worktree.to_str().unwrap()]);
    let link = world.path("link");
    std::os::unix::fs::symlink(world.root.join("skills"), &link).unwrap();
    for folder in [&world.root, &world.root.join("skills/own"), &world.remote, &worktree, &link] {
        assert!(may_have_history(folder), "{}", folder.display());
    }
    assert!(!may_have_history(world.folder.path()));
    // An unpacked folder can hold a file of that name.
    std::fs::write(world.path("HEAD"), "notes").unwrap();
    assert!(!may_have_history(world.folder.path()));
}
