//! CI supplies an unmodified previous release. Run these tests with --ignored.
#![allow(clippy::unwrap_used)]
use serde_json::Value;
use std::fs;
use std::path::{Path, PathBuf};
use std::process::Command;

fn previous() -> PathBuf {
    PathBuf::from(std::env::var_os("AQT_RIG_TEST_RELEASE").unwrap())
}

fn command(program: &Path, home: &Path) -> Command {
    let mut command = Command::new(program);
    for (name, _) in std::env::vars_os() {
        let key = name.to_string_lossy();
        if key.starts_with("GIT_") || key.starts_with("AQT_RIG_") {
            command.env_remove(name);
        }
    }
    command
        .current_dir(home)
        .env("HOME", home.parent().unwrap())
        .env("USERPROFILE", home.parent().unwrap())
        .env("GIT_CONFIG_GLOBAL", home.parent().unwrap().join("gitconfig"))
        .env("GIT_CONFIG_NOSYSTEM", "1");
    command
}

struct Machine {
    _area: tempfile::TempDir,
    home: PathBuf,
    repo: PathBuf,
}

impl Machine {
    fn new() -> Self {
        let area = tempfile::tempdir().unwrap();
        let base = rig_native::links::resolve(area.path()).unwrap();
        let home = base.join("home");
        fs::create_dir(&home).unwrap();
        fs::write(base.join("gitconfig"), "[user]\nname = Test\nemail = test@example.com\n[init]\ndefaultBranch = main\n[core]\nautocrlf = false\n").unwrap();
        Self { _area: area, home, repo: base.join("repo") }
    }

    fn run(&self, program: &Path, args: &[&str]) -> Vec<u8> {
        let mut cmd = command(program, &self.home);
        cmd.arg("--home").arg(&self.home);
        if args[0] != "new" {
            cmd.arg("--repo").arg(&self.repo);
        }
        let output = cmd.args(args).output().unwrap();
        assert!(output.status.success(), "{program:?} {args:?}: {output:?}");
        output.stdout
    }

    fn commit(&self) {
        for args in [vec!["add", "-A"], vec!["commit", "-qm", "change"]] {
            let output = command(Path::new("git"), &self.home)
                .current_dir(&self.repo)
                .args(args)
                .output()
                .unwrap();
            assert!(output.status.success(), "{output:?}");
        }
    }
}

fn write(path: &Path, text: &str) {
    fs::create_dir_all(path.parent().unwrap()).unwrap();
    fs::write(path, text).unwrap();
}
const EMPTY: &str = r#"import { profile, rig } from "aqt-rig";

export default rig({
  profiles: {
    lin: profile("linux", () => {}),
    mac: profile("mac", () => {}),
    win: profile("windows", () => {}),
  },
  default: { linux: "lin", mac: "mac", windows: "win" },
});
"#;

fn files(home: &Path) -> std::collections::BTreeMap<PathBuf, Vec<u8>> {
    fn visit(home: &Path, path: &Path, found: &mut std::collections::BTreeMap<PathBuf, Vec<u8>>) {
        let relative = path.strip_prefix(home).unwrap();
        if relative.starts_with(".local/state/aqt-rig") {
            return;
        }
        if path.is_symlink() {
            found.insert(
                relative.into(),
                fs::read_link(path).unwrap().to_string_lossy().into_owned().into_bytes(),
            );
        } else if path.is_dir() {
            for entry in fs::read_dir(path).unwrap() {
                visit(home, &entry.unwrap().path(), found);
            }
        } else {
            found.insert(relative.into(), fs::read(path).unwrap());
        }
    }
    let mut result = std::collections::BTreeMap::new();
    visit(home, home, &mut result);
    result
}

