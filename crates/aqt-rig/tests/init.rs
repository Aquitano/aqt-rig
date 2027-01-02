//! Runs `init` as a program of its own, with a git that a test wrote and no other program.

#![cfg(unix)]
#![allow(clippy::unwrap_used)]

use std::fs;
use std::os::unix::fs::PermissionsExt;
use std::path::{Path, PathBuf};
use std::process::{Command, Output};

const RIG: &str = r#"import { profile, rig } from "aqt-rig";
const main = (os) => profile(os, (m) => m.text("~/.greeting", "hello\n"));
export default rig({
  profiles: { linux: main("linux"), mac: main("mac") },
  default: { linux: "linux", mac: "mac" },
});
"#;

const URL: &str = "https://example.test/rig.git";

fn init(home: &Path, programs: &Path, url: &str, git: &str) -> Output {
    let script = programs.join("git");
    fs::write(&script, format!("#!/bin/sh\n{git}\n")).unwrap();
    fs::set_permissions(&script, fs::Permissions::from_mode(0o755)).unwrap();
    Command::new(env!("CARGO_BIN_EXE_aqt-rig"))
        .args(["init", url, "--no-timer", "--install-tools", "never"])
        .current_dir(home)
        .env_clear()
        .envs([("HOME", home), ("PATH", programs)])
        .output()
        .unwrap()
}

fn folders(root: &Path) -> [PathBuf; 3] {
    let folders = ["home", "programs", "remote"].map(|name| root.join(name));
    folders.iter().for_each(|folder| fs::create_dir(folder).unwrap());
    fs::write(folders[2].join("rig.yaml"), "").unwrap();
    fs::write(folders[2].join("rig.ts"), RIG).unwrap();
    folders
}

#[test]
fn a_clone_that_was_cut_off_blocks_no_later_init() {
    let folder = tempfile::tempdir().unwrap();
    let [home, programs, remote] = folders(folder.path());
    let checkout = home.join(".dotfiles");

    let cut_off = r#"/bin/mkdir -p "$5" && : > "$5/rig.yaml" && kill -9 $PPID"#;
    assert_eq!(init(&home, &programs, URL, cut_off).status.code(), None);
    assert!(!checkout.exists());

    let clone = format!(
        r#"[ "$1" = clone ] && /bin/mkdir -p "${{5%/*}}" && /bin/cp -R '{}' "$5""#,
        remote.display()
    );
    let ended = init(&home, &programs, URL, &clone);
    assert!(ended.status.success(), "{ended:?}");
    assert!(checkout.join("rig.ts").exists());
    // Nobody can tell what the killed one left from a folder of the owner, so it stays.
    let left = beside(&home);
    assert_eq!(left.len(), 1);
    let permissions = fs::metadata(home.join(&left[0])).unwrap().permissions();
    assert_eq!(permissions.mode() & 0o777, 0o700);
    assert_eq!(fs::read_to_string(home.join(".greeting")).unwrap(), "hello\n");
}

/// The names in the home folder that a clone uses beside the checkout.
fn beside(home: &Path) -> Vec<String> {
    let names = fs::read_dir(home).unwrap().map(|entry| entry.unwrap().file_name());
    let names = names.map(|name| name.into_string().unwrap());
    let mut names: Vec<_> = names.filter(|name| name.contains("aqt-rig-clone")).collect();
    names.sort();
    names
}

fn installed_git() -> PathBuf {
    let path = std::env::var_os("PATH").unwrap();
    std::env::split_paths(&path).map(|folder| folder.join("git")).find(|git| git.is_file()).unwrap()
}

/// Runs the git of this machine with the folders that its own programs need.
fn real_git(before: &str) -> String {
    let path = std::env::var("PATH").unwrap();
    format!("PATH='{path}'; export PATH\n{before}\nexec '{}' \"$@\"", installed_git().display())
}

