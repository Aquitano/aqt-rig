//! The releases of aqt-rig that take the place of the running one.

use std::path::{Path, PathBuf};

use rig_config::{Os, Pin, RELEASES, Release};
use rig_native::lock::LockError;
use rig_native::records::StateFolder;
use rig_state::{SelfUpgradeFailure, WantedRelease, WriterError, load, update};
use rig_system::{Installed, Programs, SELF_LIMIT, SELF_RETRY, SelfUpgrade, SelfUpgradeError};

use crate::session::Session;

impl Session<'_> {
    /// Fails unless the release exists, and says whether there is none or nobody could be asked.
    pub fn check_released(&self, release: &Release) -> Result<(), String> {
        let sums = format!("{RELEASES}/download/v{release}/checksums.txt");
        let found = self.machine.http().found(&sums, &self.machine.interrupt);
        found.map_err(|error| {
            if error.is_not_there() {
                format!("aqt-rig {release} has no release: {error}")
            } else {
                format!("cannot tell whether aqt-rig {release} is released: {error}")
            }
        })
    }

    /// Installs of aqt-rig through mise, for the program at `executable`.
    pub fn self_upgrade<'a>(
        &self,
        programs: &'a dyn Programs,
        executable: &'a Path,
        folder: &'a StateFolder,
    ) -> SelfUpgrade<'a> {
        let limit = (!self.is_at_terminal()).then_some(SELF_LIMIT);
        SelfUpgrade { programs, executable, running: self.release(), folder, limit }
    }

    /// Installs the oldest release that the pin of the repo allows, unless the owner chose a newer one
    /// it allows, and moves the job to it. It gives the binary that has to run this sync again, or
    /// `None` when this release stays: what kept it is said in lines and shows in `status`.
    pub fn follow_pin(
        &mut self,
        repo: &Path,
        wanted: &Release,
        held: Option<&WantedRelease>,
    ) -> Option<PathBuf> {
        let folder = self.state();
        let last = match load(&folder) {
            Ok(state) => state.self_upgrade,
            Err(error) => {
                self.screen.fail("release", error.to_string());
                return None;
            }
        };
        let is_recent = |last: &SelfUpgradeFailure| {
            last.release == wanted.to_string() && self.now().since(last.at) < SELF_RETRY
        };
        if last.as_ref().is_some_and(is_recent) {
            self.screen.info("release", format!("could not install {wanted} within the last day, so this sync does not try again; aqt-rig self-upgrade {wanted} does"));
            return None;
        }
        let installed = self.install_for(wanted, held, &folder);
        if self.machine.interrupt.is_raised() {
            return None;
        }
        let Installed { release, binary } = match installed {
            Ok(installed) => installed,
            Err(NotInstalled::Busy) => {
                let text = "another upgrade is running; the next sync tries again";
                self.screen.info("release", text);
                return None;
            }
            Err(NotInstalled::Held(error)) => {
                self.screen.info("release", format!("nothing is installed: {error}"));
                return None;
            }
            Err(NotInstalled::Failed(error)) => {
                let release = wanted.to_string();
                let failure = SelfUpgradeFailure { release, at: self.now(), error };
                let current = self.release_name();
                let text = format!(
                    "could not install {wanted}, and {current} stays in use: {}",
                    failure.error
                );
                self.keep_failure(&folder, Some(failure));
                self.screen.fail("release", text);
                return None;
            }
        };
        if last.is_some() {
            self.keep_failure(&folder, None);
        }
        self.screen.ok("release", format!("{release} is installed and runs this sync again"));
        match self.os() {
            // Reloading a job of launchd stops the job's own process before it can load the new one.
            Os::Mac => self.screen.info("timer", format!("the job keeps its binary and hands over to {release} on each run, since launchd would stop this run to change it; an aqt-rig sync started by hand moves it")),
            Os::Linux | Os::Windows => self.move_job_to(repo, &binary, &release, false, false),
        }
        Some(binary)
    }

    fn install_for(
        &mut self,
        wanted: &Release,
        held: Option<&WantedRelease>,
        folder: &StateFolder,
    ) -> Result<Installed, NotInstalled> {
        let interrupt = self.machine.interrupt.clone();
        let programs = self.programs(&interrupt);
        let programs = programs
            .map_err(|failure| NotInstalled::Failed(failure.message.unwrap_or_default()))?;
        self.screen.info(
            "release",
            format!("installing {wanted} through mise, as machine.yaml says self_upgrade: on"),
        );
        let pin = held.and_then(|held| Pin::parse(&held.release).ok());
        let pin = pin.unwrap_or_else(|| Pin::Exact(wanted.clone()));
        let executable = self.machine.executable.clone().unwrap_or_default();
        let upgrade = self.self_upgrade(&*programs, &executable, folder);
        upgrade.follow(wanted, &pin).map_err(|error| match error {
            SelfUpgradeError::Writer(WriterError::Lock(LockError::Held(_))) => NotInstalled::Busy,
            SelfUpgradeError::Writer(
                error @ (WriterError::Held { .. } | WriterError::Unreadable(_)),
            ) => NotInstalled::Held(error),
            SelfUpgradeError::Writer(WriterError::Lock(LockError::Io { .. }))
            | SelfUpgradeError::NotMise
            | SelfUpgradeError::Mise(_)
            | SelfUpgradeError::Unreadable(_)
            | SelfUpgradeError::NotListed(_)
            | SelfUpgradeError::Missing { .. }
            | SelfUpgradeError::DoesNotRun { .. }
            | SelfUpgradeError::OtherRelease { .. }
            | SelfUpgradeError::Ask(_)
            | SelfUpgradeError::NoLatest(_) => NotInstalled::Failed(error.to_string()),
        })
    }

    fn keep_failure(&mut self, folder: &StateFolder, failure: Option<SelfUpgradeFailure>) {
        if let Err(error) = update(folder, |state| state.self_upgrade = failure) {
            self.screen.fail("release", format!("could not save how it went: {error}"));
        }
    }
}

enum NotInstalled {
    /// Another upgrade is at work.
    Busy,
    /// A rollback began after the sync, which is no failure of the release.
    Held(WriterError),
    Failed(String),
}
