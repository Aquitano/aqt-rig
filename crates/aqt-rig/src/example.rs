//! The example config repo, and a new repo made from it.

use std::ffi::OsString;
use std::fs;
use std::io::{self, ErrorKind, Write};
use std::path::{Path, PathBuf};

use include_dir::{Dir, include_dir};
use rig_config::{Manager, RELEASES, Release};
use rig_native::atomic::{private_draft, rename_new};
use rig_sync::{Git, GitError, list};
use rig_tools::SCHEMA;

use crate::agent_skill::{self, SkillError};
use crate::library::MANIFEST;
use crate::repo_files::make_folder;

pub static EXAMPLE: Dir<'_> = include_dir!("$CARGO_MANIFEST_DIR/../../examples/config-repo");

/// The folder that the example takes the shared skills from.
pub const SKILLS: &str = "common/agents/skills";
/// The coding agents the example can set up.
pub const AGENTS: [&str; 3] = ["claude", "codex", "opencode"];

const WORKFLOW: &str = ".github/workflows/aqt-rig.yml";
const RIG: &str = "rig.yaml";
const BASE: &str = "modules/base.ts";

/// Where the agent skill of a new repo goes.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum SkillPlace {
    Local,
    Global,
    None,
}

/// What a new repo has differently from the example.
#[derive(Clone, Debug)]
pub struct Choices {
    /// Some of [`AGENTS`], in that order.
    pub agents: Vec<&'static str>,
    /// Whether it holds values, which `.env.schema` declares.
    pub values: bool,
    /// Whether a workflow checks the config with the program of `release`.
    pub workflow: bool,
    pub skill: SkillPlace,
    /// What the timer's sync upgrades.
    pub upgrade: Vec<Manager>,
    /// This program's release, which the repo pins. A development build pins none.
    pub release: Option<Release>,
}

