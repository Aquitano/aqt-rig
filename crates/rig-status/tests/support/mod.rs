//! Machines and repos for the tests, each in a folder that goes when the test ends.
#![allow(clippy::panic, clippy::unwrap_used)]

use std::ffi::OsString;
use std::fs;
use std::path::PathBuf;
use std::process::Command;
use std::sync::LazyLock;

use rig_config::{Config, NamedBy, Os, Repo, Tree};
use rig_script::{Limits, evaluate};
use rig_state::Moment;
use rig_sync::Git;
use rig_tools::{Environment, Interrupt, Place};
use serde_json::{Value, json};
use tempfile::TempDir;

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
        fs::set_permissions(path, std::os::unix::fs::PermissionsExt::from_mode(0o755)).unwrap();
    }

    /// The folder of programs, and git and sh from where they are.
    pub fn path(&self) -> String {
        let bin = self.root.path().join("bin");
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
        let own = ["user.name=t", "user.email=t@example.test", "commit.gpgsign=false"];
        let output = Command::new("git")
            .arg("-C")
            .arg(self.repo())
            .args(own.iter().flat_map(|setting| ["-c", setting]))
            .args(args)
            .output()
            .unwrap();
        assert!(output.status.success(), "{args:?}: {}", String::from_utf8_lossy(&output.stderr));
    }

    pub fn checkout(&self) -> Git {
        Git::new(self.repo(), "main".into(), None)
    }

    pub fn config(&self) -> Config {
        let (repo, home, limits) = (self.repo(), self.home(), Limits::default());
        Config::read(Tree::on_disk(&repo), || evaluate(&repo, Some(&home), &limits, &mut |_| {}))
    }
}

/// A `rig.ts` with the profile `dev`, for this machine.
pub fn rig_ts(body: &str) -> String {
    let os = Os::current().name();
    format!(
        "import {{ env, profile, rig, shell }} from \"aqt-rig\";\nvoid [env, shell];\nexport default rig({{\n  profiles: {{\n    dev: profile(\"{os}\", (m) => {{\n{body}\n    }}),\n  }},\n  default: {{ {os}: \"dev\" }},\n}});\n"
    )
}

pub fn moment(text: &str) -> Moment {
    serde_json::from_value(json!(text)).unwrap()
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
