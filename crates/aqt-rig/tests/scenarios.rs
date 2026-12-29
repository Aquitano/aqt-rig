//! Run sync and apply on two independent homes with a real, local Git remote.
#![allow(clippy::unwrap_used)]
#![allow(non_snake_case, reason = "Keep the original Test_sNN scenario names")]

use serde_json::{Value, json};
use std::fs;
use std::path::{Path, PathBuf};
use std::process::{Command, Output};
use std::time::{Duration, SystemTime};

const SKILL: &str = "common/agents/skills/own/SKILL.md";
const OTHER: &str = "common/agents/skills/team/other/SKILL.md";
const COPIED: &str = "common/agents/skills/copied/SKILL.md";
const MANIFEST: &str = "common/agents/upstream-skills.json";
const SETTINGS: &str = r#"m.json("~/tool.json",{model:"one",theme:local("dark")});"#;

fn write(path: &Path, text: &str) {
    fs::create_dir_all(path.parent().unwrap()).unwrap();
    fs::write(path, text).unwrap();
}

fn settle(path: &Path) {
    for entry in fs::read_dir(path).unwrap() {
        let path = entry.unwrap().path();
        if path.is_dir() {
            settle(&path);
        } else {
            age(&path);
        }
    }
    age(path);
}

fn age(path: &Path) {
    let mut options = fs::File::options();
    #[cfg(unix)]
    options.read(true);
    #[cfg(windows)]
    {
        use std::os::windows::fs::OpenOptionsExt;
        use windows_sys::Win32::Storage::FileSystem::{
            FILE_FLAG_BACKUP_SEMANTICS, FILE_WRITE_ATTRIBUTES,
        };
        options.access_mode(FILE_WRITE_ATTRIBUTES).custom_flags(FILE_FLAG_BACKUP_SEMANTICS);
    }
    options
        .open(path)
        .unwrap()
        .set_modified(SystemTime::now() - Duration::from_secs(3600))
        .unwrap();
}

struct Machine {
    root: tempfile::TempDir,
    home: PathBuf,
    repo: PathBuf,
}

impl Machine {
    fn new() -> Self {
        let root = tempfile::tempdir().unwrap();
        let base = rig_native::links::resolve(root.path()).unwrap();
        let home = base.join("home");
        let repo = base.join("repo");
        fs::create_dir(&repo).unwrap();
        write(
            &home.join(".gitconfig"),
            "[user]\nname = Tester\nemail = test@example.com\n[core]\nautocrlf = false\n[init]\ndefaultBranch = main\n",
        );
        Self { root, home, repo }
    }

