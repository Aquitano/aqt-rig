//! Machines and repos for the tests, each in a folder that goes when the test ends.
#![allow(dead_code, clippy::panic, clippy::unwrap_used, reason = "every test uses a part of it")]

use std::collections::BTreeMap;
use std::ffi::OsString;
use std::fs;
use std::path::{Path, PathBuf};
use std::process::Command;
use std::sync::LazyLock;
use std::time::{Duration, SystemTime};

use rig_config::{Config, Machine, NamedBy, Os, Repo, Tree};
use rig_script::{BuildError, Built, Limits, evaluate};
use rig_state::Moment;
use rig_sync::Git;
use rig_tools::{Environment, Interrupt, Place};
use serde_json::{Value, json};
use tempfile::TempDir;

/// Gives the same numbers on every run.
pub struct Random(pub u64);

impl Random {
    pub fn below(&mut self, end: usize) -> usize {
        self.0 ^= self.0 << 13;
        self.0 ^= self.0 >> 7;
        self.0 ^= self.0 << 17;
        usize::try_from(self.0 % end as u64).unwrap()
    }

    pub fn pick<'a, T: ?Sized>(&mut self, from: &[&'a T]) -> &'a T {
        from[self.below(from.len())]
    }

    pub fn chance(&mut self, one_in: usize) -> bool {
        self.below(one_in) == 0
    }
}

/// A folder with a home, a repo and a folder of programs that comes first on the path.
pub struct Scratch {
    pub root: TempDir,
}

impl Scratch {
    pub fn new() -> Self {
        let scratch = Self { root: tempfile::tempdir().unwrap() };
        for name in ["home", "repo", "bin"] {
            fs::create_dir(scratch.root.path().join(name)).unwrap();
        }
        scratch
    }

    pub fn home(&self) -> PathBuf {
        self.root.path().join("home")
    }

    pub fn repo(&self) -> PathBuf {
        self.root.path().join("repo")
    }

    /// Writes a file below the folder that holds the home and the repo.
    pub fn write(&self, path: &str, text: &str) -> PathBuf {
        let path = self.root.path().join(path);
        fs::create_dir_all(path.parent().unwrap()).unwrap();
        fs::write(&path, text).unwrap();
        path
    }

    pub fn program(&self, name: &str, script: &str) {
        let path = self.write(&format!("bin/{name}"), &format!("#!/bin/sh\n{script}\n"));
        #[cfg(unix)]
        fs::set_permissions(path, std::os::unix::fs::PermissionsExt::from_mode(0o755)).unwrap();
        #[cfg(not(unix))]
        let _ = path;
    }

    /// The folder of programs, and git and sh from where they are.
    pub fn path(&self) -> String {
        let bin = self.root.path().join("bin");
        if cfg!(windows) {
            return std::env::var("PATH").unwrap();
        }
        format!("{}:/usr/bin:/bin", bin.display())
    }

    pub fn place(&self, named_by: NamedBy) -> Place {
        let home = self.home();
        let variables: [(&str, OsString); 4] = [
            ("PATH", self.path().into()),
            ("HOME", home.clone().into()),
            ("USER", "me".into()),
            ("LOGNAME", "me".into()),
        ];
        Place {
            home,
            repo: Repo { path: self.repo(), named_by, skipped: None },
            environment: variables
                .into_iter()
                .map(|(name, value)| (name.into(), value))
                .collect::<Environment>(),
            interrupt: Interrupt::default(),
        }
    }

    pub fn git(&self, args: &[&str]) {
        git(&self.repo(), args);
    }

    pub fn commit(&self, message: &str) {
        self.git(&["add", "-A"]);
        self.git(&["commit", "-q", "--allow-empty", "-m", message]);
    }

    pub fn checkout(&self) -> Git {
        Git::new(self.repo(), "main".into(), None)
    }

    pub fn build(&self) -> Build {
        let limits = Limits::default();
        Build(evaluate(&self.repo(), Some(&self.home()), &limits, &mut |_| {}))
    }
}

pub fn git(at: &Path, args: &[&str]) {
    let own = ["user.name=t", "user.email=t@example.test", "commit.gpgsign=false"];
    let output = Command::new("git")
        .arg("-C")
        .arg(at)
        .args(own.iter().flat_map(|setting| ["-c", setting]))
        .args(args)
        .output()
        .unwrap();
    assert!(output.status.success(), "{args:?}: {}", String::from_utf8_lossy(&output.stderr));
}

/// What `rig.ts` gave, for both programs.
pub struct Build(pub Result<Built, BuildError>);

impl Build {
    pub fn config(&self, repo: &Path) -> Config {
        Config::read(Tree::on_disk(repo), || match &self.0 {
            Ok(built) => Ok(Built { plan: built.plan.clone(), files: built.files.clone() }),
            Err(error) => Err(error.clone()),
        })
    }

    /// The fields the Go tests read, with these names for the place and the message of a problem.
    pub fn question(&self, [file, reason]: [&str; 2]) -> Value {
        match &self.0 {
            Ok(built) => {
                let plan: Value = serde_json::from_str(built.plan.get()).unwrap();
                json!({"Plan": plan, "Files": built.files.keys().collect::<Vec<_>>()})
            }
            Err(error) => {
                let problem = error.problem.clone();
                let line = problem.as_ref().map_or(0, |problem| problem.line);
                let (path, message) =
                    problem.map(|problem| (problem.file, problem.message)).unwrap_or_default();
                json!({"Failed": error.to_string(), file: path, "Line": line, reason: message})
            }
        }
    }
}

/// A `rig.ts` with one profile per name, each for this machine.
pub fn rig_ts(profiles: &BTreeMap<&str, String>) -> String {
    let os = Os::current().name();
    let profiles: String = profiles
        .iter()
        .map(|(name, body)| format!("    {name}: profile(\"{os}\", (m) => {{\n{body}\n    }}),\n"))
        .collect();
    format!(
        "import {{ env, profile, rig, shell }} from \"aqt-rig\";\nvoid [env, shell];\nexport default rig({{\n  profiles: {{\n{profiles}  }},\n  default: {{ {os}: \"dev\" }},\n}});\n"
    )
}

pub fn moment(text: &str) -> Moment {
    serde_json::from_value(json!(text)).unwrap()
}

/// Dates a file, or a folder with everything in it.
pub fn set_age(path: &Path, age: Duration) {
    let at = SystemTime::now() - age;
    if path.is_dir() {
        for entry in fs::read_dir(path).unwrap() {
            set_age(&entry.unwrap().path(), age);
        }
    }
    fs::File::open(path).unwrap().set_modified(at).unwrap();
}

pub fn machine(id: Option<&str>, profile: Option<&str>) -> Machine {
    Machine { id: id.map(String::from), profile: profile.map(String::from), ..Machine::default() }
}

/// Checks a report against the contract with the programs that read it.
pub fn assert_is_a_report(document: &str) {
    static SCHEMA: LazyLock<jsonschema::Validator> = LazyLock::new(|| {
        let path =
            std::path::Path::new(env!("CARGO_MANIFEST_DIR")).join("../../docs/report.schema.json");
        let schema: Value = serde_json::from_slice(&fs::read(path).unwrap()).unwrap();
        jsonschema::validator_for(&schema).unwrap()
    });
    let report: Value = serde_json::from_str(document).unwrap();
    if let Err(error) = SCHEMA.validate(&report) {
        panic!("{error} at {}\n{document}", error.instance_path());
    }
}