fn committed(repo: &Path) {
    fs::create_dir_all(repo).unwrap();
    fs::write(repo.join("rig.yaml"), "").unwrap();
    fs::write(repo.join("rig.ts"), RIG).unwrap();
    let identity = ["-c", "user.name=a", "-c", "user.email=a@example.org"];
    for args in [&["init", "-q"][..], &["add", "-A"], &["commit", "-qm", "a"]] {
        let mut git = Command::new(installed_git());
        for (name, _) in std::env::vars_os() {
            if rig_sync::points_elsewhere(&name.to_string_lossy()) {
                git.env_remove(name);
            }
        }
        git.arg("-C").arg(repo).args(identity).args(["-c", "commit.gpgSign=false"]).args(args);
        assert!(git.env("HOME", repo).status().unwrap().success(), "{args:?}");
    }
}

/// The repo and a link have names like the folder that init clones in, so a cleanup by name would take them.
#[test]
fn a_clone_removes_nothing_that_it_did_not_make() {
    for (fails, is_alone) in [(false, true), (true, true), (false, false), (true, false)] {
        let folder = tempfile::tempdir().unwrap();
        let [home, programs, elsewhere] = folders(folder.path());
        let source = home.join("..dotfiles.aqt-rig-clone").join("clone");
        committed(&source);
        let mut mine = vec![source.join("untracked"), elsewhere.join("linked")];
        if !is_alone {
            mine.push(source.with_file_name("beside"));
        }
        mine.iter().for_each(|file| fs::write(file, "mine").unwrap());
        std::os::unix::fs::symlink(&elsewhere, home.join("..dotfiles.aqt-rig-clone-1")).unwrap();
        let before = beside(&home);
        let git = if fails { "exit 1".into() } else { real_git("") };
        let ended = init(&home, &programs, source.to_str().unwrap(), &git);
        assert_eq!(ended.status.success(), !fails, "{ended:?}");
        assert_eq!(home.join(".dotfiles/rig.ts").exists(), !fails, "{ended:?}");
        for file in &mine {
            assert_eq!(fs::read_to_string(file).unwrap(), "mine", "{file:?}");
        }
        assert_eq!(beside(&home), before);
    }
}

/// A filter of the owner's runs in the unfinished clone and may write beside it.
#[test]
fn a_failed_clone_keeps_what_a_filter_wrote_beside_it() {
    let folder = tempfile::tempdir().unwrap();
    let [home, programs, remote] = folders(folder.path());
    fs::write(remote.join(".gitattributes"), "rig.yaml filter=x\n").unwrap();
    committed(&remote);
    let filter = r#"set -- -c filter.x.required=true -c 'filter.x.smudge=echo mine > ../retained; exit 1' "$@""#;
    let ended = init(&home, &programs, remote.to_str().unwrap(), &real_git(filter));
    assert!(!ended.status.success() && !home.join(".dotfiles").exists(), "{ended:?}");
    let left = beside(&home);
    assert_eq!(left.len(), 1, "{left:?}");
    let left: Vec<_> = fs::read_dir(home.join(&left[0]))
        .unwrap()
        .map(|entry| entry.unwrap().file_name())
        .collect();
    assert_eq!(left, ["retained"], "{ended:?}");
}

#[test]
fn a_whole_clone_stays_when_only_its_hook_fails() {
    let folder = tempfile::tempdir().unwrap();
    let [home, programs, remote] = folders(folder.path());
    let hook_fails = format!(
        r#"case " $* " in
" clone "*) /bin/mkdir -p "${{5%/*}}" && exec /bin/cp -R '{}' "$5";;
*" rev-parse "*) echo 1234;;
*" read-tree -m -u HEAD "*) exit 0;;
*" hook -h "*) exit 129;;
" -C $HOME/.dotfiles hook run "*" 0000 1234 1 ") echo post-checkout failed >&2; exit 1;;
*) exit 1;;
esac"#,
        remote.display()
    );
    let ended = init(&home, &programs, URL, &hook_fails);
    assert!(!ended.status.success());
    assert!(String::from_utf8_lossy(&ended.stderr).contains("post-checkout failed"), "{ended:?}");
    assert!(home.join(".dotfiles").join("rig.ts").exists());
}