#[derive(Debug, thiserror::Error)]
pub enum NewError {
    #[error("{0} exists; give a new or empty folder")]
    Exists(String),
    #[error("{0} is not empty; give a new or empty folder")]
    NotEmpty(String),
    #[error("{path}: {source}")]
    File { path: PathBuf, source: io::Error },
    #[error("{0} appeared while the example was written")]
    Appeared(String),
    #[error("{why}\ncould not take back {left}, which stay in {folder}")]
    HalfMoved { why: Box<NewError>, left: String, folder: String },
    #[error("the example's {file} has {found} of {text:?} to replace, not one")]
    Example { file: &'static str, found: usize, text: &'static str },
    #[error(transparent)]
    Skill(#[from] SkillError),
    #[error(transparent)]
    Git(#[from] GitError),
}

impl NewError {
    fn at(path: &Path) -> impl Fn(io::Error) -> Self {
        move |source| Self::File { path: path.into(), source }
    }
}

/// A new repo that is built beside its place, so a failure leaves nothing there.
pub struct Building {
    folder: tempfile::TempDir,
    to: PathBuf,
    is_there: bool,
}

/// Whether an empty folder is at `path`. Anything else that is there is an error, a link too.
pub fn is_empty_folder(path: &Path) -> Result<bool, NewError> {
    let shown = || path.display().to_string();
    match path.symlink_metadata() {
        Err(error) if error.kind() == ErrorKind::NotFound => return Ok(false),
        Err(error) => return Err(NewError::at(path)(error)),
        Ok(found) if !found.is_dir() => return Err(NewError::Exists(shown())),
        Ok(_) => {}
    }
    match fs::read_dir(path).map_err(NewError::at(path))?.next() {
        None => Ok(true),
        Some(_) => Err(NewError::NotEmpty(shown())),
    }
}

impl Building {
    /// Writes the example as the choices want it.
    pub fn start(to: &Path, choices: &Choices) -> Result<Self, NewError> {
        let is_there = is_empty_folder(to)?;
        let beside = to.parent().unwrap_or(to);
        make_folder(beside).map_err(NewError::at(beside))?;
        let folder = private_draft(".aqt-rig-new-", beside).map_err(NewError::at(beside))?;
        let building = Self { folder, to: to.into(), is_there };
        write_all(&EXAMPLE, building.path())?;
        building.adjust(choices)?;
        Ok(building)
    }

    pub fn path(&self) -> &Path {
        self.folder.path()
    }

    /// Makes it a repository with `branch` as its first one. A monitor that the config of git names is
    /// not started here, since nothing could stop it once the folder has moved.
    pub fn init_git(&self, branch: &str) -> Result<(), NewError> {
        let branch = format!("--initial-branch={branch}");
        let args = ["-c", "core.fsmonitor=false", "init", "-q", &branch, "--end-of-options", "."];
        let git = Git::new(self.path().into(), String::new(), None);
        git.question(&args.map(AsRef::as_ref), &[], Vec::new())?;
        Ok(())
    }

    /// Moves it into place, and never over something that appeared there meanwhile.
    pub fn finish(self) -> Result<(), NewError> {
        let to = &self.to;
        if !self.is_there {
            rename(self.path(), to).map_err(|error| appeared(to, error))?;
            // It has moved, so there is nothing left to remove.
            let _ = self.folder.keep();
            return Ok(());
        }
        // Windows cannot replace a folder that someone works in.
        let mut moved: Vec<OsString> = Vec::new();
        for entry in fs::read_dir(self.path()).map_err(NewError::at(self.path()))? {
            let name = entry.map_err(NewError::at(self.path()))?.file_name();
            let target = to.join(&name);
            if let Err(error) = rename(&self.path().join(&name), &target) {
                let why = appeared(&target, error);
                moved.retain(|name| rename(&to.join(name), &self.path().join(name)).is_err());
                if moved.is_empty() {
                    return Err(why);
                }
                let left: Vec<_> = moved.iter().map(|name| name.to_string_lossy()).collect();
                let folder = to.display().to_string();
                return Err(NewError::HalfMoved { why: why.into(), left: list(&left), folder });
            }
            moved.push(name);
        }
        Ok(())
    }

    fn adjust(&self, choices: &Choices) -> Result<(), NewError> {
        let Choices { agents, values, workflow, skill, upgrade, release } = choices;
        let agents: Vec<_> = agents.iter().map(|agent| format!("{agent}: {{}}")).collect();
        let agents = match agents[..] {
            [] => "for: {}".into(),
            _ => format!("for: {{ {} }}", agents.join(", ")),
        };
        self.replace("modules/agents.ts", "for: { claude: {}, codex: {} }", &agents)?;
        if !upgrade.is_empty() {
            let managers: Vec<_> = upgrade.iter().map(|manager| manager.name()).collect();
            let hint = "# upgrade:\n#   every: weekly\n#   managers: [mise, brew-formulae]\n";
            let key = format!("upgrade:\n  every: weekly\n  managers: [{}]\n", managers.join(", "));
            self.replace(RIG, hint, &key)?;
        }
        if !values {
            let schema = self.path().join(SCHEMA);
            fs::remove_file(&schema).map_err(NewError::at(&schema))?;
            self.replace(BASE, "import { env, onPath,", "import { onPath,")?;
            self.replace(BASE, "{ name: m.user, email: env.GIT_EMAIL }", "{ name: m.user }")?;
        }
        if let Some(release) = release {
            let path = self.path().join(RIG);
            let pin =
                || writeln!(fs::OpenOptions::new().append(true).open(&path)?, "rig: \"{release}\"");
            pin().map_err(NewError::at(&path))?;
            let version = format!("\"version\": \"{release}\"");
            self.replace(MANIFEST, "\"version\": \"dev\"", &version)?;
        }
        match skill {
            SkillPlace::Local => {
                agent_skill::install_local(self.path(), SKILLS, release.as_ref())?;
            }
            SkillPlace::Global | SkillPlace::None => {}
        }
        if let (true, Some(release)) = (workflow, release) {
            let path = self.path().join(WORKFLOW);
            make_folder(path.parent().unwrap_or(&path)).map_err(NewError::at(&path))?;
            write_new(&path, workflow_of(release).as_bytes()).map_err(NewError::at(&path))?;
        }
        Ok(())
    }

    fn replace(&self, file: &'static str, text: &'static str, by: &str) -> Result<(), NewError> {
        let path = self.path().join(file);
        let whole = fs::read_to_string(&path).map_err(NewError::at(&path))?;
        match whole.matches(text).count() {
            1 => fs::write(&path, whole.replace(text, by)).map_err(NewError::at(&path)),
            found => Err(NewError::Example { file, found, text }),
        }
    }
}

fn write_all(folder: &Dir<'_>, to: &Path) -> Result<(), NewError> {
    for file in folder.files() {
        let path = to.join(file.path());
        fs::write(&path, file.contents()).map_err(NewError::at(&path))?;
    }
    for folder in folder.dirs() {
        let path = to.join(folder.path());
        fs::create_dir(&path).map_err(NewError::at(&path))?;
        write_all(folder, to)?;
    }
    Ok(())
}

/// Writes a file for this user alone.
fn write_new(path: &Path, data: &[u8]) -> io::Result<()> {
    let mut options = fs::OpenOptions::new();
    options.write(true).create_new(true);
    #[cfg(unix)]
    std::os::unix::fs::OpenOptionsExt::mode(&mut options, 0o600);
    options.open(path)?.write_all(data)
}

/// Says that something appeared at a path, or why the move failed otherwise.
fn appeared(path: &Path, error: io::Error) -> NewError {
    if [ErrorKind::AlreadyExists, ErrorKind::DirectoryNotEmpty].contains(&error.kind()) {
        NewError::Appeared(path.display().to_string())
    } else {
        NewError::at(path)(error)
    }
}

/// Moves to a path that holds nothing. On Windows a scanner can hold a file that was just written, so
/// it tries for about a second.
fn rename(from: &Path, to: &Path) -> io::Result<()> {
    let mut wait = std::time::Duration::from_millis(10);
    loop {
        match rename_new(from, to) {
            Err(error)
                if cfg!(windows)
                    && error.raw_os_error().is_some_and(|code| [5, 32, 33].contains(&code))
                    && wait.as_secs() == 0 =>
            {
                std::thread::sleep(wait);
                wait *= 2;
            }
            done => return done,
        }
    }
}

/// A workflow that checks the config with a release, whose archive it checks against the sums of the
/// release.
fn workflow_of(release: &Release) -> String {
    let archive = format!("aqt-rig_{release}_linux_amd64.tar.gz");
    format!(
        r#"# Checks the config on every push and pull request with aqt-rig {release}, the release that wrote it.
name: aqt-rig
on: [push, pull_request]
permissions:
  contents: read
jobs:
  check:
    runs-on: ubuntu-latest
    env:
      AQT_RIG_REPO: ${{{{ github.workspace }}}}
    steps:
      - uses: actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7.0.1
      - name: Install aqt-rig {release}
        run: |
          url={RELEASES}/download/v{release}
          curl -fsSLO "$url/{archive}"
          curl -fsSL "$url/checksums.txt" | grep ' {archive}$' | sha256sum -c -
          tar -xzf {archive} aqt-rig
          sudo install aqt-rig /usr/local/bin/aqt-rig
      # The Varlock and TypeScript this aqt-rig pins, so validate checks the values and the types.
      - run: aqt-rig tools --install-tools auto
      - run: aqt-rig validate --require-types
"#
    )
}

/// The start of the example's `.env.schema`, which explains how Varlock reads the values. The value of
/// the example is its last entry.
pub fn schema_header() -> &'static str {
    let schema = EXAMPLE.get_file(SCHEMA).and_then(|file| file.contents_utf8()).unwrap_or_default();
    schema.rfind("\n\n").and_then(|end| schema.get(..=end)).unwrap_or_default()
}
