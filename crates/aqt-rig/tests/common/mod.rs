//! A temporary checkout and home for history and recovery tests.

use std::fs;
use std::io::Write as _;
use std::path::{Path, PathBuf};
use std::process::{Command, Output};

pub struct Machine {
    folder: tempfile::TempDir,
}

impl Machine {
    pub fn new() -> Self {
        let machine = Self { folder: tempfile::tempdir().unwrap() };
        fs::create_dir(machine.repo()).unwrap();
        machine.git(&["init", "-q", "-b", "main"]);
        // Git on Windows takes long to start, so this needs no command and leaves out the upkeep.
        let config = machine.repo().join(".git/config");
        let config = fs::File::options().append(true).open(config).unwrap();
        writeln!(&config, "[core]\nautocrlf = false\n[maintenance]\nauto = false\n[gc]\nauto = 0")
            .unwrap();
        fs::write(machine.repo().join("rig.yaml"), "").unwrap();
        // As the repo that `aqt-rig new` makes has it.
        fs::write(machine.repo().join(".gitignore"), ".rig/\n").unwrap();
        machine
    }

    pub fn home(&self) -> &Path {
        self.folder.path()
    }

    pub fn repo(&self) -> PathBuf {
        self.home().join("repo")
    }

    pub fn git(&self, args: &[&str]) -> String {
        let identity = ["-c", "user.name=sample", "-c", "user.email=sample@example.org"];
        let output = self
            .clean(Command::new("git"))
            .args(identity)
            .args(["-c", "commit.gpgSign=false", "-c", "core.autocrlf=false"])
            .args(args)
            .current_dir(self.repo())
            .output()
            .unwrap();
        assert!(output.status.success(), "{args:?}: {}", String::from_utf8_lossy(&output.stderr));
        String::from_utf8(output.stdout).unwrap().trim().into()
    }

    /// Without the repository that a git hook running these tests names.
    pub fn clean(&self, mut command: Command) -> Command {
        for (name, _) in std::env::vars_os() {
            if rig_sync::points_elsewhere(&name.to_string_lossy()) {
                command.env_remove(name);
            }
        }
        command.env("HOME", self.home()).env("USERPROFILE", self.home());
        command
    }

    pub fn declare(&self, calls: &str) {
        let rig = format!(
            r#"import {{ env, exists, profile, rig, shell }} from "aqt-rig";
const main = (os) => profile(os, (m) => {{ {calls} }});
export default rig({{
  profiles: {{ linux: main("linux"), mac: main("mac"), windows: main("windows") }},
  default: {{ linux: "linux", mac: "mac", windows: "windows" }},
}});
"#
        );
        fs::write(self.repo().join("rig.ts"), rig).unwrap();
    }

    pub fn commit(&self, calls: &str) -> String {
        self.declare(calls);
        self.git(&["add", "-A"]);
        self.git(&["commit", "-qm", "change"]);
        self.head()
    }

    /// The commit that is checked out, without a git to start.
    pub fn head(&self) -> String {
        let folder = self.repo().join(".git");
        let head = fs::read_to_string(folder.join("HEAD")).unwrap();
        let branch = head.strip_prefix("ref: ").map(|branch| folder.join(branch.trim()));
        match branch.map(fs::read_to_string) {
            None => head.trim().into(),
            Some(Ok(commit)) => commit.trim().into(),
            Some(Err(_)) => self.git(&["rev-parse", "HEAD"]),
        }
    }

    pub fn rig(&self, args: &[&str]) -> Output {
        self.start(args).output().unwrap()
    }

    pub fn apply(&self) {
        let output = self.rig(&["apply"]);
        assert!(output.status.success(), "{}", said(&output));
    }

    pub fn greeting(&self) -> String {
        fs::read_to_string(self.home().join(".greeting")).unwrap()
    }

    pub fn start(&self, args: &[&str]) -> Command {
        let mut command = self.clean(Command::new(env!("CARGO_BIN_EXE_aqt-rig")));
        command
            .args(args)
            .args(["--repo".as_ref(), self.repo().as_os_str()])
            .current_dir(self.home());
        command
    }

    /// Runs with a git of its own that ends aqt-rig at one point of a checkout.
    #[cfg(unix)]
    pub fn cut_off(&self, args: &[&str], checkout: &str, how: &str) {
        let before = format!(
            "case \" $* \" in *\" checkout --quiet --no-overwrite-ignore {checkout}\"*) cd \"$2\" || exit 1; for last; do case \"$last\" in --*) ;; *) to=$last;; esac; done; {how}; kill -9 $PPID; exit 1;; esac"
        );
        let path = path_with_git(self.home(), &before);
        let ended = self.start(args).env("PATH", path).output();
        assert_eq!(ended.unwrap().status.code(), None, "{checkout}: {how}");
    }
}

pub fn said(output: &Output) -> String {
    String::from_utf8_lossy(&[&*output.stdout, &*output.stderr].concat()).into_owned()
}

#[cfg(unix)]
pub fn write_program(path: &Path, script: &str) {
    use std::os::unix::fs::PermissionsExt;
    fs::create_dir_all(path.parent().unwrap()).unwrap();
    fs::write(path, script).unwrap();
    fs::set_permissions(path, fs::Permissions::from_mode(0o755)).unwrap();
}

/// A PATH that finds what is in this folder first.
#[cfg(unix)]
pub fn path_after(programs: &Path) -> std::ffi::OsString {
    let path = std::env::var_os("PATH").unwrap();
    std::env::join_paths([programs.into()].into_iter().chain(std::env::split_paths(&path))).unwrap()
}

/// A PATH whose git runs `before` and then the installed one, which is `$git` there.
#[cfg(unix)]
pub fn path_with_git(home: &Path, before: &str) -> std::ffi::OsString {
    let path = std::env::var_os("PATH").unwrap();
    let mut gits = std::env::split_paths(&path).map(|folder| folder.join("git"));
    let git = gits.find(|git| git.is_file()).unwrap();
    let programs = tempfile::tempdir_in(home).unwrap().keep();
    let script = format!("#!/bin/sh\ngit='{}'\n{before}\nexec \"$git\" \"$@\"\n", git.display());
    write_program(&programs.join("git"), &script);
    path_after(&programs)
}