    fn single(calls: &str) -> Self {
        let m = Self::new();
        m.git(&["init", "-q", "-b", "main"]);
        m.put("rig.yaml", "");
        m.put(".gitignore", ".rig/\n.env.local\n");
        m.put("config", "initial");
        m.put(SKILL, "initial");
        m.put(OTHER, "other");
        m.put(COPIED, "copied");
        m.put(MANIFEST, r#"{"sources":[{"skills":{"copied":"skills/copied"}}]}"#);
        m.declare(calls);
        m.commit();
        settle(&m.repo.join("common/agents/skills"));
        m
    }

    fn pair(calls: &str) -> (Self, Self) {
        let a = Self::single(calls);
        let b = Self::new();
        let bare = a.home.join("remote.git");
        let url = bare.to_str().unwrap();
        a.git(&["init", "-q", "--bare", "-b", "main", url]);
        a.git(&["remote", "add", "origin", url]);
        a.git(&["push", "-q", "-u", "origin", "main"]);
        b.git(&["clone", "-q", url, "."]);
        settle(&b.repo.join("common/agents/skills"));
        (a, b)
    }

    fn cmd(&self, program: &str) -> Command {
        let mut cmd = Command::new(program);
        for (name, _) in std::env::vars_os() {
            let key = name.to_string_lossy();
            if key.starts_with("GIT_") || key.starts_with("AQT_RIG_") {
                cmd.env_remove(name);
            }
        }
        cmd.current_dir(&self.repo)
            .env("HOME", self.root.path())
            .env("USERPROFILE", self.root.path())
            .env("GIT_CONFIG_NOSYSTEM", "1")
            .env("GIT_CONFIG_GLOBAL", self.home.join(".gitconfig"));
        cmd
    }

    fn git(&self, args: &[&str]) -> String {
        let out = self.cmd("git").args(args).output().unwrap();
        assert!(out.status.success(), "git {args:?}: {out:?}");
        String::from_utf8(out.stdout).unwrap().trim_end().into()
    }
    fn commit(&self) {
        self.git(&["add", "-A"]);
        self.git(&["commit", "-qm", "change"]);
    }
    fn publish(&self) {
        self.commit();
        self.git(&["push", "-q"]);
    }
    fn head(&self) -> String {
        self.git(&["rev-parse", "HEAD"])
    }
    fn put(&self, file: &str, text: &str) {
        write(&self.repo.join(file), text);
    }
    fn edit(&self, file: &str, text: &str) {
        self.put(file, text);
        age(&self.repo.join(file));
    }
    fn read(&self, file: &str) -> String {
        fs::read_to_string(self.repo.join(file)).unwrap()
    }
    fn live(&self, file: &str) -> String {
        fs::read_to_string(self.home.join(file)).unwrap()
    }
    fn settings(&self) -> Value {
        serde_json::from_str(&self.live("tool.json")).unwrap()
    }
    fn app(&self, settings: Value) {
        write(&self.home.join("tool.json"), &settings.to_string());
    }

    fn declare(&self, calls: &str) {
        self.put("rig.ts",&format!(r#"import {{profile,rig,local,sync,env,shell,pwsh,exists}} from "aqt-rig";
const setup=os=>profile(os,m=>{{m.skills("~/.agent/skills","common/agents/skills");{calls}}});
export default rig({{profiles:{{lin:setup("linux"),mac:setup("mac"),win:setup("windows")}},default:{{linux:"lin",mac:"mac",windows:"win"}}}});
"#));
    }
    fn run(&self, args: &[&str]) -> Output {
        self.cmd(env!("CARGO_BIN_EXE_aqt-rig"))
            .arg("--home")
            .arg(&self.home)
            .arg("--repo")
            .arg(&self.repo)
            .args(args)
            .output()
            .unwrap()
    }
    fn expect(&self, args: &[&str], code: i32) -> String {
        let out = self.run(args);
        assert_eq!(out.status.code(), Some(code), "{args:?}: {out:?}");
        String::from_utf8(out.stdout).unwrap()
    }
    fn apply(&self) {
        self.expect(&["apply"], 0);
    }
    fn sync(&self) {
        self.expect(&["sync"], 0);
    }
    fn blocked(&self) {
        self.expect(&["sync"], 3);
    }
}

#[test]
fn Test_s01_edit_travels() {
    let (a, b) = Machine::pair("");
    a.edit(SKILL, "updated");
    a.sync();
    b.sync();
    assert_eq!(b.read(SKILL), "updated");
    let head = a.head();
    a.sync();
    b.sync();
    assert_eq!(a.head(), head);
    assert_eq!(b.head(), head);
}

#[test]
fn Test_s02_quiet_period() {
    let m = Machine::single("");
    let head = m.head();
    m.edit(SKILL, "finished");
    m.put("common/agents/skills/own/notes", "in progress");
    m.sync();
    assert_eq!(m.head(), head);
    settle(&m.repo.join("common/agents/skills"));
    m.sync();
    assert_ne!(m.head(), head);
}

#[test]
fn Test_s03_copied_skills() {
    let (a, b) = Machine::pair("");
    let head = a.head();
    a.edit(COPIED, "local");
    a.sync();
    assert_eq!(a.head(), head);
    b.put(COPIED, "upstream");
    b.publish();
    a.blocked();
    assert_eq!(a.read(COPIED), "local");
    assert_eq!(a.head(), head);
}

#[test]
fn Test_s04_conflict_and_resolution() {
    let (a, b) = Machine::pair("");
    a.edit(SKILL, "first");
    b.edit(SKILL, "second");
    a.sync();
    b.blocked();
    assert_eq!(b.git(&["show", &format!("HEAD:{SKILL}")]), "second");
    assert_eq!(b.read(SKILL), "second");
    assert!(!b.repo.join(".git/MERGE_HEAD").exists());
    assert!(
        !b.cmd("git")
            .args(["merge", "--no-edit", "origin/main"])
            .output()
            .unwrap()
            .status
            .success()
    );
    b.blocked();
    b.put(SKILL, "resolved");
    b.publish();
    a.sync();
    assert_eq!(a.read(SKILL), "resolved");
}

#[test]
fn Test_s05_push_rule() {
    let (a, b) = Machine::pair("");
    a.put("config", "secret draft");
    a.commit();
    a.edit(SKILL, "later");
    a.sync();
    b.sync();
    assert_eq!(b.read("config"), "initial");
    assert_eq!(b.read(SKILL), "initial");
    a.git(&["push", "-q"]);
    b.sync();
    assert_eq!(b.read(SKILL), "later");
}

#[test]
fn Test_s06_blocked_states() {
    let (a, _b) = Machine::pair("");
    let head = a.head();
    a.edit(SKILL, "draft");
    for args in [
        &["checkout", "-qb", "other"][..],
        &["checkout", "-q", "--detach", "main"],
        &["checkout", "-q", "main"],
    ] {
        a.git(args);
        if args.len() == 3 && args[2] == "main" {
            a.git(&["branch", "--unset-upstream"]);
        }
        a.blocked();
        assert_eq!(a.head(), head);
        assert_eq!(a.read(SKILL), "draft");
    }
}

#[test]
fn Test_s07_offline() {
    let (a, b) = Machine::pair("");
    let url = a.git(&["remote", "get-url", "origin"]);
    a.git(&["remote", "set-url", "origin", "../missing.git"]);
    a.edit(SKILL, "offline");
    a.sync();
    assert_eq!(a.git(&["show", &format!("HEAD:{SKILL}")]), "offline");
    a.git(&["remote", "set-url", "origin", &url]);
    a.sync();
    b.sync();
    assert_eq!(b.read(SKILL), "offline");
}

#[test]
fn Test_s10_local_edit_no_overlap() {
    let (a, b) = Machine::pair("");
    b.put("config", "draft");
    a.edit(SKILL, "new");
    a.sync();
    b.sync();
    assert_eq!(b.read("config"), "draft");
    assert_eq!(b.read(SKILL), "new");
}

#[test]
fn Test_s11_generated_files() {
    let (a, b) = Machine::pair(SETTINGS);
    b.apply();
    b.app(json!({"model":"two","theme":"light","app":true}));
    a.declare(&SETTINGS.replace("one", "three"));
    a.publish();
    b.sync();
    assert_eq!(b.settings(), json!({"model":"three","theme":"light","app":true}));
}

#[test]
fn Test_s13_push_race() {
    let (a, b) = Machine::pair("");
    a.edit(SKILL, "one");
    b.edit(OTHER, "two");
    b.commit();
    a.sync();
    assert!(!b.cmd("git").arg("push").output().unwrap().status.success());
    b.sync();
    a.sync();
    assert_eq!(a.read(OTHER), "two");
    assert_eq!(a.head(), b.head());
}

#[test]
fn Test_s14_staged_file_stays_out() {
    let m = Machine::single("");
    m.put("config", "staged");
    m.git(&["add", "config"]);
    m.edit(SKILL, "edit");
    m.sync();
    assert_eq!(m.git(&["show", "--format=", "--name-only", "HEAD"]), SKILL);
    assert_eq!(m.git(&["diff", "--cached", "--name-only"]), "config");
}

#[test]
fn Test_s18_copied_commit_held() {
    let (a, b) = Machine::pair("");
    a.put(COPIED, "local");
    a.commit();
    a.sync();
    b.sync();
    assert_eq!(b.read(COPIED), "copied");
}

#[test]
fn Test_s19_ownership_changes_upstream() {
    let (a, b) = Machine::pair("");
    a.edit(SKILL, "local");
    b.put(MANIFEST, r#"{"sources":[{"skills":{"own":"skills/own","copied":"skills/copied"}}]}"#);
    b.publish();
    a.sync();
    assert_eq!(a.git(&["show", &format!("origin/main:{SKILL}")]), "initial");
}

#[test]
fn Test_s20_staged_version_kept() {
    let m = Machine::single("");
    let head = m.head();
    m.edit(SKILL, "staged");
    m.git(&["add", SKILL]);
    m.edit(SKILL, "draft");
    m.sync();
    assert_eq!(m.git(&["show", &format!(":{SKILL}")]), "staged");
    assert_eq!(m.head(), head);
    assert_eq!(m.read(SKILL), "draft");
}

#[test]
fn Test_s22_path_collision() {
    let (a, b) = Machine::pair("");
    b.put("folder", "untracked");
    a.put("folder/config.json", "{}");
    a.publish();
    b.blocked();
    assert_eq!(b.read("folder"), "untracked");
}

#[test]
fn Test_s24_draft_declaration() {
    let m = Machine::single(SETTINGS);
    m.apply();
    m.declare(&SETTINGS.replace("one", "draft"));
    m.sync();
    assert_eq!(m.settings()["model"], "one");
    m.apply();
    assert_eq!(m.settings()["model"], "draft");
}

#[test]
fn Test_s29_local_only() {
    let m = Machine::single(SETTINGS);
    m.edit(SKILL, "mine");
    m.sync();
    assert_eq!(m.git(&["show", &format!("HEAD:{SKILL}")]), "mine");
    assert_eq!(m.settings()["model"], "one");
}

#[test]
fn Test_s08_two_at_once() {
    let (a, b) = Machine::pair("");
    a.edit(SKILL, "one");
    b.edit(OTHER, "two");
    a.sync();
    b.sync();
    a.sync();
    let head = a.head();
    assert_eq!(a.read(OTHER), "two");
    assert_eq!(b.read(SKILL), "one");
    a.sync();
    b.sync();
    assert_eq!(head, b.head());
    assert_eq!(a.head(), head);
}

fn delete_skill(m: &Machine) {
    fs::remove_dir_all(m.repo.join(SKILL).parent().unwrap()).unwrap();
    settle(&m.repo.join("common/agents/skills"));
}

#[test]
fn Test_s09_delete_skill() {
    let (a, b) = Machine::pair("");
    b.apply();
    let link = b.home.join(".agent/skills/own");
    assert!(link.is_symlink());
    delete_skill(&a);
    a.sync();
    b.sync();
    assert!(!b.repo.join(SKILL).exists());
    assert!(!link.is_symlink());
}

#[test]
fn Test_s15_upstream_deletes_edited_skill() {
    let (a, b) = Machine::pair("");
    delete_skill(&a);
    a.sync();
    b.edit(SKILL, "local");
    b.blocked();
    assert_eq!(b.read(SKILL), "local");
    assert!(!b.repo.join(".git/MERGE_HEAD").exists());
}

#[test]
fn Test_s16_hand_merge_is_held() {
    let (a, b) = Machine::pair("");
    a.edit(SKILL, "first");
    a.sync();
    b.edit(OTHER, "second");
    b.commit();
    b.git(&["fetch", "-q"]);
    b.git(&["merge", "--no-commit", "--no-ff", "origin/main"]);
    b.put("config", "hand edit");
    b.commit();
    b.sync();
    assert_eq!(b.git(&["show", "origin/main:config"]), "initial");
    assert_eq!(b.read("config"), "hand edit");
}

#[test]
fn Test_s17_cut_off_runs() {
    let (a, b) = Machine::pair(SETTINGS);
    a.edit(SKILL, "committed");
    a.commit();
    a.sync();
    b.git(&["fetch", "-q"]);
    b.git(&["merge", "--ff-only", "origin/main"]);
    assert_eq!(b.read(SKILL), "committed");
    assert!(!b.home.join("tool.json").exists());
    b.sync();
    assert_eq!(b.settings()["model"], "one");
}

#[test]
fn Test_s21_fresh_deletion_waits() {
    let m = Machine::single("");
    let head = m.head();
    fs::remove_file(m.repo.join(SKILL)).unwrap();
    m.sync();
    assert_eq!(head, m.head());
    settle(&m.repo.join("common/agents/skills"));
    m.sync();
    assert_ne!(head, m.head());
    assert_eq!(m.git(&["ls-files", SKILL]), "");
}

#[test]
fn Test_s23_push_keeps_failing() {
    let (a, _b) = Machine::pair("");
    a.git(&["remote", "set-url", "--push", "origin", "../missing.git"]);
    a.edit(SKILL, "local");
    for _ in 0..2 {
        let out = a.run(&["sync", "--json"]);
        assert!(String::from_utf8_lossy(&out.stdout).contains("push-failed"), "{out:?}");
        assert_eq!(a.git(&["show", &format!("HEAD:{SKILL}")]), "local");
    }
}

#[test]
fn Test_s25_broken_live_json() {
    let m = Machine::single(SETTINGS);
    m.apply();
    write(&m.home.join("tool.json"), "{");
    m.declare(&SETTINGS.replace("one", "updated"));
    m.commit();
    let out = m.run(&["sync"]);
    assert_eq!(m.live("tool.json"), "{");
    assert!(String::from_utf8_lossy(&out.stdout).contains("tool.json"), "{out:?}");
    m.app(json!({"model":"one"}));
    m.sync();
    assert_eq!(m.settings()["model"], "updated");
}

#[test]
fn Test_s26_json_types() {
    let m = Machine::single(r#"m.json("~/tool.json",{value:local(1)});"#);
    m.apply();
    m.app(json!({"value":true}));
    m.declare(r#"m.json("~/tool.json",{value:local(2)});"#);
    m.apply();
    assert_eq!(m.settings()["value"], true);
}

#[test]
fn Test_s27_busy_index() {
    let m = Machine::single("");
    let head = m.head();
    m.edit(SKILL, "draft");
    m.put(".git/index.lock", "");
    m.expect(&["sync"], 1);
    assert_eq!(m.head(), head);
    assert_eq!(m.read(SKILL), "draft");
    fs::remove_file(m.repo.join(".git/index.lock")).unwrap();
    m.sync();
    assert_ne!(m.head(), head);
}

#[test]
fn Test_s28_draft_config() {
    let (a, b) = Machine::pair(SETTINGS);
    b.apply();
    let head = b.head();
    b.put("rig.ts", "export default rig({unfinished");
    a.declare(&SETTINGS.replace("one", "two"));
    a.publish();
    b.expect(&["sync"], 1);
    assert_eq!(b.head(), head);
    assert_eq!(b.settings()["model"], "one");
    b.git(&["checkout", "--", "rig.ts"]);
    b.sync();
    assert_eq!(b.settings()["model"], "two");
}

#[test]
fn Test_s31_local_build() {
    let (a, b) = Machine::pair(SETTINGS);
    b.declare(&SETTINGS.replace("one", "local"));
    b.commit();
    a.put("config", "remote");
    a.publish();
    b.sync();
    assert_eq!(b.read("config"), "remote");
    assert_eq!(b.settings()["model"], "local");
}

#[test]
fn Test_s40_first_apply_keeps_app_keys() {
    let m = Machine::single(SETTINGS);
    m.app(json!({"app":{"window":3}}));
    m.apply();
    assert_eq!(m.settings(), json!({"app":{"window":3},"model":"one","theme":"dark"}));
    let before = m.live("tool.json");
    m.apply();
    assert_eq!(before, m.live("tool.json"));
}

#[test]
fn Test_s41_leaf_in_the_way() {
    let m = Machine::single(SETTINGS);
    m.app(json!({"model":"mine"}));
    m.sync();
    m.apply();
    assert_eq!(m.settings(), json!({"model":"mine","theme":"dark"}));
}

#[test]
fn Test_s42_app_changes_owned_leaf() {
    let m = Machine::single(SETTINGS);
    m.apply();
    m.app(json!({"model":"one","theme":"light","app":true}));
    m.declare(&SETTINGS.replace("one", "two").replace("dark", "dim"));
    m.apply();
    assert_eq!(m.settings(), json!({"model":"two","theme":"light","app":true}));
}

#[test]
fn Test_s43_removed_line() {
    let m = Machine::single(SETTINGS);
    m.apply();
    m.declare(r#"m.json("~/tool.json",{model:"two"});"#);
    m.apply();
    assert_eq!(m.settings()["theme"], "dark");
    assert!(!m.expect(&["apply"], 0).contains("theme"));
}

#[test]
fn Test_s44_overwrite() {
    let m = Machine::single(SETTINGS);
    m.app(json!({"model":"mine","app":true}));
    m.expect(&["apply", "--overwrite", "~/tool.json"], 0);
    assert_eq!(m.settings(), json!({"model":"one","theme":"dark","app":true}));
}

#[test]
fn Test_s45_overwrite_keeps_what_is_in_the_way() {
    let m = Machine::single(SETTINGS);
    m.app(json!({"theme":{"appPreference":1}}));
    m.expect(&["apply", "--overwrite", "~/tool.json"], 0);
    assert_eq!(m.settings()["theme"], json!({"appPreference":1}));
}

#[test]
fn Test_s46_deleted_file() {
    let m = Machine::single(SETTINGS);
    m.apply();
    fs::remove_file(m.home.join("tool.json")).unwrap();
    m.apply();
    assert_eq!(m.settings(), json!({"model":"one","theme":"dark"}));
}

#[test]
fn Test_s47_sync_gives_back() {
    let (a, b) = Machine::pair(SETTINGS);
    b.app(json!({"app":true}));
    b.sync();
    a.declare("");
    a.publish();
    b.sync();
    assert_eq!(b.settings(), json!({"model":"one","theme":"dark","app":true}));
    b.app(json!({"model":"mine"}));
    b.apply();
    assert_eq!(b.settings(), json!({"model":"mine"}));
}

#[test]
fn Test_s49_created_file_goes() {
    let m = Machine::single(SETTINGS);
    m.apply();
    m.declare("");
    m.apply();
    assert_eq!(m.settings(), json!({"model":"one","theme":"dark"}));
    m.app(json!({"model":"released"}));
    m.apply();
    assert_eq!(m.settings()["model"], "released");
}

#[test]
fn Test_s50_target_changes_kind() {
    let m = Machine::single(r#"m.text("~/tool.json","plain");"#);
    m.apply();
    assert_eq!(m.live("tool.json"), "plain");
    m.declare(SETTINGS);
    m.apply();
    assert_eq!(m.settings()["model"], "one");
}

const MARK: &str = r#"m.link("~/rc","config",{sync:true});"#;

#[test]
fn Test_s51_marked_link_travels() {
    let (a, b) = Machine::pair(MARK);
    a.apply();
    b.apply();
    a.edit("config", "update");
    a.sync();
    b.sync();
    assert_eq!(b.live("rc"), "update");
}

#[test]
fn Test_s52_marked_link_quiet() {
    let m = Machine::single(MARK);
    let head = m.head();
    m.put("config", "draft");
    m.sync();
    assert_eq!(m.head(), head);
}

/// Saves as many apps do: a new file takes the place of what was there.
fn app_replaces(path: &Path, text: &str) {
    let new = path.with_extension("new");
    write(&new, text);
    fs::rename(new, path).unwrap();
}

fn is_link(path: &Path) -> bool {
    fs::symlink_metadata(path).unwrap().is_symlink()
}

#[test]
fn Test_s93_marked_link_an_app_replaced_travels() {
    let (a, b) = Machine::pair(MARK);
    a.apply();
    b.apply();
    let rc = a.home.join("rc");
    app_replaces(&rc, "draft");
    a.sync();
    assert_eq!((a.live("rc"), a.read("config")), ("draft".into(), "initial".into()));

    assert!(!a.expect(&["status"], 0).contains("in the way"));
    age(&rc);
    a.expect(&["sync", "--dry-run"], 0);
    assert!(!is_link(&rc));
    a.sync();
    b.sync();
    assert_eq!(b.live("rc"), "draft");
    assert!(is_link(&rc) && !a.home.join("rc.pre-aqt-rig").exists());
}

#[test]
fn Test_s94_replaced_link_never_undoes_another_machine() {
    let (a, b) = Machine::pair(MARK);
    a.apply();
    b.apply();
    let rc = a.home.join("rc");
    app_replaces(&rc, "here");
    b.edit("config", "there");
    b.sync();
    a.sync();
    assert_eq!(a.read("config"), "there");

    app_replaces(&rc, "here again");
    age(&rc);
    let head = a.head();
    assert!(a.expect(&["sync"], 0).contains("both are kept"));
    assert_eq!((a.live("rc"), a.read("config")), ("here again".into(), "there".into()));
    assert_eq!(a.head(), head);
    assert!(a.expect(&["status"], 0).contains("in the way of a link or file: ~/rc"));

    fs::copy(&rc, a.repo.join("config")).unwrap();
    age(&a.repo.join("config"));
    a.sync();
    b.sync();
    assert!(is_link(&rc));
    assert_eq!(b.live("rc"), "here again");
}

#[test]
fn Test_s98_replaced_link_never_overwrites_a_draft() {
    let m = Machine::single(MARK);
    m.apply();
    m.put("config", "draft of the owner");
    m.sync();
    let rc = m.home.join("rc");
    app_replaces(&rc, "app");
    age(&rc);
    m.sync();
    assert_eq!((m.live("rc"), m.read("config")), ("app".into(), "draft of the owner".into()));
    age(&m.repo.join("config"));
    m.sync();
    m.sync();
    assert_eq!(m.read("config"), "app");
    assert!(m.git(&["log", "-p"]).contains("+draft of the owner"));
}

#[test]
fn Test_s99_replaced_link_that_is_no_longer_declared_stays() {
    let (a, b) = Machine::pair(MARK);
    a.apply();
    b.apply();
    let rc = a.home.join("rc");
    app_replaces(&rc, "mine");
    age(&rc);
    a.put("other", "other");
    a.declare(&MARK.replace("\"config\"", "\"other\""));
    a.publish();
    a.sync();
    a.sync();
    assert_eq!((a.live("rc"), a.read("config")), ("mine".into(), "initial".into()));
    a.declare("");
    a.publish();
    a.sync();
    b.sync();
    assert_eq!((a.live("rc"), b.read("config")), ("mine".into(), "initial".into()));
}

#[test]
fn Test_s102_replaced_link_goes_by_what_sync_would_commit() {
    let m = Machine::single(&MARK.replace("\"config\"", "\"./config\""));
    m.apply();
    let rc = m.home.join("rc");
    app_replaces(&rc, "app");
    age(&rc);
    m.sync();
    assert!(is_link(&rc));
    assert!(m.git(&["log", "-p"]).contains("+app"));

    // Two marks that overlap count as none.
    m.put("sub/config", "initial");
    m.declare(r#"m.link("~/rc","sub/config",{sync:true});"#);
    m.commit();
    m.apply();
    app_replaces(&rc, "later");
    age(&rc);
    m.declare(r#"m.link("~/rc","sub/config",{sync:true});m.link("~/sub","sub",{sync:true});"#);
    m.run(&["sync"]);
    assert_eq!((m.live("rc"), m.read("sub/config")), ("later".into(), "initial".into()));
}

/// Git runs the monitor when it looks for changes, which here undoes what sync took a moment ago.
#[cfg(unix)]
#[test]
fn Test_s101_what_an_app_saved_outlives_a_write_just_before_the_commit() {
    use std::os::unix::fs::PermissionsExt;
    let m = Machine::single(MARK);
    m.apply();
    let rc = m.home.join("rc");
    app_replaces(&rc, "app");
    age(&rc);
    let monitor = m.home.join("monitor");
    let config = m.repo.join("config");
    let undo = format!("[ -L {} ] && printf initial > {}", rc.display(), config.display());
    write(&monitor, &format!("#!/bin/sh\n{undo}\nexit 1\n"));
    fs::set_permissions(&monitor, fs::Permissions::from_mode(0o755)).unwrap();
    m.git(&["config", "core.fsmonitor", monitor.to_str().unwrap()]);
    let head = m.head();
    let said = m.expect(&["sync"], 0);
    assert_eq!((m.head(), m.read("config")), (head, "initial".into()));
    assert_eq!(m.live("rc.pre-aqt-rig"), "app");
    assert!(said.contains("rc.pre-aqt-rig"), "{said}");
}

#[test]
fn Test_s103_what_a_filter_hides_from_git_stays_in_place_of_the_link() {
    let (a, b) = Machine::pair(MARK);
    a.apply();
    b.apply();
    write(&a.repo.join(".git/info/attributes"), "config filter=same");
    a.git(&["config", "filter.same.clean", "sed s/changed/initial/"]);
    let rc = a.home.join("rc");
    // As long as what it replaces, since git takes another size for a change without the filter.
    app_replaces(&rc, "changed");
    age(&rc);
    assert!(a.expect(&["sync"], 0).contains("both are kept"));
    // The owner copies it over, as sync says for a file that diverged.
    fs::copy(&rc, a.repo.join("config")).unwrap();
    age(&a.repo.join("config"));
    a.sync();
    b.edit("config", "there");
    b.sync();
    a.sync();
    assert_eq!((a.read("config"), a.live("rc")), ("there".into(), "changed".into()));
}

#[test]
fn Test_s95_status_names_a_replaced_link() {
    let m = Machine::single(r#"m.link("~/rc","config");"#);
    m.apply();
    let rc = m.home.join("rc");
    app_replaces(&rc, "changed");
    age(&rc);
    m.sync();
    assert_eq!((m.live("rc"), m.read("config")), ("changed".into(), "initial".into()));
    let status: Value = serde_json::from_str(&m.expect(&["status", "--json"], 0)).unwrap();
    let findings = status["health"]["findings"].as_array().unwrap();
    assert!(findings.iter().any(|finding| finding["code"] == "in-the-way"), "{status}");
}

#[test]
fn Test_s60_one_mark_per_path() {
    let m = Machine::single(
        r#"m.link("~/rc","common",{sync:true});m.link("~/inner","common/agents",{sync:true});"#,
    );
    let out = m.run(&["validate"]);
    assert!(!out.status.success());
    assert!(String::from_utf8_lossy(&out.stdout).contains("sync: true"), "{out:?}");
}

#[test]
fn Test_s72_sync_puts_enforced_settings_back() {
    let m = Machine::single(SETTINGS);
    m.sync();
    m.app(json!({"model":"app","theme":"light"}));
    m.sync();
    assert_eq!(m.settings(), json!({"model":"one","theme":"light"}));
}

#[test]
fn Test_s73_skill_in_group_travels() {
    let (a, b) = Machine::pair("");
    a.edit(OTHER, "group");
    a.sync();
    b.sync();
    assert_eq!(b.live(".agent/skills/other/SKILL.md"), "group");
}

#[test]
fn Test_s75_unrecorded_skill_link_follows_a_move() {
    let m = Machine::single("");
    let link = m.home.join(".agent/skills/own");
    fs::create_dir_all(link.parent().unwrap()).unwrap();
    let old = m.repo.join(SKILL).parent().unwrap().to_path_buf();
    #[cfg(unix)]
    std::os::unix::fs::symlink(&old, &link).unwrap();
    #[cfg(windows)]
    std::os::windows::fs::symlink_dir(&old, &link).unwrap();
    fs::rename(old, m.repo.join("common/agents/skills/team/own")).unwrap();
    m.apply();
    assert_eq!(m.live(".agent/skills/own/SKILL.md"), "initial");
}

#[test]
fn Test_s76_imported_data_is_a_build_input() {
    let m = Machine::single(r#"m.text("~/model",cfg.model);"#);
    m.put("rig.ts", &format!("import cfg from \"./values.toml\";\n{}", m.read("rig.ts")));
    m.put("values.toml", "model='one'");
    m.commit();
    m.sync();
    m.put("values.toml", "model='draft'");
    m.sync();
    assert_eq!(m.live("model"), "one");
    m.apply();
    assert_eq!(m.live("model"), "draft");
}

fn sharing() -> (Machine, Machine) {
    let (a, b) = Machine::pair(
        r#"m.json("~/tool.json",{model:"one",theme:sync("dark",["dark","light","dim"])});"#,
    );
    a.sync();
    b.sync();
    (a, b)
}

#[test]
fn Test_s76_shared_setting_reaches_every_machine() {
    let (a, b) = sharing();
    a.app(json!({"model":"one","theme":"light"}));
    a.sync();
    b.sync();
    assert_eq!(b.settings()["theme"], "light");
    let head = a.head();
    a.sync();
    assert_eq!(a.head(), head);
}

#[test]
fn Test_s77_shared_setting_conflict_keeps_both_apps() {
    let (a, b) = sharing();
    a.app(json!({"theme":"light"}));
    b.app(json!({"theme":"dim"}));
    a.sync();
    let said = b.expect(&["sync"], 0);
    assert!(!said.contains("dim"));
    a.sync();
    assert_eq!(b.settings()["theme"], "dim");
    assert_eq!(a.settings()["theme"], "light");
}

#[test]
fn Test_s78_only_shared_keys_are_committed() {
    let (a, b) = sharing();
    a.app(json!({"model":"other","theme":"light","app":"private"}));
    a.sync();
    assert!(!a.git(&["show", "origin/main"]).contains("private"));
    b.sync();
    assert_eq!(b.settings(), json!({"model":"one","theme":"light"}));
}

#[test]
fn Test_s79_unpushed_config_holds_shared_settings() {
    let (a, b) = sharing();
    a.put("config", "draft");
    a.commit();
    a.app(json!({"theme":"light"}));
    a.sync();
    b.sync();
    assert_eq!(b.settings()["theme"], "dark");
    assert_eq!(b.read("config"), "initial");
}

#[test]
fn Test_s48_profile_switch() {
    let m = Machine::single("");
    let os = if cfg!(windows) {
        "windows"
    } else if cfg!(target_os = "macos") {
        "mac"
    } else {
        "linux"
    };
    m.put("rig.ts",&format!(r#"import {{profile,rig,local}} from "aqt-rig";
export default rig({{profiles:{{work:profile("{os}",m=>{{{SETTINGS}}}),personal:profile("{os}",()=>{{}})}},default:{{{os}:"personal"}}}});"#));
    m.app(json!({"app":true}));
    let prefs = m.home.join(".config/aqt-rig/machine.yaml");
    write(&prefs, "profile: work\n");
    m.apply();
    assert_eq!(m.settings()["model"], "one");
    write(&prefs, "profile: personal\n");
    m.apply();
    assert_eq!(m.settings(), json!({"app":true,"model":"one","theme":"dark"}));
}

mod steps {
    use super::*;
    const POSIX_INSTALL: &str = r#"echo added > "$HOME/installed""#;
    const POSIX_UNDO: &str = r#"rm "$HOME/installed""#;
    const POSIX_READY: &str = r#"test -f "$HOME/ready" && "#;
    const WINDOWS_INSTALL: &str = r#"Set-Content "$env:HOME/installed" added -Encoding ascii"#;
    const WINDOWS_UNDO: &str = r#"Remove-Item "$env:HOME/installed""#;
    const WINDOWS_READY: &str = r#"if (!(Test-Path "$env:HOME/ready")) { exit 1 }; "#;

    fn step(run: &str, windows_run: &str, undo: &str, windows_undo: &str) -> String {
        format!(
            r#"m.step("tool",{{check:exists("~/installed"),run:m.os === "windows" ? pwsh`{windows_run}` : shell`{run}`,undo:m.os === "windows" ? pwsh`{windows_undo}` : shell`{undo}`}});"#
        )
    }

    #[test]
    fn Test_s12_apply_retry() {
        let m = Machine::single(&step(
            &format!("{POSIX_READY}{POSIX_INSTALL}"),
            &format!("{WINDOWS_READY}{WINDOWS_INSTALL}"),
            POSIX_UNDO,
            WINDOWS_UNDO,
        ));
        let out = m.run(&["sync"]);
        assert!(!out.status.success(), "{out:?}");
        assert!(!m.home.join("installed").exists());
        write(&m.home.join("ready"), "");
        m.sync();
        assert_eq!(m.live("installed").trim(), "added");
    }

    #[test]
    fn Test_s61_step_undone() {
        let m = Machine::single(&step(POSIX_INSTALL, WINDOWS_INSTALL, POSIX_UNDO, WINDOWS_UNDO));
        m.apply();
        m.declare("");
        m.commit();
        m.sync();
        assert!(m.home.join("installed").exists());
        m.apply();
        assert!(!m.home.join("installed").exists());
    }

    #[test]
    fn Test_s62_step_found_in_place() {
        let m = Machine::single(&step(POSIX_INSTALL, WINDOWS_INSTALL, POSIX_UNDO, WINDOWS_UNDO));
        write(&m.home.join("installed"), "mine");
        m.apply();
        m.declare("");
        m.apply();
        assert_eq!(m.live("installed"), "mine");
    }

    #[test]
    fn Test_s63_undo_fails() {
        let m = Machine::single(&step(
            POSIX_INSTALL,
            WINDOWS_INSTALL,
            &format!("{POSIX_READY}{POSIX_UNDO}"),
            &format!("{WINDOWS_READY}{WINDOWS_UNDO}"),
        ));
        m.apply();
        m.declare("");
        m.expect(&["apply"], 1);
        assert!(m.home.join("installed").exists());
        write(&m.home.join("ready"), "");
        m.apply();
        assert!(!m.home.join("installed").exists());
    }

    #[test]
    fn Test_s64_step_renamed() {
        let m = Machine::single(&step(POSIX_INSTALL, WINDOWS_INSTALL, POSIX_UNDO, WINDOWS_UNDO));
        m.apply();
        m.declare(
            &step(POSIX_INSTALL, WINDOWS_INSTALL, POSIX_UNDO, WINDOWS_UNDO)
                .replace("tool", "renamed"),
        );
        m.apply();
        assert!(m.home.join("installed").exists());
        m.declare("");
        m.apply();
        assert!(!m.home.join("installed").exists());
    }
}

fn conditional(required: bool, step: &str) -> Machine {
    let m = Machine::single(&format!(
        r#"{step}m.when(env.GIT_SIGNING_FORMAT.is("ssh"),()=>m.text("~/signing","ssh"));"#
    ));
    let mode = if required { "required" } else { "optional" };
    m.put(
        ".env.schema",
        &format!("# ---\n\n# @sensitive=false @{mode} @type=enum(ssh, gpg)\nGIT_SIGNING_FORMAT=\n"),
    );
    m.commit();
    m
}

#[test]
fn Test_s32_when_holds() {
    let m = conditional(false, "");
    m.put(".env.local", "GIT_SIGNING_FORMAT=ssh\n");
    m.sync();
    assert_eq!(m.live("signing"), "ssh");
}
#[test]
fn Test_s33_when_does_not_hold() {
    let m = conditional(false, "");
    m.put(".env.local", "GIT_SIGNING_FORMAT=gpg\n");
    assert!(m.expect(&["sync"], 0).contains("skipped, since"));
    assert!(!m.home.join("signing").exists());
}
#[test]
fn Test_s34_when_undecided() {
    let m = conditional(true, "");
    assert!(m.expect(&["sync"], 0).contains("waits for GIT_SIGNING_FORMAT"));
    m.put(".env.local", "GIT_SIGNING_FORMAT=ssh\n");
    m.sync();
    assert_eq!(m.live("signing"), "ssh");
}
#[test]
fn Test_s35_when_optional_unset() {
    let m = conditional(false, "");
    let said = m.expect(&["sync"], 0);
    assert!(
        said.contains("skipped, since") && !said.contains("waits for GIT_SIGNING_FORMAT"),
        "{said}"
    );
    assert!(!m.home.join("signing").exists());
}
#[test]
fn Test_s36_when_after_step() {
    let run = r#"m.os === "windows"
        ? pwsh`Set-Content "$env:DOTFILES/.env.local" GIT_SIGNING_FORMAT=ssh -Encoding ascii`
        : shell`echo GIT_SIGNING_FORMAT=ssh > "$DOTFILES/.env.local"`"#;
    let m = conditional(
        true,
        &format!(r#"m.step("configure",{{check:exists("~/.unused"),run:{run}}});"#),
    );
    m.sync();
    assert!(!m.home.join("signing").exists());
    m.sync();
    assert_eq!(m.live("signing"), "ssh");
}

fn trust(signer: &Machine, receiver: &Machine) {
    let key = signer.home.join("key");
    let output = signer
        .cmd("ssh-keygen")
        .args(["-q", "-t", "ed25519", "-N", "", "-f"])
        .arg(&key)
        .output()
        .unwrap();
    assert!(output.status.success(), "{output:?}");
    signer.git(&["config", "gpg.format", "ssh"]);
    signer.git(&["config", "user.signingKey", key.to_str().unwrap()]);
    write(&receiver.home.join("allowed"), &format!("test@example.com {}", signer.live("key.pub")));
    write(&receiver.home.join(".config/aqt-rig/machine.yaml"), "signers: ~/allowed\n");
}

fn signed(m: &Machine) {
    m.git(&["add", "-A"]);
    m.git(&["commit", "-qS", "--allow-empty", "-m", "trusted"]);
}

fn trusted_pair() -> (Machine, Machine) {
    let (a, b) = Machine::pair("");
    trust(&a, &b);
    (a, b)
}

#[test]
fn Test_s65_unsigned_config_held() {
    let (a, b) = trusted_pair();
    let head = b.head();
    a.put("config", "changed");
    a.publish();
    b.blocked();
    assert_eq!(b.head(), head);
    signed(&a);
    a.git(&["push"]);
    b.sync();
    assert_eq!(b.read("config"), "changed");
}

#[test]
fn Test_s66_skills_travel_unsigned() {
    let (a, b) = trusted_pair();
    a.edit(SKILL, "changed");
    a.sync();
    b.sync();
    assert_eq!(b.read(SKILL), "changed");
}

#[test]
fn Test_s67_older_signed_config_held() {
    let (a, b) = trusted_pair();
    a.put("config", "older");
    signed(&a);
    a.put("config", "newest");
    signed(&a);
    a.put("config", "older");
    a.publish();
    b.blocked();
    assert_eq!(b.read("config"), "initial");
}

#[test]
fn Test_s68_signers_unreadable() {
    let (a, b) = trusted_pair();
    fs::remove_file(b.home.join("allowed")).unwrap();
    a.put("config", "updated");
    signed(&a);
    a.git(&["push"]);
    b.blocked();
    assert_eq!(b.read("config"), "initial");
}

#[test]
fn Test_s69_merged_config_held() {
    let (a, b) = trusted_pair();
    a.put("config", "first\na\nb\nc\nd\nlast\n");
    signed(&a);
    a.git(&["push"]);
    b.sync();
    a.put("config", "remote\na\nb\nc\nd\nlast\n");
    signed(&a);
    a.git(&["push"]);
    let local = "first\na\nb\nc\nd\nlocal\n";
    b.put("config", local);
    b.commit();
    let head = b.head();
    b.blocked();
    assert_eq!(b.head(), head);
    assert_eq!(b.read("config"), local);
}

#[test]
fn Test_s70_marker_makes_no_skill() {
    let (a, b) = trusted_pair();
    a.put("common/agents/skills/tools/run.sh", "data");
    signed(&a);
    a.git(&["push"]);
    b.sync();
    let marker = "common/agents/skills/tools/SKILL.md";
    a.put(marker, "now a skill");
    a.publish();
    b.blocked();
    assert!(!b.repo.join(marker).exists());
}

#[test]
fn Test_s71_skill_renamed_in_case() {
    let (a, b) = trusted_pair();
    a.git(&["mv", "common/agents/skills/own", "rename"]);
    a.git(&["mv", "rename", "common/agents/skills/Own"]);
    a.publish();
    b.sync();
    assert!(b.git(&["ls-files"]).contains("skills/Own/SKILL.md"));
}

#[test]
fn Test_s74_marker_in_group_makes_no_skill() {
    let (a, b) = trusted_pair();
    let tool = "common/agents/skills/team/tools/run.sh";
    a.put(tool, "signed");
    signed(&a);
    a.put("common/agents/skills/team/tools/SKILL.md", "now a skill");
    a.put(tool, "unsigned");
    a.publish();
    b.blocked();
    assert!(!b.repo.join(tool).exists());
}

#[test]
fn Test_s80_signers_take_a_shared_setting_only_with_a_trusted_signature() {
    let (a, b) = sharing();
    trust(&a, &b);
    a.git(&["config", "commit.gpgSign", "true"]);
    a.app(json!({"theme":"light"}));
    a.sync();
    b.sync();
    assert_eq!(b.settings()["theme"], "light");
    a.git(&["config", "commit.gpgSign", "false"]);
    a.app(json!({"theme":"dim"}));
    a.sync();
    b.blocked();
    assert_eq!(b.settings()["theme"], "light");
}

#[test]
fn Test_s81_scheduled_sync_signs_only_without_a_prompt() {
    let (a, b) = sharing();
    trust(&a, &b);
    a.git(&["config", "commit.gpgSign", "true"]);
    a.git(&["config", "gpg.ssh.program", "unavailable"]);
    let head = a.head();
    a.app(json!({"theme":"light"}));
    a.expect(&["sync", "--scheduled"], 0);
    assert_eq!(a.head(), head);
    #[cfg(unix)]
    {
        a.git(&["config", "--unset", "gpg.ssh.program"]);
        a.expect(&["sync", "--scheduled"], 0);
        b.sync();
        assert_eq!(b.settings()["theme"], "light");
    }
}

#[test]
fn Test_s82_unsigned_pin_asks_for_no_release() {
    let (a, b) = trusted_pair();
    let head = b.head();
    a.put("rig.yaml", "rig: \">=100.0.0\"\n");
    a.publish();
    let said = b.expect(&["sync", "--scheduled", "--json"], 3);
    assert!(said.contains("update-refused"), "{said}");
    assert_eq!(b.head(), head);
}

#[test]
fn Test_s83_signature_from_another_repository_approves_nothing() {
    let (a, b) = trusted_pair();
    let head = b.head();
    a.git(&["checkout", "--orphan", "unrelated"]);
    a.put("config", "unrelated");
    signed(&a);
    a.git(&["checkout", "main"]);
    a.git(&["merge", "--allow-unrelated-histories", "-s", "ours", "--no-commit", "unrelated"]);
    a.put("config", "unrelated");
    a.publish();
    b.blocked();
    assert_eq!(b.head(), head);
    signed(&a);
    a.git(&["push"]);
    b.sync();
    assert_eq!(b.read("config"), "unrelated");
}

#[test]
fn Test_s84_signed_history_comes_in() {
    let (a, b) = trusted_pair();
    a.put("config", "trusted");
    signed(&a);
    a.put(SKILL, "new skill");
    a.publish();
    b.sync();
    assert_eq!(b.read("config"), "trusted");
    assert_eq!(b.read(SKILL), "new skill");
}

#[test]
fn extensions_run_the_committed_program_and_report_failures() {
    let m = Machine::single("");
    write(
        &m.home.join(".config/aqt-rig/machine.yaml"),
        &format!("repo: {}\n", json!(m.repo.to_str().unwrap().replace('\\', "/"))),
    );
    let probe = "extensions/probe/index.ts";
    m.put(
        probe,
        r#"import { writeFileSync } from "node:fs";
import { readEvent } from "../../.rig/aqt-rig.ts";
const {event, status} = await readEvent();
writeFileSync(process.env.HOME + "/event", event + " " + status.apply.state);
"#,
    );
    m.put("extensions/broken/index.ts", "throw new Error('test failure');\n");
    m.commit();
    m.put(probe, "throw new Error('uncommitted edit');\n");
    m.apply();
    let status: Value = serde_json::from_str(&m.expect(&["status", "--json"], 0)).unwrap();
    let extensions = &status["extensions"];
    assert_eq!(extensions["commit"], m.head(), "{extensions}");
    let failed = extensions["failed"].as_array().unwrap();
    assert_eq!(failed.len(), 1, "{extensions}");
    assert_eq!(failed[0]["name"], "broken");
    assert_eq!(failed[0]["event"], "apply");
    assert!(failed[0]["error"].as_str().unwrap().contains("test failure"), "{extensions}");
    assert_eq!(m.live("event"), format!("apply {}", status["apply"]["state"].as_str().unwrap()));
}

#[test]
fn a_profile_step_can_install_the_global_skill() {
    let binary = json!(env!("CARGO_BIN_EXE_aqt-rig").replace('\\', "/"));
    let run = r#"m.os === "windows"
        ? pwsh`& "$env:RIG_BINARY" --home "$env:HOME" skill install --global`
        : shell`"$RIG_BINARY" --home "$HOME" skill install --global`"#;
    let m = Machine::single(&format!(
        r#"m.step("skill",{{check:exists("~/.agents/skills/aqt-rig/SKILL.md"),env:{{RIG_BINARY:{binary}}},run:{run}}});"#
    ));
    m.apply();
    assert!(m.home.join(".agents/skills/aqt-rig/SKILL.md").is_file());
}

/// Ends aqt-rig where it is about to commit, as a killed process would.
#[cfg(unix)]
fn killed_before_commit(m: &Machine) {
    use std::os::unix::fs::PermissionsExt;
    let path = std::env::var_os("PATH").unwrap();
    let git =
        std::env::split_paths(&path).map(|folder| folder.join("git")).find(|git| git.is_file());
    let programs = m.root.path().join("programs");
    let script = format!(
        "#!/bin/sh\ncase \" $* \" in *\" commit -q \"*) kill -9 $PPID; exit 1;; esac\nexec '{}' \"$@\"\n",
        git.unwrap().display()
    );
    write(&programs.join("git"), &script);
    fs::set_permissions(programs.join("git"), fs::Permissions::from_mode(0o755)).unwrap();
    let paths = [programs].into_iter().chain(std::env::split_paths(&path));
    let mut sync = m.cmd(env!("CARGO_BIN_EXE_aqt-rig"));
    sync.arg("--home").arg(&m.home).arg("--repo").arg(&m.repo).arg("sync");
    let ended = sync.env("PATH", std::env::join_paths(paths).unwrap()).output().unwrap();
    assert_eq!(ended.status.code(), None, "{ended:?}");
}

#[cfg(unix)]
fn sync_with_hook(m: &Machine, name: &str, body: &str) -> Output {
    use std::os::unix::fs::PermissionsExt;
    let hook = m.repo.join(".git/hooks").join(name);
    write(&hook, &format!("#!/bin/sh\n{body}\n"));
    fs::set_permissions(&hook, fs::Permissions::from_mode(0o755)).unwrap();
    let output = m.run(&["sync"]);
    fs::remove_file(hook).unwrap();
    output
}

#[cfg(unix)]
#[test]
fn Test_s90_rig_killed_during_commit_recovers_on_next_sync() {
    let m = Machine::single("");
    m.edit(SKILL, "edit");
    let output = sync_with_hook(
        &m,
        "pre-commit",
        "git_pid=$PPID; rig=$(ps -o ppid= -p $git_pid | tr -d ' '); kill -9 $rig; sleep 0.3",
    );
    assert_eq!(output.status.code(), None, "{output:?}");
    std::thread::sleep(Duration::from_millis(1500));
    assert_eq!(m.git(&["show", &format!("HEAD:{SKILL}")]), "edit");
    m.sync();
    assert_eq!(m.git(&["status", "--porcelain"]), "");
    m.edit(SKILL, "later edit");
    m.sync();
    assert_eq!(m.git(&["show", &format!("HEAD:{SKILL}")]), "later edit");
}

#[cfg(unix)]
#[test]
fn Test_s92_record_note_survives_a_slow_orphaned_commit() {
    let m = Machine::single("");
    m.edit(SKILL, "edit");
    let output = sync_with_hook(
        &m,
        "pre-commit",
        "git_pid=$PPID; rig=$(ps -o ppid= -p $git_pid | tr -d ' '); kill -9 $rig; sleep 5",
    );
    assert_eq!(output.status.code(), None, "{output:?}");
    // The second run overlaps the orphaned hook. It must leave the durable note in place.
    let _ = m.run(&["sync"]);
    std::thread::sleep(Duration::from_secs(6));
    m.sync();
    assert_eq!(m.git(&["status", "--porcelain"]), "");
    m.edit(SKILL, "later edit");
    m.sync();
    assert_eq!(m.git(&["show", &format!("HEAD:{SKILL}")]), "later edit");
}

#[cfg(unix)]
#[test]
fn Test_s91_index_lock_during_repair_recovers_on_next_sync() {
    let m = Machine::single("");
    m.edit(SKILL, "edit");
    let output = sync_with_hook(&m, "post-commit", ": > \"$(git rev-parse --git-dir)/index.lock\"");
    assert_ne!(output.status.code(), Some(0), "{output:?}");
    assert_eq!(m.git(&["status", "--porcelain"]), "MM common/agents/skills/own/SKILL.md");
    fs::remove_file(m.repo.join(".git/index.lock")).unwrap();
    m.sync();
    assert_eq!(m.git(&["status", "--porcelain"]), "");
}

#[cfg(unix)]
#[test]
fn Test_s85_killed_before_commit() {
    let new = "common/agents/skills/own/new.md";
    // What the owner may do before the next sync.
    let nothing: fn(&Machine) = |_| {};
    let commits: fn(&Machine) = |m| {
        m.put("config", "mine");
        m.git(&["commit", "-qm", "mine", "--", "config"]);
    };
    for owner in [nothing, commits] {
        let m = Machine::single("");
        m.edit(SKILL, "edit");
        m.edit(new, "new");
        settle(&m.repo.join("common/agents/skills"));
        killed_before_commit(&m);
        owner(&m);
        m.sync();
        assert_eq!(m.git(&["show", &format!("HEAD:{SKILL}")]), "edit");
        assert_eq!(m.git(&["show", &format!("HEAD:{new}")]), "new");
        assert_eq!(m.git(&["status", "--porcelain"]), "");
    }
}

#[cfg(unix)]
#[test]
fn Test_s88_deleted_after_a_kill() {
    let new = "common/agents/skills/own/new.md";
    let m = Machine::single("");
    m.edit(new, "new");
    settle(&m.repo.join("common/agents/skills"));
    killed_before_commit(&m);
    fs::remove_file(m.repo.join(new)).unwrap();
    m.sync();
    assert_eq!(m.git(&["status", "--porcelain"]), "");
}

#[cfg(unix)]
#[test]
fn Test_s89_folder_file_swap_after_a_kill() {
    let old = "common/agents/skills/own/nested/file.md";
    let replacement = "common/agents/skills/own/nested";
    let m = Machine::single("");
    m.put(old, "old");
    m.commit();
    settle(&m.repo.join("common/agents/skills"));
    fs::remove_dir_all(m.repo.join("common/agents/skills/own/nested")).unwrap();
    m.edit(replacement, "new");
    settle(&m.repo.join("common/agents/skills"));
    killed_before_commit(&m);
    m.sync();
    assert_eq!(m.git(&["show", &format!("HEAD:{replacement}")]), "new");
    assert!(!m.git(&["ls-tree", "-r", "--name-only", "HEAD"]).lines().any(|path| path == old));
    assert_eq!(m.git(&["status", "--porcelain"]), "");
}

/// The owner's own staging after a crash stays theirs, and sync goes on with everything else.
#[cfg(unix)]
#[test]
fn Test_s86_staged_after_a_kill() {
    let m = Machine::single("");
    m.edit(SKILL, "edit");
    killed_before_commit(&m);
    m.edit(SKILL, "staged by the owner");
    m.git(&["add", SKILL]);
    m.edit(OTHER, "other edit");
    m.sync();
    assert_eq!(m.git(&["show", &format!(":{SKILL}")]), "staged by the owner");
    assert_eq!(m.git(&["show", &format!("HEAD:{SKILL}")]), "initial");
    assert_eq!(m.git(&["show", &format!("HEAD:{OTHER}")]), "other edit");
}

/// Git shows no change of a file it was told to skip. The rest of its skill still goes out.
#[test]
fn Test_s87_skipped_file_of_a_skill() {
    let m = Machine::single("");
    let notes = "common/agents/skills/own/notes.md";
    m.git(&["update-index", "--skip-worktree", SKILL]);
    m.edit(SKILL, "only here");
    m.edit(notes, "notes");
    settle(&m.repo.join("common/agents/skills"));
    m.sync();
    assert_eq!(m.git(&["show", &format!("HEAD:{notes}")]), "notes");
    assert_eq!(m.git(&["show", &format!("HEAD:{SKILL}")]), "initial");
    assert_eq!(m.read(SKILL), "only here");
}
