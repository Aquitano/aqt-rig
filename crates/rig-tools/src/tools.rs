use std::ffi::{OsStr, OsString};
use std::fs;
use std::io;
use std::path::{Path, PathBuf};
use std::sync::{Mutex, PoisonError};
use std::time::{Duration, SystemTime};

use rig_native::atomic::{TEMPORARY, Whose, make_private_folder, private_draft, sweep};
use rig_native::process::RunError;
use rig_native::records::StateFolder;

use crate::http::{Expected, FetchError, Http};
use crate::pins::{Asset, Tool, platform};
use crate::place::{How, Place};
use crate::unpack::{UnpackError, unpack};
use crate::varlock::SCHEMA;

/// The file that tells tsc what to check. A repo without one has no type check.
pub const TSCONFIG: &str = "tsconfig.json";

/// Varlock sends no telemetry and writes no id into the home folder, and a shim of mise installs
/// nothing. Also the question for a version gets these.
pub(crate) const QUIET: [(&str, &str); 4] = [
    ("VARLOCK_TELEMETRY_DISABLED", "true"),
    ("DO_NOT_TRACK", "1"),
    ("MISE_AUTO_INSTALL", "false"),
    ("MISE_NOT_FOUND_AUTO_INSTALL", "false"),
];

/// The programs aqt-rig pins, as one repo gets them. It asks the Varlock it found for its version
/// once.
pub struct Tools<'p> {
    pub(crate) place: &'p Place,
    varlock: Mutex<Option<PathBuf>>,
    platform: String,
}

#[derive(Debug, thiserror::Error)]
#[error("install {tool}: {why}")]
pub struct InstallError {
    pub tool: Tool,
    #[source]
    pub why: WhyNotInstalled,
}

