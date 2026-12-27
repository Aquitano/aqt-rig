#![cfg(unix)]
#![allow(clippy::panic, clippy::unwrap_used)]

mod support;

use std::fs;
use std::os::unix::fs::symlink;
use std::process::Command;

use rig_system::{HOOK_SCRIPT, check_push};
use support::git;

/// Each commit changes some paths of its parent. A path can be a file, a script, a link, a submodule
/// or a folder.
#[test]
fn only_a_missing_or_too_old_aqt_rig_lets_an_unchecked_push_through() {
    let root = tempfile::tempdir().unwrap();
    let hook = root.path().join("pre-push");
    fs::write(&hook, HOOK_SCRIPT).unwrap();
    let run = |code: i32| {
        let mut hook = Command::new("/bin/sh");
        hook.current_dir(root.path()).args(["pre-push", "origin", "url"]);
        hook.env("PATH", root.path()).env("STUB_EXIT", code.to_string());
        hook.output().unwrap().status.code()
    };
    assert_eq!(run(9), Some(0));
    // Let sh read "hook" as data. A concurrent fork can briefly keep a new executable open for writing.
    symlink("/bin/sh", root.path().join("aqt-rig")).unwrap();
    fs::write(
        root.path().join("hook"),
        r#"[ "$#" = 3 ] && [ "$*" = 'pre-push origin url' ] && exit "$STUB_EXIT"
exit 9
"#,
    )
    .unwrap();
    for (code, push) in [(0, 0), (1, 1), (2, 0), (3, 3)] {
        assert_eq!(run(code), Some(push));
    }
}

#[test]
fn a_push_whose_rig_yaml_git_lost_is_refused() {
    let repo = tempfile::tempdir().unwrap();
    let repo = repo.path();
    git(repo, &["init", "-q", "-b", "main"], b"");
    let commit = "commit refs/heads/main\ncommitter a <a@example.test> 1 +0000\ndata 1\nx\nM 100644 inline rig.yaml\ndata 9\nrig: 1.0\n\n";
    git(repo, &["fast-import", "--quiet"], commit.as_bytes());
    let object = git(repo, &["rev-parse", "HEAD:rig.yaml"], b"");
    let (start, rest) = object.split_at(2);
    fs::remove_file(repo.join(".git/objects").join(start).join(rest)).unwrap();
    let head = git(repo, &["rev-parse", "HEAD"], b"");
    let refs = format!("refs/heads/main {head} refs/heads/main {}\n", "0".repeat(40));
    let refused = check_push(repo, "origin", refs.as_bytes(), &mut |_| Ok(Vec::new()));
    let error = refused.unwrap_err().to_string();
    assert!(error.contains("git has no content for rig.yaml"), "{error}");
}