#[test]
#[ignore = "requires AQT_RIG_TEST_RELEASE"]
fn published_release_preserves_edits_follows_moved_skills_and_gives_back() {
    let m = Machine::new();
    let rust = Path::new(env!("CARGO_BIN_EXE_aqt-rig"));
    let old = previous();
    let settings = m.home.join(".claude/settings.json");
    write(&settings, r#"{"theme":"dark"}"#);
    m.run(&old, &["new", m.repo.to_str().unwrap(), "--yes", "--skill", "none"]);
    m.commit();
    m.run(&old, &["apply"]);
    let written = fs::read_to_string(&settings).unwrap();
    let edited = written.replacen(r#""env": {"#, r#""env": { "MINE": "kept","#, 1);
    assert_ne!(written, edited);
    write(&settings, &edited);
    let skill = m.home.join(".claude/skills/review");
    assert!(skill.is_symlink());
    let before = files(&m.home);
    for _ in 0..2 {
        m.run(rust, &["apply"]);
        assert_eq!(files(&m.home), before);
    }
    let skills = m.repo.join("common/agents/skills");
    fs::create_dir(skills.join("team")).unwrap();
    fs::rename(skills.join("review"), skills.join("team/review")).unwrap();
    m.commit();
    m.run(rust, &["apply"]);
    assert!(skill.join("SKILL.md").is_file());
    write(&m.repo.join("rig.ts"), EMPTY);
    m.commit();
    m.run(rust, &["apply"]);
    let mut left = files(&m.home);
    let kept: Value =
        serde_json::from_slice(&left.remove(Path::new(".claude/settings.json")).unwrap()).unwrap();
    assert_eq!(kept["theme"], "dark");
    assert_eq!(kept["env"]["MINE"], "kept");
    left.remove(Path::new(".claude/settings.json.pre-aqt-rig"));
    assert!(left.is_empty(), "{:?}", left.keys());
}

#[test]
#[ignore = "requires AQT_RIG_TEST_RELEASE"]
fn argus_module_update_keeps_manual_policy_separate() {
    let m = Machine::new();
    let rust = Path::new(env!("CARGO_BIN_EXE_aqt-rig"));
    write(&m.repo.join("rig.yaml"), "\n");
    write(&m.home.join(".config/argus/worker.json"), r#"{"manual":true}"#);
    m.run(&previous(), &["module", "add", "argus"]);
    write(
        &m.repo.join("rig.ts"),
        r#"import { profile, rig } from "aqt-rig";
import { argus } from "./lib/argus/index.ts";
export default rig({ profiles: {
  trial: profile("linux", (m) => { argus(m, { url: "https://hub.example.org", release: "path" }); }),
}, default: { linux: "trial" } });
"#,
    );
    let before = files(&m.home);
    write(&m.repo.join("rig.yaml"), "rig: \">=0.12.0\"\n");
    m.run(rust, &["module", "update", "argus"]);
    let plan: Value = serde_json::from_slice(&m.run(rust, &["plan", "trial", "--json"])).unwrap();
    let planned: Vec<_> = plan["result"]["calls"]
        .as_array()
        .unwrap()
        .iter()
        .filter(|c| c["kind"] == "file")
        .collect();
    assert_eq!(planned.len(), 1);
    assert_eq!(planned[0]["target"], "~/.config/argus/rig-worker.json");
    assert_eq!(planned[0]["format"], "text");
    assert_eq!(files(&m.home), before);
}

#[test]
#[ignore = "requires AQT_RIG_TEST_RELEASE"]
fn round_trip_preserves_originals_and_edits() {
    let go = previous();
    let area = tempfile::tempdir().unwrap();
    let rust = Path::new(env!("CARGO_BIN_EXE_aqt-rig"));
    let home = area.path().join("home");
    let repo = area.path().join("config");
    fs::create_dir(&home).unwrap();
    fs::create_dir(&repo).unwrap();

    let run = |program: &Path, args: &[&str], code: i32| {
        let output = command(program, &home).current_dir(&repo).args(args).output().unwrap();
        assert_eq!(output.status.code(), Some(code), "{program:?} {args:?}: {output:?}");
        output.stdout
    };
    let git = |args: &[&str]| run(Path::new("git"), args, 0);
    git(&["init", "-q", "-b", "main"]);
    git(&["config", "core.autocrlf", "false"]);
    fs::write(repo.join(".gitignore"), ".rig/\n").unwrap();
    fs::write(repo.join("rig.yaml"), "").unwrap();
    let declare = |calls: &str| {
        let source = format!(
            r#"import {{ profile, rig }} from "aqt-rig";
const host = (os) => profile(os, (m) => {{ {calls} }});
export default rig({{
  profiles: {{ linux: host("linux"), mac: host("mac"), windows: host("windows") }},
  default: {{ linux: "linux", mac: "mac", windows: "windows" }},
}});
"#
        );
        fs::write(repo.join("rig.ts"), source).unwrap();
        git(&["add", "-A"]);
        git(&[
            "-c",
            "user.name=Tester",
            "-c",
            "user.email=t@example.org",
            "commit",
            "-qm",
            "declare",
        ]);
    };
    let rig = |program: &Path, args: &[&str], code| {
        let paths = ["--repo", repo.to_str().unwrap(), "--home", home.to_str().unwrap()];
        run(program, &[&paths, args].concat(), code)
    };
    let original = home.join("original.txt");
    let edited = home.join("edited.txt");
    fs::write(&original, b"before Rig").unwrap();
    declare(r#"m.text("~/original.txt", "one"); m.text("~/edited.txt", "alpha");"#);
    rig(&go, &["init", "--no-timer", "--install-tools", "never", "--replace-in-the-way"], 0);
    assert_eq!(fs::read(&original).unwrap(), b"one");
    assert_eq!(fs::read(&edited).unwrap(), b"alpha");

    rig(rust, &["apply"], 0);
    let history: Value = serde_json::from_slice(&rig(rust, &["history", "--json"], 0)).unwrap();
    let id = history["result"]["runs"][0]["id"].as_str().unwrap();
    declare(r#"m.text("~/original.txt", "two"); m.text("~/edited.txt", "beta");"#);
    rig(rust, &["apply"], 0);
    assert_eq!(fs::read(&original).unwrap(), b"two");
    rig(rust, &["rollback", id], 0);
    let hold = home.join(".local/state/aqt-rig/rollback.json");
    let marker = fs::read(&hold).unwrap();
    assert_eq!(fs::read(&edited).unwrap(), b"alpha");
    fs::write(&edited, b"owner edit during hold").unwrap();
    if let Some(bridge) = std::env::var_os("AQT_RIG_TEST_BRIDGE") {
        for args in [&["apply"][..], &["sync", "--no-push"], &["pin", "0.12.0"]] {
            rig(Path::new(&bridge), args, 3);
            assert_eq!(fs::read(&original).unwrap(), b"one");
            assert_eq!(fs::read(&edited).unwrap(), b"owner edit during hold");
            assert_eq!(fs::read(&hold).unwrap(), marker);
        }
    }
    rig(rust, &["resume"], 0);
    assert!(!hold.exists());
    assert_eq!(fs::read(&original).unwrap(), b"two");
    assert_eq!(fs::read(&edited).unwrap(), b"owner edit during hold");

    fs::write(&edited, b"owner edit").unwrap();
    rig(&go, &["apply"], 0);
    assert_eq!(fs::read(&edited).unwrap(), b"owner edit");
    declare("");
    rig(&go, &["apply"], 0);
    assert_eq!(fs::read(&original).unwrap(), b"before Rig");
    assert_eq!(fs::read(&edited).unwrap(), b"owner edit");
}
