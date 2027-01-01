//! What the program answers tsc, which asks it for the types of a repo and of its data files.
#![allow(clippy::unwrap_used)]

use std::fs;
use std::io::{BufRead, BufReader, Read, Write};
use std::path::{Path, PathBuf};
use std::process::{Child, ChildStdout, Command, Stdio};

use serde_json::{Value, json};

const RIG: &str = r#"import { profile, rig, type RepoPath, type SkillNames } from "aqt-rig";
import plans from "./plans.toml";
import preferences from "./preferences.yaml";
const selected: keyof typeof plans = preferences.plan;
const file: RepoPath = "base/new";
const skills: SkillNames<"skills">[] = ["review", "lint"];
const linux = profile("linux", () => {});
export default rig({ profiles: { lin: linux } });
"#;

struct Repo(tempfile::TempDir);

impl Repo {
    fn new() -> Self {
        let repo = Self(tempfile::tempdir().unwrap());
        let project = include_str!("../../../examples/typed-data/tsconfig.json");
        repo.write("tsconfig.json", project);
        repo.write("rig.yaml", "{}\n");
        repo.write("rig.ts", RIG);
        repo.write("plans.toml", "[free]\nprice = 0\n");
        repo.write("preferences.yaml", "plan: free\n");
        repo.write("skills/review/SKILL.md", "# review\n");
        repo.write("base/old", "old");
        repo.git(&["init", "-q", "-b", "main"]);
        repo.git(&["add", "-A"]);
        repo.git(&["commit", "-qm", "first"]);
        repo
    }

    fn path(&self) -> PathBuf {
        self.0.path().join("repo")
    }

    fn write(&self, name: &str, text: &str) {
        let path = self.path().join(name);
        fs::create_dir_all(path.parent().unwrap()).unwrap();
        fs::write(path, text).unwrap();
    }

    fn command(&self, program: &str) -> Command {
        let mut command = Command::new(program);
        for (name, _) in std::env::vars_os() {
            if rig_sync::points_elsewhere(&name.to_string_lossy()) {
                command.env_remove(name);
            }
        }
        command.current_dir(self.path()).env("AQT_RIG_HOME", self.0.path().join("home"));
        command.env("AQT_RIG_AGENT_SCHEMAS", "pinned");
        command
    }

    fn git(&self, args: &[&str]) {
        let identity = ["-c", "user.name=a", "-c", "user.email=a@example.test"];
        let mut git = self.command("git");
        let git = git.args(identity).args(["-c", "commit.gpgSign=false"]).args(args);
        assert!(git.status().unwrap().success(), "{args:?}");
    }

    /// Writes the files of the mapper into a checkout, whatever the types there say.
    fn prepare(&self, checkout: &Path) {
        let mut validate = self.command(env!("CARGO_BIN_EXE_aqt-rig"));
        validate.arg("--repo").arg(checkout).arg("validate").output().unwrap();
        assert!(checkout.join(".rig/mapper/package.json").exists());
    }
}

struct Mapper {
    program: Child,
    output: BufReader<ChildStdout>,
}

impl Mapper {
    fn start(repo: &Repo, runs_once: bool) -> Self {
        let mut command = repo.command(env!("CARGO_BIN_EXE_aqt-rig"));
        let once = if runs_once { "1" } else { "" };
        command.arg("__map-rig-data").env("AQT_RIG_MAPPER_ONCE", once);
        let mut program = command.stdin(Stdio::piped()).stdout(Stdio::piped()).spawn().unwrap();
        let output = BufReader::new(program.stdout.take().unwrap());
        Self { program, output }
    }

    fn ask(&mut self, method: &str, params: Value) -> Value {
        let request = json!({"jsonrpc": "2.0", "id": 7, "method": method, "params": params});
        let request = request.to_string();
        let input = self.program.stdin.as_mut().unwrap();
        write!(input, "Content-Length: {}\r\n\r\n{request}", request.len()).unwrap();
        let mut header = String::new();
        self.output.read_line(&mut header).unwrap();
        let length: usize =
            header.trim().strip_prefix("Content-Length: ").unwrap().parse().unwrap();
        let mut body = vec![0; length + 2];
        self.output.read_exact(&mut body).unwrap();
        let answer: Value = serde_json::from_slice(&body).unwrap();
        assert_eq!(answer["id"], 7);
        answer["result"].clone()
    }

    fn open(&mut self, checkout: &Path) -> Value {
        let config = checkout.join("tsconfig.json");
        self.ask("openProject", json!({"projectHandle": "p", "configFileName": config}))
    }

