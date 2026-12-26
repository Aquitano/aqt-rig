//! The pre-push hook in real clones, and random pushes of a random history, compared with Go.
#![cfg(unix)]
#![allow(clippy::panic, clippy::unwrap_used)]

mod support;

use std::collections::BTreeMap;
use std::fmt::Write as _;
use std::fs;
use std::io::Write;
use std::os::unix::ffi::OsStrExt;
use std::os::unix::fs::{MetadataExt, PermissionsExt, symlink};
use std::path::{Path, PathBuf};
use std::process::{Command, Stdio};

use rig_config::EntryKind;
use rig_system::{HOOK_SCRIPT, HookPlace, PushedCommit, check_push, ensure_hook};
use serde_json::{Value, json};
use support::Dice;

const COMMITS: usize = 60;
const PUSHES: usize = 250;

fn git(folder: &Path, args: &[&str], input: &[u8]) -> String {
    let mut git = Command::new("git");
    git.arg("-C").arg(folder).args(args);
    for (name, _) in std::env::vars_os().filter(|(name, _)| name.as_bytes().starts_with(b"GIT_")) {
        git.env_remove(name);
    }
    let mut git = git.stdin(Stdio::piped()).stdout(Stdio::piped()).spawn().unwrap();
    git.stdin.take().unwrap().write_all(input).unwrap();
    let output = git.wait_with_output().unwrap();
    assert!(output.status.success(), "git {args:?}");
    String::from_utf8(output.stdout).unwrap().trim().to_owned()
}

/// Each commit changes some paths of its parent. A path can be a file, a script, a link, a submodule
/// or a folder.
fn history(dice: &mut Dice) -> Vec<u8> {
    let paths: [&[u8]; 24] = [
        b"rig.ts",
        b"rig.ts",
        b"rig.yaml",
        b"rig.yaml",
        b"rig.yaml/x",
        b".env.schema",
        b".env.schema/y",
        b"lib/a.ts",
        b"lib/b.mjs",
        b"lib/a.tsx",
        b"data/x.toml",
        b"data/y.yml",
        b"README.md",
        b"preferences/p.json",
        b"preferences/p.json/q",
        b"preferences/deep/x",
        b"skills/one/SKILL.md",
        b"skills/one/tool.ts",
        b"skills/one/deep/data.json",
        b"skills/two/tool.ts",
        b"SKILL.md",
        b"scripts/run.sh",
        "\u{fc}n\u{ef} x/a.ts".as_bytes(),
        b"bad\xff.ts",
    ];
    let mut stream = Vec::new();
    for commit in 1..=COMMITS {
        write!(stream, "commit refs/heads/c{commit}\nmark :{commit}\n").unwrap();
        write!(stream, "committer a <a@example.test> 1790000000 +0000\ndata 1\nx\n").unwrap();
        if commit > 1 && !dice.hits(12) {
            writeln!(stream, "from :{}", 1 + dice.below(commit - 1)).unwrap();
        } else {
            stream.extend(b"M 100644 inline rig.yaml\ndata 0\n\n");
        }
        for _ in 0..1 + dice.below(3) {
            let path = dice.one(&paths);
            let quoted: String = path.iter().fold(String::new(), |mut text, b| {
                write!(text, "\\{b:03o}").unwrap();
                text
            });
            let (mode, text) = match dice.below(12) {
                0 | 1 => {
                    writeln!(stream, "D \"{quoted}\"").unwrap();
                    continue;
                }
                2 => {
                    writeln!(stream, "M 160000 {} \"{quoted}\"", "ab".repeat(20)).unwrap();
                    continue;
                }
                3 => ("120000", dice.one(&["../x", "lib", "README.md"])),
                4 => ("100755", "script"),
                _ => {
                    let rig = [
                        "",
                        "rig: 0.10.0\n",
                        "sync:\n  branch: main\n",
                        "bad: 1\n",
                        "nope: 1\nmore: 2\n",
                        "rig: x\n",
                    ];
                    let is_rig = path == b"rig.yaml";
                    (
                        "100644",
                        if is_rig { dice.one(&rig) } else { dice.one(&["one", "two", "three\n"]) },
                    )
                }
            };
            write!(stream, "M {mode} inline \"{quoted}\"\ndata {}\n{text}\n", text.len()).unwrap();
        }
        stream.push(b'\n');
    }
    stream
}

fn push(dice: &mut Dice, commits: &[String]) -> Value {
    let (none, unknown) = ("0".repeat(40), "12".repeat(20));
    let mut refs = String::new();
    for _ in 0..1 + dice.below(2) {
        let local = if dice.hits(15) { none.clone() } else { dice.one(commits) };
        let theirs = match dice.below(8) {
            0 => none.clone(),
            1 => unknown.clone(),
            _ => dice.one(commits),
        };
        writeln!(refs, "refs/heads/main {local} refs/heads/main {theirs}").unwrap();
    }
    if dice.hits(10) {
        refs.insert_str(0, "\nno ref line\n");
    }
    json!({
        "Remote": dice.one(&["origin", "origin", "other", "https://example.test/x"]),
        "Refs": refs,
        "Problems": dice.one(&[vec![], vec![], vec!["rig.ts:1: one", "rig.ts:2: two"]]),
        "Fails": dice.hits(5),
    })
}