#[test]
fn no_login_of_the_url_is_shown() {
    let folder = tempfile::tempdir().unwrap();
    let [home, programs, _] = folders(folder.path());
    for url in ["https://me:s3cret@example.test/rig.git", "ssh://git:s3cret@example.test/rig.git"] {
        let git = r#"echo "fatal: could not read from '$4'" >&2; exit 128"#;
        let ended = init(&home, &programs, url, git);
        let said = [ended.stdout, ended.stderr].concat();
        let said = String::from_utf8_lossy(&said);
        assert!(said.contains("could not read from") && !said.contains("s3cret"), "{said}");
    }
}

/// What a host adds to the home folder is its alone, also where another host declares the same target.
#[cfg(target_os = "linux")]
#[test]
fn a_machine_under_hosts_takes_its_profile_with_what_it_adds() {
    let folder = tempfile::tempdir().unwrap();
    let [home, programs, remote] = folders(folder.path());
    let release = fs::read_to_string("/etc/os-release").unwrap();
    let id = release.lines().find_map(|line| line.strip_prefix("ID=")).unwrap().trim_matches('"');
    if !["ubuntu", "debian"].contains(&id) {
        return;
    }
    let other = if id == "ubuntu" { "debian" } else { "ubuntu" };
    let rig = format!(
        r#"import {{ auto, host, profile, rig }} from "aqt-rig";
const server = (distro) => profile(distro, (m) => m.text("~/.greeting", "hello\n"), auto("x", () => {{}}));
const own = server("{id}"), other = server("{other}");
const adds = (text) => (m) => {{ m.text("~/.own", text); m.skills("~/.claude/skills", "skills"); }};
export default rig({{
  profiles: {{ own, other, linux: profile("linux", () => {{}}) }},
  hosts: {{ another: host(own, {{ user: "me" }}, adds("another")), "HOSTNAME": host(own, {{ user: "me" }}, adds("this")) }},
  default: {{ linux: "linux" }},
}});
"#
    );
    let hostname = Command::new("hostname").arg("-s").output().unwrap().stdout;
    let hostname = String::from_utf8(hostname).unwrap().trim().to_lowercase();
    fs::write(remote.join("rig.ts"), rig.replace("HOSTNAME", &hostname)).unwrap();
    fs::create_dir_all(remote.join("skills/one")).unwrap();
    fs::write(remote.join("skills/one/SKILL.md"), "---\nname: one\ndescription: x\n---\n").unwrap();
    let clone = format!(
        r#"[ "$1" = clone ] && /bin/mkdir -p "${{5%/*}}" && /bin/cp -R '{}' "$5""#,
        remote.display()
    );
    let ended = init(&home, &programs, URL, &clone);
    assert!(ended.status.success(), "{ended:?}");
    assert!(String::from_utf8_lossy(&ended.stdout).contains("host setup"), "{ended:?}");
    assert_eq!(fs::read_to_string(home.join(".greeting")).unwrap(), "hello\n");
    assert_eq!(fs::read_to_string(home.join(".own")).unwrap(), "this");
    assert!(home.join(".claude/skills/one/SKILL.md").exists());

    fs::remove_file(home.join(".greeting")).unwrap();
    let wrong = Command::new(env!("CARGO_BIN_EXE_aqt-rig"))
        .args(["init", "--profile", "other", "--no-timer", "--install-tools", "never"])
        .current_dir(&home)
        .env_clear()
        .envs([("HOME", &home), ("PATH", &programs)])
        .output()
        .unwrap();
    assert!(
        String::from_utf8_lossy(&wrong.stderr).contains(&format!("is for {other}")),
        "{wrong:?}"
    );
    assert!(!home.join(".greeting").exists());
}