    fn transform(&mut self, file: &Path, content: &str) -> Value {
        let params = json!({"projectHandle": "p", "fileName": file, "content": content});
        self.ask("transform", params)
    }
}

impl Drop for Mapper {
    fn drop(&mut self) {
        drop(self.program.stdin.take());
        assert!(self.program.wait().unwrap().success());
    }
}

#[test]
fn a_worktree_gives_its_types_and_is_opened_again_when_its_index_changes() {
    let repo = Repo::new();
    let checkout = repo.0.path().join("worktree");
    repo.git(&["worktree", "add", "-q", checkout.to_str().unwrap()]);
    repo.prepare(&checkout);
    let left = checkout.join(".rig").join("types-left");
    fs::create_dir(&left).unwrap();
    let mut mapper = Mapper::start(&repo, true);
    let project = mapper.open(&checkout);
    let watched = project["watchedFiles"].as_array().unwrap();
    let ends_with = |end: &str| watched.iter().any(|file| file.as_str().unwrap().ends_with(end));
    assert!(ends_with("/.git/worktrees/worktree/index"), "{watched:?}");
    assert!(ends_with("/worktree/.rig/mapper/repo.aqt"), "{watched:?}");
    let types = mapper.transform(&checkout.join(".rig/mapper/repo.aqt"), "")["text"].to_string();
    assert!(types.contains("base/old") && types.contains("review"), "{types}");
    assert!(left.exists(), "it may be the one of another mapper");
}

#[test]
fn data_and_what_is_wrong_in_it_keep_their_lines() {
    let repo = Repo::new();
    repo.write("machines.yaml", "laptop: lin\n");
    repo.prepare(&repo.path());
    let mut mapper = Mapper::start(&repo, false);
    mapper.open(&repo.path());
    let data = mapper.transform(&repo.path().join("plans.toml"), "[team]\nprice = 24\n");
    let module =
        "const data = { value: {\"team\":{\"price\":24}} } as const; export default data.value;";
    assert_eq!(data, json!({"extension": ".ts", "text": module}));
    let broken = mapper.transform(&repo.path().join("plans.toml"), "a = '\u{e9}'\nb = !");
    let at = &broken["diagnostics"][0];
    assert_eq!([&at["start"], &at["length"]], [9, 5], "in bytes: {broken}");

    let machines = repo.path().join("machines.yaml");
    let checked = mapper.transform(&machines, "# mine\r\nlaptop: lin\r\nserver: 001\r\n");
    let text = checked["text"].as_str().unwrap();
    let row = |name: &str, start: usize, length: usize| {
        json!([text.rfind(name).unwrap(), name.len(), start, length, 1, 0])
    };
    assert_eq!(checked["mappings"], json!([row("\"lin\"", 8, 11), row("\"001\"", 21, 11)]));
    assert_eq!(mapper.transform(&machines, "{}\n")["mappings"], json!([]));
    let empty = mapper.transform(&machines, "# no machine\n");
    assert_eq!(empty, json!({"extension": ".ts", "text": "export default undefined;"}));
}

#[test]
fn a_mapper_that_someone_else_wrote_gets_no_types() {
    let repo = Repo::new();
    repo.prepare(&repo.path());
    repo.write(".rig/mapper/package.json", "{}");
    let mut mapper = Mapper::start(&repo, true);
    assert_eq!(mapper.open(&repo.path())["watchedFiles"], json!([]));
    let types = mapper.transform(&repo.path().join(".rig/mapper/repo.aqt"), "");
    assert!(types["diagnostics"][0]["messageText"].as_str().unwrap().contains("validate"));
}

#[test]
fn tsc_that_watches_a_repo_sees_new_files_skills_and_machines() {
    if std::env::var_os("AQT_RIG_TEST_TSC").is_none_or(|set| set != "1") {
        eprintln!("skipped: set AQT_RIG_TEST_TSC=1 to run tsc --watch");
        return;
    }
    let repo = Repo::new();
    repo.prepare(&repo.path());
    let mut tsc = repo.command(if cfg!(windows) { "tsc.cmd" } else { "tsc" });
    tsc.args(["--noEmit", "--watch", "--runExternalCode", "--pretty", "false"]);
    let mut tsc = tsc.arg("--preserveWatchOutput").stdout(Stdio::piped()).spawn().unwrap();
    let mut lines = BufReader::new(tsc.stdout.take().unwrap()).lines();
    let mut finds = |errors: usize| {
        let mut said = String::new();
        for line in lines.by_ref() {
            let line = line.unwrap();
            said = said + &line + "\n";
            if line.contains(&format!("Found {errors} error")) {
                return said;
            }
        }
        panic!("tsc ended before it found {errors} errors:\n{said}");
    };
    finds(2);
    repo.write("base/new", "new");
    repo.write("skills/group/lint/SKILL.md", "# lint\n");
    finds(0);
    repo.write("preferences.yaml", "plan: team\n");
    finds(1);
    repo.write("plans.toml", "[free]\nprice = 0\n[team]\nprice = 24\n");
    finds(0);
    repo.write("machines.yaml", "# mine\nlaptop: liin\n");
    let said = finds(1);
    assert!(said.contains("machines.yaml(2,1)") && said.contains("\"lin\""), "{said}");
    repo.write("machines.yaml", "laptop: lin\n");
    finds(0);
    tsc.kill().unwrap();
    tsc.wait().unwrap();
}