#[derive(Debug, thiserror::Error)]
pub enum WhyNotInstalled {
    #[error(transparent)]
    Fetch(#[from] FetchError),
    #[error(transparent)]
    Unpack(#[from] UnpackError),
    #[error(transparent)]
    Folder(#[from] io::Error),
    /// The copy is removed again.
    #[error("it does not start: {error}{needs}")]
    Start { error: RunError, needs: &'static str },
}

/// A program to start, and whether it answered the question for its version.
pub(crate) struct Found {
    pub program: PathBuf,
    pub answers: bool,
}

impl<'p> Tools<'p> {
    pub fn new(place: &'p Place) -> Self {
        Self { place, varlock: Mutex::new(None), platform: platform() }
    }

    pub fn place(&self) -> &'p Place {
        self.place
    }

    fn repo_has(&self, name: &str) -> bool {
        self.place.repo.path.join(name).exists()
    }

    /// Whether the repo has a use for the tool, so `aqt-rig tools` offers it.
    pub fn needs(&self, tool: Tool) -> bool {
        match tool {
            Tool::Varlock => self.repo_has(SCHEMA),
            Tool::TypeScript => self.place.repo.path.join(TSCONFIG).is_file(),
            Tool::Node => false,
        }
    }

    /// Says how to download a tool this machine lacks, when the repo needs it and there is one.
    pub fn install_hint(&self, tool: Tool) -> Option<String> {
        install_hint(tool, self.needs(tool), &self.platform)
    }

    /// Says how to get a tool that is not here at all, when the repo needs it.
    pub fn missing_hint(&self, tool: Tool) -> Option<String> {
        missing_hint(tool, self.needs(tool), &self.platform)
    }

    fn folder(&self, tool: Tool) -> PathBuf {
        let state = StateFolder::of(&self.place.home);
        state.path().join("tools").join(tool.name()).join(tool.version())
    }

    fn program(&self, tool: Tool, named: &str) -> PathBuf {
        let mut program = self.folder(tool);
        program.extend(named.split('/'));
        program
    }

    /// aqt-rig's own copy of a tool, where its download for this system puts it.
    pub fn own(&self, tool: Tool) -> PathBuf {
        let asset = tool.download_for(&self.platform);
        let named = || format!("{}{}", tool.name(), std::env::consts::EXE_SUFFIX);
        self.program(tool, &asset.map_or_else(named, |asset| asset.program))
    }

    /// Whether aqt-rig's own copy is there and starts. A broken one is downloaded again.
    pub fn has_own(&self, tool: Tool) -> bool {
        let own = self.own(tool);
        own.is_file() && self.version(&own, &self.search_path()).is_ok_and(|v| !v.is_empty())
    }

    pub fn has_varlock(&self) -> bool {
        self.varlock().is_some_and(|found| found.answers)
    }

    /// Where Varlock is looked for. `PATH` comes first, so the version a terminal runs wins over the
    /// shims of mise, which fail in a folder that pins none.
    pub(crate) fn search_path(&self) -> OsString {
        self.place.path_then_tools(self.own(Tool::Varlock).parent())
    }

    /// The first Varlock that answers. Without one it is the first that failed, since what that
    /// prints says why, and the next question looks again: a step may install one during the run.
    pub(crate) fn varlock(&self) -> Option<Found> {
        self.varlock_but(None)
    }

    /// The first Varlock on the path, unless one has answered already.
    pub(crate) fn unasked_varlock(&self) -> Option<PathBuf> {
        let known = self.varlock.lock().unwrap_or_else(PoisonError::into_inner);
        if known.as_ref().is_some_and(|program| program.exists()) {
            return None;
        }
        self.place.find(Tool::Varlock.name(), &self.search_path())
    }

    pub(crate) fn trust_varlock(&self, program: PathBuf) {
        *self.varlock.lock().unwrap_or_else(PoisonError::into_inner) = Some(program);
    }

    /// As [`Tools::varlock`], without asking `silent`, which is known not to answer.
    pub(crate) fn varlock_but(&self, silent: Option<&Path>) -> Option<Found> {
        let mut known = self.varlock.lock().unwrap_or_else(PoisonError::into_inner);
        if let Some(program) = known.as_ref().filter(|program| program.exists()) {
            return Some(Found { program: program.clone(), answers: true });
        }
        let path = self.search_path();
        let mut failed = None;
        for folder in std::env::split_paths(&path) {
            let Some(program) = self.place.find(Tool::Varlock.name(), folder.as_os_str()) else {
                continue;
            };
            let answers = silent != Some(program.as_path())
                && self.version(&program, &path).is_ok_and(|version| !version.is_empty());
            if answers {
                *known = Some(program.clone());
                return Some(Found { program, answers: true });
            }
            failed.get_or_insert(program);
        }
        failed.map(|program| Found { program, answers: false })
    }

    /// Asks a program for its version, with the `PATH` it would run with.
    pub(crate) fn version(&self, program: &Path, path: &OsStr) -> Result<String, RunError> {
        let mut set = vec![("PATH", path)];
        set.extend(QUIET.iter().map(|(name, value)| (*name, OsStr::new(value))));
        let how = How::captured(Duration::from_secs(10));
        let variables = self.place.environment.with(&set);
        let output = self.place.run(program, &["--version".as_ref()], variables, how)?;
        Ok(String::from_utf8_lossy(&output.stdout.kept).trim().into())
    }

    /// Makes a download aqt-rig's own copy of the tool, with what else it holds. Nothing gets into
    /// that folder before its SHA-256 matches, and a copy that does not start is removed.
    pub fn install(&self, http: &Http, tool: Tool, asset: &Asset) -> Result<(), InstallError> {
        self.unpacked(http, tool, asset)
            .and_then(|()| {
                let program = self.program(tool, &asset.program);
                let Err(error) = self.version(&program, &self.search_path()) else { return Ok(()) };
                fs::remove_dir_all(self.folder(tool))?;
                Err(WhyNotInstalled::Start { error, needs: self.system_needs(tool) })
            })
            .map_err(|why| InstallError { tool, why })
    }

    fn unpacked(&self, http: &Http, tool: Tool, asset: &Asset) -> Result<(), WhyNotInstalled> {
        let folder = self.folder(tool);
        let beside = folder.parent().unwrap_or(&folder);
        make_private_folder(beside)?;
        sweep(beside, Whose::Ours, SystemTime::now()).map_err(io::Error::other)?;
        let mut download = tempfile::Builder::new().prefix(TEMPORARY).tempfile_in(beside)?;
        let expected = Expected { url: &asset.url, sha256: &asset.sha256, size: Some(asset.size) };
        http.fetch(expected, &self.place.interrupt, download.as_file_mut())?;
        let staging = private_draft(TEMPORARY, beside)?;
        let unpacked = staging.path().join("unpacked");
        make_private_folder(&unpacked)?;
        unpack(download.path(), asset.packing, &unpacked, &asset.program)?;
        match fs::remove_dir_all(&folder) {
            Err(error) if error.kind() != io::ErrorKind::NotFound => return Err(error.into()),
            Ok(()) | Err(_) => {}
        }
        Ok(fs::rename(&unpacked, &folder)?)
    }

    fn system_needs(&self, tool: Tool) -> &'static str {
        match tool {
            Tool::Varlock | Tool::TypeScript => "",
            Tool::Node if self.platform.starts_with("linux-musl/") => {
                "; Node needs libstdc++ and libatomic, for example apk add libstdc++ libatomic"
            }
            Tool::Node if self.platform.starts_with("linux/") => {
                "; Node needs libstdc++ and libatomic"
            }
            Tool::Node => "",
        }
    }
}

pub(crate) fn install_hint(tool: Tool, needed: bool, platform: &str) -> Option<String> {
    let offered = needed && tool.download_for(platform).is_some();
    // It names no flags: a command copied from a run with --home would download into the real home.
    offered.then(|| "aqt-rig tools downloads one for this checkout".into())
}

pub(crate) fn missing_hint(tool: Tool, needed: bool, platform: &str) -> Option<String> {
    let elsewhere = || {
        format!(
            "aqt-rig has no download of {} for this machine, so install one on the tool path, for example with mise",
            tool.name()
        )
    };
    install_hint(tool, needed, platform).or_else(|| needed.then(elsewhere))
}