fn contents(root: &Path, folder: &Path, found: &mut BTreeMap<String, String>) {
    for entry in fs::read_dir(folder).unwrap() {
        let path = entry.unwrap().path();
        if path.is_dir() {
            contents(root, &path, found);
        } else {
            let name = path.strip_prefix(root).unwrap().to_string_lossy().into_owned();
            found.insert(name, String::from_utf8(fs::read(&path).unwrap()).unwrap());
        }
    }
}

fn answer(repo: &Path, push: &Value) -> Value {
    let mut builds = Vec::new();
    let mut build = |commit: PushedCommit<'_>| {
        let folder = commit.folder;
        let mut inputs = BTreeMap::new();
        contents(folder, folder, &mut inputs);
        let files = commit.files.iter().map(|file| {
            let (kind, target) = match &file.kind {
                EntryKind::File => ("file", String::new()),
                EntryKind::Link(target) => ("link", String::from_utf8(target.clone()).unwrap()),
                EntryKind::Submodule => ("submodule", String::new()),
                EntryKind::Folder => panic!("a commit lists no folder"),
            };
            json!([file.path.to_string(), kind, target])
        });
        builds.push(json!({
            "Inputs": inputs, "Files": files.collect::<Vec<_>>(),
            "Changed": commit.changed.map(|all| all.iter().map(ToString::to_string).collect::<Vec<_>>()),
        }));
        if push["Fails"] == true {
            let folder = folder.display();
            return Err(format!("{folder}/lib/a.ts:3: boom in {folder}"));
        }
        Ok(serde_json::from_value(push["Problems"].clone()).unwrap())
    };
    let refs = push["Refs"].as_str().unwrap().as_bytes();
    let done = check_push(repo, push["Remote"].as_str().unwrap(), refs, &mut build);
    let error = done.err().map(|error| error.to_string()).unwrap_or_default();
    json!({ "Error": without_folder(&error), "Builds": builds })
}

/// The name of the temporary folder is random.
fn without_folder(error: &str) -> String {
    error.split(" boom in ").next().unwrap().to_owned()
}

fn as_ours(go: &Value) -> Value {
    let build = |build: &Value| {
        let files = build["Files"].as_array().unwrap().iter().map(|file| {
            let kind = match file["Mode"].as_str().unwrap() {
                "100644" | "100755" => "file",
                "120000" => "link",
                "160000" => "submodule",
                other => panic!("{other}"),
            };
            json!([file["Path"], kind, file["Target"]])
        });
        json!({
            "Inputs": build["Inputs"], "Files": files.collect::<Vec<_>>(), "Changed": build["Changed"],
        })
    };
    let builds: Option<Vec<Value>> =
        go["Builds"].as_array().map(|builds| builds.iter().map(build).collect());
    json!({
        "Error": without_folder(go["Error"].as_str().unwrap()),
        "Builds": builds.unwrap_or_default(),
    })
}

#[test]
fn a_push_is_checked_and_refused_as_go_does() {
    let root = tempfile::tempdir().unwrap();
    let repo = root.path().join("repo");
    fs::create_dir(&repo).unwrap();
    git(&repo, &["init", "-q", "-b", "main"], b"");
    let mut dice = Dice(5);
    git(&repo, &["fast-import", "--quiet"], &history(&mut dice));
    let commits = git(&repo, &["for-each-ref", "--format=%(objectname)", "refs/heads"], b"");
    let commits: Vec<_> = commits.lines().map(str::to_owned).collect();
    assert_eq!(commits.len(), COMMITS);
    git(&repo, &["update-ref", "refs/remotes/origin/HEAD", &commits[3]], b"");
    let pushes: Vec<_> = (0..PUSHES).map(|_| push(&mut dice, &commits)).collect();
    let asked = json!({ "Repo": repo, "Pushes": pushes });
    let go = rig_oracle::ask("./internal/hook", "TestOraclePushes", asked.to_string().as_bytes());
    let go: Vec<Value> = serde_json::from_slice(&go).unwrap();
    assert_eq!(go.len(), PUSHES);
    let mut seen: BTreeMap<&str, usize> = BTreeMap::new();
    for (push, go) in pushes.iter().zip(&go) {
        assert_eq!(answer(&repo, push), as_ours(go), "{push:#}");
        let error = go["Error"].as_str().unwrap();
        let kinds =
            ["where aqt-rig reads a file", "does not parse", "does not build", "has problems"];
        let kind = kinds.into_iter().find(|kind| error.contains(kind));
        let passed = if go["Builds"].is_null() { "not built" } else { "built" };
        *seen.entry(kind.unwrap_or(passed)).or_default() += 1;
        assert!(kind.is_some() || error.is_empty(), "{error}");
    }
    println!("{seen:?}");
    assert!(seen.len() == 6 && seen.values().all(|seen| *seen >= 5), "{seen:?}");
}