/// A link there leads into a folder of the owner's, whose schema the one for the types would replace.
#[cfg(unix)]
#[test]
fn the_schema_for_the_types_is_never_written_through_a_link() {
    let repo = Repo::new();
    fs::remove_file(repo.path().join("tsconfig.json")).unwrap();
    repo.write(".env.schema", "NAME=\n");
    fs::create_dir(repo.path().join(".rig")).unwrap();
    std::os::unix::fs::symlink("..", repo.path().join(".rig/varlock")).unwrap();
    repo.command(env!("CARGO_BIN_EXE_aqt-rig")).args(["--repo", ".", "validate"]).output().unwrap();
    assert_eq!(fs::read_to_string(repo.path().join(".env.schema")).unwrap(), "NAME=\n");
}

#[test]
fn typescript_checks_module_options_and_the_repo_with_and_without_varlock() {
    if std::env::var("AQT_RIG_TEST_TSC").as_deref() != Ok("1") {
        return;
    }
    fn copy_files(from: &Path, to: &Path) {
        fs::create_dir_all(to).unwrap();
        for entry in fs::read_dir(from).unwrap() {
            let entry = entry.unwrap();
            let dest = to.join(entry.file_name());
            if entry.path().is_dir() {
                copy_files(&entry.path(), &dest);
            } else {
                fs::copy(entry.path(), dest).unwrap();
            }
        }
    }
    for fixture in ["loose", "mistakes"] {
        let repo = Repo(tempfile::tempdir().unwrap());
        let data = Path::new(env!("CARGO_MANIFEST_DIR")).join("../../internal/rigts/testdata");
        copy_files(&data.join(fixture), &repo.path());
        if fixture == "mistakes" {
            repo.write(
                "rig.ts",
                r#"import {profile, rig} from "aqt-rig";
export default rig({ profiles: { lin: profile("linux", () => {}) } });
"#,
            );
        }
        let rig = || {
            let mut cmd = repo.command(env!("CARGO_BIN_EXE_aqt-rig"));
            cmd.arg("--repo").arg(repo.path());
            cmd
        };
        for module in ["agents", "argus", "cliproxy", "git", "system", "t3code"] {
            let out = rig().args(["module", "add", module]).output().unwrap();
            assert!(out.status.success(), "{out:?}");
        }
        // The modules of a machine, which rig.ts never loads.
        let machines = r#"import { auto, host, hosts } from "aqt-rig";
import * as system from "./lib/system/index.ts";
export default hosts({
  lab: host({ user: "dev" },
    system.account({ uid: 1001, groups: ["audio"] }), [system.packages("jq"), system.swap("1G")], system.ssh,
    system.firewall({ allow: ["22/tcp"] }), auto(system.docker({ rootless: true, versions: { "docker-ce": "5:29.0" } })),
    system.nvidia("580-server"), system.browsers, system.rustCache({ size: "2G", memory: "512M" }), system.securityUpdates,
    system.passwordlessSudo, auto("own", (s) => s.service("x.service", { user: true, text: "" })),
  ),
});
"#;
        repo.write("hosts.ts", machines);
        let listed = rig().args(["host", "list"]).output().unwrap();
        let listed = String::from_utf8_lossy(&listed.stdout).into_owned();
        assert!(
            listed.contains("  auto  docker\n") && listed.contains("  hold  ssh\n"),
            "{listed}"
        );
        let mut validate = rig();
        if fixture == "loose" {
            validate.env("PATH", repo.path());
        }
        let validated = validate.arg("validate").output().unwrap();
        assert_eq!(
            repo.path().join(".rig/varlock-types.ts").exists(),
            fixture == "mistakes",
            "{validated:?}"
        );
        let out = repo
            .command(if cfg!(windows) { "tsc.cmd" } else { "tsc" })
            .args(["-p", ".", "--pretty", "false"])
            .output()
            .unwrap();
        assert!(out.status.success(), "{fixture}: {out:?}");
    }
}