/// Clones whose hook is missing, current, old, someone else's, not executable, a link, and moved by core.hooksPath.
fn clones(root: &Path) -> Vec<PathBuf> {
    let earlier = "#!/bin/sh\n# Written by aqt-rig for hooks.pre-push in rig.yaml; aqt-rig replaces or removes this file.\nold\n";
    let changed = HOOK_SCRIPT.replace("exit 0", "exit 7").replace('\n', "\r\n");
    let hooks = [
        None,
        Some(HOOK_SCRIPT),
        Some(earlier),
        Some(&changed),
        Some("#!/bin/sh\nmine\n"),
        Some(""),
    ];
    let mut clones = Vec::new();
    let mut clone = |name: &str| {
        let clone = root.join(name);
        fs::create_dir_all(&clone).unwrap();
        git(&clone, &["init", "-q"], b"");
        let hooks = clone.join(".git").join("hooks");
        fs::create_dir_all(&hooks).unwrap();
        clones.push(clone.clone());
        (clone, hooks)
    };
    for (at, hook) in hooks.into_iter().enumerate() {
        let (_, folder) = clone(&format!("hook {at}"));
        if let Some(hook) = hook {
            let path = folder.join("pre-push");
            fs::write(&path, hook).unwrap();
            fs::set_permissions(path, fs::Permissions::from_mode(0o755)).unwrap();
        }
    }
    let (_, folder) = clone("not executable");
    fs::write(folder.join("pre-push"), HOOK_SCRIPT).unwrap();
    fs::set_permissions(folder.join("pre-push"), fs::Permissions::from_mode(0o644)).unwrap();
    let (_, folder) = clone("dead link");
    symlink(root.join("written-through"), folder.join("pre-push")).unwrap();
    let (moved, _) = clone("outside");
    git(&moved, &["config", "core.hooksPath", root.join("shared").to_str().unwrap()], b"");
    let (inside, _) = clone("inside");
    git(
        &inside,
        &["config", "core.hooksPath", inside.join(".git/own/hooks").to_str().unwrap()],
        b"",
    );
    let (linked, _) = clone("linked");
    fs::create_dir_all(root.join("elsewhere")).unwrap();
    symlink(root.join("elsewhere"), linked.join(".git/away")).unwrap();
    git(
        &linked,
        &["config", "core.hooksPath", linked.join(".git/away/new").to_str().unwrap()],
        b"",
    );
    clones
}

#[test]
fn both_programs_write_the_same_hook_and_take_over_each_others() {
    let roots = [tempfile::tempdir().unwrap(), tempfile::tempdir().unwrap()];
    let all = roots.each_ref().map(|root| clones(root.path()));
    let ask = |clones: &[PathBuf]| -> Vec<[String; 3]> {
        let asked = serde_json::to_vec(clones).unwrap();
        serde_json::from_slice(&rig_oracle::ask("./internal/hook", "TestOracleEnsure", &asked))
            .unwrap()
    };
    let name = |place| match place {
        HookPlace::Unchanged => "unchanged",
        HookPlace::Installed => "installed",
        HookPlace::Foreign => "foreign",
        HookPlace::Outside => "outside",
    };
    let ours = |clone: &PathBuf| {
        let hook = ensure_hook(clone).unwrap();
        assert_eq!(hook.needs_owner(), ["foreign", "outside"].contains(&name(hook.place)));
        let path = hook.path.to_str().unwrap().to_owned();
        [name(hook.place).into(), path, hook.message().unwrap_or_default()]
    };
    let go = ask(&all[0]);
    let rust: Vec<_> = all[1].iter().map(ours).collect();
    let places: Vec<_> = rust.iter().map(|[place, ..]| place.as_str()).collect();
    assert_eq!(
        places,
        [
            "installed",
            "unchanged",
            "installed",
            "installed",
            "foreign",
            "foreign",
            "installed",
            "foreign",
            "outside",
            "installed",
            "outside"
        ]
    );
    let roots = roots.each_ref().map(|root| root.path().to_str().unwrap());
    for ((go, rust), clone) in go.iter().zip(&rust).zip(&all[1]) {
        assert_eq!(&go.clone().map(|text| text.replace(roots[0], roots[1])), rust, "{clone:?}");
        let [place, path, _] = rust;
        let hook = fs::read(path).ok();
        assert_eq!(hook, fs::read(path.replace(roots[1], roots[0])).ok(), "{clone:?}");
        if place == "installed" {
            assert_eq!(hook.as_deref(), Some(HOOK_SCRIPT.as_bytes()));
            let mode = fs::metadata(path).unwrap().mode();
            assert_eq!(mode & 0o100, 0o100, "git runs only an executable hook");
        }
    }
    assert!(!Path::new(roots[1]).join("written-through").exists());
    let again: Vec<_> = all[0].iter().map(ours).map(|[place, ..]| place).collect();
    let back: Vec<_> = ask(&all[1]).into_iter().map(|[place, ..]| place).collect();
    assert_eq!(again, back);
    assert!(again.iter().all(|place| place != "installed"), "{again:?}");
}

/// Runs the hook itself with a program in the place of aqt-rig.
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
